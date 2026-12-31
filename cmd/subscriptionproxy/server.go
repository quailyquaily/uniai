package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/quailyquaily/uniai/chat"
	"github.com/quailyquaily/uniai/jsonmap"
)

const (
	maxRequestBody      = 32 << 20
	defaultInstructions = "You are a helpful assistant."
)

type chatRunner interface {
	Chat(context.Context, ...chat.Option) (*chat.Result, error)
}

type chatCompletionParams struct {
	Model                string                             `json:"model"`
	Messages             []chatCompletionMessageParam       `json:"messages"`
	Temperature          *float64                           `json:"temperature"`
	TopP                 *float64                           `json:"top_p"`
	MaxCompletionTokens  *int64                             `json:"max_completion_tokens"`
	MaxTokens            *int64                             `json:"max_tokens"`
	Stop                 []string                           `json:"-"`
	PresencePenalty      *float64                           `json:"presence_penalty"`
	FrequencyPenalty     *float64                           `json:"frequency_penalty"`
	User                 *string                            `json:"user"`
	ReasoningEffort      string                             `json:"reasoning_effort"`
	Tools                []chatCompletionToolParam          `json:"tools"`
	ToolChoice           *chat.ToolChoice                   `json:"-"`
	N                    *int64                             `json:"n"`
	Seed                 *int64                             `json:"seed"`
	Logprobs             *bool                              `json:"logprobs"`
	TopLogprobs          *int64                             `json:"top_logprobs"`
	ParallelToolCalls    *bool                              `json:"parallel_tool_calls"`
	Store                *bool                              `json:"store"`
	PromptCacheKey       *string                            `json:"prompt_cache_key"`
	PromptCacheRetention string                             `json:"prompt_cache_retention"`
	PromptCacheOptions   *chatCompletionPromptCacheOptions  `json:"prompt_cache_options"`
	SafetyIdentifier     *string                            `json:"safety_identifier"`
	Verbosity            string                             `json:"verbosity"`
	ServiceTier          string                             `json:"service_tier"`
	Modalities           []string                           `json:"modalities"`
	LogitBias            map[string]int64                   `json:"logit_bias"`
	Metadata             map[string]string                  `json:"metadata"`
	ResponseFormat       *chatCompletionResponseFormatParam `json:"response_format"`
}

type chatCompletionPromptCacheOptions struct {
	Mode string `json:"mode"`
	TTL  string `json:"ttl"`
}

type chatCompletionResponseFormatParam struct {
	Type       string                              `json:"type"`
	JSONSchema *chatCompletionResponseFormatSchema `json:"json_schema"`
}

type chatCompletionResponseFormatSchema struct {
	Name        string          `json:"name"`
	Strict      *bool           `json:"strict"`
	Description *string         `json:"description"`
	Schema      json.RawMessage `json:"schema"`
}

type chatCompletionMessageParam struct {
	Role             string                        `json:"role"`
	Content          json.RawMessage               `json:"content"`
	Name             string                        `json:"name"`
	ToolCallID       string                        `json:"tool_call_id"`
	ToolCalls        []chatCompletionToolCallParam `json:"tool_calls"`
	ReasoningContent string                        `json:"reasoning_content"`
	EncryptedContent string                        `json:"encrypted_content"`
}

type chatCompletionToolCallParam struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function *struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
	ExtraContent *struct {
		Google *struct {
			ThoughtSignature      string `json:"thought_signature"`
			ThoughtSignatureCamel string `json:"thoughtSignature"`
		} `json:"google"`
	} `json:"extra_content"`
}

type chatCompletionToolParam struct {
	Type     string `json:"type"`
	Function *struct {
		Name        string          `json:"name"`
		Description *string         `json:"description"`
		Strict      *bool           `json:"strict"`
		Parameters  json.RawMessage `json:"parameters"`
	} `json:"function"`
}

type chatCompletionRequest struct {
	chatCompletionParams
	Stream        bool            `json:"stream"`
	StopRaw       json.RawMessage `json:"stop"`
	ToolChoiceRaw json.RawMessage `json:"tool_choice"`
}

type imageGenerationRequest struct {
	Model             string `json:"model"`
	Prompt            string `json:"prompt"`
	N                 *int   `json:"n"`
	Size              string `json:"size"`
	Quality           string `json:"quality"`
	Background        string `json:"background"`
	OutputFormat      string `json:"output_format"`
	OutputCompression *int   `json:"output_compression"`
	Moderation        string `json:"moderation"`
	ResponseFormat    string `json:"response_format"`
	Stream            bool   `json:"stream"`
	User              string `json:"user"`
}

type apiHandler struct {
	runners      map[string]chatRunner
	backend      string
	defaultModel string
}

func newAPIHandler(runner chatRunner, backend, defaultModel string) http.Handler {
	return &apiHandler{
		runners:      map[string]chatRunner{backend: runner},
		backend:      backend,
		defaultModel: strings.TrimSpace(defaultModel),
	}
}

func newRoutedAPIHandler(runners map[string]chatRunner, defaultModel string) http.Handler {
	return &apiHandler{
		runners:      runners,
		defaultModel: strings.TrimSpace(defaultModel),
	}
}

