package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/quailyquaily/uniai"
	"github.com/quailyquaily/uniai/chat"
	"github.com/quailyquaily/uniai/subscription"
)

func TestChatCompletionsEndpoint(t *testing.T) {
	runner := &fakeChatRunner{run: func(_ context.Context, opts ...chat.Option) (*chat.Result, error) {
		req, err := chat.BuildRequest(opts...)
		if err != nil {
			return nil, err
		}
		if req.Model != "requested-model" {
			t.Fatalf("model = %q", req.Model)
		}
		if len(req.Messages) != 2 || req.Messages[0].Role != chat.RoleUser || req.Messages[1].Role != chat.RoleSystem {
			t.Fatalf("messages = %+v", req.Messages)
		}
		return &chat.Result{
			ID: "resp_123", Text: "hello", Model: "served-model",
			Usage: chat.Usage{InputTokens: 4, OutputTokens: 2, TotalTokens: 6},
		}, nil
	}}
	handler := newAPIHandler(runner, backendCodex, "default-model")
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{
		"model":"requested-model",
		"messages":[{"role":"user","content":"hi"}]
	}`))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
	}
	var response map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response["id"] != "resp_123" || response["object"] != "chat.completion" || response["model"] != "served-model" {
		t.Fatalf("response = %#v", response)
	}
}

func TestDecodeChatCompletionRequest(t *testing.T) {
	params, stream, err := decodeChatCompletionRequest([]byte(`{
		"model":"gpt-5.4",
		"stream":true,
		"messages":[{"role":"user","content":"hi"}],
		"reasoning_effort":"high"
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if !stream || params.Model != "gpt-5.4" || len(params.Messages) != 1 || params.ReasoningEffort != "high" {
		t.Fatalf("stream=%t params=%+v", stream, params)
	}
}

func TestDecodeChatCompletionFunctionToolChoice(t *testing.T) {
	params, _, err := decodeChatCompletionRequest([]byte(`{"model":"claude-sonnet-4-6","tool_choice":{"type":"function","function":{"name":"lookup"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if params.ToolChoice == nil || params.ToolChoice.Mode != "function" || params.ToolChoice.FunctionName != "lookup" {
		t.Fatalf("tool choice=%+v", params.ToolChoice)
	}
}

func TestDecodeResponsesRequestPreservesJSONNumbers(t *testing.T) {
	payload, err := decodeResponsesRequest([]byte(`{"model":"gpt-5.4","max_output_tokens":9007199254740993}`))
	if err != nil {
		t.Fatal(err)
	}
	value, ok := payload["max_output_tokens"].(json.Number)
	if !ok || value.String() != "9007199254740993" {
		t.Fatalf("max_output_tokens = %#v", payload["max_output_tokens"])
	}
}

func TestChatCompletionsAcceptsSingleTextChoiceAndReasoningEffort(t *testing.T) {
	runner := &fakeChatRunner{run: func(_ context.Context, opts ...chat.Option) (*chat.Result, error) {
		req, err := chat.BuildRequest(opts...)
		if err != nil {
			return nil, err
		}
		if req.Options.ReasoningEffort == nil || *req.Options.ReasoningEffort != chat.ReasoningEffortHigh {
			return nil, fmt.Errorf("reasoning effort = %#v", req.Options.ReasoningEffort)
		}
		if req.Options.OpenAI.HasKey("n") || req.Options.OpenAI.HasKey("modalities") || req.Options.OpenAI.HasKey("reasoning_effort") {
			return nil, fmt.Errorf("unexpected raw options: %#v", req.Options.OpenAI)
		}
		return &chat.Result{ID: "resp_123", Text: "hello", Model: "gpt-5.4"}, nil
	}}
	handler := newAPIHandler(runner, backendXAI, "gpt-5.4")
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{
		"model":"gpt-5.4",
		"messages":[{"role":"user","content":"hi"}],
		"n":1,
		"modalities":["text"],
		"reasoning_effort":"high"
	}`))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
	}
}

