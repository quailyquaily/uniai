package uniai

import (
	"net/url"
	"strings"

	"github.com/quailyquaily/uniai/internal/apibase"
	"github.com/quailyquaily/uniai/internal/providers/minimax"
)

const (
	deepseekAPIBase = "https://api.deepseek.com"
	xaiAPIBase      = "https://api.x.ai/v1"
	groqAPIBase     = "https://api.groq.com/openai/v1"
	sakanaAPIBase   = "https://api.sakana.ai/v1"
	metaAPIBase     = "https://api.meta.ai/v1"
	// arkAPIBase is Volcengine Ark's Beijing region. Other regions, such as
	// BytePlus ModelArk (https://ark.ap-southeast.bytepluses.com/api/v3), are
	// selected through Config.OpenAIAPIBase.
	arkAPIBase = apibase.ArkBeijing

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
	case "deepseek", "deepseek_cn":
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
	case "minimax":
		out.Model = c.cfg.MiniMaxModel
		out.APIBase = c.cfg.MiniMaxAPIBase
		if out.APIBase == "" {
			out.APIBase = DefaultMiniMaxAPIBase
		}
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
// another endpoint, such as the BytePlus ModelArk region. A base whose
// requests reach the same endpoint as the OpenAI default is not an override,
// so an Ark key is never sent to api.openai.com. See apibase.IsOpenAIDefault.
func resolveArkAPIBase(openAIAPIBase string) string {
	return apibase.ResolveArk(openAIAPIBase)
}

// isOpenAIDefaultAPIBase reports whether requests built from base reach the
// same endpoint as DefaultOpenAIAPIBase.
func isOpenAIDefaultAPIBase(base string) bool {
	return apibase.IsOpenAIDefault(base)
}

// resolveMiniMaxAPIBase normalizes a MiniMax Anthropic-compatible base URL for
// the Anthropic Messages client, which appends /messages (and /models for
// ListModels). All three official MiniMax hosts (api.minimax.io,
// api.minimaxi.com, api.minimax.cn, checked 2026-12-15) serve Chat and
// ListModels only under /anthropic/v1 (bare /v1/messages returns 404). A bare
// host (official or custom proxy) gets /anthropic/v1; an official host with
// /anthropic, /anthropic/v1, or /v1 (any case) emits <origin>/anthropic/v1;
// custom bases already ending in /v1 are kept as-is, and other paths get /v1
// appended.
func resolveMiniMaxAPIBase(base string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(base), "/")
	if trimmed == "" {
		trimmed = DefaultMiniMaxAPIBase
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return trimmed
	}
	p := strings.TrimRight(u.Path, "/")
	lower := strings.ToLower(p)
	switch {
	case p == "":
		return trimmed + "/anthropic/v1"
	case minimax.IsOfficialHost(u.Hostname()) && (lower == "/v1" || lower == "/anthropic" || lower == "/anthropic/v1"):
		u.Path = "/anthropic/v1"
		u.RawPath = ""
		return u.String()
	case strings.HasSuffix(p, "/v1"):
		return trimmed
	default:
		return trimmed + "/v1"
	}
}
