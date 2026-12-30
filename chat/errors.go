package chat

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	// MaxHTTPErrorBodyBytes caps the response body bytes stored on HTTPError.Body.
	// Longer response bodies are truncated to a 64 KiB copy.
	MaxHTTPErrorBodyBytes = 64 * 1024

	// HTTPError.Error() bounds rendered fields on UTF-8 rune boundaries so
	// unbounded upstream error strings cannot flood logs, while leaving the
	// struct fields intact for programmatic parameter recovery.
	maxHTTPErrorProviderRunes    = 64
	maxHTTPErrorCodeRunes        = 128
	maxHTTPErrorDetailRunes      = 512
	maxHTTPErrorRedactInputRunes = 4096

	httpErrorRedactedPlaceholder = "[redacted]"
)

type httpErrorRedactionRule struct {
	pattern     *regexp.Regexp
	replacement string
}

const (
	// Unquoted single token: stops at whitespace, list/query separators, quotes,
	// backticks, backslashes, or any bracket/brace/paren delimiter so an unquoted
	// fallback never partially consumes a container like `[Bearer <token>]`.
	httpErrorSingleToken = `[^\s,;&'"` + "`" + `{}\[\]()\\]+`

	// Quoted or angle-bracketed value (closing delimiter optional for truncated inputs).
	httpErrorQuotedValue = `(?:\\"(?:[^"\\\r\n]|\\[^"])*(?:\\")?|"(?:\\.|[^"\\\r\n])*"?|'(?:\\.|[^'\\\r\n])*'?|` + "`[^`\\r\\n]*`?" + `|<[^<>=\s][^<>\r\n]*>?)`

	// Bracketed slice/list value:
	// - Go %#v slice literals: []string{"Bearer ..."}
	// - Escaped-JSON, double-quoted, or single-quoted string arrays (preserving `]` inside quotes)
	// - Unquoted Go http.Header / slice lists (`[Bearer tok]`, `[tok1 tok2]`, nested `[[tok]]`, or truncated `[tok...`)
	httpErrorBracketValue = `(?:\[\]string\{(?:\\.|"(?:\\.|[^"\\\r\n])*"|[^}\r\n])*\}?|\[[ \t]*\\"(?:[^"\\\r\n]|\\[^"])*\\"(?:[ \t]*,[ \t]*\\"(?:[^"\\\r\n]|\\[^"])*\\")*[ \t]*\]?|\[[ \t]*"(?:\\.|[^"\\\r\n])*"(?:[ \t]*,[ \t]*"(?:\\.|[^"\\\r\n])*")*[ \t]*\]?|\[[ \t]*'(?:\\.|[^'\\\r\n])*'(?:[ \t]*,[ \t]*'(?:\\.|[^'\\\r\n])*')*[ \t]*\]?|\[(?:[^\[\]\r\n]*|\[[^\[\]\r\n]*\]?)*\]?)`

	// Any container (bracketed, braced, parenthesized) or quoted credential value.
	httpErrorContainerOrQuotedValue = `(?:` + httpErrorBracketValue + `|` + httpErrorQuotedValue + `|\{(?:\\.|"(?:\\.|[^"\\\r\n])*"|'(?:\\.|[^'\\\r\n])*'|[^{}\r\n])*\}?|\((?:\\.|"(?:\\.|[^"\\\r\n])*"|'(?:\\.|[^'\\\r\n])*'|[^()\r\n])*\)?)`

	// HTTP authentication scheme keywords.
	httpErrorAuthScheme = `(?:bearer|basic|digest|token|apikey|api[-_]?key|oauth2?|dpop|gnap|mac|aws4-hmac-sha256|sharedkey|sharedaccesssignature|negotiate|ntlm|hoba|mutual|vapid|scram-sha-(?:1|256|512)|privatetoken|concealed)`

	// Comma-separated key=value auth parameters (Digest, AWS4-HMAC-SHA256, etc.).
	httpErrorAuthParamList = `[A-Za-z0-9_.-]+=(?:` + httpErrorQuotedValue + `|` + httpErrorSingleToken + `)(?:[ \t]*,[ \t]*[A-Za-z0-9_.-]+=(?:` + httpErrorQuotedValue + `|` + httpErrorSingleToken + `))*`

	// Single scheme-prefixed or raw credential value after Authorization-style keys.
	httpErrorAuthSingleItem = `(?:` + httpErrorContainerOrQuotedValue + `|` + httpErrorAuthParamList + `|(?:` + httpErrorAuthScheme + `\b[ \t]+)+(?:` + httpErrorContainerOrQuotedValue + `|` + httpErrorAuthParamList + `|` + httpErrorSingleToken + `)|` + httpErrorSingleToken + `)`

	// Authorization header value (including comma-joined multi-header schemes).
	httpErrorAuthValue = httpErrorAuthSingleItem + `(?:[ \t]*,[ \t]*(?:` + httpErrorAuthScheme + `\b[ \t]+)+(?:` + httpErrorContainerOrQuotedValue + `|` + httpErrorAuthParamList + `|` + httpErrorSingleToken + `))*`

	// Named credential field/header value (supports containers, quotes, optional auth scheme prefix, or opaque token).
	httpErrorNamedCredValue = `(?:` + httpErrorContainerOrQuotedValue + `|(?:` + httpErrorAuthScheme + `\b[ \t]+)+(?:` + httpErrorContainerOrQuotedValue + `|` + httpErrorSingleToken + `)|` + httpErrorSingleToken + `)`

	// Explicit credential header and field names.
	httpErrorNamedCredKey = `(?:x-api-key|x-goog-api-key|x-auth-token|x-auth-key|x-access-token|x-session-token|x-csrf-token|x-xsrf-token|x-amz-security-token|cf-api-token|cf-access-client-secret|(?:x|custom|gateway|proxy|upstream|backend|client|service|app|org|project|vendor|partner)-(?:[a-z0-9-]+-)?(?:api|auth|access|secret|private|gateway|proxy|client|service|bearer|session|oauth2?|security|refresh|signing|webhook|app)?-?(?:key|token|secret|password|passwd|pwd)s?|(?:set-)?cookie|(?:openai|anthropic|gemini|google|xai|groq|deepseek|ark|volcengine|byteplus|minimax|cloudflare|azure|aws|bedrock|jina|doubao|sakana|typesafe|codex|claude|moonshot|kimi|qwen|dashscope|mistral|cohere|together|fireworks|perplexity|openrouter|huggingface|hf|replicate|voyage)[-_]?(?:api[-_]?)?(?:key|token|secret)s?|api[-_]?keys?|apikeys?|api[ \t]+keys?(?:[ \t]+provided)?|(?:(?:access|refresh|id|auth|api|bearer|session|oauth2?|security|client|gateway|proxy|service|private|secret|personal|pat)[-_]?)tokens?|token|(?:(?:client|api|app|jwt|webhook|signing|aws|shared|consumer|master|admin|gateway|proxy)[-_]?)?secrets?|(?:secret|private|access|signing|master|admin|gateway|proxy|auth)[-_]?keys?|passwords?|passwd|pwd|passphrase|credentials?)`

	// Arbitrary prefixed credential key names (e.g. custom_api_key, my-gateway-token, proxy_password).
	httpErrorPrefixedCredKey = `[a-z0-9][a-z0-9_.-]*?(?:[-_]?(?:api[-_]?keys?|apikeys?|passwords?|passwd|pwd|passphrase|secrets?)|[-_]?(?:access|refresh|id|auth|api|bearer|session|oauth2?|security|client|gateway|proxy|service|private|secret)[-_]?tokens?|[-_]?(?:secret|private|access|signing|auth|gateway|proxy)[-_]?keys?)`
)

