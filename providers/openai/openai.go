package openai

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/quailyquaily/uniai/chat"
	"github.com/quailyquaily/uniai/internal/apibase"
	"github.com/quailyquaily/uniai/internal/diag"
	"github.com/quailyquaily/uniai/internal/httputil"
	"github.com/quailyquaily/uniai/internal/modelcompat"
	"github.com/quailyquaily/uniai/internal/oaicompat"
)

type Config struct {
	APIKey       string
	BaseURL      string
	DefaultModel string
	Headers      map[string]string
	HTTPClient   *http.Client
	MaxRetries   *int
	Debug        bool
	// Ark marks the Volcengine Ark / BytePlus ModelArk route. The Seed
	// parameter rules (thinking toggle, unsupported sampling fields, stop with
	// thinking) and the prompt_cache_options refusal apply only on this route;
	// an OpenAI-compatible gateway serving the same model IDs is left as is.
	// With Ark set, an empty BaseURL, or one whose requests reach the OpenAI
	// default endpoint, selects Ark Beijing, and the client does not read
	// OPENAI_* environment defaults (base URL, custom headers, organization,
	// project, admin key).
	Ark bool
}

type Provider struct {
	client       oaicompat.Client
	defaultModel string
	debug        bool
	// officialAPI is true when requests go to api.openai.com. GPT-6 tool
	// calls are refused on Chat Completions only there; a compatible gateway
	// is trusted to route them.
	officialAPI bool
	ark         bool
}

// chatRoute describes where Chat Completions requests are sent.
type chatRoute struct {
	// officialAPI is true for api.openai.com.
	officialAPI bool
	// ark is true for Volcengine Ark / BytePlus ModelArk.
	ark bool
}

func New(cfg Config) (*Provider, error) {
	if cfg.APIKey == "" {
		return nil, fmt.Errorf("openai api key is required")
	}

	headers := make(http.Header)
	baseURL := cfg.BaseURL
	if cfg.Ark {
		// An empty base, or one that reaches the OpenAI default endpoint,
		// selects Ark Beijing, so direct callers never send the Ark key to
		// api.openai.com. The Ark route never reads OPENAI_* environment
		// defaults.
		baseURL = apibase.ResolveArk(baseURL)
	} else {
		if strings.TrimSpace(baseURL) == "" {
			if envBase, ok := os.LookupEnv("OPENAI_BASE_URL"); ok && strings.TrimSpace(envBase) != "" {
				baseURL = envBase
			} else {
				baseURL = apibase.OpenAIDefault
			}
		}
		applyOpenAIEnvironmentHeaders(headers)
	}

	headers.Set("Authorization", "Bearer "+cfg.APIKey)
	httputil.ApplyHeaders(headers, httputil.CloneHeaders(cfg.Headers))

	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = oaicompat.DefaultHTTPClient()
	}

	return &Provider{
		client: oaicompat.Client{
			BaseURL:    baseURL,
			Headers:    headers,
			HTTPClient: httpClient,
			MaxRetries: oaicompat.ResolveRetries(cfg.MaxRetries),
		},
		defaultModel: cfg.DefaultModel,
		debug:        cfg.Debug,
		officialAPI:  !cfg.Ark && modelcompat.IsOfficialOpenAIBase(cfg.BaseURL),
		ark:          cfg.Ark,
	}, nil
}

func applyOpenAIEnvironmentHeaders(dst http.Header) {
	if org, ok := os.LookupEnv("OPENAI_ORG_ID"); ok && org != "" {
		dst.Set("OpenAI-Organization", org)
	}
	if proj, ok := os.LookupEnv("OPENAI_PROJECT_ID"); ok && proj != "" {
		dst.Set("OpenAI-Project", proj)
	}
	if custom, ok := os.LookupEnv("OPENAI_CUSTOM_HEADERS"); ok {
		for _, line := range strings.Split(custom, "\n") {
			if colon := strings.Index(line, ":"); colon >= 0 {
				if key := strings.TrimSpace(line[:colon]); key != "" {
					dst.Set(key, strings.TrimSpace(line[colon+1:]))
				}
			}
		}
	}
}

