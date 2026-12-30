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

var httpErrorRedactionRules = []httpErrorRedactionRule{
	// URL authority userinfo (scheme://user:pass@host or scheme://token@host).
	{
		pattern:     regexp.MustCompile(`(?i)(\b[a-z][a-z0-9+.-]*://)[^\s/@"']+@`),
		replacement: "${1}" + httpErrorRedactedPlaceholder + "@",
	},
	// Authorization and Proxy-Authorization headers or assignments at word boundaries.
	{
		pattern:     regexp.MustCompile(`(?i)(?:\\?["'])?\b(?:proxy-)?authorization\b(?:\\?["'])?(?:[ \t]*[:=][ \t]*(?:\\"(?:[^"\\\r\n]|\\[^"])*(?:\\")?|"(?:\\.|[^"\\\r\n])*"?|'(?:\\.|[^'\\\r\n])*'?|(?:(?:bearer|basic|digest|token|apikey|api-key)[ \t]+)+[^\s,;&'"}\])\\]+|[^\s,;&'"}\])\\]+)|[ \t]+(?:bearer|basic|digest|token|apikey|api-key)[ \t]+[^\s,;&'"}\])\\]+)`),
		replacement: httpErrorRedactedPlaceholder,
	},
	// Snake_case-prefixed Authorization (e.g. header_Authorization: Bearer ... or bad_authorization=...).
	{
		pattern:     regexp.MustCompile(`(?i)(^|[^A-Za-z0-9-])(?:proxy-)?authorization\b(?:[ \t]*=[ \t]*[^\s,;&'"}\])\\]+|[ \t]*:?[ \t]+(?:bearer|basic|digest|token|apikey|api-key)[ \t]+[^\s,;&'"}\])\\]+)`),
		replacement: "${1}" + httpErrorRedactedPlaceholder,
	},
	// Named credential assignments (api_key, apikey, x-api-key, token, password, secret, etc.).
	{
		pattern:     regexp.MustCompile(`(?i)(?:\\?["'])?\b(?:x-api-key|x-goog-api-key|x-auth-token|cf-api-token|(?:openai|anthropic|gemini|xai|groq|deepseek|ark|minimax|cloudflare|azure|aws|jina|doubao)[-_]?(?:api[-_]?)?(?:key|token|secret)|api[-_]?key|apikey|api[ \t]+key(?:[ \t]+provided)?|(?:(?:access|refresh|id|auth|api|bearer|session|oauth|security|client)[-_]?)?token|(?:(?:client|api|app|jwt|webhook|signing|aws|shared)[-_]?)?secret|(?:secret|private|access)[-_]?key|password|passwd|pwd)\b(?:\\?["'])?[ \t]*[:=][ \t]*(?:\\"(?:[^"\\\r\n]|\\[^"])*(?:\\")?|"(?:\\.|[^"\\\r\n])*"?|'(?:\\.|[^'\\\r\n])*'?|[^\s,;&'"}\])\\]+)`),
		replacement: httpErrorRedactedPlaceholder,
	},
	// Arbitrary prefixed credential key=value assignments (e.g. custom_api_key=..., proxy_password=...).
	{
		pattern:     regexp.MustCompile(`(?i)(?:\\?["'])?\b[a-z0-9_]+(?:[-_]?(?:api[-_]?key|apikey|password|passwd|secret)|[-_]?(?:access|refresh|id|auth|api|bearer|session|oauth|security|client)[-_]?token)\b(?:\\?["'])?[ \t]*=[ \t]*(?:\\"(?:[^"\\\r\n]|\\[^"])*(?:\\")?|"(?:\\.|[^"\\\r\n])*"?|'(?:\\.|[^'\\\r\n])*'?|[^\s,;&'"}\])\\]+)`),
		replacement: httpErrorRedactedPlaceholder,
	},
	// Standalone Bearer tokens and Basic base64 credentials (including after '_' in snake_case codes).
	{
		pattern:     regexp.MustCompile(`(?i)(^|[^A-Za-z0-9-])bearer[ \t]+[^\s,;&'"}\])\\]+`),
		replacement: "${1}" + httpErrorRedactedPlaceholder,
	},
	{
		pattern:     regexp.MustCompile(`(^|[^A-Za-z0-9-])(?i:basic)[ \t]+(?:[A-Za-z0-9+/=_-]*[0-9+/=][A-Za-z0-9+/=_-]*|[A-Za-z0-9+/_-]*[a-z][A-Z][A-Za-z0-9+/_-]*|[A-Z]{2,}[A-Za-z0-9+/_-]{2,})`),
		replacement: "${1}" + httpErrorRedactedPlaceholder,
	},
	// Standalone provider/API key prefixes and JWTs (including after '_' in snake_case codes).
	{
		pattern:     regexp.MustCompile(`(?i)(^|[^A-Za-z0-9-])(?:sk-[a-z0-9_*-]{2,}(?:\.[a-z0-9_*-]+)*|sk_[a-z0-9_*-]{4,}(?:\.[a-z0-9_*-]+)*|gsk_[a-z0-9_*-]{6,}|xai-[a-z0-9_*-]{8,})`),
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