func TestChatCompletionsRejectsUnsupportedParametersBeforeCallingBackend(t *testing.T) {
	tests := []struct {
		name  string
		field string
	}{
		{name: "multiple choices", field: `"n":2`},
		{name: "seed", field: `"seed":42`},
		{name: "log probabilities", field: `"logprobs":true`},
		{name: "audio modality", field: `"modalities":["audio"]`},
		{name: "logit bias", field: `"logit_bias":{"123":1}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			called := false
			runner := &fakeChatRunner{run: func(_ context.Context, _ ...chat.Option) (*chat.Result, error) {
				called = true
				return &chat.Result{Text: "unexpected"}, nil
			}}
			handler := newAPIHandler(runner, backendXAI, "gpt-5.4")
			body := fmt.Sprintf(`{"messages":[{"role":"user","content":"hi"}],%s}`, tt.field)
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body)))
			if recorder.Code != http.StatusBadRequest {
				t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
			}
			if called {
				t.Fatal("backend was called")
			}
		})
	}
}

func TestClaudeChatResponseFormatValidation(t *testing.T) {
	formats := []struct {
		name    string
		field   string
		allowed bool
	}{
		{name: "omitted", allowed: true},
		{name: "text", field: `,"response_format":{"type":"text"}`, allowed: true},
		{name: "json object", field: `,"response_format":{"type":"json_object"}`},
		{name: "json schema", field: `,"response_format":{"type":"json_schema","json_schema":{"name":"answer","strict":true,"schema":{"type":"object","properties":{"ok":{"type":"boolean"}},"required":["ok"],"additionalProperties":false}}}`},
		{name: "schema without name", field: `,"response_format":{"type":"json_schema","json_schema":{"schema":{"type":"object"}}}`},
	}
	for _, routed := range []bool{false, true} {
		for _, stream := range []bool{false, true} {
			for _, tt := range formats {
				t.Run(fmt.Sprintf("routed=%t/stream=%t/%s", routed, stream, tt.name), func(t *testing.T) {
					called := false
					runner := &fakeChatRunner{run: func(_ context.Context, opts ...chat.Option) (*chat.Result, error) {
						called = true
						req, err := chat.BuildRequest(opts...)
						if err != nil {
							return nil, err
						}
						if req.Options.OnStream != nil {
							if err := req.Options.OnStream(chat.StreamEvent{Done: true}); err != nil {
								return nil, err
							}
						}
						return &chat.Result{Text: "ok"}, nil
					}}
					handler := newAPIHandler(runner, backendClaude, "claude-sonnet-4-6")
					model := ""
					if routed {
						handler = newRoutedAPIHandler(map[string]chatRunner{backendClaude: runner}, "")
						model = `,"model":"claude-sonnet-4-6"`
					}
					body := fmt.Sprintf(`{"messages":[{"role":"user","content":"hi"}],"stream":%t%s%s}`, stream, model, tt.field)
					recorder := httptest.NewRecorder()
					handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body)))
					if tt.allowed {
						if recorder.Code != http.StatusOK || !called {
							t.Fatalf("status=%d called=%t body=%s", recorder.Code, called, recorder.Body.String())
						}
						return
					}
					if recorder.Code != http.StatusBadRequest || called || recorder.Header().Get("Content-Type") != "application/json" {
						t.Fatalf("status=%d called=%t headers=%v body=%s", recorder.Code, called, recorder.Header(), recorder.Body.String())
					}
					if !strings.Contains(recorder.Body.String(), "response_format") || strings.Contains(recorder.Body.String(), "data:") {
						t.Fatalf("expected parameter error before SSE starts: %s", recorder.Body.String())
					}
				})
			}
		}
	}
}

func TestOtherSubscriptionBackendsPreserveResponseFormat(t *testing.T) {
	for _, backend := range []string{backendCodex, backendXAI} {
		for _, format := range []string{`{"type":"json_object"}`, `{"type":"json_schema","json_schema":{"name":"answer","strict":true,"schema":{"type":"object","properties":{},"additionalProperties":false}}}`} {
			t.Run(backend+"/"+format, func(t *testing.T) {
				runner := &fakeChatRunner{run: func(_ context.Context, opts ...chat.Option) (*chat.Result, error) {
					req, err := chat.BuildRequest(opts...)
					if err != nil {
						return nil, err
					}
					if !req.Options.OpenAI.HasKey("response_format") {
						t.Fatal("response_format was lost")
					}
					return &chat.Result{Text: "{}"}, nil
				}}
				recorder := httptest.NewRecorder()
				body := `{"messages":[{"role":"user","content":"hi"}],"response_format":` + format + `}`
				newAPIHandler(runner, backend, "model").ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body)))
				if recorder.Code != http.StatusOK {
					t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
				}
			})
		}
	}
}

func TestResponsesEndpointReturnsRawUpstreamResponse(t *testing.T) {
	raw := map[string]any{"id": "resp_raw", "object": "response", "status": "completed", "output": []any{}}
	runner := &fakeChatRunner{run: func(_ context.Context, opts ...chat.Option) (*chat.Result, error) {
		req, err := chat.BuildRequest(opts...)
		if err != nil {
			return nil, err
		}
		if req.Model != "requested-model" || req.Options.OpenAI.GetString("instructions") != "be concise" {
			t.Fatalf("request = %+v", req)
		}
		if !req.Options.OpenAI.HasKey("input") || req.Options.OpenAI.HasKey("model") || req.Options.OpenAI.HasKey("stream") {
			t.Fatalf("openai options = %#v", req.Options.OpenAI)
		}
		return &chat.Result{Raw: raw}, nil
	}}
	handler := newAPIHandler(runner, backendXAI, "default-model")
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{
		"model":"requested-model",
		"instructions":"be concise",
		"input":"hello"
	}`))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
	}
	var response map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response["id"] != "resp_raw" || response["object"] != "response" {
		t.Fatalf("response = %#v", response)
	}
}