func (p *Provider) Chat(ctx context.Context, req *chat.Request) (*chat.Result, error) {
	debugFn := req.Options.DebugFn
	params, err := buildChatParams(req, p.defaultModel, chatRoute{officialAPI: p.officialAPI, ark: p.ark})
	if err != nil {
		return nil, err
	}
	diag.LogJSON(p.debug, debugFn, "openai.chat.request", params)

	if req.Options.OnStream != nil {
		streamDebug := newStreamRawErrorDebug(p.debug, debugFn, "openai.chat.stream.raw_error")
		var mws []oaicompat.Middleware
		if streamDebug != nil {
			mws = append(mws, streamDebug.Middleware())
		}
		result, err := oaicompat.ChatStream(ctx, &p.client, params, req.Options.ReasoningDetails, req.Options.OnStream, mws...)
		if err != nil {
			streamDebug.Emit(err)
			diag.LogError(p.debug, debugFn, "openai.chat.response", err)
			return nil, oaicompat.WrapHTTPError("openai", err)
		}
		return result, nil
	}

	result, raw, err := p.client.ChatCompletion(ctx, params)
	if err != nil {
		diag.LogError(p.debug, debugFn, "openai.chat.response", err)
		return nil, oaicompat.WrapHTTPError("openai", err)
	}
	if req.Options.ReasoningDetails {
		oaicompat.ApplyReasoningDetails(result)
	}
	if raw != "" {
		diag.LogText(p.debug, debugFn, "openai.chat.response", raw)
	} else {
		diag.LogJSON(p.debug, debugFn, "openai.chat.response", result.Raw)
	}
	return result, nil
}

// buildParams builds Chat Completions parameters for api.openai.com.
func buildParams(req *chat.Request, defaultModel string) (oaicompat.ChatParams, error) {
	return buildParamsForBase(req, defaultModel, true)
}

// buildParamsForBase builds Chat Completions parameters. officialAPI selects
// whether OpenAI's GPT-6 Responses-routing rules apply: they do for
// api.openai.com and not for an OpenAI-compatible gateway, which exposes
// GPT-6 model IDs over Chat Completions and translates upstream itself.
func buildParamsForBase(req *chat.Request, defaultModel string, officialAPI bool) (oaicompat.ChatParams, error) {
	return buildChatParams(req, defaultModel, chatRoute{officialAPI: officialAPI})
}