var httpErrorRedactionRules = []httpErrorRedactionRule{
	// URL authority userinfo (scheme://user:pass@host or scheme://token@host).
	{
		pattern:     regexp.MustCompile(`(?i)(\b[a-z][a-z0-9+.-]*://)[^\s/@"'\[\],;(){}]+@`),
		replacement: "${1}" + httpErrorRedactedPlaceholder + "@",
	},
	// URL query credential parameters (?key=..., &api_key=..., &token=..., &sig=...).
	{
		pattern:     regexp.MustCompile(`(?i)([?&](?:api[-_]?key|apikey|key|access[-_]?token|auth[-_]?token|token|auth|client[-_]?secret|secret|password|passwd|pwd|sig|signature|x-amz-security-token|x-amz-signature|x-goog-signature|x-goog-credential)=)` + httpErrorSingleToken),
		replacement: "${1}" + httpErrorRedactedPlaceholder,
	},
	// Authorization, Proxy-Authorization, and X-Authorization headers, map entries, bracketed logs, or assignments.
	{
		pattern:     regexp.MustCompile(`(?i)(?:(?:\\?["'` + "`" + `])?\b(?:proxy-|x-)?authorization\b(?:\\?["'` + "`" + `])?(?:[ \t]*[:=][ \t]*` + httpErrorAuthValue + `|[ \t]+\[[ \t]*` + httpErrorAuthScheme + `\b[^\[\]\r\n]*\]?|[ \t]+` + httpErrorAuthScheme + `\b[ \t]*(?:[:=][ \t]*|[ \t]+)(?:` + httpErrorContainerOrQuotedValue + `|` + httpErrorAuthParamList + `|` + httpErrorSingleToken + `))|\[[ \t]*(?:proxy-|x-)?authorization[ \t]*\](?:[ \t]*[:=][ \t]*` + httpErrorAuthValue + `|[ \t]*(?:\[[ \t]*` + httpErrorAuthScheme + `[ \t]*\][ \t]*)?` + httpErrorBracketValue + `|[ \t]+` + httpErrorAuthScheme + `\b[ \t]+(?:` + httpErrorContainerOrQuotedValue + `|` + httpErrorAuthParamList + `|` + httpErrorSingleToken + `)))`),
		replacement: httpErrorRedactedPlaceholder,
	},
	// Snake_case-prefixed Authorization (e.g. header_Authorization: Bearer ..., bad_authorization=..., header_Authorization: [Bearer ...]).
	{
		pattern:     regexp.MustCompile(`(?i)(^|[^A-Za-z0-9-])(?:proxy-|x-)?authorization\b(?:[ \t]*=[ \t]*` + httpErrorAuthValue + `|[ \t]*:?[ \t]*(?:\[[ \t]*` + httpErrorAuthScheme + `\b[^\[\]\r\n]*\]?|` + httpErrorAuthScheme + `\b[ \t]+(?:` + httpErrorContainerOrQuotedValue + `|` + httpErrorAuthParamList + `|` + httpErrorSingleToken + `)))`),
		replacement: "${1}" + httpErrorRedactedPlaceholder,
	},
	// Arbitrary prefixed credential keys (e.g. custom_api_key=..., "custom_api_key": "...", map[My-Custom-Api-Key:[...]]).
	// Runs before httpErrorNamedCredKey so hyphenated prefixes like `My-Custom-Api-Key:[...]` redact as a whole key.
	// Unquoted `prefix_api_key: prose` is intentionally excluded so diagnostic error codes like `invalid_api_key: Unsupported ...` stay intact.
	{
		pattern:     regexp.MustCompile(`(?i)(?:(?:\\?["'` + "`" + `])\b` + httpErrorPrefixedCredKey + `\b(?:\\?["'` + "`" + `])[ \t]*[:=][ \t]*` + httpErrorNamedCredValue + `|\b` + httpErrorPrefixedCredKey + `\b(?:[ \t]*=[ \t]*` + httpErrorNamedCredValue + `|[ \t]*:[ \t]*` + httpErrorBracketValue + `)|\[[ \t]*` + httpErrorPrefixedCredKey + `[ \t]*\](?:[ \t]*[:=][ \t]*` + httpErrorNamedCredValue + `|[ \t]*` + httpErrorBracketValue + `))`),
		replacement: httpErrorRedactedPlaceholder,
	},
	// Named credential headers, map entries, bracket-paired logs, and assignments (X-Api-Key, api_key, token, secret, password, etc.).
	{
		pattern:     regexp.MustCompile(`(?i)(?:(?:\\?["'` + "`" + `])?\b` + httpErrorNamedCredKey + `\b(?:\\?["'` + "`" + `])?[ \t]*[:=][ \t]*` + httpErrorNamedCredValue + `|\[[ \t]*` + httpErrorNamedCredKey + `[ \t]*\](?:[ \t]*[:=][ \t]*` + httpErrorNamedCredValue + `|[ \t]*` + httpErrorBracketValue + `))`),
		replacement: httpErrorRedactedPlaceholder,
	},
	// Bare plural "tokens" with bracketed/quoted token lists or non-numeric assignment (leaves integer counts like "tokens: 128000" intact).
	{
		pattern:     regexp.MustCompile(`(?i)(?:(?:\\?["'` + "`" + `])?\btokens\b(?:\\?["'` + "`" + `])?(?:[ \t]*[:=][ \t]*` + httpErrorContainerOrQuotedValue + `|[ \t]*=[ \t]*[A-Za-z_][^\s,;&'"` + "`" + `{}\[\]()\\]*)|\[[ \t]*tokens[ \t]*\](?:[ \t]*[:=][ \t]*` + httpErrorContainerOrQuotedValue + `|[ \t]*` + httpErrorBracketValue + `))`),
		replacement: httpErrorRedactedPlaceholder,
	},
	// Standalone bracketed auth-scheme slices (e.g. `[Bearer tok1, tok2]`, `[Bearer tok1 tok2]`, `[ApiKey tok]`, `[Bearer][tok]`).
	{
		pattern:     regexp.MustCompile(`(?i)(?:\[[ \t]*(?:bearer|basic|digest|apikey|api[-_]?key|dpop|gnap|oauth2?|aws4-hmac-sha256|sharedkey|sharedaccesssignature|negotiate|ntlm)\b[ \t:=-]+(?:\\"(?:[^"\\\r\n]|\\[^"])*(?:\\")?|"(?:\\.|[^"\\\r\n])*"|'(?:\\.|[^'\\\r\n])*'|` + "`[^`\\r\\n]*`" + `|[^\[\]\r\n])+\]?|\[[ \t]*(?:bearer|basic|digest|token|apikey|api[-_]?key|oauth2?|dpop)[ \t]*\][ \t]*(?:` + httpErrorContainerOrQuotedValue + `|` + httpErrorSingleToken + `))`),
		replacement: httpErrorRedactedPlaceholder,
	},
	// Standalone Bearer / DPoP / AWS4-HMAC-SHA256 / Digest credentials (including featureless opaque tokens and snake_case prefixes).
	{
		pattern:     regexp.MustCompile(`(?i)(^|[^A-Za-z0-9-])(?:(?:bearer|dpop)(?:[ \t]*[:=][ \t]*|[ \t]+)(?:` + httpErrorContainerOrQuotedValue + `|` + httpErrorSingleToken + `)|aws4-hmac-sha256[ \t]+(?:` + httpErrorAuthParamList + `|` + httpErrorContainerOrQuotedValue + `|` + httpErrorSingleToken + `)|digest[ \t]+` + httpErrorAuthParamList + `)`),
		replacement: "${1}" + httpErrorRedactedPlaceholder,
	},
	// Standalone Basic / ApiKey / Api-Key credentials (handles containers, quotes, base64, and featureless opaque tokens while preserving prose like "Basic authentication").
	{
		pattern:     regexp.MustCompile(`(^|[^A-Za-z0-9-])(?i:basic|apikey|api-key)[ \t]+(?:` + httpErrorContainerOrQuotedValue + `|(?:[A-Za-z0-9+/=_.:~-]*[0-9+/=_.:~][A-Za-z0-9+/=_.:~-]*|[A-Za-z0-9+/_.-]*[a-z][A-Z][A-Za-z0-9+/_.-]*|[A-Z]{2,}[A-Za-z0-9+/_.-]{2,}|[A-Za-z0-9+/_-]{16,}))`),
		replacement: "${1}" + httpErrorRedactedPlaceholder,
	},
	// Standalone auth keywords followed by a quoted (len >= 4) or bracketed token without `:`/`=`.
	{
		pattern:     regexp.MustCompile(`(?i)\b(?:api[ \t_-]?keys?|apikeys?|(?:(?:access|refresh|id|auth|api|bearer|session|oauth2?|security|client)[ \t_-])?tokens?|secrets?|passwords?|passwd)\b[ \t]+(?:` + httpErrorBracketValue + `|\\"(?:[^"\\\r\n]|\\[^"]){4,}(?:\\")?|"(?:\\.|[^"\\\r\n]){4,}"?|'(?:\\.|[^'\\\r\n]){4,}'?|` + "`[^`\\r\\n]{4,}`?" + `)`),
		replacement: httpErrorRedactedPlaceholder,
	},
	// Capitalized `Token` / `OAuth` auth schemes followed by container/quoted or credential-shaped tokens.
	{
		pattern:     regexp.MustCompile(`(^|[^A-Za-z0-9-])(?:Token|TOKEN|OAuth2?|OAUTH2?)[ \t]+(?:` + httpErrorContainerOrQuotedValue + `|(?:[A-Za-z0-9+/=._~-]*[0-9+/=~][A-Za-z0-9+/=._~-]*|[A-Za-z0-9+/_.-]*[a-z][A-Z][A-Za-z0-9+/_.-]*|[A-Za-z0-9+/_-]{20,}))`),
		replacement: "${1}" + httpErrorRedactedPlaceholder,
	},
	// Standalone provider/API key prefixes and JWTs (including after '_' in snake_case codes).
	{
		pattern:     regexp.MustCompile(`(?i)(^|[^A-Za-z0-9-])(?:sk-[a-z0-9_*-]{2,}(?:\.[a-z0-9_*-]+)*|sk_[a-z0-9_*-]{4,}(?:\.[a-z0-9_*-]+)*|gsk_[a-z0-9_*-]{6,}|xai-[a-z0-9_*-]{8,}|jina_[a-z0-9_-]{20,}|pplx-[a-z0-9_-]{20,})`),
		replacement: "${1}" + httpErrorRedactedPlaceholder,
	},
	{
		pattern:     regexp.MustCompile(`(^|[^A-Za-z0-9-])(?:AIza[0-9A-Za-z_-]{16,}|gh[pousr]_[A-Za-z0-9_]{16,}|github_pat_[A-Za-z0-9_]{16,}|hf_[A-Za-z0-9]{16,}|glpat-[A-Za-z0-9_-]{16,}|xox[baprs]-[A-Za-z0-9-]{10,}|(?:AKIA|ASIA)[0-9A-Z]{16}\b|eyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}(?:\.[A-Za-z0-9_-]+)?)`),
		replacement: "${1}" + httpErrorRedactedPlaceholder,
	},
}