func (h *apiHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/healthz":
		if r.Method != http.MethodGet {
			writeOpenAIError(w, http.StatusMethodNotAllowed, "method not allowed", "invalid_request_error")
			return
		}
		backend := h.backend
		if backend == "" {
			var names []string
			for _, name := range []string{backendCodex, backendXAI, backendClaude} {
				if h.runners[name] != nil {
					names = append(names, displayBackend(name))
				}
			}
			backend = strings.Join(names, ",")
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "backend": backend})
	case "/v1/chat/completions":
		if r.Method != http.MethodPost {
			writeOpenAIError(w, http.StatusMethodNotAllowed, "method not allowed", "invalid_request_error")
			return
		}
		h.handleChatCompletions(w, r)
	case "/v1/responses":
		if r.Method != http.MethodPost {
			writeOpenAIError(w, http.StatusMethodNotAllowed, "method not allowed", "invalid_request_error")
			return
		}
		h.handleResponses(w, r)
	case "/v1/images/generations":
		if r.Method != http.MethodPost {
			writeOpenAIError(w, http.StatusMethodNotAllowed, "method not allowed", "invalid_request_error")
			return
		}
		h.handleImageGenerations(w, r)
	default:
		writeOpenAIError(w, http.StatusNotFound, "not found", "invalid_request_error")
	}
}

func (h *apiHandler) handleChatCompletions(w http.ResponseWriter, r *http.Request) {
	body, err := readRequestBody(w, r)
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, err.Error(), "invalid_request_error")
		return
	}
	params, stream, err := decodeChatCompletionRequest(body)
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid JSON request", "invalid_request_error")
		return
	}
	if err := validateSubscriptionChatParams(params); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, err.Error(), "invalid_request_error")
		return
	}
	model, backend, runner, err := h.resolveTarget(params.Model)
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, err.Error(), "invalid_request_error")
		return
	}
	if backend == backendClaude && params.ResponseFormat != nil &&
		(params.ResponseFormat.Type == "json_object" || params.ResponseFormat.Type == "json_schema") {
		writeOpenAIError(w, http.StatusBadRequest, "Claude subscriptions do not support response_format json_object or json_schema; omit response_format or use text", "invalid_request_error")
		return
	}
	options, err := chatParamsToOptions(params)
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, err.Error(), "invalid_request_error")
		return
	}
	options = append(options, chat.WithModel(model))
	if backend == backendClaude && params.ParallelToolCalls != nil {
		options = append(options, chat.WithAnthropicOptions(chat.JSONMap{"disable_parallel_tool_use": !*params.ParallelToolCalls}))
	}
	if backend == backendCodex && !chatParamsHaveInstructions(params) {
		options = append(options, chat.WithMessages(chat.System(defaultInstructions)))
	}
	if stream {
		h.streamChatCompletions(w, r, runner, model, options)
		return
	}
	result, err := runner.Chat(r.Context(), options...)
	if err != nil {
		writeOpenAIError(w, http.StatusBadGateway, err.Error(), "upstream_error")
		return
	}
	if result == nil {
		writeOpenAIError(w, http.StatusBadGateway, "upstream returned an empty response", "upstream_error")
		return
	}
	writeJSON(w, http.StatusOK, toChatCompletionResponse(result, model))
}

func (h *apiHandler) streamChatCompletions(w http.ResponseWriter, r *http.Request, runner chatRunner, model string, options []chat.Option) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeOpenAIError(w, http.StatusInternalServerError, "streaming is unavailable", "server_error")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	id := fmt.Sprintf("chatcmpl-%d", time.Now().UnixNano())
	created := time.Now().Unix()
	_ = writeSSE(w, map[string]any{
		"id": id, "object": "chat.completion.chunk", "created": created, "model": model,
		"choices": []any{map[string]any{
			"index": 0, "delta": map[string]any{"role": "assistant"}, "finish_reason": nil,
		}},
	})
	flusher.Flush()

	toolCallsSeen := false
	toolCallIndexes := map[int]int{}
	nextToolCallIndex := 0
	options = append(options, chat.WithOnStream(func(event chat.StreamEvent) error {
		if event.Done {
			finishReason := event.FinishReason
			if finishReason == "" {
				finishReason = "stop"
				if toolCallsSeen {
					finishReason = "tool_calls"
				}
			}
			chunk := map[string]any{
				"id": id, "object": "chat.completion.chunk", "created": created, "model": model,
				"choices": []any{map[string]any{
					"index": 0, "delta": map[string]any{}, "finish_reason": finishReason,
				}},
			}
			if event.Usage != nil {
				chunk["usage"] = chatCompletionUsage(*event.Usage)
			}
			if err := writeSSE(w, chunk); err != nil {
				return err
			}
			flusher.Flush()
			return nil
		}

		delta := map[string]any{}
		if event.Delta != "" {
			delta["content"] = event.Delta
		}
		if event.ReasoningDelta != nil && event.ReasoningDelta.Delta != "" {
			delta["reasoning_content"] = event.ReasoningDelta.Delta
		}
		if event.ToolCallDelta != nil {
			toolCallsSeen = true
			toolCallIndex, ok := toolCallIndexes[event.ToolCallDelta.Index]
			if !ok {
				toolCallIndex = nextToolCallIndex
				toolCallIndexes[event.ToolCallDelta.Index] = toolCallIndex
				nextToolCallIndex++
			}
			toolCall := map[string]any{"index": toolCallIndex, "type": "function"}
			if event.ToolCallDelta.ID != "" {
				toolCall["id"] = event.ToolCallDelta.ID
			}
			function := map[string]any{}
			if event.ToolCallDelta.Name != "" {
				function["name"] = event.ToolCallDelta.Name
			}
			if event.ToolCallDelta.ArgsChunk != "" {
				function["arguments"] = event.ToolCallDelta.ArgsChunk
			}
			toolCall["function"] = function
			delta["tool_calls"] = []any{toolCall}
		}
		if len(delta) == 0 {
			return nil
		}
		if err := writeSSE(w, map[string]any{
			"id": id, "object": "chat.completion.chunk", "created": created, "model": model,
			"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": nil}},
		}); err != nil {
			return err
		}
		flusher.Flush()
		return nil
	}))
	_, err := runner.Chat(r.Context(), options...)
	if err != nil {
		_ = writeSSE(w, map[string]any{"error": map[string]string{
			"message": err.Error(), "type": "upstream_error",
		}})
	}
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
	flusher.Flush()
}