func TestResponsesEndpointMergesNormalizedOutputIntoIncompleteRawResponse(t *testing.T) {
	const arguments = `{"from":"新宿","to":"神田站"}`
	response := json.RawMessage(`{
		"id":"resp_1",
		"object":"response",
		"model":"gpt-5.6-luna",
		"status":"completed",
		"output":[]
	}`)
	runner := &fakeChatRunner{run: func(context.Context, ...chat.Option) (*chat.Result, error) {
		return &chat.Result{
			Text: "正在查询路线。",
			ToolCalls: []chat.ToolCall{{
				ID:   "call_1",
				Type: "function",
				Function: chat.ToolCallFunction{
					Name:      "get_direction",
					Arguments: arguments,
				},
			}},
			Raw: response,
		}, nil
	}}
	handler := newAPIHandler(runner, backendCodex, "gpt-5.6-luna")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"input":"查询新宿到神田站的路线"}`)))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}

	var roundTrip decodedProxyResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &roundTrip); err != nil {
		t.Fatal(err)
	}
	if roundTrip.outputText() != "正在查询路线。" {
		t.Fatalf("output text = %q", roundTrip.outputText())
	}
	if len(roundTrip.Output) != 2 {
		t.Fatalf("output = %#v", roundTrip.Output)
	}
	call := roundTrip.Output[1]
	if call.Type != "function_call" || call.CallID != "call_1" || call.Name != "get_direction" || call.Arguments != arguments {
		t.Fatalf("function call = %+v", call)
	}
}

func TestResponsesEndpointPreservesSDKFunctionCallArguments(t *testing.T) {
	const arguments = `{"cmd":"uname -a"}`
	response := json.RawMessage(`{
		"id":"resp_1",
		"object":"response",
		"model":"gpt-5.4",
		"status":"completed",
		"output":[{
			"id":"fc_1",
			"type":"function_call",
			"status":"completed",
			"call_id":"call_1",
			"name":"bash",
			"arguments":"{\"cmd\":\"uname -a\"}"
		}]
	}`)
	runner := &fakeChatRunner{run: func(context.Context, ...chat.Option) (*chat.Result, error) {
		return &chat.Result{
			ToolCalls: []chat.ToolCall{{
				ID:   "call_1",
				Type: "function",
				Function: chat.ToolCallFunction{
					Name:      "bash",
					Arguments: arguments,
				},
			}},
			Raw: response,
		}, nil
	}}
	handler := newAPIHandler(runner, backendXAI, "gpt-5.4")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"input":"run uname"}`)))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	if strings.Contains(recorder.Body.String(), "OfString") || strings.Contains(recorder.Body.String(), "OfResponseToolSearchCallArguments") {
		t.Fatalf("SDK union fields leaked into response: %s", recorder.Body.String())
	}
	var roundTrip decodedProxyResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &roundTrip); err != nil {
		t.Fatal(err)
	}
	if len(roundTrip.Output) != 1 {
		t.Fatalf("output = %#v", roundTrip.Output)
	}
	if roundTrip.Output[0].Type != "function_call" || roundTrip.Output[0].Arguments != arguments {
		t.Fatalf("function call = %+v", roundTrip.Output[0])
	}
}

func TestImageGenerationsEndpointUsesCodexResponsesTool(t *testing.T) {
	runner := &fakeChatRunner{run: func(_ context.Context, opts ...chat.Option) (*chat.Result, error) {
		req, err := chat.BuildRequest(opts...)
		if err != nil {
			return nil, err
		}
		if req.Model != "gpt-5.6-sol" {
			return nil, fmt.Errorf("mainline model = %q", req.Model)
		}
		if req.Options.OpenAI.GetString("input") != "Draw a small lighthouse." {
			return nil, fmt.Errorf("input = %#v", req.Options.OpenAI["input"])
		}
		if req.Options.OpenAI.GetString("instructions") != defaultInstructions {
			return nil, fmt.Errorf("instructions = %#v", req.Options.OpenAI["instructions"])
		}
		toolData, err := json.Marshal(req.Options.OpenAI["tools"])
		if err != nil {
			return nil, err
		}
		var tools []map[string]any
		if err := json.Unmarshal(toolData, &tools); err != nil {
			return nil, err
		}
		if len(tools) != 1 {
			return nil, fmt.Errorf("tools = %#v", tools)
		}
		tool := tools[0]
		if tool["type"] != "image_generation" || tool["action"] != "generate" || tool["model"] != "gpt-image-2" ||
			tool["size"] != "1536x1024" || tool["quality"] != "high" || tool["background"] != "opaque" ||
			tool["output_format"] != "webp" || tool["output_compression"] != float64(80) || tool["moderation"] != "low" {
			return nil, fmt.Errorf("image tool = %#v", tool)
		}
		return &chat.Result{Raw: map[string]any{
			"id": "resp_image", "object": "response", "created_at": int64(1234), "status": "completed",
			"output": []any{map[string]any{
				"id": "ig_1", "type": "image_generation_call", "status": "completed",
				"result": "QUJD", "revised_prompt": "A precise lighthouse.",
			}},
			"usage": map[string]any{"input_tokens": 7, "output_tokens": 11, "total_tokens": 18},
		}}, nil
	}}
	handler := newAPIHandler(runner, backendCodex, "gpt-5.6-sol")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{
		"model":"gpt-image-2",
		"prompt":"Draw a small lighthouse.",
		"n":1,
		"size":"1536x1024",
		"quality":"high",
		"background":"opaque",
		"output_format":"webp",
		"output_compression":80,
		"moderation":"low"
	}`)))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	var response struct {
		Created int64 `json:"created"`
		Data    []struct {
			B64JSON       string `json:"b64_json"`
			RevisedPrompt string `json:"revised_prompt"`
		} `json:"data"`
		Usage struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
			TotalTokens  int `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Created != 1234 || len(response.Data) != 1 || response.Data[0].B64JSON != "QUJD" ||
		response.Data[0].RevisedPrompt != "A precise lighthouse." {
		t.Fatalf("response = %#v", response)
	}
	if response.Usage.InputTokens != 7 || response.Usage.OutputTokens != 11 || response.Usage.TotalTokens != 18 {
		t.Fatalf("usage = %#v", response.Usage)
	}
}

