package openairesp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/quailyquaily/uniai/chat"
	"github.com/quailyquaily/uniai/internal/diag"
	"github.com/quailyquaily/uniai/internal/httputil"
	"github.com/quailyquaily/uniai/internal/modelcompat"
	"github.com/quailyquaily/uniai/internal/sse"
	"github.com/quailyquaily/uniai/internal/toolschema"
	"github.com/quailyquaily/uniai/jsonmap"
)

const maxPromptCacheKeyCharacters = 64

type Config struct {
	APIKey       string
	BaseURL      string
	DefaultModel string
	Headers      map[string]string
	HTTPClient   *http.Client
	MaxRetries   *int
	Debug        bool
	OpenAICodex  bool
}

type Provider struct {
	apiKey                string
	baseURL               *url.URL
	defaultModel          string
	headers               map[string]string
	httpClient            *http.Client
	defaultClientMu       sync.Mutex
	defaultBase           *http.Transport
	defaultHeaderTimeout  time.Duration
	defaultClient         *http.Client
	responseHeaderTimeout time.Duration
	onRequestClient       func(*http.Client)
	maxRetries            *int
	baseRetryDelay        time.Duration
	debug                 bool
	openAICodex           bool
}

func New(cfg Config) (*Provider, error) {
	if strings.TrimSpace(cfg.APIKey) == "" {
		return nil, fmt.Errorf("openai api key is required")
	}
	baseURL, err := resolveBaseURL(cfg.BaseURL)
	if err != nil {
		return nil, err
	}
	var maxRetries *int
	if cfg.MaxRetries != nil {
		clamped := max(*cfg.MaxRetries, 0)
		maxRetries = &clamped
	}

	return &Provider{
		apiKey:       cfg.APIKey,
		baseURL:      baseURL,
		defaultModel: cfg.DefaultModel,
		headers:      httputil.CloneHeaders(cfg.Headers),
		httpClient:   cfg.HTTPClient,
		maxRetries:   maxRetries,
		debug:        cfg.Debug,
		openAICodex:  cfg.OpenAICodex,
	}, nil
}

func (p *Provider) Chat(ctx context.Context, req *chat.Request) (*chat.Result, error) {
	if req == nil {
		return nil, fmt.Errorf("openai responses request is nil")
	}
	debugFn := req.Options.DebugFn
	params, err := buildParams(req, p.defaultModel, p.openAICodex)
	if err != nil {
		return nil, err
	}
	diag.LogJSON(p.debug, debugFn, "openai.responses.request", params)

	var perReqHeaders map[string]string
	if p.openAICodex && params.PromptCacheKey != nil && *params.PromptCacheKey != "" {
		// Use the normalized request key for both routing headers. Per-request
		// headers override client defaults without changing the shared client.
		perReqHeaders = map[string]string{
			"session-id":          *params.PromptCacheKey,
			"x-client-request-id": *params.PromptCacheKey,
		}
	}

	if req.Options.OnStream != nil {
		result, err := p.streamChat(ctx, params, req.Options.ReasoningDetails, req.Options.OnStream, perReqHeaders)
		if err != nil {
			diag.LogError(p.debug, debugFn, "openai.responses.response", err)
			return nil, err
		}
		return result, nil
	}

	result, raw, err := p.response(ctx, params, req.Options.ReasoningDetails, perReqHeaders)
	if err != nil {
		diag.LogError(p.debug, debugFn, "openai.responses.response", err)
		return nil, err
	}
	if raw != "" {
		diag.LogText(p.debug, debugFn, "openai.responses.response", raw)
	} else {
		diag.LogJSON(p.debug, debugFn, "openai.responses.response", result.Raw)
	}

	return result, nil
}

func (p *Provider) response(
	ctx context.Context,
	params responseNewParams,
	reasoningDetails bool,
	perReqHeaders map[string]string,
) (*chat.Result, string, error) {
	rawResp, err := p.doPost(ctx, "responses", params, perReqHeaders, false, p.maxAttempts())
	if err != nil {
		return nil, "", err
	}
	if rawResp == nil || rawResp.Body == nil {
		return nil, "", fmt.Errorf("openai responses response is empty")
	}

	if isEventStreamContentType(rawResp.Header.Get("Content-Type")) {
		result, err := consumeResponseStream(ctx, rawResp.Body, reasoningDetails, nil)
		if isEmptyMissingCompletedStream(err) {
			result, err = p.streamChat(ctx, params, reasoningDetails, nil, perReqHeaders)
			return result, "", err
		}
		return result, "", err
	}

	data, err := readBodyWithContext(ctx, rawResp.Body)
	if err != nil {
		return nil, "", err
	}
	var resp wireResponse
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, string(data), err
	}
	if err := responseStatusError(&resp); err != nil {
		return nil, string(data), err
	}
	rawJSON := json.RawMessage(bytes.Clone(bytes.TrimSpace(data)))
	return toResult(&resp, rawJSON), string(data), nil
}

var openAIResponsesOptionKeys = map[string]struct{}{
	"access_programs":        {},
	"background":             {},
	"conversation":           {},
	"include":                {},
	"input":                  {},
	"instructions":           {},
	"max_tool_calls":         {},
	"metadata":               {},
	"parallel_tool_calls":    {},
	"previous_response_id":   {},
	"prompt":                 {},
	"prompt_cache_key":       {},
	"prompt_cache_options":   {},
	"prompt_cache_retention": {},
	"reasoning":              {},
	"response_format":        {},
	"safety_identifier":      {},
	"service_tier":           {},
	"store":                  {},
	"stream_options":         {},
	"text":                   {},
	"tool_choice":            {},
	"tools":                  {},
	"top_logprobs":           {},
	"truncation":             {},
	"user":                   {},
	"verbosity":              {},
}

