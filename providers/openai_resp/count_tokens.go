package openairesp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"

	"github.com/quailyquaily/uniai/chat"
)

// CountTokens uses the Responses input mapping and the input_tokens endpoint.
func (p *Provider) CountTokens(ctx context.Context, req *chat.Request) (*chat.TokenCount, error) {
	if req == nil {
		return nil, fmt.Errorf("openai responses request is nil")
	}
	if req.Options.OpenAI.HasKey("prompt") {
		return nil, fmt.Errorf("%w: the Responses counting endpoint cannot resolve stored prompt templates", chat.ErrTokenCountUnsupported)
	}
	// An explicit empty input permits tools-only counting without adding a message
	// or weakening the inference builder's required-message validation.
	partial := *req
	if len(req.Messages) == 0 && !req.Options.OpenAI.HasKey("input") {
		partial.Options.OpenAI = maps.Clone(req.Options.OpenAI)
		if partial.Options.OpenAI == nil {
			partial.Options.OpenAI = map[string]any{}
		}
		partial.Options.OpenAI["input"] = []any{}
	}
	params, err := buildParams(&partial, p.defaultModel, p.openAICodex)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	var generated map[string]json.RawMessage
	if err := json.Unmarshal(data, &generated); err != nil {
		return nil, err
	}
	// Preserve raw input items and schema extensions while projecting only the
	// fields accepted by the counting endpoint.
	payload := make(map[string]json.RawMessage)
	for _, key := range []string{"model", "input", "instructions", "tools", "tool_choice", "parallel_tool_calls", "reasoning", "text", "conversation", "previous_response_id", "truncation", "personality"} {
		if value, ok := generated[key]; ok {
			payload[key] = value
		}
	}

	var perReqHeaders map[string]string
	if p.openAICodex && params.PromptCacheKey != nil && *params.PromptCacheKey != "" {
		perReqHeaders = map[string]string{
			"session-id":          *params.PromptCacheKey,
			"x-client-request-id": *params.PromptCacheKey,
		}
	}

	// CountTokens is pinned to a single attempt regardless of Config.MaxRetries.
	resp, err := p.doPost(ctx, "responses/input_tokens", payload, perReqHeaders, false, 1)
	if err != nil {
		var httpErr *chat.HTTPError
		if errors.As(err, &httpErr) && (httpErr.StatusCode == http.StatusMethodNotAllowed || httpErr.StatusCode == http.StatusNotImplemented) {
			return nil, fmt.Errorf("%w: %w", chat.ErrTokenCountUnsupported, err)
		}
		return nil, err
	}
	body, err := readBodyWithContext(ctx, resp.Body)
	if err != nil {
		return nil, err
	}
	var out struct {
		InputTokens *int `json:"input_tokens"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, err
	}
	if out.InputTokens == nil || *out.InputTokens < 0 {
		return nil, fmt.Errorf("openai CountTokens: missing or invalid input_tokens")
	}
	return &chat.TokenCount{Model: params.Model, InputTokens: *out.InputTokens}, nil
}