func (h *apiHandler) handleResponses(w http.ResponseWriter, r *http.Request) {
	body, err := readRequestBody(w, r)
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, err.Error(), "invalid_request_error")
		return
	}
	payload, err := decodeResponsesRequest(body)
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid JSON request", "invalid_request_error")
		return
	}
	stream, _ := payload["stream"].(bool)
	requestedModel, _ := payload["model"].(string)
	model, backend, runner, err := h.resolveTarget(requestedModel)
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, err.Error(), "invalid_request_error")
		return
	}
	if backend == backendClaude {
		writeOpenAIError(w, http.StatusBadRequest, "Claude subscriptions support /v1/chat/completions, not /v1/responses", "invalid_request_error")
		return
	}
	delete(payload, "model")
	delete(payload, "stream")
	if backend == backendCodex {
		if instructions, _ := payload["instructions"].(string); strings.TrimSpace(instructions) == "" {
			payload["instructions"] = defaultInstructions
		}
	}
	options := []chat.Option{
		chat.WithModel(model),
		chat.WithOpenAIOptions(chat.JSONMap(payload)),
	}
	if stream {
		h.streamResponses(w, r, runner, options)
		return
	}
	result, err := runner.Chat(r.Context(), options...)
	if err != nil {
		writeOpenAIError(w, http.StatusBadGateway, err.Error(), "upstream_error")
		return
	}
	if result == nil || result.Raw == nil {
		writeOpenAIError(w, http.StatusBadGateway, "upstream returned an empty Responses payload", "upstream_error")
		return
	}
	responsePayload, err := responsesResultPayload(result)
	if err != nil {
		writeOpenAIError(w, http.StatusBadGateway, err.Error(), "upstream_error")
		return
	}
	writeJSON(w, http.StatusOK, responsePayload)
}