// HTTPError reports an HTTP or protocol error from a chat provider without
// requiring callers to import vendor SDK error types.
//
// Body holds a bounded (up to MaxHTTPErrorBodyBytes) copy of the upstream
// response detail for parameter recovery when available, and nil otherwise.
// Error redacts credential-shaped substrings echoed in Code or Message, bounds
// rendered detail length, and never includes Body. During the SDK transition,
// Err preserves the underlying SDK error for errors.As and errors.Is callers.
type HTTPError struct {
	Provider   string
	StatusCode int
	Code       string
	Param      string
	Type       string
	Message    string
	Body       []byte // bounded response detail for parameter recovery; nil when unavailable
	RetryAfter string
	Err        error // original SDK error, via Unwrap
}

// Error formats the provider, HTTP status, code, and message without exposing
// Body or credentials. Credential-shaped substrings in Code and Message are
// redacted and the rendered detail is capped at 512 UTF-8 runes (Code at 128
// runes), leaving the struct fields unchanged. It is safe on a nil receiver or
// zero value.
func (e *HTTPError) Error() string {
	if e == nil {
		return "http error"
	}
	provider := sanitizeHTTPErrorField(e.Provider, maxHTTPErrorProviderRunes)
	code := sanitizeHTTPErrorField(e.Code, maxHTTPErrorCodeRunes)
	msg := sanitizeHTTPErrorField(e.Message, maxHTTPErrorDetailRunes)

	var detail string
	switch {
	case code != "" && msg != "":
		detail = truncateHTTPErrorRunes(redactHTTPErrorCredentials(code+": "+msg), maxHTTPErrorDetailRunes, "...")
	case code != "":
		detail = code
	case msg != "":
		detail = msg
	}

	if e.StatusCode > 0 {
		head := fmt.Sprintf("HTTP %d", e.StatusCode)
		if provider != "" {
			head = fmt.Sprintf("%s: %s", provider, head)
		}
		if detail != "" {
			return head + " " + detail
		}
		return head
	}

	if provider != "" && detail != "" {
		return provider + ": " + detail
	}
	if provider != "" {
		return provider + ": http error"
	}
	if detail != "" {
		return detail
	}
	return "http error"
}