func buildParams(req *chat.Request, defaultModel string, openAICodex bool) (responseNewParams, error) {
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = strings.TrimSpace(defaultModel)
	}
	if model == "" {
		return responseNewParams{}, fmt.Errorf("model is required")
	}
	if req.Options.ReasoningBudget != nil && !openAICodex {
		return responseNewParams{}, fmt.Errorf("openai_resp provider does not support reasoning budget tokens; use reasoning effort")
	}
	if len(req.Options.Stop) > 0 {
		return responseNewParams{}, fmt.Errorf("openai_resp provider does not support stop sequences on the Responses API")
	}
	if req.Options.PresencePenalty != nil {
		return responseNewParams{}, fmt.Errorf("openai_resp provider does not support presence penalty on the Responses API")
	}
	if req.Options.FrequencyPenalty != nil {
		return responseNewParams{}, fmt.Errorf("openai_resp provider does not support frequency penalty on the Responses API")
	}
	if !openAICodex {
		var cacheControlErr error
		if modelcompat.OpenAIUsesPromptCacheOptions(model) {
			cacheControlErr = chat.ValidatePromptCacheControl(req, "openai_resp")
		} else {
			cacheControlErr = chat.ValidateNoScopedCacheControl(req, "openai_resp")
		}
		if cacheControlErr != nil {
			return responseNewParams{}, cacheControlErr
		}
	}

	opts := req.Options.OpenAI
	if openAICodex {
		opts = filterOpenAICodexOptions(opts)
	}
	if err := validateOpenAIResponsesOptions(opts); err != nil {
		return responseNewParams{}, err
	}
	if err := validateOpenAIResponsesConflicts(req, opts); err != nil {
		return responseNewParams{}, err
	}
	if opts.HasKey("prompt_cache_options") && modelcompat.OpenAIRejectsPromptCacheOptions(model) {
		return responseNewParams{}, fmt.Errorf("openai model %q does not support prompt_cache_options; use prompt_cache_retention", model)
	}

	params := responseNewParams{
		Model: model,
	}

	if req.Options.Temperature != nil && !openAICodex {
		v := *req.Options.Temperature
		params.Temperature = &v
	}
	if req.Options.TopP != nil {
		v := *req.Options.TopP
		params.TopP = &v
	}
	if req.Options.MaxTokens != nil && !openAICodex {
		v := int64(*req.Options.MaxTokens)
		params.MaxOutputTokens = &v
	}
	if req.Options.User != nil {
		v := *req.Options.User
		params.User = &v
	}

	if err := applyRawRootOptions(&params, opts); err != nil {
		return responseNewParams{}, err
	}

	if opts.HasKey("reasoning") {
		reasoning, err := decodeReasoningParam(opts["reasoning"])
		if err != nil {
			return responseNewParams{}, fmt.Errorf("openai reasoning: %w", err)
		}
		params.Reasoning = reasoning
	} else if req.Options.ReasoningEffort != nil || req.Options.ReasoningDetails {
		reasoning := &responseReasoningParam{}
		if req.Options.ReasoningEffort != nil {
			reasoning.Effort = string(*req.Options.ReasoningEffort)
		}
		if req.Options.ReasoningDetails && !modelcompat.ResponsesOmitsReasoningSummary(model) {
			reasoning.Summary = "auto"
		}
		if reasoning.Effort != "" || reasoning.Summary != "" {
			params.Reasoning = reasoning
		}
	}
	if !modelcompat.OpenAIReasoningEffortSupported(model, params.reasoningEffort()) {
		return responseNewParams{}, fmt.Errorf("openai model %q does not support reasoning effort %q", model, params.reasoningEffort())
	}
	if !modelcompat.OpenAIReasoningModeSupported(model, params.reasoningMode()) {
		return responseNewParams{}, fmt.Errorf("openai model %q does not support reasoning mode %q", model, params.reasoningMode())
	}
	if !modelcompat.OpenAIReasoningContextSupported(model, params.reasoningContext()) {
		return responseNewParams{}, fmt.Errorf("openai model %q does not support reasoning context %q", model, params.reasoningContext())
	}

	if opts.HasKey("text") {
		text, err := decodeTextConfigParam(opts["text"])
		if err != nil {
			return responseNewParams{}, fmt.Errorf("openai text: %w", err)
		}
		params.Text = text
	} else {
		text, hasText, err := buildTextConfig(opts)
		if err != nil {
			return responseNewParams{}, err
		}
		if hasText {
			params.Text = text
		}
	}

	if opts.HasKey("input") {
		data, err := json.Marshal(opts["input"])
		if err != nil {
			return responseNewParams{}, fmt.Errorf("openai input: %w", err)
		}
		if openAICodex {
			data, err = removePromptCacheBreakpoints(data)
			if err != nil {
				return responseNewParams{}, err
			}
		} else {
			hasPromptCacheBreakpoint, err := validatePromptCacheBreakpoints(data)
			if err != nil {
				return responseNewParams{}, err
			}
			if hasPromptCacheBreakpoint && !modelcompat.OpenAIUsesPromptCacheOptions(model) {
				return responseNewParams{}, fmt.Errorf("openai model %q does not support prompt_cache_breakpoint", model)
			}
		}
		params.Input = json.RawMessage(bytes.Clone(bytes.TrimSpace(data)))
	} else {
		input, err := buildInputFromMessages(req.Messages, !openAICodex)
		if err != nil {
			return responseNewParams{}, err
		}
		params.Input = input
	}
	if openAICodex {
		if err := ensureOpenAICodexJSONInput(&params); err != nil {
			return responseNewParams{}, err
		}
	}

	rawTools, err := decodeRawTools(opts)
	if err != nil {
		return responseNewParams{}, err
	}
	compatTools, err := buildFunctionTools(req.Tools)
	if err != nil {
		return responseNewParams{}, err
	}
	if len(rawTools)+len(compatTools) > 0 {
		params.Tools = append(rawTools, compatTools...)
	}

	if opts.HasKey("tool_choice") {
		choice, err := decodeRawToolChoiceParam(opts["tool_choice"])
		if err != nil {
			return responseNewParams{}, fmt.Errorf("openai tool_choice: %w", err)
		}
		params.ToolChoice = choice
	} else if req.ToolChoice != nil {
		params.ToolChoice, err = buildToolChoice(*req.ToolChoice)
		if err != nil {
			return responseNewParams{}, err
		}
	}
	if modelcompat.IsMuse(model) && params.ToolChoice != nil && !params.ToolChoice.isAuto() {
		// Meta accepts only tool_choice auto on the Responses API too.
		return responseNewParams{}, fmt.Errorf("meta model %q supports only tool choice auto", model)
	}
	if modelcompat.IsMiniMaxM3OrLater(model) && params.ToolChoice != nil && !params.ToolChoice.isAuto() {
		return responseNewParams{}, fmt.Errorf("minimax model %q supports only tool choice auto", model)
	}

	applyModelParameterOverlay(&params, opts.HasKey("prompt_cache_options"))
	if openAICodex {
		// Model defaults may add cache retention when a cache key is present,
		// but Codex does not accept either TTL option.
		params.PromptCacheRetention = ""
		params.PromptCacheOptions = nil
	}
	return params, nil
}

var openAICodexIgnoredOptionKeys = map[string]struct{}{
	"access_programs":         {},
	"temperature":             {},
	"max_tokens":              {},
	"max_output_tokens":       {},
	"prompt_cache_retention":  {},
	"prompt_cache_options":    {},
	"reasoning_budget_tokens": {},
}

func filterOpenAICodexOptions(opts jsonmap.JSONMap) jsonmap.JSONMap {
	if len(opts) == 0 {
		return opts
	}
	filtered := make(jsonmap.JSONMap, len(opts))
	for key, value := range opts {
		if _, ignored := openAICodexIgnoredOptionKeys[key]; ignored {
			continue
		}
		filtered[key] = value
	}
	return filtered
}

func removePromptCacheBreakpoints(data []byte) ([]byte, error) {
	var input any
	if err := json.Unmarshal(data, &input); err != nil {
		return nil, fmt.Errorf("openai input: %w", err)
	}

	var remove func(any)
	remove = func(value any) {
		switch value := value.(type) {
		case []any:
			for _, item := range value {
				remove(item)
			}
		case map[string]any:
			delete(value, "prompt_cache_breakpoint")
			for _, item := range value {
				remove(item)
			}
		}
	}
	remove(input)

	cleaned, err := json.Marshal(input)
	if err != nil {
		return nil, fmt.Errorf("openai input: %w", err)
	}
	return cleaned, nil
}

func ensureOpenAICodexJSONInput(params *responseNewParams) error {
	if params == nil || params.Text.formatType() != "json_object" {
		return nil
	}

	var input any
	if err := json.Unmarshal(params.Input, &input); err != nil {
		return fmt.Errorf("openai input: %w", err)
	}
	hasJSON := false
	if text, ok := input.(string); ok {
		hasJSON = strings.Contains(text, "JSON")
	} else {
		hasJSON = inputMessagesContainJSON(input)
	}
	if hasJSON {
		return nil
	}

	items := []any{
		map[string]any{
			"type": "message",
			"role": "user",
			"content": []any{
				map[string]any{
					"type": "input_text",
					"text": "Return the response as JSON.",
				},
			},
		},
	}
	switch input := input.(type) {
	case string:
		items = append(items, map[string]any{
			"type":    "message",
			"role":    "user",
			"content": input,
		})
	case []any:
		items = append(items, input...)
	default:
		return fmt.Errorf("openai input must be a string or array")
	}
	data, err := json.Marshal(items)
	if err != nil {
		return fmt.Errorf("openai input: %w", err)
	}
	params.Input = json.RawMessage(data)
	return nil
}