func (h *apiHandler) handleImageGenerations(w http.ResponseWriter, r *http.Request) {
	body, err := readRequestBody(w, r)
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, err.Error(), "invalid_request_error")
		return
	}
	var request imageGenerationRequest
	if err := json.Unmarshal(body, &request); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid JSON request", "invalid_request_error")
		return
	}
	runner := h.runners[backendCodex]
	if runner == nil {
		writeOpenAIError(w, http.StatusBadRequest, "Codex backend is not configured", "invalid_request_error")
		return
	}
	mainlineModel := strings.TrimSpace(h.defaultModel)
	if mainlineModel == "" {
		writeOpenAIError(w, http.StatusBadRequest, "server default model is required for image generation", "invalid_request_error")
		return
	}
	request.Model = strings.TrimSpace(request.Model)
	if request.Model == "" {
		writeOpenAIError(w, http.StatusBadRequest, "image model is required", "invalid_request_error")
		return
	}
	request.Prompt = strings.TrimSpace(request.Prompt)
	if request.Prompt == "" {
		writeOpenAIError(w, http.StatusBadRequest, "prompt is required", "invalid_request_error")
		return
	}
	if request.N != nil && *request.N != 1 {
		writeOpenAIError(w, http.StatusBadRequest, "subscription proxy supports only n=1 for image generation", "invalid_request_error")
		return
	}
	if format := strings.ToLower(strings.TrimSpace(request.ResponseFormat)); format != "" && format != "b64_json" {
		writeOpenAIError(w, http.StatusBadRequest, "subscription proxy supports only b64_json image responses", "invalid_request_error")
		return
	}
	if request.Stream {
		writeOpenAIError(w, http.StatusBadRequest, "subscription proxy does not support streaming image generation", "invalid_request_error")
		return
	}
	if strings.TrimSpace(request.User) != "" {
		writeOpenAIError(w, http.StatusBadRequest, "subscription proxy does not support user for image generation", "invalid_request_error")
		return
	}

	tool := map[string]any{
		"type":   "image_generation",
		"action": "generate",
		"model":  request.Model,
	}
	if value := strings.TrimSpace(request.Size); value != "" {
		tool["size"] = value
	}
	if value := strings.TrimSpace(request.Quality); value != "" {
		tool["quality"] = value
	}
	if value := strings.TrimSpace(request.Background); value != "" {
		tool["background"] = value
	}
	if value := strings.TrimSpace(request.OutputFormat); value != "" {
		tool["output_format"] = value
	}
	if request.OutputCompression != nil {
		tool["output_compression"] = *request.OutputCompression
	}
	if value := strings.TrimSpace(request.Moderation); value != "" {
		tool["moderation"] = value
	}

	result, err := runner.Chat(r.Context(),
		chat.WithModel(mainlineModel),
		chat.WithOpenAIOptions(chat.JSONMap{
			"instructions": defaultInstructions,
			"input":        request.Prompt,
			"tools":        []any{tool},
		}),
	)
	if err != nil {
		writeOpenAIError(w, http.StatusBadGateway, err.Error(), "upstream_error")
		return
	}
	payload, err := imageGenerationResultPayload(result)
	if err != nil {
		writeOpenAIError(w, http.StatusBadGateway, err.Error(), "upstream_error")
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

func imageGenerationResultPayload(result *chat.Result) (any, error) {
	if result == nil || result.Raw == nil {
		return nil, fmt.Errorf("upstream returned an empty image generation response")
	}
	data, err := json.Marshal(result.Raw)
	if err != nil {
		return nil, fmt.Errorf("encode upstream image generation response: %w", err)
	}
	var response struct {
		CreatedAt int64 `json:"created_at"`
		Output    []struct {
			Type          string `json:"type"`
			Result        string `json:"result"`
			RevisedPrompt string `json:"revised_prompt"`
		} `json:"output"`
		Usage json.RawMessage `json:"usage"`
	}
	if err := json.Unmarshal(data, &response); err != nil {
		return nil, fmt.Errorf("decode upstream image generation response: %w", err)
	}
	images := make([]map[string]string, 0, 1)
	for _, output := range response.Output {
		if output.Type != "image_generation_call" || strings.TrimSpace(output.Result) == "" {
			continue
		}
		image := map[string]string{"b64_json": output.Result}
		if output.RevisedPrompt != "" {
			image["revised_prompt"] = output.RevisedPrompt
		}
		images = append(images, image)
	}
	if len(images) == 0 {
		return nil, fmt.Errorf("upstream response did not include a generated image")
	}
	payload := map[string]any{
		"created": response.CreatedAt,
		"data":    images,
	}
	if len(response.Usage) > 0 && string(response.Usage) != "null" {
		payload["usage"] = response.Usage
	}
	return payload, nil
}

func responsesResultPayload(result *chat.Result) (any, error) {
	if result == nil {
		return nil, nil
	}
	if result.Text == "" && len(result.ToolCalls) == 0 {
		return result.Raw, nil
	}

	data, err := json.Marshal(result.Raw)
	if err != nil {
		return nil, fmt.Errorf("encode upstream Responses payload: %w", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	response := map[string]any{}
	if err := decoder.Decode(&response); err != nil {
		return nil, fmt.Errorf("decode upstream Responses payload: %w", err)
	}

	var output []any
	if rawOutput, exists := response["output"]; exists && rawOutput != nil {
		var ok bool
		output, ok = rawOutput.([]any)
		if !ok {
			return nil, fmt.Errorf("upstream Responses output is not an array")
		}
	}

	hasText := false
	functionCalls := make(map[string]map[string]any)
	for _, value := range output {
		item, ok := value.(map[string]any)
		if !ok {
			continue
		}
		switch item["type"] {
		case "message":
			content, _ := item["content"].([]any)
			for _, value := range content {
				part, ok := value.(map[string]any)
				if !ok || part["type"] != "output_text" {
					continue
				}
				if text, _ := part["text"].(string); text != "" {
					hasText = true
				}
			}
		case "function_call":
			if callID, _ := item["call_id"].(string); callID != "" {
				functionCalls[callID] = item
			}
		}
	}

	if result.Text != "" && !hasText {
		item := map[string]any{
			"type": "message", "role": "assistant", "status": "completed",
			"content": []any{map[string]any{
				"type": "output_text", "text": result.Text, "annotations": []any{},
			}},
		}
		if responseID, _ := response["id"].(string); responseID != "" {
			item["id"] = "msg_" + strings.TrimPrefix(responseID, "resp_")
		}
		output = append(output, item)
	}

	for _, call := range result.ToolCalls {
		if item := functionCalls[call.ID]; item != nil {
			if name, _ := item["name"].(string); name == "" {
				item["name"] = call.Function.Name
			}
			if arguments, _ := item["arguments"].(string); arguments == "" {
				item["arguments"] = call.Function.Arguments
			}
			continue
		}
		output = append(output, map[string]any{
			"type":      "function_call",
			"status":    "completed",
			"call_id":   call.ID,
			"name":      call.Function.Name,
			"arguments": call.Function.Arguments,
		})
	}
	response["output"] = output
	return response, nil
}

func (h *apiHandler) streamResponses(w http.ResponseWriter, r *http.Request, runner chatRunner, options []chat.Option) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeOpenAIError(w, http.StatusInternalServerError, "streaming is unavailable", "server_error")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	lastSequence := int64(0)
	terminal := false
	options = append(options, chat.WithOnStream(func(event chat.StreamEvent) error {
		if event.Done {
			if terminal {
				return nil
			}
			responseJSON, err := json.Marshal(event.Raw)
			if err != nil {
				return err
			}
			lastSequence++
			terminal = true
			if err := writeSSE(w, map[string]any{
				"type": "response.completed", "sequence_number": lastSequence, "response": json.RawMessage(responseJSON),
			}); err != nil {
				return err
			}
			flusher.Flush()
			return nil
		}
		if event.Raw == nil {
			return nil
		}
		eventType, sequence, hasSequence := responseStreamEventMetadata(event.Raw)
		if hasSequence && sequence > lastSequence {
			lastSequence = sequence
		}
		switch eventType {
		case "response.completed", "response.failed", "response.incomplete":
			terminal = true
		}
		if err := writeSSE(w, event.Raw); err != nil {
			return err
		}
		flusher.Flush()
		return nil
	}))
	result, err := runner.Chat(r.Context(), options...)
	if err != nil {
		if !terminal {
			_ = writeSSE(w, map[string]any{"error": map[string]string{
				"message": err.Error(), "type": "upstream_error",
			}})
		}
	} else if !terminal && result != nil && result.Raw != nil {
		responseJSON, rawErr := json.Marshal(result.Raw)
		if rawErr != nil {
			_ = writeSSE(w, map[string]any{"error": map[string]string{
				"message": "encode upstream response", "type": "server_error",
			}})
		} else {
			lastSequence++
			_ = writeSSE(w, map[string]any{
				"type": "response.completed", "sequence_number": lastSequence, "response": json.RawMessage(responseJSON),
			})
		}
	}
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
	flusher.Flush()
}

func decodeChatCompletionRequest(body []byte) (chatCompletionParams, bool, error) {
	var request chatCompletionRequest
	if err := json.Unmarshal(body, &request); err != nil {
		return chatCompletionParams{}, false, err
	}
	if stop, err := decodeChatStop(request.StopRaw); err != nil {
		return chatCompletionParams{}, false, err
	} else {
		request.chatCompletionParams.Stop = stop
	}
	if choice, err := decodeChatToolChoice(request.ToolChoiceRaw); err != nil {
		return chatCompletionParams{}, false, err
	} else {
		request.chatCompletionParams.ToolChoice = choice
	}
	return request.chatCompletionParams, request.Stream, nil
}

func decodeChatStop(raw json.RawMessage) ([]string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	if trimmed[0] == '"' {
		var single string
		if err := json.Unmarshal(trimmed, &single); err != nil {
			return nil, err
		}
		return []string{single}, nil
	}
	var list []string
	if err := json.Unmarshal(trimmed, &list); err != nil {
		return nil, err
	}
	return list, nil
}

func decodeChatToolChoice(raw json.RawMessage) (*chat.ToolChoice, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	if trimmed[0] == '"' {
		var mode string
		if err := json.Unmarshal(trimmed, &mode); err != nil {
			return nil, err
		}
		switch mode {
		case "auto":
			c := chat.ToolChoiceAuto()
			return &c, nil
		case "none":
			c := chat.ToolChoiceNone()
			return &c, nil
		case "required":
			c := chat.ToolChoiceRequired()
			return &c, nil
		default:
			return nil, fmt.Errorf("unsupported tool_choice %q", mode)
		}
	}
	if trimmed[0] != '{' {
		return nil, fmt.Errorf("invalid tool_choice")
	}
	var obj struct {
		Type     string `json:"type"`
		Function *struct {
			Name string `json:"name"`
		} `json:"function"`
	}
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return nil, err
	}
	if obj.Type == "function" {
		name := ""
		if obj.Function != nil {
			name = strings.TrimSpace(obj.Function.Name)
		}
		if name == "" {
			return nil, fmt.Errorf("tool_choice function name is required")
		}
		c := chat.ToolChoiceFunction(name)
		return &c, nil
	}
	return nil, nil
}

func chatParamsToOptions(req chatCompletionParams) ([]chat.Option, error) {
	opts := []chat.Option{}
	if req.Model != "" {
		opts = append(opts, chat.WithModel(req.Model))
	}
	if len(req.Messages) > 0 {
		msgs := make([]chat.Message, 0, len(req.Messages))
		for _, m := range req.Messages {
			msg, err := chatParamToMessage(m)
			if err != nil {
				return nil, err
			}
			msgs = append(msgs, msg)
		}
		opts = append(opts, chat.WithMessages(msgs...))
	}
	if req.Temperature != nil {
		opts = append(opts, chat.WithTemperature(*req.Temperature))
	}
	if req.TopP != nil {
		opts = append(opts, chat.WithTopP(*req.TopP))
	}
	if req.MaxCompletionTokens != nil {
		opts = append(opts, chat.WithMaxCompletionTokens(int(*req.MaxCompletionTokens)))
	} else if req.MaxTokens != nil {
		opts = append(opts, chat.WithMaxTokens(int(*req.MaxTokens)))
	}
	if len(req.Stop) > 0 {
		opts = append(opts, chat.WithStopWords(req.Stop...))
	}
	if req.PresencePenalty != nil {
		opts = append(opts, chat.WithPresencePenalty(*req.PresencePenalty))
	}
	if req.FrequencyPenalty != nil {
		opts = append(opts, chat.WithFrequencyPenalty(*req.FrequencyPenalty))
	}
	if req.User != nil {
		opts = append(opts, chat.WithUser(*req.User))
	}
	if req.ReasoningEffort != "" {
		opts = append(opts, chat.WithReasoningEffort(chat.ReasoningEffort(req.ReasoningEffort)))
	}
	if len(req.Tools) > 0 {
		tools := make([]chat.Tool, 0, len(req.Tools))
		for _, t := range req.Tools {
			if t.Type != "function" || t.Function == nil {
				continue
			}
			tool := chat.Tool{
				Type: "function",
				Function: chat.ToolFunction{
					Name: t.Function.Name,
				},
			}
			if t.Function.Description != nil {
				tool.Function.Description = *t.Function.Description
			}
			if t.Function.Strict != nil {
				v := *t.Function.Strict
				tool.Function.Strict = &v
			}
			if params := bytes.TrimSpace(t.Function.Parameters); len(params) > 0 && !bytes.Equal(params, []byte("null")) {
				var check map[string]any
				if err := json.Unmarshal(params, &check); err != nil {
					return nil, fmt.Errorf("invalid tool parameters")
				}
				tool.Function.ParametersJSONSchema = bytes.Clone(params)
			}
			tools = append(tools, tool)
		}
		if len(tools) > 0 {
			opts = append(opts, chat.WithTools(tools))
		}
	}
	if req.ToolChoice != nil {
		opts = append(opts, chat.WithToolChoice(*req.ToolChoice))
	}
	if extra, err := chatParamsToOpenAIOptions(req); err != nil {
		return nil, err
	} else if len(extra) > 0 {
		opts = append(opts, chat.WithOpenAIOptions(extra))
	}
	return opts, nil
}

func chatParamToMessage(m chatCompletionMessageParam) (chat.Message, error) {
	switch m.Role {
	case "developer":
		content, err := decodeTextContentUnion(m.Content, "developer", true)
		if err != nil {
			return chat.Message{}, err
		}
		return chat.Message{Role: chat.RoleSystem, Content: content, Name: m.Name}, nil
	case chat.RoleSystem:
		content, err := decodeTextContentUnion(m.Content, "system", true)
		if err != nil {
			return chat.Message{}, err
		}
		return chat.Message{Role: chat.RoleSystem, Content: content, Name: m.Name}, nil
	case chat.RoleUser:
		content, parts, err := decodeUserContentUnion(m.Content)
		if err != nil {
			return chat.Message{}, err
		}
		msg := chat.Message{Role: chat.RoleUser, Content: content, Name: m.Name}
		if len(parts) > 0 {
			msg.Parts = parts
		}
		return msg, nil
	case chat.RoleAssistant:
		content, err := decodeAssistantContentUnion(m.Content)
		if err != nil {
			return chat.Message{}, err
		}
		msg := chat.Message{
			Role:             chat.RoleAssistant,
			Content:          content,
			Name:             m.Name,
			ReasoningContent: m.ReasoningContent,
			EncryptedContent: m.EncryptedContent,
		}
		if len(m.ToolCalls) > 0 {
			calls := make([]chat.ToolCall, 0, len(m.ToolCalls))
			for _, tc := range m.ToolCalls {
				if (tc.Type != "" && tc.Type != "function") || tc.Function == nil {
					continue
				}
				sig := ""
				if tc.ExtraContent != nil && tc.ExtraContent.Google != nil {
					sig = strings.TrimSpace(tc.ExtraContent.Google.ThoughtSignature)
					if sig == "" {
						sig = strings.TrimSpace(tc.ExtraContent.Google.ThoughtSignatureCamel)
					}
				}
				calls = append(calls, chat.ToolCall{
					ID:   tc.ID,
					Type: "function",
					Function: chat.ToolCallFunction{
						Name:      tc.Function.Name,
						Arguments: tc.Function.Arguments,
					},
					ThoughtSignature: sig,
				})
			}
			msg.ToolCalls = calls
		}
		return msg, nil
	case chat.RoleTool:
		content, err := decodeTextContentUnion(m.Content, "tool", false)
		if err != nil {
			return chat.Message{}, err
		}
		return chat.Message{Role: chat.RoleTool, Content: content, ToolCallID: m.ToolCallID}, nil
	case "function":
		if m.Name == "" {
			return chat.Message{}, fmt.Errorf("function message name is required")
		}
		content, err := decodeTextContentUnion(m.Content, "function", false)
		if err != nil {
			return chat.Message{}, err
		}
		return chat.Message{Role: chat.RoleAssistant, Content: content, Name: m.Name}, nil
	default:
		return chat.Message{}, fmt.Errorf("unsupported message type")
	}
}

func decodeTextContentUnion(raw json.RawMessage, role string, requireNonEmptyParts bool) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return "", err
		}
		return s, nil
	}
	if trimmed[0] != '[' {
		return "", fmt.Errorf("unsupported %s content", role)
	}
	var rawParts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(trimmed, &rawParts); err != nil {
		return "", err
	}
	if len(rawParts) == 0 {
		return "", nil
	}
	parts := make([]string, 0, len(rawParts))
	for _, p := range rawParts {
		if p.Type != "" && p.Type != "text" {
			continue
		}
		if text := strings.TrimSpace(p.Text); text != "" {
			parts = append(parts, text)
		}
	}
	if requireNonEmptyParts && len(parts) == 0 {
		return "", fmt.Errorf("unsupported %s content parts", role)
	}
	return strings.Join(parts, "\n"), nil
}

