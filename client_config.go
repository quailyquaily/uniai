package uniai

import (
	"net/url"
	"path"
	"strings"
)

const (
	deepseekAPIBase = "https://api.deepseek.com"
	xaiAPIBase      = "https://api.x.ai/v1"
	groqAPIBase     = "https://api.groq.com/openai/v1"
	sakanaAPIBase   = "https://api.sakana.ai/v1"
	metaAPIBase     = "https://api.ai.meta.com/v1"
	// arkAPIBase is Volcengine Ark's Beijing region. Other regions, such as
	// BytePlus ModelArk (https://ark.ap-southeast.bytepluses.com/api/v3), are
	// selected through Config.OpenAIAPIBase.
	arkAPIBase = "https://ark.cn-beijing.volces.com/api/v3"

	// arkProviderAlias is accepted wherever the provider name "ark" is.
	// Ark also hosts non-Doubao models, so "ark" is the canonical name.
	arkProviderAlias = "doubao"
)

// ClientConfigView is a non-sensitive view of runtime client config.
// It is intended for diagnostics and helper tools.
type ClientConfigView struct {
	Provider string
	Model    string
	APIBase  string
}

// GetConfig returns a non-sensitive client configuration snapshot.
// It intentionally excludes secrets such as API keys.
func (c *Client) GetConfig() ClientConfigView {
	provider := c.cfg.Provider
	if provider == "" {
		provider = "openai"
	}
	if provider == arkProviderAlias {
		provider = "ark"
	}

	out := ClientConfigView{
		Provider: provider,
	}

	switch provider {
	case "openai":
		out.Model = c.cfg.OpenAIModel
		out.APIBase = c.cfg.OpenAIAPIBase
	case "deepseek":
		out.Model = c.cfg.OpenAIModel
		out.APIBase = deepseekAPIBase
	case "xai":
		out.Model = c.cfg.OpenAIModel
		out.APIBase = xaiAPIBase
	case "groq":
		out.Model = c.cfg.OpenAIModel
		out.APIBase = groqAPIBase
	case "sakana":
		out.Model = c.cfg.OpenAIModel
		out.APIBase = resolveSakanaAPIBase(c.cfg.OpenAIAPIBase)
	case "meta":
		out.Model = c.cfg.OpenAIModel
		out.APIBase = resolveMetaAPIBase(c.cfg.OpenAIAPIBase)
	case "ark":
		out.Model = c.cfg.OpenAIModel
		out.APIBase = resolveArkAPIBase(c.cfg.OpenAIAPIBase)
	case "gemini":
		out.Model = c.cfg.GeminiModel
		if out.Model == "" {
			out.Model = c.cfg.OpenAIModel
		}
		out.APIBase = c.cfg.GeminiAPIBase
	case "azure":
		out.Model = c.cfg.AzureOpenAIModel
		out.APIBase = c.cfg.AzureOpenAIEndpoint
	case "anthropic":
		out.Model = c.cfg.AnthropicModel
		out.APIBase = c.cfg.AnthropicAPIBase
	case "claude_oauth":
		out.Model = c.cfg.AnthropicModel
		out.APIBase = DefaultAnthropicAPIBase
	case "bedrock":
		out.Model = c.cfg.AwsBedrockModelArn
		out.APIBase = c.cfg.AwsRegion
	case "cloudflare":
		// Cloudflare chat requires request model; callers usually set this in OpenAIModel.
		out.Model = c.cfg.OpenAIModel
		out.APIBase = c.cfg.CloudflareAPIBase
	default:
		out.Model = c.cfg.OpenAIModel
		out.APIBase = c.cfg.OpenAIAPIBase
	}

	return out
}

func resolveSakanaAPIBase(openAIAPIBase string) string {
	if openAIAPIBase == "" || openAIAPIBase == DefaultOpenAIAPIBase {
		return sakanaAPIBase
	}
	return openAIAPIBase
}

func resolveMetaAPIBase(openAIAPIBase string) string {
	if openAIAPIBase == "" || openAIAPIBase == DefaultOpenAIAPIBase {
		return metaAPIBase
	}
	return openAIAPIBase
}

// resolveArkAPIBase returns the Ark Beijing base unless OpenAIAPIBase names
// another endpoint, such as the BytePlus ModelArk region. A base that reaches
// the same service as the OpenAI default is not an override, so an Ark key is
// never sent to api.openai.com.
func resolveArkAPIBase(openAIAPIBase string) string {
	if strings.TrimSpace(openAIAPIBase) == "" || isOpenAIDefaultAPIBase(openAIAPIBase) {
		return arkAPIBase
	}
	return openAIAPIBase
}

// isOpenAIDefaultAPIBase reports whether base reaches the same service as
// DefaultOpenAIAPIBase. The URLs are parsed and compared by scheme, host
// (case-insensitive, ignoring a trailing dot), effective port, and normalized
// path, so "https://API.openai.com:443/v1/" and "https://api.openai.com/v1/."
// match. User info, query, and fragment do not change the destination and are
// ignored.
func isOpenAIDefaultAPIBase(base string) bool {
	got, ok := parseAPIBaseEndpoint(base)
	if !ok {
		return false
	}
	want, _ := parseAPIBaseEndpoint(DefaultOpenAIAPIBase)
	return got == want
}

type apiBaseEndpoint struct {
	scheme, host, port, path string
}

func parseAPIBaseEndpoint(base string) (apiBaseEndpoint, bool) {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil || u.Host == "" {
		return apiBaseEndpoint{}, false
	}
	scheme := strings.ToLower(u.Scheme)
	port := u.Port()
	if port == "" {
		switch scheme {
		case "https":
			port = "443"
		case "http":
			port = "80"
		}
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	return apiBaseEndpoint{
		scheme: scheme,
		host:   host,
		port:   strings.TrimLeft(port, "0"),
		path:   normalizeAPIBasePath(u.Path),
	}, true
}

// normalizeAPIBasePath returns the decoded base path with dot segments,
// repeated slashes, and trailing slashes removed.
//
// The openai-go SDK does not send the base path verbatim: option.WithBaseURL
// appends "/" and each request resolves its endpoint against that base with
// url.URL.Parse, which removes "." and ".." segments (RFC 3986 section 5.2).
// "https://api.openai.com/v1/." therefore sends to
// "https://api.openai.com/v1/chat/completions", and "/v1/x/.." does the same.
// path.Clean applies the same dot-segment rules. It also folds repeated
// slashes and percent-encoded characters (the decoded path is used), which the
// SDK sends as written but a server may normalize; counting those spellings as
// the OpenAI default only keeps the Ark key on Ark.
func normalizeAPIBasePath(p string) string {
	p = path.Clean("/" + p)
	if p == "/" {
		return ""
	}
	return p
}