func inputMessagesContainJSON(value any) bool {
	items, ok := value.([]any)
	if !ok {
		return false
	}
	for _, rawItem := range items {
		item, ok := rawItem.(map[string]any)
		if !ok {
			continue
		}
		itemType, _ := item["type"].(string)
		if itemType != "" && itemType != "message" {
			continue
		}
		if itemType == "" {
			if _, ok := item["role"].(string); !ok {
				continue
			}
		}

		content := item["content"]
		if text, ok := content.(string); ok {
			if strings.Contains(text, "JSON") {
				return true
			}
			continue
		}
		parts, ok := content.([]any)
		if !ok {
			continue
		}
		for _, rawPart := range parts {
			part, ok := rawPart.(map[string]any)
			if !ok {
				continue
			}
			if text, ok := part["text"].(string); ok && strings.Contains(text, "JSON") {
				return true
			}
		}
	}
	return false
}

func validatePromptCacheBreakpoints(data []byte) (bool, error) {
	var input any
	if err := json.Unmarshal(data, &input); err != nil {
		return false, fmt.Errorf("openai input: %w", err)
	}

	found := false
	var walk func(any) error
	walk = func(value any) error {
		switch value := value.(type) {
		case []any:
			for _, item := range value {
				if err := walk(item); err != nil {
					return err
				}
			}
		case map[string]any:
			for key, item := range value {
				if key == "prompt_cache_breakpoint" {
					found = true
					breakpoint, ok := item.(map[string]any)
					if !ok || breakpoint["mode"] != "explicit" {
						return fmt.Errorf("openai input prompt_cache_breakpoint.mode must be explicit")
					}
				}
				if err := walk(item); err != nil {
					return err
				}
			}
		}
		return nil
	}

	if err := walk(input); err != nil {
		return found, err
	}
	return found, nil
}

func applyModelParameterOverlay(params *responseNewParams, hasPromptCacheOptions bool) {
	if params == nil {
		return
	}
	model := params.Model
	reasoningRequested := params.Reasoning != nil && (params.Reasoning.Effort != "" ||
		params.Reasoning.Summary != "" ||
		params.Reasoning.GenerateSummary != "" ||
		params.Reasoning.Mode != "" ||
		params.Reasoning.Context != "")
	dropSampling := modelcompat.OpenAIDropsSampling(model, params.reasoningEffort(), reasoningRequested)
	if modelcompat.IsGemini4(model) {
		params.Temperature = nil
		params.TopP = nil
	}
	if modelcompat.KimiUsesFixedSampling(model) || modelcompat.IsMiniMaxM3OrLater(model) || dropSampling {
		params.Temperature = nil
		params.TopP = nil
		params.TopLogprobs = nil
	}
	if (modelcompat.IsGPT6(model) || modelcompat.IsGPT62(model) || modelcompat.IsGPT63(model)) && dropSampling {
		params.Include = slices.DeleteFunc(params.Include, func(item string) bool {
			return item == "message.output_text.logprobs"
		})
	}
	if modelcompat.OpenAIRequires24hPromptCacheRetention(model) {
		if (params.PromptCacheKey != nil && *params.PromptCacheKey != "") || params.PromptCacheRetention != "" {
			params.PromptCacheRetention = "24h"
		}
	}
	if modelcompat.OpenAIUsesPromptCacheOptions(model) {
		if !hasPromptCacheOptions && params.PromptCacheRetention != "" {
			if params.PromptCacheOptions == nil {
				params.PromptCacheOptions = &responsePromptCacheOptions{}
			}
			params.PromptCacheOptions.TTL = "30m"
		}
		params.PromptCacheRetention = ""
	}
}

func validateOpenAIResponsesOptions(opts jsonmap.JSONMap) error {
	if len(opts) == 0 {
		return nil
	}
	var unsupported []string
	for key := range opts {
		if _, ok := openAIResponsesOptionKeys[key]; !ok {
			unsupported = append(unsupported, key)
		}
	}
	if len(unsupported) == 0 {
		return nil
	}
	sort.Strings(unsupported)
	return fmt.Errorf("openai_resp provider does not support OpenAI options: %s", strings.Join(unsupported, ", "))
}

func validateOpenAIResponsesConflicts(req *chat.Request, opts jsonmap.JSONMap) error {
	if opts.HasKey("input") && len(req.Messages) > 0 {
		return fmt.Errorf("openai_resp provider does not allow openai.input together with chat messages")
	}
	if opts.HasKey("reasoning") && (req.Options.ReasoningEffort != nil || req.Options.ReasoningDetails) {
		return fmt.Errorf("openai_resp provider does not allow openai.reasoning together with WithReasoningEffort or WithReasoningDetails")
	}
	if opts.HasKey("tool_choice") && req.ToolChoice != nil {
		return fmt.Errorf("openai_resp provider does not allow openai.tool_choice together with WithToolChoice")
	}
	if opts.HasKey("previous_response_id") && opts.HasKey("conversation") {
		return fmt.Errorf("openai_resp provider does not allow openai.previous_response_id together with openai.conversation")
	}
	if opts.HasKey("text") && (opts.HasKey("response_format") || opts.HasKey("verbosity")) {
		return fmt.Errorf("openai_resp provider does not allow openai.text together with response_format or verbosity shortcuts")
	}
	if req.Options.User != nil && opts.HasKey("user") {
		return fmt.Errorf("openai_resp provider does not allow openai.user together with WithUser")
	}
	return nil
}

func applyRawRootOptions(params *responseNewParams, opts jsonmap.JSONMap) error {
	if params == nil || len(opts) == 0 {
		return nil
	}
	if opts.HasKey("access_programs") {
		accessPrograms, err := parseOpenAIAccessPrograms(opts["access_programs"])
		if err != nil {
			return err
		}
		params.AccessPrograms = accessPrograms
	}
	if opts.HasKey("background") {
		v := opts.GetBool("background")
		params.Background = &v
	}
	if opts.HasKey("conversation") {
		conversation, err := marshalValidatedStringOrObject(opts["conversation"])
		if err != nil {
			return fmt.Errorf("openai conversation: %w", err)
		}
		params.Conversation = conversation
	}
	if opts.HasKey("include") {
		include, err := decodeJSONValue[[]string](opts["include"])
		if err != nil {
			return fmt.Errorf("openai include: %w", err)
		}
		params.Include = include
	}
	if opts.HasKey("instructions") {
		if val := strings.TrimSpace(opts.GetString("instructions")); val != "" {
			params.Instructions = &val
		}
	}
	if opts.HasKey("max_tool_calls") {
		val, ok := toInt64(opts["max_tool_calls"])
		if !ok {
			return fmt.Errorf("openai max_tool_calls must be numeric")
		}
		params.MaxToolCalls = &val
	}
	if opts.HasKey("metadata") {
		if meta := parseStringMap(opts["metadata"]); len(meta) > 0 {
			params.Metadata = meta
		}
	}
	if opts.HasKey("parallel_tool_calls") {
		v := opts.GetBool("parallel_tool_calls")
		params.ParallelToolCalls = &v
	}
	if opts.HasKey("previous_response_id") {
		if val := strings.TrimSpace(opts.GetString("previous_response_id")); val != "" {
			params.PreviousResponseID = &val
		}
	}
	if opts.HasKey("prompt") {
		prompt, err := marshalValidatedJSONObject(opts["prompt"])
		if err != nil {
			return fmt.Errorf("openai prompt: %w", err)
		}
		params.Prompt = prompt
	}
	if opts.HasKey("prompt_cache_key") {
		if val := strings.TrimSpace(opts.GetString("prompt_cache_key")); val != "" {
			if err := validatePromptCacheKey(val); err != nil {
				return err
			}
			params.PromptCacheKey = &val
		}
	}
	if opts.HasKey("prompt_cache_retention") {
		if val := strings.TrimSpace(opts.GetString("prompt_cache_retention")); val != "" {
			params.PromptCacheRetention = val
		}
	}
	if opts.HasKey("prompt_cache_options") {
		options, err := parsePromptCacheOptions(opts["prompt_cache_options"], params.Model)
		if err != nil {
			return err
		}
		params.PromptCacheOptions = &options
	}
	if opts.HasKey("safety_identifier") {
		if val := strings.TrimSpace(opts.GetString("safety_identifier")); val != "" {
			params.SafetyIdentifier = &val
		}
	}
	if opts.HasKey("service_tier") {
		if val := strings.TrimSpace(opts.GetString("service_tier")); val != "" {
			params.ServiceTier = val
		}
	}
	if opts.HasKey("store") {
		v := opts.GetBool("store")
		params.Store = &v
	}
	if opts.HasKey("stream_options") {
		streamOptions, err := marshalValidatedJSONObject(opts["stream_options"])
		if err != nil {
			return fmt.Errorf("openai stream_options: %w", err)
		}
		params.StreamOptions = streamOptions
	}
	if opts.HasKey("top_logprobs") {
		val, ok := toInt64(opts["top_logprobs"])
		if !ok {
			return fmt.Errorf("openai top_logprobs must be numeric")
		}
		params.TopLogprobs = &val
	}
	if opts.HasKey("truncation") {
		if val := strings.TrimSpace(opts.GetString("truncation")); val != "" {
			params.Truncation = val
		}
	}
	if opts.HasKey("user") {
		if val := strings.TrimSpace(opts.GetString("user")); val != "" {
			params.User = &val
		}
	}
	return nil
}