func sanitizeHTTPErrorField(raw string, maxRunes int) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || maxRunes <= 0 {
		return ""
	}
	bounded := truncateHTTPErrorRunes(trimmed, maxHTTPErrorRedactInputRunes, "")
	redacted := strings.TrimSpace(redactHTTPErrorCredentials(bounded))
	return truncateHTTPErrorRunes(redacted, maxRunes, "...")
}

func redactHTTPErrorCredentials(s string) string {
	if s == "" {
		return ""
	}
	out := s
	for _, rule := range httpErrorRedactionRules {
		out = rule.pattern.ReplaceAllString(out, rule.replacement)
	}
	return out
}

func truncateHTTPErrorRunes(s string, maxRunes int, suffix string) string {
	if maxRunes <= 0 || s == "" {
		return ""
	}
	if len(s) <= maxRunes && utf8.ValidString(s) {
		return s
	}
	suffixRunes := utf8.RuneCountInString(suffix)
	keep := maxRunes
	useSuffix := false
	if suffixRunes > 0 && maxRunes > suffixRunes {
		keep = maxRunes - suffixRunes
		useSuffix = true
	}

	var b strings.Builder
	count := 0
	keepLen := 0
	for i := 0; i < len(s); {
		r, width := utf8.DecodeRuneInString(s[i:])
		if count == maxRunes {
			out := b.String()
			if useSuffix {
				return out[:keepLen] + suffix
			}
			return out
		}
		if r == utf8.RuneError && width == 1 {
			b.WriteRune('\uFFFD')
		} else {
			b.WriteRune(r)
		}
		count++
		if count == keep {
			keepLen = b.Len()
		}
		i += width
	}
	return b.String()
}

// Unwrap returns the underlying cause, preserving errors.As and errors.Is chains.
func (e *HTTPError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}
