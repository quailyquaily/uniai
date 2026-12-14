package anthropic

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/quailyquaily/uniai/chat"
	"github.com/quailyquaily/uniai/internal/httputil"
	"github.com/quailyquaily/uniai/jsonmap"
)

func TestBuildRequestMapsUserImageBase64Part(t *testing.T) {
	req := &chat.Request{
		Model: "claude-sonnet-4-20250514",
		Messages: []chat.Message{
			chat.UserParts(
				chat.TextPart("describe this"),
				chat.ImageBase64Part("image/jpeg", "QUJD"),
			),
		},
	}

	body, err := buildRequest(req, req.Model)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(body.Messages) != 1 {
		t.Fatalf("expected 1 message, got %d", len(body.Messages))
	}
	msg := body.Messages[0]
	if msg.Role != "user" {
		t.Fatalf("expected user role, got %q", msg.Role)
	}
	if len(msg.Content) != 2 {
		t.Fatalf("expected 2 content parts, got %d", len(msg.Content))
	}
	if msg.Content[0].Type != "text" || msg.Content[0].Text != "describe this" {
		t.Fatalf("unexpected first content part: %#v", msg.Content[0])
	}
	if msg.Content[1].Type != "image" || msg.Content[1].Source == nil {
		t.Fatalf("expected image content part, got %#v", msg.Content[1])
	}
	if msg.Content[1].Source.Type != "base64" {
		t.Fatalf("expected base64 source, got %#v", msg.Content[1].Source)
	}
	if msg.Content[1].Source.MediaType != "image/jpeg" || msg.Content[1].Source.Data != "QUJD" {
		t.Fatalf("unexpected base64 payload: %#v", msg.Content[1].Source)
	}
}

func TestBuildRequestMapsUserImageURLPart(t *testing.T) {
	req := &chat.Request{
		Model: "claude-sonnet-4-20250514",
		Messages: []chat.Message{
			chat.UserParts(
				chat.TextPart("what is in this image"),
				chat.ImageURLPart("https://example.com/cat.png"),
			),
		},
	}

	body, err := buildRequest(req, req.Model)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	msg := body.Messages[0]
	if len(msg.Content) != 2 {
		t.Fatalf("expected 2 content parts, got %d", len(msg.Content))
	}
	if msg.Content[1].Type != "image" || msg.Content[1].Source == nil {
		t.Fatalf("expected image part, got %#v", msg.Content[1])
	}
	if msg.Content[1].Source.Type != "url" || msg.Content[1].Source.URL != "https://example.com/cat.png" {
		t.Fatalf("unexpected image url source: %#v", msg.Content[1].Source)
	}
}

func TestBuildRequestDefaultsImageBase64MIMEType(t *testing.T) {
	req := &chat.Request{
		Model: "claude-sonnet-4-20250514",
		Messages: []chat.Message{
			chat.UserParts(chat.ImageBase64Part("", "QUJD")),
		},
	}

	body, err := buildRequest(req, req.Model)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	msg := body.Messages[0]
	if len(msg.Content) != 1 || msg.Content[0].Source == nil {
		t.Fatalf("unexpected content: %#v", msg.Content)
	}
	if got := msg.Content[0].Source.MediaType; got != "image/png" {
		t.Fatalf("expected default mime image/png, got %q", got)
	}
}

