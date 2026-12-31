package openairesp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// responseNewParams holds the native wire payload for POST /responses.
// Pointer fields preserve explicit zero and false values while omitting unset fields.
type responseNewParams struct {
	Model                string                      `json:"model"`
	AccessPrograms       map[string]any              `json:"access_programs,omitempty"`
	Background           *bool                       `json:"background,omitempty"`
	Conversation         json.RawMessage             `json:"conversation,omitempty"`
	Include              []string                    `json:"include,omitempty"`
	Input                json.RawMessage             `json:"input,omitempty"`
	Instructions         *string                     `json:"instructions,omitempty"`
	MaxOutputTokens      *int64                      `json:"max_output_tokens,omitempty"`
	MaxToolCalls         *int64                      `json:"max_tool_calls,omitempty"`
	Metadata             map[string]string           `json:"metadata,omitempty"`
	ParallelToolCalls    *bool                       `json:"parallel_tool_calls,omitempty"`
	PreviousResponseID   *string                     `json:"previous_response_id,omitempty"`
	Prompt               json.RawMessage             `json:"prompt,omitempty"`
	PromptCacheKey       *string                     `json:"prompt_cache_key,omitempty"`
	PromptCacheOptions   *responsePromptCacheOptions `json:"prompt_cache_options,omitempty"`
	PromptCacheRetention string                      `json:"prompt_cache_retention,omitempty"`
	Reasoning            *responseReasoningParam     `json:"reasoning,omitempty"`
	SafetyIdentifier     *string                     `json:"safety_identifier,omitempty"`
	ServiceTier          string                      `json:"service_tier,omitempty"`
	Store                *bool                       `json:"store,omitempty"`
	Stream               *bool                       `json:"stream,omitempty"`
	StreamOptions        json.RawMessage             `json:"stream_options,omitempty"`
	Temperature          *float64                    `json:"temperature,omitempty"`
	Text                 *responseTextConfigParam    `json:"text,omitempty"`
	ToolChoice           *responseToolChoiceParam    `json:"tool_choice,omitempty"`
	Tools                []responseToolParam         `json:"tools,omitempty"`
	TopLogprobs          *int64                      `json:"top_logprobs,omitempty"`
	TopP                 *float64                    `json:"top_p,omitempty"`
	Truncation           string                      `json:"truncation,omitempty"`
	User                 *string                     `json:"user,omitempty"`
}

func (p *responseNewParams) reasoningEffort() string {
	if p == nil || p.Reasoning == nil {
		return ""
	}
	return p.Reasoning.Effort
}

func (p *responseNewParams) reasoningMode() string {
	if p == nil || p.Reasoning == nil {
		return ""
	}
	return p.Reasoning.Mode
}

func (p *responseNewParams) reasoningContext() string {
	if p == nil || p.Reasoning == nil {
		return ""
	}
	return p.Reasoning.Context
}

type responsePromptCacheOptions struct {
	Mode string `json:"mode,omitempty"`
	TTL  string `json:"ttl,omitempty"`
}

type responseReasoningParam struct {
	Context         string          `json:"context,omitempty"`
	Effort          string          `json:"effort,omitempty"`
	GenerateSummary string          `json:"generate_summary,omitempty"`
	Mode            string          `json:"mode,omitempty"`
	Summary         string          `json:"summary,omitempty"`
	raw             json.RawMessage `json:"-"`
}

func (r responseReasoningParam) MarshalJSON() ([]byte, error) {
	if len(r.raw) > 0 {
		return r.raw, nil
	}
	type plain responseReasoningParam
	return json.Marshal(plain(r))
}

func decodeReasoningParam(value any) (*responseReasoningParam, error) {
	raw, err := marshalValidatedJSONObject(value)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Context         string `json:"context"`
		Effort          string `json:"effort"`
		GenerateSummary string `json:"generate_summary"`
		Mode            string `json:"mode"`
		Summary         string `json:"summary"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}
	return &responseReasoningParam{
		Context:         parsed.Context,
		Effort:          parsed.Effort,
		GenerateSummary: parsed.GenerateSummary,
		Mode:            parsed.Mode,
		Summary:         parsed.Summary,
		raw:             raw,
	}, nil
}

type responseTextConfigParam struct {
	Verbosity string                   `json:"verbosity,omitempty"`
	Format    *responseTextFormatParam `json:"format,omitempty"`
	raw       json.RawMessage          `json:"-"`
	rawFormat string                   `json:"-"`
}

func (t responseTextConfigParam) MarshalJSON() ([]byte, error) {
	if len(t.raw) > 0 {
		return t.raw, nil
	}
	type plain responseTextConfigParam
	return json.Marshal(plain(t))
}

func (t *responseTextConfigParam) formatType() string {
	if t == nil {
		return ""
	}
	if t.Format != nil && t.Format.Type != "" {
		return t.Format.Type
	}
	return t.rawFormat
}

type responseTextFormatParam struct {
	Type        string         `json:"type"`
	Name        string         `json:"name,omitempty"`
	Schema      map[string]any `json:"schema,omitempty"`
	Strict      *bool          `json:"strict,omitempty"`
	Description *string        `json:"description,omitempty"`
}

func decodeTextConfigParam(value any) (*responseTextConfigParam, error) {
	raw, err := marshalValidatedJSONObject(value)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Verbosity string `json:"verbosity"`
		Format    *struct {
			Type string `json:"type"`
		} `json:"format"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}
	formatType := ""
	if parsed.Format != nil {
		formatType = parsed.Format.Type
	}
	return &responseTextConfigParam{
		Verbosity: parsed.Verbosity,
		raw:       raw,
		rawFormat: formatType,
	}, nil
}

