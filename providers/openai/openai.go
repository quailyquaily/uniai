package openai

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	openai "github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/packages/param"
	"github.com/openai/openai-go/v3/shared"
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
	// default endpoint, selects Ark Beijing, and the client does not read the
	// SDK's OPENAI_* environment defaults (base URL, custom headers,
	// organization, project, admin key).
	Ark bool
}

type Provider struct {
	client       openai.Client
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

	baseURL := cfg.BaseURL
	if cfg.Ark {
		// An empty base, or one that reaches the OpenAI default endpoint,
		// selects Ark Beijing, so direct callers never send the Ark key to
		// api.openai.com.
		baseURL = apibase.ResolveArk(baseURL)
	}
	opts := []option.RequestOption{option.WithAPIKey(cfg.APIKey)}
	if baseURL != "" {
		opts = append(opts, option.WithBaseURL(baseURL))
	}
	if cfg.HTTPClient != nil {
		opts = append(opts, option.WithHTTPClient(cfg.HTTPClient))
	}
	if cfg.MaxRetries != nil {
		opts = append(opts, option.WithMaxRetries(max(*cfg.MaxRetries, 0)))
	}
	for key, value := range httputil.CloneHeaders(cfg.Headers) {
		opts = append(opts, option.WithHeader(key, value))
	}
	var client openai.Client
	if cfg.Ark {
		client = newArkClient(opts, cfg.HTTPClient)
	} else {
		client = openai.NewClient(opts...)
	}
	return &Provider{
		client:       client,
		defaultModel: cfg.DefaultModel,
		debug:        cfg.Debug,
		officialAPI:  !cfg.Ark && modelcompat.IsOfficialOpenAIBase(baseURL),
		ark:          cfg.Ark,
	}, nil
}

// newArkClient returns an SDK client for the Ark route that does not read the
// SDK's OPENAI_* environment defaults. openai.NewClient applies
// OPENAI_CUSTOM_HEADERS, OPENAI_ORG_ID, OPENAI_PROJECT_ID, OPENAI_ADMIN_KEY,
// and OPENAI_BASE_URL to every request, so a process configured for another
// gateway would send that gateway's credentials to Ark. The Ark request
// carries only the Ark key, the explicit base, and Config.Headers.
//
// Client.Execute, the only method the provider calls, uses Options alone.
func newArkClient(opts []option.RequestOption, httpClient *http.Client) openai.Client {
	if httpClient != nil {
		return openai.Client{Options: append([]option.RequestOption(nil), opts...)}
	}
	return openai.Client{Options: append([]option.RequestOption{option.WithHTTPClient(sdkDefaultHTTPClient())}, opts...)}
}

// sdkDefaultHTTPClient mirrors the openai-go SDK's default HTTP client, which
// is set only through its environment defaults: http.DefaultTransport, cloned
// with a response-header timeout when it is a plain *http.Transport.
func sdkDefaultHTTPClient() *http.Client {
	if t, ok := http.DefaultTransport.(*http.Transport); ok {
		t = t.Clone()
		t.ResponseHeaderTimeout = 10 * time.Minute
		return &http.Client{Transport: t}
	}
	return &http.Client{Transport: http.DefaultTransport}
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
		var opts []option.RequestOption
		if streamDebug != nil {
			opts = append(opts, streamDebug.Option())
		}
		result, err := oaicompat.ChatStream(ctx, &p.client, params, req.Options.ReasoningDetails, req.Options.OnStream, opts...)
		if err != nil {
			streamDebug.Emit(err)
			diag.LogError(p.debug, debugFn, "openai.chat.response", err)
			return nil, oaicompat.WrapHTTPError("openai", err)
		}
		return result, nil
	}

	result, raw, err := p.chatCompletion(ctx, params)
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

func (p *Provider) chatCompletion(ctx context.Context, params openai.ChatCompletionNewParams) (*chat.Result, string, error) {
	var rawResp *http.Response
	if err := p.client.Execute(ctx, http.MethodPost, "chat/completions", params, &rawResp); err != nil {
		return nil, "", err
	}
	if rawResp == nil || rawResp.Body == nil {
		return nil, "", fmt.Errorf("openai chat response is empty")
	}
	defer rawResp.Body.Close()

	if oaicompat.IsEventStreamContentType(rawResp.Header.Get("Content-Type")) {
		result, err := oaicompat.ChatStreamFromResponse(rawResp, false, nil)
		return result, "", err
	}

	data, err := io.ReadAll(rawResp.Body)
	if err != nil {
		return nil, "", err
	}
	var resp openai.ChatCompletion
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, string(data), err
	}
	return toResult(&resp), string(data), nil
}

// buildParams builds Chat Completions parameters for api.openai.com.
func buildParams(req *chat.Request, defaultModel string) (openai.ChatCompletionNewParams, error) {
	return buildParamsForBase(req, defaultModel, true)
}