func TestImageGenerationsEndpointRejectsUnsupportedRequests(t *testing.T) {
	tests := []struct {
		name         string
		backend      string
		defaultModel string
		body         string
		want         string
	}{
		{name: "codex backend required", backend: backendXAI, defaultModel: "grok-4.5", body: `{"model":"gpt-image-2","prompt":"draw"}`, want: "Codex backend is not configured"},
		{name: "mainline model required", backend: backendCodex, body: `{"model":"gpt-image-2","prompt":"draw"}`, want: "server default model is required"},
		{name: "image model required", backend: backendCodex, defaultModel: "gpt-5.6-sol", body: `{"prompt":"draw"}`, want: "image model is required"},
		{name: "prompt required", backend: backendCodex, defaultModel: "gpt-5.6-sol", body: `{"model":"gpt-image-2"}`, want: "prompt is required"},
		{name: "one image only", backend: backendCodex, defaultModel: "gpt-5.6-sol", body: `{"model":"gpt-image-2","prompt":"draw","n":2}`, want: "supports only n=1"},
		{name: "base64 only", backend: backendCodex, defaultModel: "gpt-5.6-sol", body: `{"model":"gpt-image-2","prompt":"draw","response_format":"url"}`, want: "supports only b64_json"},
		{name: "non-streaming only", backend: backendCodex, defaultModel: "gpt-5.6-sol", body: `{"model":"gpt-image-2","prompt":"draw","stream":true}`, want: "does not support streaming"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			called := false
			runner := &fakeChatRunner{run: func(context.Context, ...chat.Option) (*chat.Result, error) {
				called = true
				return &chat.Result{}, nil
			}}
			handler := newAPIHandler(runner, tt.backend, tt.defaultModel)
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(tt.body)))
			if recorder.Code != http.StatusBadRequest || !strings.Contains(recorder.Body.String(), tt.want) {
				t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
			}
			if called {
				t.Fatal("backend was called")
			}
		})
	}
}

func TestDualBackendRoutesChatCompletionsByModel(t *testing.T) {
	calls := map[string]int{}
	newRunner := func(backend string) chatRunner {
		return &fakeChatRunner{run: func(_ context.Context, opts ...chat.Option) (*chat.Result, error) {
			req, err := chat.BuildRequest(opts...)
			if err != nil {
				return nil, err
			}
			calls[backend]++
			return &chat.Result{ID: backend, Text: backend, Model: req.Model}, nil
		}}
	}
	handler := newRoutedAPIHandler(map[string]chatRunner{backendCodex: newRunner(backendCodex), backendXAI: newRunner(backendXAI)}, "")

	for _, model := range []string{"gpt-5.4", "grok-4.5"} {
		recorder := httptest.NewRecorder()
		body := fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"hi"}]}`, model)
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body)))
		if recorder.Code != http.StatusOK {
			t.Fatalf("model=%s status=%d body=%s", model, recorder.Code, recorder.Body.String())
		}
	}
	if calls[backendCodex] != 1 || calls[backendXAI] != 1 {
		t.Fatalf("calls = %#v", calls)
	}
}

func TestDualBackendRoutesResponsesByModel(t *testing.T) {
	calls := map[string]int{}
	newRunner := func(backend string) chatRunner {
		return &fakeChatRunner{run: func(_ context.Context, opts ...chat.Option) (*chat.Result, error) {
			req, err := chat.BuildRequest(opts...)
			if err != nil {
				return nil, err
			}
			calls[backend]++
			return &chat.Result{Raw: map[string]any{
				"id": "resp_" + backend, "object": "response", "model": req.Model,
			}}, nil
		}}
	}
	handler := newRoutedAPIHandler(map[string]chatRunner{backendCodex: newRunner(backendCodex), backendXAI: newRunner(backendXAI)}, "")

	for _, model := range []string{"o3", "GROK-4.5"} {
		recorder := httptest.NewRecorder()
		body := fmt.Sprintf(`{"model":%q,"input":"hi"}`, model)
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body)))
		if recorder.Code != http.StatusOK {
			t.Fatalf("model=%s status=%d body=%s", model, recorder.Code, recorder.Body.String())
		}
	}
	if calls[backendCodex] != 1 || calls[backendXAI] != 1 {
		t.Fatalf("calls = %#v", calls)
	}
}

func TestDualBackendRequiresModelWithoutDefault(t *testing.T) {
	called := false
	runner := &fakeChatRunner{run: func(_ context.Context, _ ...chat.Option) (*chat.Result, error) {
		called = true
		return &chat.Result{}, nil
	}}
	handler := newRoutedAPIHandler(map[string]chatRunner{backendCodex: runner, backendXAI: runner}, "")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"input":"hi"}`)))
	if recorder.Code != http.StatusBadRequest || !strings.Contains(recorder.Body.String(), "model is required") {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	if called {
		t.Fatal("backend was called")
	}
}