// buildChatParams builds Chat Completions parameters for route.
func buildChatParams(req *chat.Request, defaultModel string, route chatRoute) (oaicompat.ChatParams, error) {
	officialAPI := route.officialAPI
	model := req.Model
	if model == "" {
		model = defaultModel
	}
	if model == "" {
		return oaicompat.ChatParams{}, fmt.Errorf("model is required")
	}
	if officialAPI && modelcompat.OpenAIRequiresResponsesEndpoint(model) {
		return oaicompat.ChatParams{}, fmt.Errorf("openai model %q requires the Responses API; use provider openai_resp", model)
	}
	if officialAPI && len(req.Tools) > 0 && modelcompat.OpenAIRequiresResponsesForTools(model) {
		return oaicompat.ChatParams{}, fmt.Errorf("openai model %q requires the Responses API for tool calling; use provider openai_resp", model)
	}
	if req.Options.ReasoningBudget != nil {
		return oaicompat.ChatParams{}, fmt.Errorf("openai provider does not support reasoning budget tokens; use reasoning effort")
	}
	if err := validateCacheControl(req, model); err != nil {
		return oaicompat.ChatParams{}, err
	}

	messages, err := oaicompat.ToMessages(req.Messages, model)
	if err != nil {
		return oaicompat.ChatParams{}, fmt.Errorf("openai provider model %q: %w", model, err)
	}

	params := oaicompat.ChatParams{
		Model:    model,
		Messages: messages,
	}

	if req.Options.Temperature != nil {
		params.Temperature = oaicompat.Float64(*req.Options.Temperature)
	}
	if req.Options.TopP != nil {
		params.TopP = oaicompat.Float64(*req.Options.TopP)
	}
	if req.Options.MaxTokens != nil {
		maxTokens := int64(*req.Options.MaxTokens)
		if useMaxCompletionTokens(model) || (route.ark && req.Options.MaxTokensIncludeReasoning) {
			// On Ark, max_tokens caps only the answer on Seed models;
			// max_completion_tokens caps answer plus reasoning, and the two
			// cannot be sent together.
			params.MaxCompletionTokens = oaicompat.Int64(maxTokens)
		} else {
			params.MaxTokens = oaicompat.Int64(maxTokens)
		}
	}
	if len(req.Options.Stop) > 0 {
		params.Stop = append([]string{}, req.Options.Stop...)
	}
	if req.Options.PresencePenalty != nil {
		params.PresencePenalty = oaicompat.Float64(*req.Options.PresencePenalty)
	}
	if req.Options.FrequencyPenalty != nil {
		params.FrequencyPenalty = oaicompat.Float64(*req.Options.FrequencyPenalty)
	}
	if req.Options.User != nil {
		params.User = oaicompat.String(*req.Options.User)
	}
	if req.Options.ReasoningEffort != nil {
		params.ReasoningEffort = string(*req.Options.ReasoningEffort)
	}

	if len(req.Tools) > 0 {
		tools, err := oaicompat.ToToolParams(req.Tools)
		if err != nil {
			return oaicompat.ChatParams{}, err
		}
		params.Tools = tools
	}

	if req.ToolChoice != nil {
		params.ToolChoice = oaicompat.ToToolChoice(req.ToolChoice)
	}

	openAIOptions := req.Options.OpenAI
	if route.ark && openAIOptions.HasKey("prompt_cache_options") {
		// Ark has no prompt_cache_options; its context cache is a separate API
		// that uniai does not support.
		return oaicompat.ChatParams{}, fmt.Errorf("ark provider does not support prompt_cache_options")
	}
	if openAIOptions.HasKey("prompt_cache_options") && modelcompat.OpenAIRejectsPromptCacheOptions(model) {
		return oaicompat.ChatParams{}, fmt.Errorf("openai model %q does not support prompt_cache_options; use prompt_cache_retention", model)
	}
	if err := oaicompat.ApplyOptions(&params, openAIOptions); err != nil {
		return oaicompat.ChatParams{}, err
	}
	reasoningEffort, ok := modelcompat.NormalizeKimiReasoningEffort(model, params.ReasoningEffort)
	if !ok {
		return oaicompat.ChatParams{}, fmt.Errorf("model %q does not support reasoning effort %q", model, params.ReasoningEffort)
	}
	params.ReasoningEffort = reasoningEffort
	if !modelcompat.OpenAIReasoningEffortSupported(model, params.ReasoningEffort) {
		return oaicompat.ChatParams{}, fmt.Errorf("openai model %q does not support reasoning effort %q", model, params.ReasoningEffort)
	}
	if officialAPI && len(params.Tools) > 0 && modelcompat.IsGPT6(model) && params.ReasoningEffort != "none" {
		return oaicompat.ChatParams{}, fmt.Errorf("openai model %q requires the Responses API for tool calling with reasoning; use provider openai_resp or reasoning effort none", model)
	}
	if route.ark && modelcompat.ArkSeedUsesThinkingMode(model) && len(params.Stop) > 0 && !modelcompat.ArkSeedThinkingDisabled(params.ReasoningEffort) {
		// Ark accepts stop on these models only with thinking disabled. The
		// effective effort (raw options override public ones) decides: none
		// becomes thinking.type=disabled below, and Ark turns thinking off for
		// minimal itself.
		return oaicompat.ChatParams{}, fmt.Errorf("ark model %q supports stop only with thinking disabled; set reasoning effort none or minimal", model)
	}
	if modelcompat.IsMuse(model) {
		if err := validateMuseParams(model, &params); err != nil {
			return oaicompat.ChatParams{}, err
		}
	}
	if modelcompat.IsMiniMaxM3OrLater(model) && params.ToolChoice != nil && !params.ToolChoice.IsAuto() {
		return oaicompat.ChatParams{}, fmt.Errorf("minimax model %q supports only tool choice auto", model)
	}
	applyModelParameterOverlay(&params, openAIOptions.HasKey("prompt_cache_options"), route)

	return params, nil
}

// ValidateCacheControl reports whether req's explicit cache controls (on
// message parts and tools) are supported for its model, defaultModel when
// req.Model is empty. Chat applies the same check; callers that rewrite a
// request before sending it, such as tool emulation, use it to refuse the
// original settings instead of dropping them.
func ValidateCacheControl(req *chat.Request, defaultModel string) error {
	model := req.Model
	if model == "" {
		model = defaultModel
	}
	return validateCacheControl(req, model)
}