func decodeUserContentUnion(raw json.RawMessage) (string, []chat.Part, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", nil, nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return "", nil, err
		}
		return s, nil, nil
	}
	if trimmed[0] != '[' {
		return "", nil, fmt.Errorf("unsupported user content")
	}
	var rawParts []struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		ImageURL *struct {
			URL string `json:"url"`
		} `json:"image_url"`
	}
	if err := json.Unmarshal(trimmed, &rawParts); err != nil {
		return "", nil, err
	}
	if len(rawParts) == 0 {
		return "", nil, nil
	}
	outParts := make([]chat.Part, 0, len(rawParts))
	texts := make([]string, 0, len(rawParts))
	for _, p := range rawParts {
		switch p.Type {
		case "text":
			if text := strings.TrimSpace(p.Text); text != "" {
				texts = append(texts, text)
				outParts = append(outParts, chat.TextPart(text))
			}
		case "image_url":
			if p.ImageURL != nil {
				if u := strings.TrimSpace(p.ImageURL.URL); u != "" {
					outParts = append(outParts, chat.ImageURLPart(u))
				}
			}
		}
	}
	if len(outParts) == 0 {
		return "", nil, fmt.Errorf("unsupported user content parts")
	}
	return strings.Join(texts, "\n"), outParts, nil
}