type responseFunctionToolParam struct {
	Type        string         `json:"type"`
	Name        string         `json:"name"`
	Description *string        `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitempty"`
	Strict      *bool          `json:"strict,omitempty"`
}

type responseToolParam struct {
	Function *responseFunctionToolParam
	raw      json.RawMessage
}

func (t responseToolParam) MarshalJSON() ([]byte, error) {
	if len(t.raw) > 0 {
		return t.raw, nil
	}
	if t.Function != nil {
		return json.Marshal(t.Function)
	}
	return []byte("null"), nil
}

type responseToolChoiceParam struct {
	Mode         string
	FunctionName string
	raw          json.RawMessage
}

func (c responseToolChoiceParam) MarshalJSON() ([]byte, error) {
	if len(c.raw) > 0 {
		return c.raw, nil
	}
	if c.FunctionName != "" {
		return json.Marshal(struct {
			Type string `json:"type"`
			Name string `json:"name"`
		}{
			Type: "function",
			Name: c.FunctionName,
		})
	}
	return json.Marshal(c.Mode)
}

func (c *responseToolChoiceParam) isAuto() bool {
	return c != nil && len(c.raw) == 0 && c.FunctionName == "" && c.Mode == "auto"
}

func decodeRawToolChoiceParam(value any) (*responseToolChoiceParam, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, fmt.Errorf("tool_choice cannot be null")
	}
	switch trimmed[0] {
	case '"':
		var mode string
		if err := json.Unmarshal(trimmed, &mode); err != nil {
			return nil, err
		}
		if mode == "auto" {
			return &responseToolChoiceParam{Mode: "auto"}, nil
		}
		return &responseToolChoiceParam{Mode: mode, raw: json.RawMessage(bytes.Clone(trimmed))}, nil
	case '{':
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &obj); err != nil {
			return nil, err
		}
		return &responseToolChoiceParam{raw: json.RawMessage(bytes.Clone(trimmed))}, nil
	default:
		return nil, fmt.Errorf("tool_choice must be a string or object")
	}
}

type responsePromptCacheBreakpoint struct {
	Mode string `json:"mode"`
}

func newExplicitPromptCacheBreakpoint() *responsePromptCacheBreakpoint {
	return &responsePromptCacheBreakpoint{Mode: "explicit"}
}

// Field declaration order matches SDK serialization order: text, prompt_cache_breakpoint, type.
type responseInputTextParam struct {
	Text                  string                         `json:"text"`
	PromptCacheBreakpoint *responsePromptCacheBreakpoint `json:"prompt_cache_breakpoint,omitempty"`
	Type                  string                         `json:"type"`
}

type responseOutputTextParam struct {
	Type                  string                         `json:"type"`
	Annotations           []any                          `json:"annotations"`
	Text                  string                         `json:"text"`
	PromptCacheBreakpoint *responsePromptCacheBreakpoint `json:"prompt_cache_breakpoint,omitempty"`
}

type responseInputImageParam struct {
	Type     string `json:"type"`
	Detail   string `json:"detail"`
	ImageURL string `json:"image_url,omitempty"`
}

type responseEasyMessageParam struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type responseFunctionCallInputParam struct {
	Type      string `json:"type"`
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type responseFunctionCallOutputInputParam struct {
	Type   string `json:"type"`
	CallID string `json:"call_id"`
	Output string `json:"output"`
}

func marshalValidatedJSONObject(value any) (json.RawMessage, error) {
	if value == nil {
		return nil, fmt.Errorf("must be a JSON object")
	}
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, fmt.Errorf("must be a JSON object")
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return nil, err
	}
	return json.RawMessage(bytes.Clone(trimmed)), nil
}