func TestChatCompletionsStreamingEndpoint(t *testing.T) {
	runner := &fakeChatRunner{run: func(_ context.Context, opts ...chat.Option) (*chat.Result, error) {
		req, err := chat.BuildRequest(opts...)
		if err != nil {
			return nil, err
		}
		if req.Options.OnStream == nil {
			t.Fatal("stream callback is missing")
		}
		_ = req.Options.OnStream(chat.StreamEvent{Delta: "hel"})
		_ = req.Options.OnStream(chat.StreamEvent{Delta: "lo"})
		_ = req.Options.OnStream(chat.StreamEvent{Done: true, Usage: &chat.Usage{InputTokens: 2, OutputTokens: 1, TotalTokens: 3}})
		return &chat.Result{ID: "resp_stream", Text: "hello", Model: "model"}, nil
	}}
	handler := newAPIHandler(runner, backendXAI, "default-model")
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{
		"stream":true,
		"messages":[{"role":"user","content":"hi"}]
	}`))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)
	body := recorder.Body.String()
	if recorder.Code != http.StatusOK || !strings.Contains(body, `"object":"chat.completion.chunk"`) ||
		!strings.Contains(body, `"content":"hel"`) || !strings.Contains(body, "data: [DONE]") {
		t.Fatalf("status=%d body=%s", recorder.Code, body)
	}
}

func TestChatCompletionsStreamingFinishReason(t *testing.T) {
	for _, tt := range []struct {
		name, reason, want string
		tool               bool
	}{
		{name: "legacy text", want: "stop"},
		{name: "legacy tool", want: "tool_calls", tool: true},
		{name: "normal stop", reason: "stop", want: "stop"},
		{name: "truncated text", reason: "length", want: "length"},
		{name: "truncated tool", reason: "length", want: "length", tool: true},
		{name: "tool use", reason: "tool_calls", want: "tool_calls", tool: true},
		{name: "refusal", reason: "content_filter", want: "content_filter"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			runner := &fakeChatRunner{run: func(_ context.Context, opts ...chat.Option) (*chat.Result, error) {
				req, err := chat.BuildRequest(opts...)
				if err != nil {
					return nil, err
				}
				delta := chat.StreamEvent{Delta: "{"}
				if tt.tool {
					delta = chat.StreamEvent{ToolCallDelta: &chat.ToolCallDelta{ID: "call_1", Name: "lookup", ArgsChunk: `{"n":`}}
				}
				if err := req.Options.OnStream(delta); err != nil {
					return nil, err
				}
				if err := req.Options.OnStream(chat.StreamEvent{Done: true, FinishReason: tt.reason}); err != nil {
					return nil, err
				}
				return &chat.Result{FinishReason: tt.reason}, nil
			}}
			recorder := httptest.NewRecorder()
			newAPIHandler(runner, backendClaude, "claude-sonnet-4-6").ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"messages":[{"role":"user","content":"hi"}],"stream":true}`)))
			if recorder.Code != http.StatusOK {
				t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
			}
			var reasons []string
			for _, event := range decodeSSEJSONEvents(t, recorder.Body.String()) {
				choices, _ := event["choices"].([]any)
				if len(choices) != 1 {
					t.Fatalf("unexpected chunk: %+v", event)
				}
				if reason, ok := choices[0].(map[string]any)["finish_reason"].(string); ok {
					reasons = append(reasons, reason)
				}
			}
			if len(reasons) != 1 || reasons[0] != tt.want {
				t.Fatalf("reasons=%v want=%s body=%s", reasons, tt.want, recorder.Body.String())
			}
		})
	}
}

func TestChatCompletionsStreamingRemapsToolCallIndexes(t *testing.T) {
	runner := &fakeChatRunner{run: func(_ context.Context, opts ...chat.Option) (*chat.Result, error) {
		req, err := chat.BuildRequest(opts...)
		if err != nil {
			return nil, err
		}
		_ = req.Options.OnStream(chat.StreamEvent{ToolCallDelta: &chat.ToolCallDelta{
			Index: 1, ID: "call_1", Name: "first", ArgsChunk: `{"a":`,
		}})
		_ = req.Options.OnStream(chat.StreamEvent{ToolCallDelta: &chat.ToolCallDelta{
			Index: 1, ArgsChunk: `1}`,
		}})
		_ = req.Options.OnStream(chat.StreamEvent{ToolCallDelta: &chat.ToolCallDelta{
			Index: 3, ID: "call_2", Name: "second", ArgsChunk: `{}`,
		}})
		_ = req.Options.OnStream(chat.StreamEvent{Done: true})
		return &chat.Result{}, nil
	}}
	handler := newAPIHandler(runner, backendXAI, "gpt-5.4")
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{
		"stream":true,
		"messages":[{"role":"user","content":"hi"}]
	}`))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)

	var indexes []int
	for _, event := range decodeSSEJSONEvents(t, recorder.Body.String()) {
		choices, _ := event["choices"].([]any)
		if len(choices) == 0 {
			continue
		}
		choice, _ := choices[0].(map[string]any)
		delta, _ := choice["delta"].(map[string]any)
		toolCalls, _ := delta["tool_calls"].([]any)
		if len(toolCalls) == 0 {
			continue
		}
		toolCall, _ := toolCalls[0].(map[string]any)
		index, _ := toolCall["index"].(float64)
		indexes = append(indexes, int(index))
	}
	if got := fmt.Sprint(indexes); got != "[0 0 1]" {
		t.Fatalf("tool call indexes = %s body=%s", got, recorder.Body.String())
	}
}

func TestResponsesStreamingEndpoint(t *testing.T) {
	runner := &fakeChatRunner{run: func(_ context.Context, opts ...chat.Option) (*chat.Result, error) {
		req, err := chat.BuildRequest(opts...)
		if err != nil {
			return nil, err
		}
		_ = req.Options.OnStream(chat.StreamEvent{
			Delta: "hi", Raw: map[string]any{"type": "response.output_text.delta", "delta": "hi"},
		})
		_ = req.Options.OnStream(chat.StreamEvent{
			Done: true, Raw: map[string]any{"id": "resp_stream", "object": "response", "status": "completed"},
		})
		return &chat.Result{}, nil
	}}
	handler := newAPIHandler(runner, backendXAI, "default-model")
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{
		"stream":true,
		"input":"hello"
	}`))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)
	body := recorder.Body.String()
	if recorder.Code != http.StatusOK || !strings.Contains(body, `"type":"response.output_text.delta"`) ||
		!strings.Contains(body, `"type":"response.completed"`) || !strings.Contains(body, "data: [DONE]") {
		t.Fatalf("status=%d body=%s", recorder.Code, body)
	}
}