func decodeAssistantContentUnion(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return "", err
		}
		return s, nil
	}
	if trimmed[0] != '[' {
		return "", fmt.Errorf("unsupported assistant content")
	}
	var rawParts []struct {
		Type    string `json:"type"`
		Text    string `json:"text"`
		Refusal string `json:"refusal"`
	}
	if err := json.Unmarshal(trimmed, &rawParts); err != nil {
		return "", err
	}
	if len(rawParts) == 0 {
		return "", nil
	}
	parts := make([]string, 0, len(rawParts))
	for _, p := range rawParts {
		switch p.Type {
		case "text":
			if text := strings.TrimSpace(p.Text); text != "" {
				parts = append(parts, text)
			}
		case "refusal":
			if text := strings.TrimSpace(p.Refusal); text != "" {
				parts = append(parts, text)
			}
		}
	}
	if len(parts) == 0 {
		return "", fmt.Errorf("unsupported assistant content parts")
	}
	return strings.Join(parts, "\n"), nil
}

func chatParamsToOpenAIOptions(req chatCompletionParams) (jsonmap.JSONMap, error) {
	opts := jsonmap.NewJSONMap()
	if req.N != nil && *req.N > 1 {
		opts["n"] = *req.N
	}
	if req.Seed != nil {
		opts["seed"] = *req.Seed
	}
	if req.Logprobs != nil && *req.Logprobs {
		opts["logprobs"] = *req.Logprobs
	}
	if req.TopLogprobs != nil {
		opts["top_logprobs"] = *req.TopLogprobs
	}
	if req.ParallelToolCalls != nil {
		opts["parallel_tool_calls"] = *req.ParallelToolCalls
	}
	if req.Store != nil {
		opts["store"] = *req.Store
	}
	if req.PromptCacheKey != nil {
		opts["prompt_cache_key"] = *req.PromptCacheKey
	}
	if req.PromptCacheRetention != "" {
		opts["prompt_cache_retention"] = req.PromptCacheRetention
	}
	if req.PromptCacheOptions != nil && (req.PromptCacheOptions.Mode != "" || req.PromptCacheOptions.TTL != "") {
		cacheOptions := map[string]any{}
		if req.PromptCacheOptions.Mode != "" {
			cacheOptions["mode"] = req.PromptCacheOptions.Mode
		}
		if req.PromptCacheOptions.TTL != "" {
			cacheOptions["ttl"] = req.PromptCacheOptions.TTL
		}
		opts["prompt_cache_options"] = cacheOptions
	}
	if req.SafetyIdentifier != nil {
		opts["safety_identifier"] = *req.SafetyIdentifier
	}
	if req.Verbosity != "" {
		opts["verbosity"] = req.Verbosity
	}
	if req.ServiceTier != "" {
		opts["service_tier"] = req.ServiceTier
	}
	if len(req.Modalities) > 0 && !(len(req.Modalities) == 1 && req.Modalities[0] == "text") {
		opts["modalities"] = append([]string{}, req.Modalities...)
	}
	if len(req.LogitBias) > 0 {
		bias := make(map[string]any, len(req.LogitBias))
		for k, v := range req.LogitBias {
			bias[k] = v
		}
		opts["logit_bias"] = bias
	}
	if len(req.Metadata) > 0 {
		meta := make(map[string]any, len(req.Metadata))
		for k, v := range req.Metadata {
			meta[k] = v
		}
		opts["metadata"] = meta
	}
	if rf, err := responseFormatToOption(req.ResponseFormat); err != nil {
		return nil, err
	} else if rf != nil {
		opts["response_format"] = rf
	}
	if len(opts) == 0 {
		return nil, nil
	}
	return opts, nil
}