// buildParamsForBase builds Chat Completions parameters. officialAPI selects
// whether OpenAI's GPT-6 Responses-routing rules apply: they do for
// api.openai.com and not for an OpenAI-compatible gateway, which exposes
// GPT-6 model IDs over Chat Completions and translates upstream itself.
func buildParamsForBase(req *chat.Request, defaultModel string, officialAPI bool) (openai.ChatCompletionNewParams, error) {
	return buildChatParams(req, defaultModel, chatRoute{officialAPI: officialAPI})
}

// buildChatParams builds Chat Completions parameters for route.
func buildChatParams(req *chat.Request, defaultModel string, route chatRoute) (openai.ChatCompletionNewParams, error) {
	officialAPI := route.officialAPI
	model := req.Model
	if model == "" {
		model = defaultModel
	}
	if model == "" {
		return openai.ChatCompletionNewParams{}, fmt.Errorf("model is required")
	}
	if officialAPI && modelcompat.OpenAIRequiresResponsesEndpoint(model) {
		return openai.ChatCompletionNewParams{}, fmt.Errorf("openai model %q requires the Responses API; use provider openai_resp", model)
	}
	if officialAPI && len(req.Tools) > 0 && modelcompat.OpenAIRequiresResponsesForTools(model) {
		return openai.ChatCompletionNewParams{}, fmt.Errorf("openai model %q requires the Responses API for tool calling; use provider openai_resp", model)
	}
	if req.Options.ReasoningBudget != nil {
		return openai.ChatCompletionNewParams{}, fmt.Errorf("openai provider does not support reasoning budget tokens; use reasoning effort")
	}
	if err := validateCacheControl(req, model); err != nil {
		return openai.ChatCompletionNewParams{}, err
	}

	messages, err := oaicompat.ToMessages(req.Messages, model)
	if err != nil {
		return openai.ChatCompletionNewParams{}, fmt.Errorf("openai provider model %q: %w", model, err)
	}

	params := openai.ChatCompletionNewParams{
		Model:    openai.ChatModel(model),
		Messages: messages,
	}

	if req.Options.Temperature != nil {
		params.Temperature = openai.Float(*req.Options.Temperature)
	}
	if req.Options.TopP != nil {
		params.TopP = openai.Float(*req.Options.TopP)
	}
	if req.Options.MaxTokens != nil {
		maxTokens := int64(*req.Options.MaxTokens)
		if useMaxCompletionTokens(model) || (route.ark && req.Options.MaxTokensIncludeReasoning) {
			// On Ark, max_tokens caps only the answer on Seed models;
			// max_completion_tokens caps answer plus reasoning, and the two
			// cannot be sent together.
			params.MaxCompletionTokens = openai.Int(maxTokens)
		} else {
			params.MaxTokens = openai.Int(maxTokens)
		}
	}
	if len(req.Options.Stop) > 0 {
		params.Stop = openai.ChatCompletionNewParamsStopUnion{
			OfStringArray: append([]string{}, req.Options.Stop...),
		}
	}
	if req.Options.PresencePenalty != nil {
		params.PresencePenalty = openai.Float(*req.Options.PresencePenalty)
	}
	if req.Options.FrequencyPenalty != nil {
		params.FrequencyPenalty = openai.Float(*req.Options.FrequencyPenalty)
	}
	if req.Options.User != nil {
		params.User = openai.String(*req.Options.User)
	}
	if req.Options.ReasoningEffort != nil {
		params.ReasoningEffort = shared.ReasoningEffort(*req.Options.ReasoningEffort)
	}

	if len(req.Tools) > 0 {
		tools, err := oaicompat.ToToolParams(req.Tools)
		if err != nil {
			return openai.ChatCompletionNewParams{}, err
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
		return openai.ChatCompletionNewParams{}, fmt.Errorf("ark provider does not support prompt_cache_options")
	}
	if openAIOptions.HasKey("prompt_cache_options") && modelcompat.OpenAIRejectsPromptCacheOptions(model) {
		return openai.ChatCompletionNewParams{}, fmt.Errorf("openai model %q does not support prompt_cache_options; use prompt_cache_retention", model)
	}
	if err := oaicompat.ApplyOptions(&params, openAIOptions); err != nil {
		return openai.ChatCompletionNewParams{}, err
	}
	reasoningEffort, ok := modelcompat.NormalizeKimiReasoningEffort(model, string(params.ReasoningEffort))
	if !ok {
		return openai.ChatCompletionNewParams{}, fmt.Errorf("model %q does not support reasoning effort %q", model, params.ReasoningEffort)
	}
	params.ReasoningEffort = shared.ReasoningEffort(reasoningEffort)
	if !modelcompat.OpenAIReasoningEffortSupported(model, string(params.ReasoningEffort)) {
		return openai.ChatCompletionNewParams{}, fmt.Errorf("openai model %q does not support reasoning effort %q", model, params.ReasoningEffort)
	}
	if officialAPI && len(params.Tools) > 0 && modelcompat.IsGPT6(model) && params.ReasoningEffort != "none" {
		return openai.ChatCompletionNewParams{}, fmt.Errorf("openai model %q requires the Responses API for tool calling with reasoning; use provider openai_resp or reasoning effort none", model)
	}
	if route.ark && modelcompat.ArkSeedUsesThinkingMode(model) && len(params.Stop.OfStringArray) > 0 && !modelcompat.ArkSeedThinkingDisabled(string(params.ReasoningEffort)) {
		// Ark accepts stop on these models only with thinking disabled. The
		// effective effort (raw options override public ones) decides: none
		// becomes thinking.type=disabled below, and Ark turns thinking off for
		// minimal itself.
		return openai.ChatCompletionNewParams{}, fmt.Errorf("ark model %q supports stop only with thinking disabled; set reasoning effort none or minimal", model)
	}
	if modelcompat.IsMuse(model) {
		if err := validateMuseParams(model, &params); err != nil {
			return openai.ChatCompletionNewParams{}, err
		}
	}
	if modelcompat.IsMiniMaxM3OrLater(model) && !param.IsOmitted(params.ToolChoice) &&
		!(params.ToolChoice.OfAuto.Valid() && params.ToolChoice.OfAuto.Value == string(openai.ChatCompletionToolChoiceOptionAutoAuto)) {
		return openai.ChatCompletionNewParams{}, fmt.Errorf("minimax model %q supports only tool choice auto", model)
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
func validateMuseParams(model string, params *openai.ChatCompletionNewParams) error {
	if len(params.Stop.OfStringArray) > 0 || params.Stop.OfString.Valid() {
		return fmt.Errorf("meta model %q does not support stop sequences", model)
	}
	if params.N.Valid() && params.N.Value > 1 {
		return fmt.Errorf("meta model %q supports only n=1", model)
	}
	if !param.IsOmitted(params.ToolChoice) && !(params.ToolChoice.OfAuto.Valid() && params.ToolChoice.OfAuto.Value == string(openai.ChatCompletionToolChoiceOptionAutoAuto)) {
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

func applyModelParameterOverlay(params *openai.ChatCompletionNewParams, hasPromptCacheOptions bool, route chatRoute) {
	if params == nil {
		return
	}
	model := string(params.Model)
	if modelcompat.IsMuse(model) {
		// Runs after public and raw options are merged. Meta does not support
		// the penalties, and returns HTTP 400 for logprobs and logit_bias.
		params.PresencePenalty = param.Opt[float64]{}
		params.FrequencyPenalty = param.Opt[float64]{}
		params.Logprobs = param.Opt[bool]{}
		params.TopLogprobs = param.Opt[int64]{}
		params.LogitBias = nil
	}
	arkSeedThinking := route.ark && modelcompat.ArkSeedUsesThinkingMode(model)
	if (modelcompat.DeepSeekUsesThinkingMode(model) || arkSeedThinking) && params.ReasoningEffort == "none" {
		params.SetExtraFields(map[string]any{"thinking": map[string]string{"type": "disabled"}})
		params.ReasoningEffort = ""
	}
	// Runs after public and raw options are merged, so neither can send the
	// fields these Seed models do not support on Ark.
	if route.ark && modelcompat.ArkSeedDropsPenalties(model) {
		params.PresencePenalty = param.Opt[float64]{}
		params.FrequencyPenalty = param.Opt[float64]{}
	}
	if route.ark && modelcompat.ArkSeedDropsLogprobs(model) {
		params.Logprobs = param.Opt[bool]{}
		params.TopLogprobs = param.Opt[int64]{}
		params.LogitBias = nil
	}
	if modelcompat.KimiUsesFixedSampling(model) {
		params.Temperature = param.Opt[float64]{}
		params.TopP = param.Opt[float64]{}
		params.N = param.Opt[int64]{}
		params.PresencePenalty = param.Opt[float64]{}
		params.FrequencyPenalty = param.Opt[float64]{}
	}
	if modelcompat.IsGemini4(model) || modelcompat.IsMiniMaxM3OrLater(model) {
		// Gemini 4 and MiniMax M3/M4 fix temperature and top_p; omit them rather than imply control.
		params.Temperature = param.Opt[float64]{}
		params.TopP = param.Opt[float64]{}
	}
	if modelcompat.OpenAIDropsSampling(model, string(params.ReasoningEffort), params.ReasoningEffort != "") {
		params.Temperature = param.Opt[float64]{}
		params.TopP = param.Opt[float64]{}
		params.Logprobs = param.Opt[bool]{}
		params.TopLogprobs = param.Opt[int64]{}
	}
	if modelcompat.OpenAIRequires24hPromptCacheRetention(model) {
		if params.PromptCacheKey.Valid() || params.PromptCacheRetention != "" {
			params.PromptCacheRetention = openai.ChatCompletionNewParamsPromptCacheRetention24h
		}
	}
	if modelcompat.OpenAIUsesPromptCacheOptions(model) {
		if !hasPromptCacheOptions && params.PromptCacheRetention != "" {
			params.PromptCacheOptions.Ttl = "30m"
		}
		params.PromptCacheRetention = ""
	}
}

func toResult(resp *openai.ChatCompletion) *chat.Result {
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