func marshalValidatedStringOrObject(value any) (json.RawMessage, error) {
	if value == nil {
		return nil, fmt.Errorf("must be a string or JSON object")
	}
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("must be a string or JSON object")
	}
	switch trimmed[0] {
	case '"':
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return nil, err
		}
		return json.RawMessage(bytes.Clone(trimmed)), nil
	case '{':
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &obj); err != nil {
			return nil, err
		}
		return json.RawMessage(bytes.Clone(trimmed)), nil
	default:
		return nil, fmt.Errorf("must be a string or JSON object")
	}
}

// flexString decodes JSON string, number, or null into a Go string without failing.
type flexString string

func (s *flexString) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*s = ""
		return nil
	}
	if trimmed[0] == '"' {
		var str string
		if err := json.Unmarshal(trimmed, &str); err != nil {
			return err
		}
		*s = flexString(str)
		return nil
	}
	var num json.Number
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&num); err == nil {
		*s = flexString(num.String())
		return nil
	}
	return fmt.Errorf("cannot decode %s as string", string(trimmed))
}

// wireResponse models the Responses API response object needed for normalization.
// Unknown item types and fields are tolerated while the exact wire JSON is kept
// separately in json.RawMessage for Result.Raw / StreamEvent.Raw.
type wireResponse struct {
	ID                string            `json:"id"`
	Model             string            `json:"model"`
	Status            string            `json:"status"`
	Output            []wireOutputItem  `json:"output"`
	Usage             wireResponseUsage `json:"usage"`
	Error             wireResponseError `json:"error"`
	IncompleteDetails struct {
		Reason string `json:"reason"`
	} `json:"incomplete_details"`
}

func (r *wireResponse) outputText() string {
	if r == nil {
		return ""
	}
	var out strings.Builder
	for _, item := range r.Output {
		if item.Type != "message" {
			continue
		}
		for _, content := range item.MessageContent {
			if content.Type == "output_text" {
				out.WriteString(content.Text)
			}
		}
	}
	return out.String()
}

type wireResponseError struct {
	Code    flexString `json:"code"`
	Message string     `json:"message"`
}

type wireMessageContent struct {
	Type    string `json:"type"`
	Text    string `json:"text"`
	Refusal string `json:"refusal"`
}

type wireReasoningText struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// wireOutputItem decodes by "type" so non-message/non-function items (such as
// hosted tool calls with object-shaped arguments or content) never collide with
// message or function_call field types.
type wireOutputItem struct {
	Type string
	ID   string

	// message fields
	Role           string
	MessageContent []wireMessageContent

	// function_call fields
	CallID    string
	Name      string
	Arguments string

	// reasoning fields
	Summary          []wireReasoningText
	ReasoningContent []wireReasoningText
	EncryptedContent string
}