func responseFormatToOption(format *chatCompletionResponseFormatParam) (any, error) {
	if format == nil || format.Type == "" {
		return nil, nil
	}
	switch format.Type {
	case "text":
		return "text", nil
	case "json_object":
		return "json_object", nil
	case "json_schema":
		if format.JSONSchema == nil || format.JSONSchema.Name == "" {
			return nil, nil
		}
		jsonSchema := map[string]any{
			"name": format.JSONSchema.Name,
		}
		if format.JSONSchema.Strict != nil {
			jsonSchema["strict"] = *format.JSONSchema.Strict
		}
		if format.JSONSchema.Description != nil {
			jsonSchema["description"] = *format.JSONSchema.Description
		}
		if rawSchema := bytes.TrimSpace(format.JSONSchema.Schema); len(rawSchema) > 0 && !bytes.Equal(rawSchema, []byte("null")) {
			var decoded any
			dec := json.NewDecoder(bytes.NewReader(rawSchema))
			dec.UseNumber()
			if err := dec.Decode(&decoded); err != nil {
				return nil, fmt.Errorf("invalid response_format json_schema")
			}
			jsonSchema["schema"] = decoded
		}
		return map[string]any{
			"type":        "json_schema",
			"json_schema": jsonSchema,
		}, nil
	default:
		return nil, fmt.Errorf("unsupported response_format type %q", format.Type)
	}
}

func toChatCompletionResponse(result *chat.Result, model string) map[string]any {
	if result == nil {
		result = &chat.Result{}
	}
	var choices []map[string]any
	if len(result.Choices) > 1 {
		choices = make([]map[string]any, 0, len(result.Choices))
		for _, choice := range result.Choices {
			text := choice.Message.Content
			if joined, err := chat.MessageText(choice.Message); err == nil && joined != "" {
				text = joined
			}
			choices = append(choices, map[string]any{
				"index":         choice.Index,
				"message":       toChatCompletionAssistantMessage(text, choice.Message.ToolCalls, &choice.Message),
				"finish_reason": chatFinishReasonOr(choice.FinishReason, choice.Message.ToolCalls),
			})
		}
	} else {
		choices = []map[string]any{{
			"index":         0,
			"message":       toChatCompletionAssistantMessage(result.Text, result.ToolCalls, chatReplayMessage(result)),
			"finish_reason": chatFinishReasonOr(result.FinishReason, result.ToolCalls),
		}}
	}

	servedModel := model
	if result.Model != "" {
		servedModel = result.Model
	}
	return map[string]any{
		"id":      result.ID,
		"object":  "chat.completion",
		"created": time.Now().Unix(),
		"model":   servedModel,
		"choices": choices,
		"usage":   chatCompletionUsage(result.Usage),
	}
}