func TestResponsesStreamingPreservesLifecycleEventsAndSequenceNumbers(t *testing.T) {
	response := map[string]any{"id": "resp_stream", "object": "response", "status": "completed"}
	runner := &fakeChatRunner{run: func(_ context.Context, opts ...chat.Option) (*chat.Result, error) {
		req, err := chat.BuildRequest(opts...)
		if err != nil {
			return nil, err
		}
		rawEvents := []map[string]any{
			{"type": "response.created", "sequence_number": 1, "response": map[string]any{"id": "resp_stream"}},
			{"type": "response.output_item.added", "sequence_number": 2, "output_index": 0},
			{"type": "response.output_text.delta", "sequence_number": 3, "delta": "hi"},
			{"type": "response.completed", "sequence_number": 4, "response": response},
		}
		for _, raw := range rawEvents {
			if err := req.Options.OnStream(chat.StreamEvent{Raw: raw}); err != nil {
				return nil, err
			}
		}
		if err := req.Options.OnStream(chat.StreamEvent{Done: true, Raw: response}); err != nil {
			return nil, err
		}
		return &chat.Result{Raw: response}, nil
	}}
	handler := newAPIHandler(runner, backendXAI, "gpt-5.4")
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{
		"stream":true,
		"input":"hello"
	}`))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)

	events := decodeSSEJSONEvents(t, recorder.Body.String())
	var types []string
	var sequences []int
	for _, event := range events {
		eventType, _ := event["type"].(string)
		if eventType == "" {
			continue
		}
		types = append(types, eventType)
		sequence, _ := event["sequence_number"].(float64)
		sequences = append(sequences, int(sequence))
	}
	if got := strings.Join(types, ","); got != "response.created,response.output_item.added,response.output_text.delta,response.completed" {
		t.Fatalf("event types = %s body=%s", got, recorder.Body.String())
	}
	if got := fmt.Sprint(sequences); got != "[1 2 3 4]" {
		t.Fatalf("sequence numbers = %s body=%s", got, recorder.Body.String())
	}
}

func TestResponsesStreamingPreservesSDKFunctionCallArguments(t *testing.T) {
	const arguments = `{"cmd":"uname -a"}`
	response := json.RawMessage(`{
		"id":"resp_1",
		"object":"response",
		"model":"gpt-5.4",
		"status":"completed",
		"output":[{
			"id":"fc_1",
			"type":"function_call",
			"status":"completed",
			"call_id":"call_1",
			"name":"bash",
			"arguments":"{\"cmd\":\"uname -a\"}"
		}]
	}`)
	eventJSON := []string{
		`{"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"id":"fc_1","type":"function_call","status":"in_progress","call_id":"call_1","name":"bash","arguments":"{\"cmd\":\"uname -a\"}"}}`,
		`{"type":"response.output_item.done","sequence_number":2,"output_index":0,"item":{"id":"fc_1","type":"function_call","status":"completed","call_id":"call_1","name":"bash","arguments":"{\"cmd\":\"uname -a\"}"}}`,
		`{"type":"response.function_call_arguments.done","sequence_number":3,"output_index":0,"item_id":"fc_1","name":"bash","arguments":"{\"cmd\":\"uname -a\"}"}`,
		`{"type":"response.completed","sequence_number":4,"response":{"id":"resp_1","object":"response","model":"gpt-5.4","status":"completed","output":[{"id":"fc_1","type":"function_call","status":"completed","call_id":"call_1","name":"bash","arguments":"{\"cmd\":\"uname -a\"}"}]}}`,
	}
	runner := &fakeChatRunner{run: func(_ context.Context, opts ...chat.Option) (*chat.Result, error) {
		req, err := chat.BuildRequest(opts...)
		if err != nil {
			return nil, err
		}
		for _, raw := range eventJSON {
			if err := req.Options.OnStream(chat.StreamEvent{Raw: json.RawMessage(raw)}); err != nil {
				return nil, err
			}
		}
		if err := req.Options.OnStream(chat.StreamEvent{Done: true, Raw: response}); err != nil {
			return nil, err
		}
		return &chat.Result{Raw: response}, nil
	}}
	handler := newAPIHandler(runner, backendXAI, "gpt-5.4")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"stream":true,"input":"run uname"}`)))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	if strings.Contains(recorder.Body.String(), "OfString") || strings.Contains(recorder.Body.String(), "OfResponseToolSearchCallArguments") {
		t.Fatalf("SDK union fields leaked into stream: %s", recorder.Body.String())
	}

	seen := map[string]bool{}
	for _, raw := range decodeSSERawEvents(t, recorder.Body.String()) {
		var event struct {
			Type      string               `json:"type"`
			Arguments string               `json:"arguments"`
			Item      decodedProxyOutput   `json:"item"`
			Response  decodedProxyResponse `json:"response"`
		}
		if err := json.Unmarshal(raw, &event); err != nil {
			t.Fatalf("decode SSE event %s: %v", raw, err)
		}
		seen[event.Type] = true
		switch event.Type {
		case "response.output_item.added", "response.output_item.done":
			if event.Item.Type != "function_call" || event.Item.Arguments != arguments {
				t.Fatalf("%s item = %+v", event.Type, event.Item)
			}
		case "response.function_call_arguments.done":
			if event.Arguments != arguments {
				t.Fatalf("done arguments = %q", event.Arguments)
			}
		case "response.completed":
			if len(event.Response.Output) != 1 || event.Response.Output[0].Type != "function_call" || event.Response.Output[0].Arguments != arguments {
				t.Fatalf("completed output = %+v", event.Response.Output)
			}
		}
	}
	for _, eventType := range []string{
		"response.output_item.added",
		"response.output_item.done",
		"response.function_call_arguments.done",
		"response.completed",
	} {
		if !seen[eventType] {
			t.Fatalf("missing event %s in %s", eventType, recorder.Body.String())
		}
	}
}