func validatePromptCacheKey(value string) error {
	length := utf8.RuneCountInString(value)
	if length > maxPromptCacheKeyCharacters {
		return fmt.Errorf(
			"openai prompt_cache_key must not exceed %d characters (got %d)",
			maxPromptCacheKeyCharacters,
			length,
		)
	}
	return nil
}

func parsePromptCacheOptions(value any, model string) (responsePromptCacheOptions, error) {
	var options responsePromptCacheOptions
	if value == nil {
		return options, fmt.Errorf("prompt_cache_options must be an object")
	}
	data, err := json.Marshal(value)
	if err != nil {
		return options, fmt.Errorf("prompt_cache_options must be an object: %w", err)
	}
	if err := json.Unmarshal(data, &options); err != nil {
		return options, fmt.Errorf("prompt_cache_options must be an object: %w", err)
	}

	options.Mode = strings.ToLower(strings.TrimSpace(options.Mode))
	options.TTL = strings.ToLower(strings.TrimSpace(options.TTL))
	if modelcompat.IsKimiK3(model) {
		if options.Mode != "" && options.Mode != "implicit" {
			return responsePromptCacheOptions{}, fmt.Errorf("Kimi prompt_cache_options.mode must be implicit, got %q", options.Mode)
		}
		if options.TTL != "" && options.TTL != "5m" && options.TTL != "1h" {
			return responsePromptCacheOptions{}, fmt.Errorf("Kimi prompt_cache_options.ttl must be 5m or 1h, got %q", options.TTL)
		}
		return options, nil
	}
	switch options.Mode {
	case "", "implicit", "explicit":
	default:
		return responsePromptCacheOptions{}, fmt.Errorf("prompt_cache_options.mode must be implicit or explicit, got %q", options.Mode)
	}
	switch options.TTL {
	case "", "30m":
	default:
		return responsePromptCacheOptions{}, fmt.Errorf("prompt_cache_options.ttl must be 30m, got %q", options.TTL)
	}
	return options, nil
}