func TestBuildRequestRejectsNonTextPartForSystemRole(t *testing.T) {
	req := &chat.Request{
		Model: "claude-sonnet-4-20250514",
		Messages: []chat.Message{
			chat.SystemParts(chat.ImageURLPart("https://example.com/not-allowed.png")),
			chat.User("hello"),
		},
	}

	_, err := buildRequest(req, req.Model)
	if err == nil {
		t.Fatalf("expected error")
	}
	if !strings.Contains(err.Error(), `role "system"`) || !strings.Contains(err.Error(), `unsupported part type "image_url"`) {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestBuildRequestMapsReasoningBudget(t *testing.T) {
	budget := 4096
	req := &chat.Request{
		Model: "claude-opus-4-5-20250929",
		Messages: []chat.Message{
			chat.User("hello"),
		},
		Options: chat.Options{
			ReasoningBudget: &budget,
		},
	}

	body, err := buildRequest(req, req.Model)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if body.Thinking == nil || body.Thinking.Type != "enabled" || body.Thinking.BudgetTokens == nil || *body.Thinking.BudgetTokens != budget {
		t.Fatalf("unexpected thinking config: %#v", body.Thinking)
	}
}

func TestBuildRequestMapsCacheControl(t *testing.T) {
	req := &chat.Request{
		Model: "claude-sonnet-4-20250514",
		Messages: []chat.Message{
			chat.SystemParts(chat.WithPartCacheControl(chat.TextPart("system prefix"), chat.CacheTTL1h())),
			chat.UserParts(chat.WithPartCacheControl(chat.TextPart("user prefix"), chat.CacheTTL5m())),
			chat.AssistantParts(chat.WithPartCacheControl(chat.TextPart("assistant prefix"), chat.CacheTTL5m())),
		},
		Tools: []chat.Tool{
			chat.WithToolCacheControl(chat.FunctionTool("lookup", "desc", []byte(`{"type":"object"}`)), chat.CacheTTL5m()),
		},
	}

	body, err := buildRequest(req, req.Model)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	system, ok := body.System.([]anthropicSystemPart)
	if !ok || len(system) != 1 {
		t.Fatalf("expected structured system blocks, got %#v", body.System)
	}
	if system[0].CacheControl == nil || system[0].CacheControl.TTL != "1h" {
		t.Fatalf("unexpected system cache control: %#v", system[0].CacheControl)
	}
	if body.Messages[0].Content[0].CacheControl == nil || body.Messages[0].Content[0].CacheControl.TTL != "5m" {
		t.Fatalf("unexpected user cache control: %#v", body.Messages[0].Content[0].CacheControl)
	}
	if body.Messages[1].Content[0].CacheControl == nil || body.Messages[1].Content[0].CacheControl.TTL != "5m" {
		t.Fatalf("unexpected assistant cache control: %#v", body.Messages[1].Content[0].CacheControl)
	}
	if len(body.Tools) != 1 || body.Tools[0].CacheControl == nil || body.Tools[0].CacheControl.TTL != "5m" {
		t.Fatalf("unexpected tool cache control: %#v", body.Tools)
	}
}

func TestBuildRequestRejectsEmptyCachedTextPart(t *testing.T) {
	req := &chat.Request{
		Model: "claude-sonnet-4-20250514",
		Messages: []chat.Message{
			chat.UserParts(chat.WithPartCacheControl(chat.TextPart(" "), chat.CacheTTL5m())),
		},
	}

	_, err := buildRequest(req, req.Model)
	if err == nil {
		t.Fatalf("expected error")
	}
	if got := err.Error(); !strings.Contains(got, "non-empty text part") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestBuildRequestMapsReasoningDetailsToAdaptiveThinking(t *testing.T) {
	for _, model := range []string{"claude-sonnet-4-6-20260201", "claude-sonnet-5", "claude-opus-5"} {
		req := &chat.Request{
			Model: model,
			Messages: []chat.Message{
				chat.User("hello"),
			},
			Options: chat.Options{
				ReasoningDetails: true,
			},
		}

		body, err := buildRequest(req, req.Model)
		if err != nil {
			t.Fatalf("unexpected error for %s: %v", model, err)
		}
		if body.Thinking == nil || body.Thinking.Type != "adaptive" {
			t.Fatalf("expected %s adaptive thinking, got %#v", model, body.Thinking)
		}
		if model == "claude-opus-5" && body.Thinking.Display != "summarized" {
			t.Fatalf("expected %s summarized thinking details, got %#v", model, body.Thinking)
		}
	}
}

func TestBuildRequestAppliesSamplingOverlayForEffortModels(t *testing.T) {
	temperature := 0.2
	topP := 0.9

	for _, model := range []string{
		"claude-opus-5",
		"models/Claude-Opus-4.7",
		"claude-opus-4-8",
		"claude-sonnet-5",
		"claude-fable-5",
		"claude-mythos-5",
	} {
		req := &chat.Request{
			Model: model,
			Messages: []chat.Message{
				chat.User("hello"),
			},
			Options: chat.Options{
				Temperature: &temperature,
				TopP:        &topP,
				Anthropic:   jsonmap.JSONMap{"top_k": 5},
			},
		}

		body, err := buildRequest(req, req.Model)
		if err != nil {
			t.Fatalf("unexpected error for %s: %v", model, err)
		}
		if body.Temperature != nil || body.TopP != nil || body.TopK != nil {
			t.Fatalf("expected %s sampling params to be omitted, got temperature=%v top_p=%v top_k=%v", model, body.Temperature, body.TopP, body.TopK)
		}
	}
}

func TestBuildRequestKeepsSamplingForOpus46(t *testing.T) {
	temperature := 0.2
	req := &chat.Request{
		Model: "claude-opus-4-6",
		Messages: []chat.Message{
			chat.User("hello"),
		},
		Options: chat.Options{
			Temperature: &temperature,
			Anthropic:   jsonmap.JSONMap{"top_k": 5},
		},
	}

	body, err := buildRequest(req, req.Model)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if body.Temperature == nil || *body.Temperature != temperature {
		t.Fatalf("expected temperature to be preserved, got %v", body.Temperature)
	}
	if body.TopK == nil || *body.TopK != 5 {
		t.Fatalf("expected top_k to be preserved, got %v", body.TopK)
	}
}

func TestBuildRequestMapsReasoningEffortForNewEffortModels(t *testing.T) {
	effort := chat.ReasoningEffortMedium

	for _, model := range []string{
		"claude-opus-5",
		"claude-opus-4-8",
		"claude-sonnet-5",
		"claude-fable-5",
		"claude-mythos-5",
	} {
		req := &chat.Request{
			Model: model,
			Messages: []chat.Message{
				chat.User("hello"),
			},
			Options: chat.Options{
				ReasoningEffort: &effort,
			},
		}

		body, err := buildRequest(req, req.Model)
		if err != nil {
			t.Fatalf("unexpected error for %s: %v", model, err)
		}
		if body.OutputConfig == nil || body.OutputConfig.Effort != "medium" {
			t.Fatalf("expected %s effort medium, got %#v", model, body.OutputConfig)
		}
	}
}

func TestBuildRequestMapsOpus47ReasoningDetailsToSummarizedAdaptiveThinking(t *testing.T) {
	effort := chat.ReasoningEffortXHigh
	req := &chat.Request{
		Model: "claude-opus-4-7",
		Messages: []chat.Message{
			chat.User("hello"),
		},
		Options: chat.Options{
			ReasoningDetails: true,
			ReasoningEffort:  &effort,
		},
	}

	body, err := buildRequest(req, req.Model)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if body.Thinking == nil || body.Thinking.Type != "adaptive" || body.Thinking.Display != "summarized" {
		t.Fatalf("expected summarized adaptive thinking, got %#v", body.Thinking)
	}
	if body.OutputConfig == nil || body.OutputConfig.Effort != "xhigh" {
		t.Fatalf("expected effort xhigh, got %#v", body.OutputConfig)
	}
}

func TestBuildRequestRejectsReasoningBudgetOnOpus47(t *testing.T) {
	budget := 4096
	req := &chat.Request{
		Model: "claude-opus-4-7",
		Messages: []chat.Message{
			chat.User("hello"),
		},
		Options: chat.Options{
			ReasoningBudget: &budget,
		},
	}

	_, err := buildRequest(req, req.Model)
	if err == nil {
		t.Fatalf("expected error")
	}
	if !strings.Contains(err.Error(), "reasoning effort") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestBuildRequestAllowsReasoningDetailsWithoutBudgetOnManualModel(t *testing.T) {
	req := &chat.Request{
		Model: "claude-opus-4-5-20250929",
		Messages: []chat.Message{
			chat.User("hello"),
		},
		Options: chat.Options{
			ReasoningDetails: true,
		},
	}

	body, err := buildRequest(req, req.Model)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	if body.Thinking != nil {
		t.Fatalf("details alone must not invent a manual thinking budget: %#v", body.Thinking)
	}
}

func TestBuildRequestRejectsReasoningBudgetOnEffortModels(t *testing.T) {
	budget := 4096

	for _, model := range []string{"claude-sonnet-4-6-20260201", "claude-opus-5"} {
		req := &chat.Request{
			Model: model,
			Messages: []chat.Message{
				chat.User("hello"),
			},
			Options: chat.Options{
				ReasoningBudget: &budget,
			},
		}

		_, err := buildRequest(req, req.Model)
		if err == nil {
			t.Fatalf("expected error for %s", model)
		}
		if !strings.Contains(err.Error(), "reasoning effort") {
			t.Fatalf("unexpected error for %s: %v", model, err)
		}
	}
}

func TestToResultParsesReasoningDetails(t *testing.T) {
	out, err := toResult(&anthropicResponse{
		Model: "claude-opus-4-5-20250929",
		Content: []anthropicContentPart{
			{Type: "thinking", Thinking: "I should inspect the file", Signature: "sig1"},
			{Type: "redacted_thinking", Data: "opaque"},
			{Type: "text", Text: "done"},
		},
	}, true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.Text != "done" {
		t.Fatalf("unexpected text: %q", out.Text)
	}
	if out.Reasoning == nil || len(out.Reasoning.Summary) != 1 || out.Reasoning.Summary[0] != "I should inspect the file" {
		t.Fatalf("unexpected reasoning summary: %#v", out.Reasoning)
	}
	if len(out.Reasoning.Blocks) != 2 {
		t.Fatalf("unexpected reasoning blocks: %#v", out.Reasoning)
	}
}

func TestToResultParsesCacheUsage(t *testing.T) {
	out, err := toResult(&anthropicResponse{
		Model: "claude-sonnet-4-20250514",
		Content: []anthropicContentPart{
			{Type: "text", Text: "ok"},
		},
		Usage: anthropicUsage{
			InputTokens:              100,
			OutputTokens:             20,
			CacheReadInputTokens:     80,
			CacheCreationInputTokens: 40,
			CacheCreation: map[string]int{
				"ephemeral_5m_input_tokens": 40,
			},
		},
	}, false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.Usage.Cache.CachedInputTokens != 80 || out.Usage.Cache.CacheCreationInputTokens != 40 {
		t.Fatalf("unexpected cache usage: %#v", out.Usage.Cache)
	}
	if out.Usage.Cache.Details["ephemeral_5m_input_tokens"] != 40 {
		t.Fatalf("unexpected cache details: %#v", out.Usage.Cache.Details)
	}
}

func TestChatAppliesCustomHeaders(t *testing.T) {
	originalTransport := httputil.DefaultClient.Transport
	defer func() {
		httputil.DefaultClient.Transport = originalTransport
	}()

	httputil.DefaultClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if got := r.Header.Get("X-Test-Header"); got != "test-value" {
			t.Fatalf("expected custom header, got %q", got)
		}
		if got := r.Header.Get("anthropic-version"); got != "2024-01-01" {
			t.Fatalf("expected overridden anthropic-version header, got %q", got)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body: io.NopCloser(strings.NewReader(`{
				"content":[{"type":"text","text":"ok"}],
				"model":"claude-sonnet-test",
				"usage":{"input_tokens":1,"output_tokens":1}
			}`)),
		}, nil
	})

	p := New(Config{
		APIKey:       "test-key",
		DefaultModel: "claude-sonnet-test",
		Headers: map[string]string{
			"X-Test-Header":     "test-value",
			"anthropic-version": "2024-01-01",
		},
	})

	resp, err := p.Chat(context.Background(), &chat.Request{
		Messages: []chat.Message{
			chat.User("hello"),
		},
	})
	if err != nil {
		t.Fatalf("chat: %v", err)
	}
	if resp.Text != "ok" {
		t.Fatalf("unexpected text: %q", resp.Text)
	}
}

func TestChatUsesCustomAPIBase(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/anthropic/messages" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		if got := r.Header.Get("x-api-key"); got != "test-key" {
			t.Fatalf("unexpected api key header: %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{
			"content":[{"type":"text","text":"ok"}],
			"model":"claude-sonnet-test",
			"usage":{"input_tokens":1,"output_tokens":1}
		}`)
	}))
	defer server.Close()

	p := New(Config{
		APIKey:       "test-key",
		APIBase:      server.URL + "/anthropic",
		DefaultModel: "claude-sonnet-test",
	})

	resp, err := p.Chat(context.Background(), &chat.Request{
		Messages: []chat.Message{
			chat.User("hello"),
		},
	})
	if err != nil {
		t.Fatalf("chat: %v", err)
	}
	if resp.Text != "ok" {
		t.Fatalf("unexpected text: %q", resp.Text)
	}
}

func TestNormalizeAPIBase(t *testing.T) {
	tests := []struct {
		name string
		base string
		want string
	}{
		{
			name: "empty",
			want: DefaultAPIBase,
		},
		{
			name: "root",
			base: "https://example.test",
			want: "https://example.test",
		},
		{
			name: "versioned",
			base: "https://example.test/v1",
			want: "https://example.test/v1",
		},
		{
			name: "versioned trailing slash",
			base: "https://example.test/v1/",
			want: "https://example.test/v1",
		},
		{
			name: "path prefix",
			base: "https://example.test/anthropic",
			want: "https://example.test/anthropic",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := normalizeAPIBase(tt.base); got != tt.want {
				t.Fatalf("normalizeAPIBase(%q) = %q, want %q", tt.base, got, tt.want)
			}
		})
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return fn(r)
}