func TestAPIRejectsUnknownPathWithOpenAIError(t *testing.T) {
	handler := newAPIHandler(&fakeChatRunner{}, backendXAI, "model")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/unknown", nil))
	if recorder.Code != http.StatusNotFound || !strings.Contains(recorder.Body.String(), `"error"`) {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
}

func decodeSSEJSONEvents(t *testing.T, body string) []map[string]any {
	t.Helper()
	var events []map[string]any
	for _, data := range decodeSSERawEvents(t, body) {
		var event map[string]any
		if err := json.Unmarshal(data, &event); err != nil {
			t.Fatalf("decode SSE event %q: %v", data, err)
		}
		events = append(events, event)
	}
	return events
}

func decodeSSERawEvents(t *testing.T, body string) [][]byte {
	t.Helper()
	var events [][]byte
	for _, block := range strings.Split(body, "\n\n") {
		for _, line := range strings.Split(block, "\n") {
			if !strings.HasPrefix(line, "data: ") {
				continue
			}
			data := strings.TrimPrefix(line, "data: ")
			if data == "[DONE]" {
				continue
			}
			events = append(events, []byte(data))
		}
	}
	return events
}

type decodedProxyOutput struct {
	Type      string `json:"type"`
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
	Content   []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
}

type decodedProxyResponse struct {
	ID     string               `json:"id"`
	Object string               `json:"object"`
	Status string               `json:"status"`
	Output []decodedProxyOutput `json:"output"`
}

func (r decodedProxyResponse) outputText() string {
	var out strings.Builder
	for _, item := range r.Output {
		for _, part := range item.Content {
			if part.Type == "output_text" {
				out.WriteString(part.Text)
			}
		}
	}
	return out.String()
}

type fakeChatRunner struct {
	run func(context.Context, ...chat.Option) (*chat.Result, error)
}

func (r *fakeChatRunner) Chat(ctx context.Context, opts ...chat.Option) (*chat.Result, error) {
	if r.run == nil {
		return &chat.Result{}, nil
	}
	return r.run(ctx, opts...)
}

type staticProxyCreds struct {
	cred subscription.Credential
}

func (s staticProxyCreds) Credential(context.Context) (subscription.Credential, error) {
	return s.cred, nil
}

func (s staticProxyCreds) RefreshRejected(context.Context, string) (subscription.Credential, error) {
	return s.cred, nil
}

func TestResponsesAndImagesEndToEndThroughNativeOpenAIResp(t *testing.T) {
	xaiClient := uniai.New(uniai.Config{
		Provider:        "xai_oauth",
		OpenAIModel:     "grok-4.5",
		XAISubscription: staticProxyCreds{cred: subscription.Credential{AccessToken: "xai-tok"}},
		SubscriptionHTTPClient: &http.Client{Transport: claudeTransport(func(r *http.Request) (*http.Response, error) {
			var payload map[string]any
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				return nil, err
			}
			if payload["stream"] == true {
				sse := strings.Join([]string{
					`data: {"type":"response.created","sequence_number":1,"response":{"id":"resp_e2e_stream","object":"response","status":"in_progress"}}`,
					`data: {"type":"response.output_text.delta","sequence_number":2,"delta":"native "}`,
					`data: {"type":"response.output_text.delta","sequence_number":3,"delta":"stream"}`,
					`data: {"type":"response.completed","sequence_number":4,"response":{"id":"resp_e2e_stream","object":"response","model":"grok-4.5","status":"completed","output":[{"id":"msg_1","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"native stream","annotations":[]}]}],"usage":{"input_tokens":3,"output_tokens":2,"total_tokens":5}}}`,
				}, "\n\n") + "\n\n"
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"text/event-stream"}},
					Body:       io.NopCloser(strings.NewReader(sse)),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body: io.NopCloser(strings.NewReader(
					`{"id":"resp_e2e_block","object":"response","model":"grok-4.5","status":"completed","output":[{"id":"msg_1","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"native block","annotations":[]}]}],"usage":{"input_tokens":4,"output_tokens":2,"total_tokens":6}}`,
				)),
			}, nil
		})},
	})

	codexClient := uniai.New(uniai.Config{
		Provider:          "openai_codex",
		OpenAIModel:       "gpt-5.6-sol",
		CodexSubscription: staticProxyCreds{cred: subscription.Credential{AccessToken: "codex-tok", AccountID: "acct-1"}},
		SubscriptionHTTPClient: &http.Client{Transport: claudeTransport(func(r *http.Request) (*http.Response, error) {
			sse := `data: {"type":"response.completed","sequence_number":1,"response":{"id":"resp_img_e2e","object":"response","created_at":1700000000,"model":"gpt-5.6-sol","status":"completed","output":[{"id":"ig_1","type":"image_generation_call","status":"completed","result":"SU1BR0U=","revised_prompt":"Clean native image"}],"usage":{"input_tokens":5,"output_tokens":10,"total_tokens":15}}}` + "\n\n"
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(sse)),
			}, nil
		})},
	})

	handler := newRoutedAPIHandler(map[string]chatRunner{
		backendCodex: codexClient,
		backendXAI:   xaiClient,
	}, "gpt-5.6-sol")

	// 1. Blocking /v1/responses
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"grok-4.5","input":"hi"}`)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"id":"resp_e2e_block"`) || !strings.Contains(rec.Body.String(), `"native block"`) {
		t.Fatalf("blocking /v1/responses: status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 2. Streaming /v1/responses
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"grok-4.5","stream":true,"input":"hi"}`)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"native "`) || !strings.Contains(rec.Body.String(), `"response.completed"`) || !strings.Contains(rec.Body.String(), "data: [DONE]") {
		t.Fatalf("streaming /v1/responses: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if count := strings.Count(rec.Body.String(), `"type":"response.completed"`); count != 1 {
		t.Fatalf("expected exactly 1 response.completed event, got %d in %s", count, rec.Body.String())
	}

	// 3. /v1/images/generations via Codex native Raw JSON
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"model":"gpt-image-2","prompt":"draw"}`)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"b64_json":"SU1BR0U="`) || !strings.Contains(rec.Body.String(), `"Clean native image"`) {
		t.Fatalf("/v1/images/generations: status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestNativeChatCompletionsMappingAndResponseEncoding(t *testing.T) {
	runner := &fakeChatRunner{run: func(_ context.Context, opts ...chat.Option) (*chat.Result, error) {
		req, err := chat.BuildRequest(opts...)
		if err != nil {
			return nil, err
		}
		if len(req.Messages) != 4 {
			return nil, fmt.Errorf("messages count = %d, want 4", len(req.Messages))
		}
		if req.Messages[0].Role != chat.RoleSystem || req.Messages[0].Content != "dev rules" {
			return nil, fmt.Errorf("msg[0] = %+v", req.Messages[0])
		}
		if req.Messages[1].Role != chat.RoleUser || len(req.Messages[1].Parts) != 2 || req.Messages[1].Parts[1].URL != "https://example.com/cat.png" {
			return nil, fmt.Errorf("msg[1] = %+v", req.Messages[1])
		}
		if req.Messages[2].Role != chat.RoleAssistant || req.Messages[2].ReasoningContent != "prior thought" ||
			req.Messages[2].EncryptedContent != "enc_1" || len(req.Messages[2].ToolCalls) != 1 ||
			req.Messages[2].ToolCalls[0].ThoughtSignature != "sig_1" {
			return nil, fmt.Errorf("msg[2] = %+v", req.Messages[2])
		}
		if req.Messages[3].Role != chat.RoleTool || req.Messages[3].ToolCallID != "call_1" || req.Messages[3].Content != "sunny" {
			return nil, fmt.Errorf("msg[3] = %+v", req.Messages[3])
		}
		if len(req.Options.Stop) != 1 || req.Options.Stop[0] != "STOP" {
			return nil, fmt.Errorf("stop = %#v", req.Options.Stop)
		}
		return &chat.Result{
			ID:           "chatcmpl_native",
			Model:        "grok-4.5",
			Text:         "All set.",
			FinishReason: "stop",
			Messages: []chat.Message{{
				Role:             chat.RoleAssistant,
				Content:          "All set.",
				ReasoningContent: "final thought",
				EncryptedContent: "enc_2",
			}},
			Usage: chat.Usage{
				InputTokens:  12,
				OutputTokens: 4,
				TotalTokens:  16,
				Cache:        chat.UsageCache{CachedInputTokens: 6},
			},
		}, nil
	}}

	handler := newAPIHandler(runner, backendXAI, "grok-4.5")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{
		"model":"grok-4.5",
		"stop":"STOP",
		"messages":[
			{"role":"developer","content":[{"type":"text","text":"dev rules"}]},
			{"role":"user","content":[{"type":"text","text":"look"},{"type":"image_url","image_url":{"url":"https://example.com/cat.png"}}]},
			{"role":"assistant","content":null,"reasoning_content":"prior thought","encrypted_content":"enc_1","tool_calls":[{"id":"call_1","type":"function","function":{"name":"weather","arguments":"{}"},"extra_content":{"google":{"thought_signature":"sig_1"}}}]},
			{"role":"tool","tool_call_id":"call_1","content":"sunny"}
		]
	}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var got struct {
		ID      string `json:"id"`
		Object  string `json:"object"`
		Model   string `json:"model"`
		Choices []struct {
			Index        int    `json:"index"`
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Role             string `json:"role"`
				Content          string `json:"content"`
				ReasoningContent string `json:"reasoning_content"`
				EncryptedContent string `json:"encrypted_content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			PromptTokens        int `json:"prompt_tokens"`
			CompletionTokens    int `json:"completion_tokens"`
			TotalTokens         int `json:"total_tokens"`
			PromptTokensDetails struct {
				CachedTokens int `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.ID != "chatcmpl_native" || got.Object != "chat.completion" || len(got.Choices) != 1 ||
		got.Choices[0].Message.Content != "All set." ||
		got.Choices[0].Message.ReasoningContent != "final thought" ||
		got.Choices[0].Message.EncryptedContent != "enc_2" ||
		got.Usage.PromptTokens != 12 || got.Usage.PromptTokensDetails.CachedTokens != 6 {
		t.Fatalf("unexpected response: %+v", got)
	}
}