func parseStringMap(value any) map[string]string {
	out := map[string]string{}
	switch m := value.(type) {
	case map[string]any:
		for k, v := range m {
			out[k] = fmt.Sprint(v)
		}
	case jsonmap.JSONMap:
		for k, v := range m {
			out[k] = fmt.Sprint(v)
		}
	case map[string]string:
		for k, v := range m {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func toInt64(value any) (int64, bool) {
	switch v := value.(type) {
	case int:
		return int64(v), true
	case int64:
		return v, true
	case float64:
		return int64(v), true
	case json.Number:
		if val, err := v.Int64(); err == nil {
			return val, true
		}
	case string:
		if val, err := strconv.ParseInt(v, 10, 64); err == nil {
			return val, true
		}
	}
	return 0, false
}

// parseOpenAIAccessPrograms validates and clones the Responses API
// access_programs object (for example {"cyber": "daybreak_red"} or
// {"cyber": "daybreak_blue"}). Checked 2026-12-22 against
// https://developers.openai.com/api/docs/guides/daybreak: OpenAI rejects
// request-side null for access_programs and access_programs.cyber.
func parseOpenAIAccessPrograms(raw any) (map[string]any, error) {
	if raw == nil {
		return nil, fmt.Errorf("openai access_programs cannot be null")
	}
	var entries map[string]any
	switch v := raw.(type) {
	case jsonmap.JSONMap:
		if v == nil {
			return nil, fmt.Errorf("openai access_programs cannot be null")
		}
		entries = map[string]any(v)
	case map[string]any:
		if v == nil {
			return nil, fmt.Errorf("openai access_programs cannot be null")
		}
		entries = v
	case map[string]string:
		if v == nil {
			return nil, fmt.Errorf("openai access_programs cannot be null")
		}
		entries = make(map[string]any, len(v))
		for k, val := range v {
			entries[k] = val
		}
	default:
		data, err := json.Marshal(raw)
		if err != nil {
			return nil, fmt.Errorf("openai access_programs: %w", err)
		}
		if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
			return nil, fmt.Errorf("openai access_programs cannot be null")
		}
		if err := json.Unmarshal(data, &entries); err != nil {
			return nil, fmt.Errorf("openai access_programs must be an object")
		}
	}

	cloned := make(map[string]any, len(entries))
	for key, val := range entries {
		if val == nil {
			return nil, fmt.Errorf("openai access_programs.%s cannot be null", key)
		}
		if key == "cyber" {
			str, ok := val.(string)
			if !ok {
				return nil, fmt.Errorf("openai access_programs.cyber must be a string")
			}
			str = strings.TrimSpace(str)
			if str == "" {
				return nil, fmt.Errorf("openai access_programs.cyber cannot be empty")
			}
			cloned[key] = str
			continue
		}
		cloned[key] = val
	}
	return cloned, nil
}

func buildTextConfig(opts jsonmap.JSONMap) (*responseTextConfigParam, bool, error) {
	cfg := &responseTextConfigParam{}
	hasText := false

	if opts.HasKey("verbosity") {
		val := strings.TrimSpace(opts.GetString("verbosity"))
		if val != "" {
			cfg.Verbosity = val
			hasText = true
		}
	}
	if opts.HasKey("response_format") {
		if err := applyResponseFormat(cfg, opts["response_format"]); err != nil {
			return nil, false, err
		}
		hasText = true
	}

	if !hasText {
		return nil, false, nil
	}
	return cfg, true, nil
}

func applyResponseFormat(cfg *responseTextConfigParam, value any) error {
	switch v := value.(type) {
	case string:
		return setResponseFormatByType(cfg, v, nil)
	case map[string]any:
		return setResponseFormatByType(cfg, "", v)
	case jsonmap.JSONMap:
		return setResponseFormatByType(cfg, "", map[string]any(v))
	default:
		return fmt.Errorf("openai response_format has unsupported type %T", value)
	}
}

func setResponseFormatByType(cfg *responseTextConfigParam, typeName string, payload map[string]any) error {
	if cfg == nil {
		return nil
	}
	typ := strings.ToLower(strings.TrimSpace(typeName))
	if typ == "" && payload != nil {
		if raw, ok := payload["type"].(string); ok {
			typ = strings.ToLower(strings.TrimSpace(raw))
		}
	}

	switch typ {
	case "text":
		cfg.Format = &responseTextFormatParam{Type: "text"}
		return nil
	case "json_object":
		cfg.Format = &responseTextFormatParam{Type: "json_object"}
		return nil
	case "json_schema":
		schemaPayload := payload
		if payload != nil {
			if raw, ok := payload["json_schema"]; ok {
				switch schema := raw.(type) {
				case map[string]any:
					schemaPayload = schema
				case jsonmap.JSONMap:
					schemaPayload = map[string]any(schema)
				}
			}
		}
		if schemaPayload == nil {
			return fmt.Errorf("openai response_format json_schema requires payload")
		}
		name, _ := schemaPayload["name"].(string)
		name = strings.TrimSpace(name)
		if name == "" {
			return fmt.Errorf("openai response_format json_schema requires name")
		}
		out := &responseTextFormatParam{
			Type:   "json_schema",
			Name:   name,
			Schema: map[string]any{},
		}
		if schema, ok := schemaPayload["schema"].(map[string]any); ok {
			out.Schema = schema
		} else if schema, ok := schemaPayload["schema"].(jsonmap.JSONMap); ok {
			out.Schema = map[string]any(schema)
		}
		if raw, ok := schemaPayload["strict"].(bool); ok {
			v := raw
			out.Strict = &v
		}
		if raw, ok := schemaPayload["description"].(string); ok && strings.TrimSpace(raw) != "" {
			v := raw
			out.Description = &v
		}
		cfg.Format = out
		return nil
	default:
		return fmt.Errorf("openai response_format type %q is not supported on openai_resp", typ)
	}
}

func decodeRawTools(opts jsonmap.JSONMap) ([]responseToolParam, error) {
	if !opts.HasKey("tools") {
		return nil, nil
	}
	data, err := json.Marshal(opts["tools"])
	if err != nil {
		return nil, fmt.Errorf("openai tools: %w", err)
	}
	var rawItems []json.RawMessage
	if err := json.Unmarshal(data, &rawItems); err != nil {
		return nil, fmt.Errorf("openai tools: %w", err)
	}
	if len(rawItems) == 0 {
		return nil, nil
	}
	out := make([]responseToolParam, 0, len(rawItems))
	for _, rawItem := range rawItems {
		trimmed := bytes.TrimSpace(rawItem)
		if len(trimmed) == 0 || trimmed[0] != '{' {
			return nil, fmt.Errorf("openai tools: each tool must be a JSON object")
		}
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &obj); err != nil {
			return nil, fmt.Errorf("openai tools: %w", err)
		}
		item := responseToolParam{raw: json.RawMessage(bytes.Clone(trimmed))}
		var head struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(trimmed, &head) == nil && head.Type == "function" {
			var fn responseFunctionToolParam
			if json.Unmarshal(trimmed, &fn) == nil {
				item.Function = &fn
			}
		}
		out = append(out, item)
	}
	return out, nil
}

func buildFunctionTools(tools []chat.Tool) ([]responseToolParam, error) {
	out := make([]responseToolParam, 0, len(tools))
	for _, tool := range tools {
		if tool.Type != "function" {
			continue
		}
		name := strings.TrimSpace(tool.Function.Name)
		if name == "" {
			continue
		}
		params := map[string]any{"type": "object"}
		if len(tool.Function.ParametersJSONSchema) > 0 {
			if err := json.Unmarshal(tool.Function.ParametersJSONSchema, &params); err != nil {
				return nil, err
			}
			toolschema.Normalize(params)
			if tool.Function.Strict != nil && *tool.Function.Strict {
				normalizeOpenAIStrictSchema(params)
			}
		}
		// Responses API treats omitted strict as provider-default strict mode.
		// Default to false here so uniai preserves ordinary JSON Schema semantics
		// unless the caller explicitly opts into strict validation.
		strict := false
		if tool.Function.Strict != nil {
			strict = *tool.Function.Strict
		}
		fn := &responseFunctionToolParam{
			Type:       "function",
			Name:       name,
			Parameters: params,
			Strict:     &strict,
		}
		if desc := strings.TrimSpace(tool.Function.Description); desc != "" {
			fn.Description = &desc
		}
		out = append(out, responseToolParam{Function: fn})
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func normalizeOpenAIStrictSchema(value any) {
	switch node := value.(type) {
	case map[string]any:
		normalizeOpenAIStrictSchemaMap(node)
	case []any:
		for _, item := range node {
			normalizeOpenAIStrictSchema(item)
		}
	}
}

func normalizeOpenAIStrictSchemaMap(node map[string]any) {
	if isObjectSchema(node) {
		if _, ok := node["additionalProperties"]; !ok {
			node["additionalProperties"] = false
		}
	}

	for _, key := range []string{"properties", "patternProperties", "definitions", "$defs"} {
		if props, ok := node[key].(map[string]any); ok {
			for _, val := range props {
				normalizeOpenAIStrictSchema(val)
			}
		}
	}
	for _, key := range []string{"items", "additionalProperties", "contains", "not", "if", "then", "else", "propertyNames"} {
		if val, ok := node[key]; ok {
			normalizeOpenAIStrictSchema(val)
		}
	}
	for _, key := range []string{"allOf", "anyOf", "oneOf", "prefixItems"} {
		if items, ok := node[key].([]any); ok {
			for _, val := range items {
				normalizeOpenAIStrictSchema(val)
			}
		}
	}
}

func isObjectSchema(node map[string]any) bool {
	switch t := node["type"].(type) {
	case string:
		return strings.EqualFold(strings.TrimSpace(t), "object")
	case []string:
		for _, item := range t {
			if strings.EqualFold(strings.TrimSpace(item), "object") {
				return true
			}
		}
	case []any:
		for _, item := range t {
			if s, ok := item.(string); ok && strings.EqualFold(strings.TrimSpace(s), "object") {
				return true
			}
		}
	}
	_, hasProps := node["properties"]
	return hasProps
}

func buildToolChoice(choice chat.ToolChoice) (*responseToolChoiceParam, error) {
	switch strings.ToLower(strings.TrimSpace(choice.Mode)) {
	case "", "auto":
		return &responseToolChoiceParam{Mode: "auto"}, nil
	case "none":
		return &responseToolChoiceParam{Mode: "none"}, nil
	case "required":
		return &responseToolChoiceParam{Mode: "required"}, nil
	case "function":
		name := strings.TrimSpace(choice.FunctionName)
		if name == "" {
			return nil, fmt.Errorf("tool_choice function_name is required when mode=function")
		}
		return &responseToolChoiceParam{FunctionName: name}, nil
	default:
		return nil, fmt.Errorf("unsupported tool choice mode %q", choice.Mode)
	}
}

func buildInputFromMessages(messages []chat.Message, promptCacheBreakpoints bool) (json.RawMessage, error) {
	items := make([]any, 0, len(messages))
	autoID := 0

	for _, msg := range messages {
		if strings.TrimSpace(msg.Name) != "" {
			return nil, fmt.Errorf("openai_resp provider does not support message names")
		}
		if msg.Role != chat.RoleAssistant && len(msg.ToolCalls) > 0 {
			return nil, fmt.Errorf("role %q does not support tool calls", msg.Role)
		}

		switch msg.Role {
		case chat.RoleUser:
			content, ok, err := buildUserInputContent(msg, promptCacheBreakpoints)
			if err != nil {
				return nil, fmt.Errorf("role %q: %w", msg.Role, err)
			}
			if !ok {
				continue
			}
			items = append(items, responseEasyMessageParam{
				Role:    chat.RoleUser,
				Content: content,
			})
		case chat.RoleSystem, chat.RoleAssistant:
			var content []any
			if promptCacheBreakpoints {
				var err error
				content, err = buildCachedTextInputContent(msg)
				if err != nil {
					return nil, fmt.Errorf("role %q: %w", msg.Role, err)
				}
			}
			if content != nil {
				items = append(items, responseEasyMessageParam{
					Role:    msg.Role,
					Content: content,
				})
			} else {
				text, err := chat.MessageText(msg)
				if err != nil {
					return nil, fmt.Errorf("role %q: %w", msg.Role, err)
				}
				if strings.TrimSpace(text) != "" {
					items = append(items, responseEasyMessageParam{
						Role:    msg.Role,
						Content: text,
					})
				}
			}
			for _, call := range msg.ToolCalls {
				name := strings.TrimSpace(call.Function.Name)
				if name == "" {
					return nil, fmt.Errorf("assistant tool call name is required")
				}
				callType := strings.ToLower(strings.TrimSpace(call.Type))
				if callType == "" {
					callType = "function"
				}
				if callType != "function" {
					return nil, fmt.Errorf("unsupported assistant tool call type %q", call.Type)
				}
				callID := strings.TrimSpace(call.ID)
				if callID == "" {
					autoID++
					callID = fmt.Sprintf("call_%d", autoID)
				}
				args := strings.TrimSpace(call.Function.Arguments)
				if args == "" {
					args = "{}"
				}
				items = append(items, responseFunctionCallInputParam{
					Type:      "function_call",
					CallID:    callID,
					Name:      name,
					Arguments: args,
				})
			}
		case chat.RoleTool:
			callID := strings.TrimSpace(msg.ToolCallID)
			if callID == "" {
				return nil, fmt.Errorf("tool_call_id is required for tool messages")
			}
			text, err := chat.MessageText(msg)
			if err != nil {
				return nil, fmt.Errorf("role %q: %w", msg.Role, err)
			}
			items = append(items, responseFunctionCallOutputInputParam{
				Type:   "function_call_output",
				CallID: callID,
				Output: text,
			})
		default:
			return nil, fmt.Errorf("unsupported message role %q", msg.Role)
		}
	}

	if len(items) == 0 {
		return nil, fmt.Errorf("messages are required")
	}

	data, err := json.Marshal(items)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(data), nil
}

func buildCachedTextInputContent(msg chat.Message) ([]any, error) {
	parts := chat.NormalizeMessageParts(msg)
	hasCacheControl := false
	for _, part := range parts {
		if part.CacheControl != nil {
			hasCacheControl = true
			break
		}
	}
	if !hasCacheControl {
		return nil, nil
	}

	out := make([]any, 0, len(parts))
	for i, part := range parts {
		if err := chat.ValidatePart(part); err != nil {
			return nil, fmt.Errorf("part[%d]: %w", i, err)
		}
		if part.Type != chat.PartTypeText {
			return nil, fmt.Errorf("part[%d]: unsupported part type %q", i, part.Type)
		}
		if msg.Role == chat.RoleAssistant {
			item := responseOutputTextParam{
				Type:        "output_text",
				Annotations: []any{},
				Text:        part.Text,
			}
			if part.CacheControl != nil {
				item.PromptCacheBreakpoint = newExplicitPromptCacheBreakpoint()
			}
			out = append(out, item)
			continue
		}
		item := responseInputTextParam{
			Type: "input_text",
			Text: part.Text,
		}
		if part.CacheControl != nil {
			item.PromptCacheBreakpoint = newExplicitPromptCacheBreakpoint()
		}
		out = append(out, item)
	}
	return out, nil
}

func buildUserInputContent(msg chat.Message, promptCacheBreakpoints bool) ([]any, bool, error) {
	parts := chat.NormalizeMessageParts(msg)
	if len(parts) == 0 {
		return nil, false, nil
	}

	out := make([]any, 0, len(parts))
	for _, part := range parts {
		if err := chat.ValidatePart(part); err != nil {
			return nil, false, err
		}
		switch part.Type {
		case chat.PartTypeText:
			item := responseInputTextParam{
				Type: "input_text",
				Text: part.Text,
			}
			if promptCacheBreakpoints && part.CacheControl != nil {
				item.PromptCacheBreakpoint = newExplicitPromptCacheBreakpoint()
			}
			out = append(out, item)
		case chat.PartTypeImageURL:
			out = append(out, responseInputImageParam{
				Type:     "input_image",
				Detail:   "auto",
				ImageURL: part.URL,
			})
		case chat.PartTypeImageBase64:
			mimeType := strings.TrimSpace(part.MIMEType)
			if mimeType == "" {
				return nil, false, fmt.Errorf("part type %q requires mime_type for openai_resp", chat.PartTypeImageBase64)
			}
			out = append(out, responseInputImageParam{
				Type:     "input_image",
				Detail:   "auto",
				ImageURL: fmt.Sprintf("data:%s;base64,%s", mimeType, part.DataBase64),
			})
		default:
			return nil, false, fmt.Errorf("unsupported part type %q", part.Type)
		}
	}

	return out, true, nil
}

func toResult(resp *wireResponse, raw json.RawMessage) *chat.Result {
	if resp == nil {
		return &chat.Result{Warnings: []string{"openai responses response is nil"}}
	}

	usage := responseUsageToChatUsage(resp.Usage)

	result := &chat.Result{
		ID:    resp.ID,
		Text:  resp.outputText(),
		Model: resp.Model,
		Usage: usage,
	}
	if len(raw) > 0 {
		result.Raw = raw
	}
	if resp.Status == "completed" {
		result.FinishReason = "stop"
	}

	var textMessages []chat.Message
	var toolCalls []chat.ToolCall
	var reasoning *chat.ReasoningResult
	for _, item := range resp.Output {
		switch item.Type {
		case "message":
			var text strings.Builder
			parts := make([]chat.Part, 0, len(item.MessageContent))
			for _, content := range item.MessageContent {
				switch content.Type {
				case "output_text":
					if content.Text != "" {
						text.WriteString(content.Text)
						parts = append(parts, chat.TextPart(content.Text))
					}
				case "refusal":
					if resp.Status == "completed" {
						result.FinishReason = "content_filter"
					}
				}
			}
			if len(parts) > 0 {
				result.Parts = append(result.Parts, parts...)
			}
			if strings.TrimSpace(text.String()) != "" {
				textMessages = append(textMessages, chat.Message{
					Role:    chat.RoleAssistant,
					Content: text.String(),
					Parts:   parts,
				})
			}
		case "function_call":
			toolCalls = append(toolCalls, chat.ToolCall{
				ID:   item.CallID,
				Type: "function",
				Function: chat.ToolCallFunction{
					Name:      item.Name,
					Arguments: item.Arguments,
				},
			})
		case "reasoning":
			if reasoning == nil {
				reasoning = &chat.ReasoningResult{}
			}
			for _, summary := range item.Summary {
				if strings.TrimSpace(summary.Text) != "" {
					reasoning.Summary = append(reasoning.Summary, summary.Text)
				}
			}
			for _, content := range item.ReasoningContent {
				if strings.TrimSpace(content.Text) != "" {
					reasoning.Blocks = append(reasoning.Blocks, chat.ReasoningBlock{
						Type: "thinking",
						Text: content.Text,
					})
				}
			}
			if strings.TrimSpace(item.EncryptedContent) != "" {
				reasoning.Blocks = append(reasoning.Blocks, chat.ReasoningBlock{
					Type: "encrypted",
					Data: item.EncryptedContent,
				})
			}
		}
	}

	if len(toolCalls) > 0 {
		result.ToolCalls = toolCalls
		if result.FinishReason == "stop" {
			result.FinishReason = "tool_calls"
		}
		textMessages = append(textMessages, chat.Message{
			Role:      chat.RoleAssistant,
			ToolCalls: append([]chat.ToolCall{}, toolCalls...),
		})
	}
	if len(textMessages) > 0 {
		result.Messages = textMessages
	}
	if reasoning != nil && (len(reasoning.Summary) > 0 || len(reasoning.Blocks) > 0) {
		result.Reasoning = reasoning
	}
	chat.EnsureResultParts(result)
	return result
}

func responseUsageToChatUsage(usage wireResponseUsage) chat.Usage {
	inputTokens := usage.InputTokens
	outputTokens := usage.OutputTokens
	cachedInputTokens := usage.InputTokensDetails.CachedTokens

	if usage.InputTokensDetails.OrchestrationInputTokens > 0 {
		inputTokens += usage.InputTokensDetails.OrchestrationInputTokens
	}
	if usage.InputTokensDetails.OrchestrationInputCachedTokens > 0 {
		cachedInputTokens += usage.InputTokensDetails.OrchestrationInputCachedTokens
	}
	if usage.OutputTokensDetails.OrchestrationOutputTokens > 0 {
		outputTokens += usage.OutputTokensDetails.OrchestrationOutputTokens
	}

	return chat.Usage{
		InputTokens:  inputTokens,
		OutputTokens: outputTokens,
		TotalTokens:  usage.TotalTokens,
		Cache: chat.UsageCache{
			CachedInputTokens:        cachedInputTokens,
			CacheCreationInputTokens: usage.InputTokensDetails.CacheWriteTokens,
		},
	}
}

func responseStatusError(resp *wireResponse) error {
	if resp == nil {
		return fmt.Errorf("openai responses response is nil")
	}
	switch resp.Status {
	case "failed":
		if strings.TrimSpace(resp.Error.Message) != "" {
			return fmt.Errorf("openai responses failed: %s", resp.Error.Message)
		}
		return fmt.Errorf("openai responses failed")
	case "incomplete":
		reason := strings.TrimSpace(resp.IncompleteDetails.Reason)
		if reason != "" {
			return fmt.Errorf("openai responses incomplete: %s", reason)
		}
		return fmt.Errorf("openai responses incomplete")
	default:
		return nil
	}
}

type streamToolCallState struct {
	CallID    string
	ItemID    string
	Name      string
	Arguments string
}

type responseStreamState struct {
	toolCalls    map[int]streamToolCallState
	completed    *wireResponse
	completedRaw json.RawMessage
	text         strings.Builder
	summaries    responseReasoningTextState
	thinking     responseReasoningTextState
	events       int
}

type responseReasoningKey struct {
	itemID      string
	outputIndex int64
	partIndex   int64
}

type responseReasoningTextState struct {
	indexes map[responseReasoningKey]int
	values  []string
}

func (s *responseReasoningTextState) append(key responseReasoningKey, delta string) int {
	if s.indexes == nil {
		s.indexes = make(map[responseReasoningKey]int)
	}
	index, ok := s.indexes[key]
	if !ok {
		index = len(s.values)
		s.indexes[key] = index
		s.values = append(s.values, "")
	}
	s.values[index] += delta
	return index
}

type missingCompletedStreamError struct {
	events    int
	textLen   int
	toolCalls int
}

func (e *missingCompletedStreamError) Error() string {
	return "openai responses stream ended without a completed response"
}

func (e *missingCompletedStreamError) empty() bool {
	return e != nil && e.events == 0 && e.textLen == 0 && e.toolCalls == 0
}

func isEmptyMissingCompletedStream(err error) bool {
	var missing *missingCompletedStreamError
	return errors.As(err, &missing) && missing.empty()
}

func (p *Provider) streamChat(
	ctx context.Context,
	params responseNewParams,
	reasoningDetails bool,
	onStream chat.OnStreamFunc,
	perReqHeaders map[string]string,
) (*chat.Result, error) {
	streamTrue := true
	params.Stream = &streamTrue
	resp, err := p.doPost(ctx, "responses", params, perReqHeaders, true, p.maxAttempts())
	if err != nil {
		return nil, err
	}
	if resp == nil || resp.Body == nil {
		return nil, fmt.Errorf("openai responses stream response is empty")
	}
	return consumeResponseStream(ctx, resp.Body, reasoningDetails, onStream)
}

func consumeResponseStream(ctx context.Context, body io.ReadCloser, reasoningDetails bool, onStream chat.OnStreamFunc) (*chat.Result, error) {
	if body == nil {
		return nil, fmt.Errorf("openai responses stream response is empty")
	}
	closeOnce := sync.OnceFunc(func() {
		_ = body.Close()
	})
	defer closeOnce()
	if ctx != nil {
		stop := context.AfterFunc(ctx, closeOnce)
		defer stop()
	}

	reader := sse.NewReader(body)
	state := &responseStreamState{
		toolCalls: map[int]streamToolCallState{},
	}

	for reader.Next() {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		raw := bytes.TrimSpace(reader.Event().Data)
		if len(raw) == 0 {
			continue
		}
		if bytes.Equal(raw, []byte("[DONE]")) {
			break
		}
		ev, err := decodeWireStreamEvent(raw)
		if err != nil {
			return nil, err
		}
		state.events++
		if err := processStreamEvent(ev, state, reasoningDetails, onStream); err != nil {
			return nil, err
		}
		if state.completed != nil {
			break
		}
	}
	if err := reader.Err(); err != nil {
		if ctx != nil {
			if ctxErr := ctx.Err(); ctxErr != nil && !errors.Is(err, ctxErr) {
				return nil, ctxErr
			}
		}
		return nil, err
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}

	result, err := finalizeStreamResult(state)
	if err != nil {
		return nil, err
	}
	if onStream != nil {
		if err := onStream(chat.StreamEvent{
			FinishReason: result.FinishReason,
			Done:         true,
			Usage:        &result.Usage,
			Raw:          state.completedRaw,
		}); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func processStreamEvent(ev wireStreamEvent, state *responseStreamState, reasoningDetails bool, onStream chat.OnStreamFunc) error {
	emitRaw := func() error {
		if onStream == nil {
			return nil
		}
		return onStream(chat.StreamEvent{Raw: ev.Raw})
	}
	switch ev.Type {
	case "error":
		return fmt.Errorf("openai responses stream error: %w", &chat.HTTPError{
			Provider: providerName,
			Code:     ev.Code,
			Param:    ev.Param,
			Message:  ev.Message,
		})
	case "response.output_item.added", "response.output_item.done":
		if ev.Item != nil {
			registerStreamOutputItem(*ev.Item, int(ev.OutputIndex), state)
		}
		return emitRaw()
	case "response.output_text.delta":
		if ev.Delta == "" {
			return emitRaw()
		}
		if state != nil {
			state.text.WriteString(ev.Delta)
		}
		if onStream == nil {
			return nil
		}
		return onStream(chat.StreamEvent{Delta: ev.Delta, Raw: ev.Raw})
	case "response.reasoning_summary_text.delta":
		if !reasoningDetails || ev.Delta == "" {
			return emitRaw()
		}
		index := 0
		if state != nil {
			index = state.summaries.append(responseReasoningKey{
				itemID:      ev.ItemID,
				outputIndex: ev.OutputIndex,
				partIndex:   ev.SummaryIndex,
			}, ev.Delta)
		}
		if onStream == nil {
			return nil
		}
		return onStream(chat.StreamEvent{
			ReasoningDelta: &chat.ReasoningDelta{
				Index: index,
				Type:  chat.ReasoningDeltaSummary,
				Delta: ev.Delta,
			},
			Raw: ev.Raw,
		})
	case "response.reasoning_text.delta":
		if !reasoningDetails || ev.Delta == "" {
			return emitRaw()
		}
		index := 0
		if state != nil {
			index = state.thinking.append(responseReasoningKey{
				itemID:      ev.ItemID,
				outputIndex: ev.OutputIndex,
				partIndex:   ev.ContentIndex,
			}, ev.Delta)
		}
		if onStream == nil {
			return nil
		}
		return onStream(chat.StreamEvent{
			ReasoningDelta: &chat.ReasoningDelta{
				Index: index,
				Type:  chat.ReasoningDeltaThinking,
				Delta: ev.Delta,
			},
			Raw: ev.Raw,
		})
	case "response.function_call_arguments.delta":
		meta := state.toolCalls[int(ev.OutputIndex)]
		id := strings.TrimSpace(meta.CallID)
		if id == "" {
			id = strings.TrimSpace(meta.ItemID)
		}
		if id == "" {
			id = strings.TrimSpace(ev.ItemID)
		}
		meta.Arguments += ev.Delta
		state.toolCalls[int(ev.OutputIndex)] = meta
		if onStream == nil {
			return nil
		}
		return onStream(chat.StreamEvent{
			ToolCallDelta: &chat.ToolCallDelta{
				Index:     int(ev.OutputIndex),
				ID:        id,
				Name:      meta.Name,
				ArgsChunk: ev.Delta,
			},
			Raw: ev.Raw,
		})
	case "response.function_call_arguments.done":
		meta := state.toolCalls[int(ev.OutputIndex)]
		meta.Name = firstNonEmptyString(strings.TrimSpace(ev.Name), meta.Name)
		if meta.ItemID == "" {
			meta.ItemID = strings.TrimSpace(ev.ItemID)
		}
		if args := strings.TrimSpace(ev.Arguments); args != "" {
			meta.Arguments = args
		}
		state.toolCalls[int(ev.OutputIndex)] = meta
		id := strings.TrimSpace(meta.CallID)
		if id == "" {
			id = firstNonEmptyString(meta.ItemID, strings.TrimSpace(ev.ItemID))
		}
		if onStream == nil {
			return nil
		}
		return onStream(chat.StreamEvent{
			ToolCallDelta: &chat.ToolCallDelta{
				Index: int(ev.OutputIndex),
				ID:    id,
				Name:  meta.Name,
			},
			Raw: ev.Raw,
		})
	case "response.completed", "response.incomplete", "response.failed":
		state.completed = ev.Response
		state.completedRaw = ev.ResponseRaw
		return emitRaw()
	default:
		return emitRaw()
	}
}

func finalizeStreamResult(state *responseStreamState) (*chat.Result, error) {
	if state == nil || state.completed == nil {
		if state == nil {
			return nil, &missingCompletedStreamError{}
		}
		return nil, &missingCompletedStreamError{
			events:    state.events,
			textLen:   state.text.Len(),
			toolCalls: len(state.toolCalls),
		}
	}
	if err := responseStatusError(state.completed); err != nil {
		return nil, err
	}

	result := toResult(state.completed, state.completedRaw)
	if strings.TrimSpace(result.Text) == "" && state.text.Len() > 0 {
		result.Text = state.text.String()
		chat.EnsureResultParts(result)
	}
	applyStreamReasoningFallback(result, state)
	if fallback := accumulatedStreamToolCalls(state); len(fallback) > 0 {
		result.ToolCalls = mergeStreamToolCalls(result.ToolCalls, fallback)
		ensureResultToolCallMessage(result)
		if result.FinishReason == "stop" {
			result.FinishReason = "tool_calls"
		}
	}
	return result, nil
}

func applyStreamReasoningFallback(result *chat.Result, state *responseStreamState) {
	if result == nil || state == nil {
		return
	}

	reasoning := result.Reasoning
	if len(state.summaries.values) > 0 && (reasoning == nil || len(reasoning.Summary) == 0) {
		if reasoning == nil {
			reasoning = &chat.ReasoningResult{}
		}
		for _, summary := range state.summaries.values {
			if strings.TrimSpace(summary) != "" {
				reasoning.Summary = append(reasoning.Summary, summary)
			}
		}
	}

	hasThinking := false
	if reasoning != nil {
		for _, block := range reasoning.Blocks {
			if block.Type == "thinking" && strings.TrimSpace(block.Text) != "" {
				hasThinking = true
				break
			}
		}
	}
	if len(state.thinking.values) > 0 && !hasThinking {
		if reasoning == nil {
			reasoning = &chat.ReasoningResult{}
		}
		for _, thinking := range state.thinking.values {
			if strings.TrimSpace(thinking) != "" {
				reasoning.Blocks = append(reasoning.Blocks, chat.ReasoningBlock{
					Type: "thinking",
					Text: thinking,
				})
			}
		}
	}

	if reasoning != nil && (len(reasoning.Summary) > 0 || len(reasoning.Blocks) > 0) {
		result.Reasoning = reasoning
	}
}

func accumulatedStreamToolCalls(state *responseStreamState) []chat.ToolCall {
	if state == nil || len(state.toolCalls) == 0 {
		return nil
	}

	indexes := make([]int, 0, len(state.toolCalls))
	for index := range state.toolCalls {
		indexes = append(indexes, index)
	}
	sort.Ints(indexes)

	out := make([]chat.ToolCall, 0, len(indexes))
	for _, index := range indexes {
		meta := state.toolCalls[index]
		id := firstNonEmptyString(meta.CallID, meta.ItemID)
		if id == "" && meta.Name == "" && meta.Arguments == "" {
			continue
		}
		out = append(out, chat.ToolCall{
			ID:   id,
			Type: "function",
			Function: chat.ToolCallFunction{
				Name:      meta.Name,
				Arguments: meta.Arguments,
			},
		})
	}
	return out
}

func mergeStreamToolCalls(current, fallback []chat.ToolCall) []chat.ToolCall {
	if len(fallback) == 0 {
		return current
	}
	if len(current) == 0 {
		return append([]chat.ToolCall{}, fallback...)
	}

	out := append([]chat.ToolCall{}, current...)
	for i, tc := range fallback {
		if i >= len(out) {
			out = append(out, tc)
			continue
		}
		out[i].ID = firstNonEmptyString(out[i].ID, tc.ID)
		out[i].Type = firstNonEmptyString(out[i].Type, tc.Type)
		out[i].Function.Name = firstNonEmptyString(out[i].Function.Name, tc.Function.Name)
		out[i].Function.Arguments = firstNonEmptyString(out[i].Function.Arguments, tc.Function.Arguments)
	}
	return out
}

func ensureResultToolCallMessage(result *chat.Result) {
	if result == nil || len(result.ToolCalls) == 0 {
		return
	}
	for i := range result.Messages {
		if len(result.Messages[i].ToolCalls) == 0 {
			continue
		}
		result.Messages[i].ToolCalls = mergeStreamToolCalls(result.Messages[i].ToolCalls, result.ToolCalls)
		return
	}
	result.Messages = append(result.Messages, chat.Message{
		Role:      chat.RoleAssistant,
		ToolCalls: append([]chat.ToolCall{}, result.ToolCalls...),
	})
}

func registerStreamOutputItem(item wireOutputItem, outputIndex int, state *responseStreamState) {
	if state == nil || item.Type != "function_call" {
		return
	}
	meta := state.toolCalls[outputIndex]
	meta.CallID = firstNonEmptyString(strings.TrimSpace(item.CallID), meta.CallID)
	meta.ItemID = firstNonEmptyString(strings.TrimSpace(item.ID), meta.ItemID)
	meta.Name = firstNonEmptyString(strings.TrimSpace(item.Name), meta.Name)
	if args := strings.TrimSpace(item.Arguments); args != "" {
		meta.Arguments = args
	}
	state.toolCalls[outputIndex] = meta
}

func firstNonEmptyString(vals ...string) string {
	for _, val := range vals {
		if strings.TrimSpace(val) != "" {
			return val
		}
	}
	return ""
}

func decodeJSONValue[T any](value any) (T, error) {
	var out T
	data, err := json.Marshal(value)
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return out, err
	}
	return out, nil
}