func validateCacheControl(req *chat.Request, model string) error {
	if modelcompat.OpenAIUsesPromptCacheOptions(model) {
		return chat.ValidatePromptCacheControl(req, "openai")
	}
	return chat.ValidateNoScopedCacheControl(req, "openai")
}

// validateMuseParams refuses the merged public and raw options that Meta's
// Chat Completions endpoint rejects for Muse models and that cannot be dropped
// without changing what the caller asked for. See modelcompat.IsMuse.
func validateMuseParams(model string, params *oaicompat.ChatParams) error {
	if len(params.Stop) > 0 {
		return fmt.Errorf("meta model %q does not support stop sequences", model)
	}
	if params.N != nil && *params.N > 1 {
		return fmt.Errorf("meta model %q supports only n=1", model)
	}
	if params.ToolChoice != nil && !params.ToolChoice.IsAuto() {
		return fmt.Errorf("meta model %q supports only tool choice auto", model)
	}
	if params.Verbosity != "" {
		return fmt.Errorf("meta model %q does not support verbosity on Chat Completions", model)
	}
	if len(params.Modalities) > 0 {
		return fmt.Errorf("meta model %q does not support modalities on Chat Completions", model)
	}
	return nil
}

func applyModelParameterOverlay(params *oaicompat.ChatParams, hasPromptCacheOptions bool, route chatRoute) {
	if params == nil {
		return
	}
	model := params.Model
	if modelcompat.IsMuse(model) {
		// Runs after public and raw options are merged. Meta does not support
		// the penalties, and returns HTTP 400 for logprobs and logit_bias.
		params.PresencePenalty = nil
		params.FrequencyPenalty = nil
		params.Logprobs = nil
		params.TopLogprobs = nil
		params.LogitBias = nil
	}
	arkSeedThinking := route.ark && modelcompat.ArkSeedUsesThinkingMode(model)
	if (modelcompat.DeepSeekUsesThinkingMode(model) || arkSeedThinking) && params.ReasoningEffort == "none" {
		params.Thinking = &oaicompat.ThinkingParam{Type: "disabled"}
		params.ReasoningEffort = ""
	}
	// Runs after public and raw options are merged, so neither can send the
	// fields these Seed models do not support on Ark.
	if route.ark && modelcompat.ArkSeedDropsPenalties(model) {
		params.PresencePenalty = nil
		params.FrequencyPenalty = nil
	}
	if route.ark && modelcompat.ArkSeedDropsLogprobs(model) {
		params.Logprobs = nil
		params.TopLogprobs = nil
		params.LogitBias = nil
	}
	if modelcompat.KimiUsesFixedSampling(model) {
		params.Temperature = nil
		params.TopP = nil
		params.N = nil
		params.PresencePenalty = nil
		params.FrequencyPenalty = nil
	}
	if modelcompat.IsGemini4(model) || modelcompat.IsMiniMaxM3OrLater(model) {
		// Gemini 4 and MiniMax M3/M4 fix temperature and top_p; omit them rather than imply control.
		params.Temperature = nil
		params.TopP = nil
	}
	if modelcompat.OpenAIDropsSampling(model, params.ReasoningEffort, params.ReasoningEffort != "") {
		params.Temperature = nil
		params.TopP = nil
		params.Logprobs = nil
		params.TopLogprobs = nil
	}
	if modelcompat.OpenAIRequires24hPromptCacheRetention(model) {
		if params.PromptCacheKey != nil || params.PromptCacheRetention != "" {
			params.PromptCacheRetention = "24h"
		}
	}
	if modelcompat.OpenAIUsesPromptCacheOptions(model) {
		if !hasPromptCacheOptions && params.PromptCacheRetention != "" {
			params.PromptCacheOptions = &oaicompat.PromptCacheOptions{TTL: "30m"}
		}
		params.PromptCacheRetention = ""
	}
}

func toResult(resp *oaicompat.ChatCompletion) *chat.Result {
	return oaicompat.ChatCompletionToResult(resp)
}

func useMaxCompletionTokens(model string) bool {
	model = modelcompat.Normalize(model)
	return strings.HasPrefix(model, "gpt") ||
		modelcompat.IsKimiK3(model) ||
		modelcompat.IsMuse(model) ||
		modelcompat.IsMiniMaxM3OrLater(model) ||
		strings.HasPrefix(model, "o1") ||
		strings.HasPrefix(model, "o3") ||
		strings.HasPrefix(model, "o4")
}