func toChatCompletionAssistantMessage(text string, calls []chat.ToolCall, replay *chat.Message) map[string]any {
	msg := map[string]any{
		"role":    "assistant",
		"content": text,
	}
	if len(calls) > 0 {
		toolCalls := make([]map[string]any, 0, len(calls))
		for _, tc := range calls {
			toolCalls = append(toolCalls, map[string]any{
				"id":   tc.ID,
				"type": "function",
				"function": map[string]any{
					"name":      tc.Function.Name,
					"arguments": tc.Function.Arguments,
				},
			})
		}
		msg["tool_calls"] = toolCalls
	}
	if replay != nil {
		if replay.ReasoningContent != "" {
			msg["reasoning_content"] = replay.ReasoningContent
		}
		if replay.EncryptedContent != "" {
			msg["encrypted_content"] = replay.EncryptedContent
		}
	}
	return msg
}

func chatReplayMessage(result *chat.Result) *chat.Message {
	var first, withReplay *chat.Message
	for i := range result.Messages {
		msg := &result.Messages[i]
		if msg.Role != chat.RoleAssistant {
			continue
		}
		if len(result.ToolCalls) > 0 && len(msg.ToolCalls) > 0 && msg.ToolCalls[0].ID == result.ToolCalls[0].ID {
			return msg
		}
		if first == nil {
			first = msg
		}
		if withReplay == nil && (msg.ReasoningContent != "" || msg.EncryptedContent != "") {
			withReplay = msg
		}
	}
	if withReplay != nil {
		return withReplay
	}
	return first
}

func chatFinishReasonOr(reason string, calls []chat.ToolCall) string {
	if reason != "" {
		return reason
	}
	if len(calls) > 0 {
		return "tool_calls"
	}
	return "stop"
}

func decodeResponsesRequest(body []byte) (map[string]any, error) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	payload := map[string]any{}
	if err := decoder.Decode(&payload); err != nil {
		return nil, err
	}
	return payload, nil
}

func (h *apiHandler) resolveTarget(requestedModel string) (string, string, chatRunner, error) {
	model := strings.TrimSpace(requestedModel)
	if model == "" {
		model = h.defaultModel
	}
	if model == "" {
		return "", "", nil, fmt.Errorf("model is required")
	}
	backend := h.backend
	if backend == "" {
		backend = backendCodex
		if strings.HasPrefix(strings.ToLower(model), "grok-") {
			backend = backendXAI
		} else if strings.HasPrefix(strings.ToLower(model), "claude-") {
			backend = backendClaude
		}
	}
	runner := h.runners[backend]
	if runner == nil {
		return "", "", nil, fmt.Errorf("backend %s is not configured", displayBackend(backend))
	}
	return model, backend, runner, nil
}

func validateSubscriptionChatParams(params chatCompletionParams) error {
	if params.N != nil && *params.N != 1 {
		return fmt.Errorf("subscription proxy supports only n=1")
	}
	if params.Seed != nil {
		return fmt.Errorf("subscription proxy does not support seed")
	}
	if params.Logprobs != nil && *params.Logprobs {
		return fmt.Errorf("subscription proxy does not support logprobs")
	}
	if len(params.Modalities) > 0 && !(len(params.Modalities) == 1 && params.Modalities[0] == "text") {
		return fmt.Errorf("subscription proxy supports only the text modality")
	}
	if len(params.LogitBias) > 0 {
		return fmt.Errorf("subscription proxy does not support logit_bias")
	}
	return nil
}

func responseStreamEventMetadata(raw any) (string, int64, bool) {
	data, err := json.Marshal(raw)
	if err != nil {
		return "", 0, false
	}
	var envelope struct {
		Type           string `json:"type"`
		SequenceNumber *int64 `json:"sequence_number"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return "", 0, false
	}
	if envelope.SequenceNumber == nil {
		return envelope.Type, 0, false
	}
	return envelope.Type, *envelope.SequenceNumber, true
}

func chatParamsHaveInstructions(params chatCompletionParams) bool {
	for _, message := range params.Messages {
		if message.Role == chat.RoleSystem || message.Role == "developer" {
			return true
		}
	}
	return false
}

func chatCompletionUsage(usage chat.Usage) map[string]any {
	return map[string]any{
		"prompt_tokens": usage.InputTokens, "completion_tokens": usage.OutputTokens, "total_tokens": usage.TotalTokens,
		"prompt_tokens_details": map[string]any{"cached_tokens": usage.Cache.CachedInputTokens},
	}
}

func readRequestBody(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBody)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, fmt.Errorf("read request body: %w", err)
	}
	return body, nil
}

func writeSSE(w io.Writer, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "data: %s\n\n", data)
	return err
}

func writeOpenAIError(w http.ResponseWriter, status int, message, errorType string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{
		"message": message, "type": errorType,
	}})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	data, err := json.Marshal(value)
	if err != nil {
		status = http.StatusInternalServerError
		data = []byte(`{"error":{"message":"encode JSON response","type":"server_error"}}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}