func (i *wireOutputItem) UnmarshalJSON(data []byte) error {
	var head struct {
		Type string `json:"type"`
		ID   string `json:"id"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		return err
	}
	*i = wireOutputItem{
		Type: head.Type,
		ID:   head.ID,
	}
	switch head.Type {
	case "message":
		var msg struct {
			Role    string               `json:"role"`
			Content []wireMessageContent `json:"content"`
		}
		if err := json.Unmarshal(data, &msg); err != nil {
			return err
		}
		i.Role = msg.Role
		i.MessageContent = msg.Content
	case "function_call":
		var call struct {
			CallID    string `json:"call_id"`
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}
		if err := json.Unmarshal(data, &call); err != nil {
			return err
		}
		i.CallID = call.CallID
		i.Name = call.Name
		i.Arguments = call.Arguments
	case "reasoning":
		var rs struct {
			Summary          []wireReasoningText `json:"summary"`
			Content          []wireReasoningText `json:"content"`
			EncryptedContent string              `json:"encrypted_content"`
		}
		if err := json.Unmarshal(data, &rs); err != nil {
			return err
		}
		i.Summary = rs.Summary
		i.ReasoningContent = rs.Content
		i.EncryptedContent = rs.EncryptedContent
	}
	return nil
}

type wireResponseUsage struct {
	InputTokens        int `json:"input_tokens"`
	OutputTokens       int `json:"output_tokens"`
	TotalTokens        int `json:"total_tokens"`
	InputTokensDetails struct {
		CachedTokens                   int `json:"cached_tokens"`
		OrchestrationInputTokens       int `json:"orchestration_input_tokens"`
		OrchestrationInputCachedTokens int `json:"orchestration_input_cached_tokens"`
		CacheWriteTokens               int `json:"cache_write_tokens"`
	} `json:"input_tokens_details"`
	OutputTokensDetails struct {
		ReasoningTokens           int `json:"reasoning_tokens"`
		OrchestrationOutputTokens int `json:"orchestration_output_tokens"`
	} `json:"output_tokens_details"`
}

// wireStreamEvent decodes a Responses SSE JSON payload by "type" while keeping
// the exact event JSON in Raw.
type wireStreamEvent struct {
	Type string
	Raw  json.RawMessage

	// error event
	Code    string
	Param   string
	Message string

	// item & delta events
	OutputIndex  int64
	ContentIndex int64
	SummaryIndex int64
	ItemID       string
	Delta        string
	Name         string
	Arguments    string
	Item         *wireOutputItem

	// terminal response.completed / response.incomplete / response.failed
	Response    *wireResponse
	ResponseRaw json.RawMessage
}

func decodeWireStreamEvent(raw []byte) (wireStreamEvent, error) {
	trimmed := bytes.TrimSpace(raw)
	var head struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(trimmed, &head); err != nil {
		return wireStreamEvent{}, err
	}
	ev := wireStreamEvent{
		Type: head.Type,
		Raw:  json.RawMessage(bytes.Clone(trimmed)),
	}
	switch head.Type {
	case "error":
		var e struct {
			Code    flexString `json:"code"`
			Param   flexString `json:"param"`
			Message string     `json:"message"`
		}
		if err := json.Unmarshal(trimmed, &e); err != nil {
			return wireStreamEvent{}, err
		}
		ev.Code = string(e.Code)
		ev.Param = string(e.Param)
		ev.Message = e.Message
	case "response.output_item.added", "response.output_item.done":
		var itemEv struct {
			OutputIndex int64          `json:"output_index"`
			Item        wireOutputItem `json:"item"`
		}
		if err := json.Unmarshal(trimmed, &itemEv); err != nil {
			return wireStreamEvent{}, err
		}
		ev.OutputIndex = itemEv.OutputIndex
		ev.Item = &itemEv.Item
	case "response.output_text.delta":
		var d struct {
			OutputIndex  int64  `json:"output_index"`
			ContentIndex int64  `json:"content_index"`
			ItemID       string `json:"item_id"`
			Delta        string `json:"delta"`
		}
		if err := json.Unmarshal(trimmed, &d); err != nil {
			return wireStreamEvent{}, err
		}
		ev.OutputIndex = d.OutputIndex
		ev.ContentIndex = d.ContentIndex
		ev.ItemID = d.ItemID
		ev.Delta = d.Delta
	case "response.reasoning_summary_text.delta":
		var d struct {
			OutputIndex  int64  `json:"output_index"`
			SummaryIndex int64  `json:"summary_index"`
			ItemID       string `json:"item_id"`
			Delta        string `json:"delta"`
		}
		if err := json.Unmarshal(trimmed, &d); err != nil {
			return wireStreamEvent{}, err
		}
		ev.OutputIndex = d.OutputIndex
		ev.SummaryIndex = d.SummaryIndex
		ev.ItemID = d.ItemID
		ev.Delta = d.Delta
	case "response.reasoning_text.delta":
		var d struct {
			OutputIndex  int64  `json:"output_index"`
			ContentIndex int64  `json:"content_index"`
			ItemID       string `json:"item_id"`
			Delta        string `json:"delta"`
		}
		if err := json.Unmarshal(trimmed, &d); err != nil {
			return wireStreamEvent{}, err
		}
		ev.OutputIndex = d.OutputIndex
		ev.ContentIndex = d.ContentIndex
		ev.ItemID = d.ItemID
		ev.Delta = d.Delta
	case "response.function_call_arguments.delta":
		var d struct {
			OutputIndex int64  `json:"output_index"`
			ItemID      string `json:"item_id"`
			Delta       string `json:"delta"`
		}
		if err := json.Unmarshal(trimmed, &d); err != nil {
			return wireStreamEvent{}, err
		}
		ev.OutputIndex = d.OutputIndex
		ev.ItemID = d.ItemID
		ev.Delta = d.Delta
	case "response.function_call_arguments.done":
		var d struct {
			OutputIndex int64  `json:"output_index"`
			ItemID      string `json:"item_id"`
			Name        string `json:"name"`
			Arguments   string `json:"arguments"`
		}
		if err := json.Unmarshal(trimmed, &d); err != nil {
			return wireStreamEvent{}, err
		}
		ev.OutputIndex = d.OutputIndex
		ev.ItemID = d.ItemID
		ev.Name = d.Name
		ev.Arguments = d.Arguments
	case "response.completed", "response.incomplete", "response.failed":
		var term struct {
			Response json.RawMessage `json:"response"`
		}
		if err := json.Unmarshal(trimmed, &term); err != nil {
			return wireStreamEvent{}, err
		}
		respBytes := bytes.TrimSpace(term.Response)
		if len(respBytes) == 0 || bytes.Equal(respBytes, []byte("null")) {
			return wireStreamEvent{}, fmt.Errorf("openai responses %s event missing response object", head.Type)
		}
		var resp wireResponse
		if err := json.Unmarshal(respBytes, &resp); err != nil {
			return wireStreamEvent{}, err
		}
		ev.Response = &resp
		ev.ResponseRaw = json.RawMessage(bytes.Clone(respBytes))
	}
	return ev, nil
}
