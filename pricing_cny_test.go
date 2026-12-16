package uniai

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/quailyquaily/uniai/audio"
	"github.com/quailyquaily/uniai/chat"
	"github.com/quailyquaily/uniai/evaluate"
	"github.com/quailyquaily/uniai/image"
	"github.com/quailyquaily/uniai/internal/modelcompat"
)

func TestDefaultPricingCatalogMiniMaxChinaAndInternationalRates(t *testing.T) {
	catalog := DefaultPricingCatalog()
	usage := Usage{InputTokens: 1000, OutputTokens: 200, TotalTokens: 1200, Cache: UsageCache{CachedInputTokens: 400}}

	// China CNY rates (minimax_cn).
	for _, tt := range []struct {
		model          string
		in, cache, out float64
	}{
		{"MiniMax-M4", 5.00, 0.30, 20.00},
		{"MiniMax-M4-Highspeed", 10.00, 0.60, 40.00},
		{"MiniMax-M3.1-Flash", 1.00, 0.10, 4.00},
		{"DeepSeek-Flash", 1.00, 0.02, 4.00},
	} {
		t.Run("CNY/"+tt.model, func(t *testing.T) {
			cost, ok := catalog.EstimateChatCostWithInferenceProvider("minimax_cn", tt.model, usage)
			if !ok || cost == nil || cost.Currency != "CNY" || !cost.Estimated {
				t.Fatalf("expected CNY cost, got %#v (ok=%v)", cost, ok)
			}
			assertNearlyEqual(t, cost.Input, 600*tt.in/1_000_000)
			assertNearlyEqual(t, cost.CachedInput, 400*tt.cache/1_000_000)
			assertNearlyEqual(t, cost.Output, 200*tt.out/1_000_000)
			assertNearlyEqual(t, cost.Total, cost.Input+cost.CachedInput+cost.Output)
		})
	}

	// International USD rates (minimax and unhinted default).
	for _, tt := range []struct {
		model          string
		in, cache, out float64
	}{
		{"MiniMax-M4", 0.80, 0.05, 3.10},
		{"MiniMax-M4-Highspeed", 1.60, 0.10, 6.20},
		{"MiniMax-M3.1-Flash", 0.15, 0.015, 0.60},
	} {
		for _, provider := range []string{"", "minimax"} {
			t.Run(fmt.Sprintf("USD/%q/%s", provider, tt.model), func(t *testing.T) {
				cost, ok := catalog.EstimateChatCostWithInferenceProvider(provider, tt.model, usage)
				if !ok || cost == nil || cost.Currency != "USD" {
					t.Fatalf("expected USD cost, got %#v (ok=%v)", cost, ok)
				}
				assertNearlyEqual(t, cost.Input, 600*tt.in/1_000_000)
				assertNearlyEqual(t, cost.CachedInput, 400*tt.cache/1_000_000)
				assertNearlyEqual(t, cost.Output, 200*tt.out/1_000_000)
			})
		}
	}

	// MiniMax-M3 512000 boundary on minimax_cn.
	for _, c := range []struct {
		input          int
		in, cache, out float64
	}{
		{512000, 2.10, 0.42, 8.40},
		{512001, 4.20, 0.84, 16.80},
	} {
		cost, ok := catalog.EstimateChatCostWithInferenceProvider("minimax_cn", "MiniMax-M3", Usage{
			InputTokens: c.input, OutputTokens: 100, Cache: UsageCache{CachedInputTokens: 1000},
		})
		if !ok || cost == nil || cost.Currency != "CNY" {
			t.Fatalf("M3/%d: expected CNY cost, got %#v", c.input, cost)
		}
		assertNearlyEqual(t, cost.Input, float64(c.input-1000)*c.in/1_000_000)
		assertNearlyEqual(t, cost.CachedInput, 1000*c.cache/1_000_000)
		assertNearlyEqual(t, cost.Output, 100*c.out/1_000_000)
	}

	// Retired M2.x models have no CNY entry under minimax_cn and do not silently
	// fall back to international USD rates.
	if cost, ok := catalog.EstimateChatCostWithInferenceProvider("minimax_cn", "MiniMax-M2.7", usage); ok || cost != nil {
		t.Fatalf("expected retired M2.7 to stay unpriced under minimax_cn, got %#v", cost)
	}

	// DeepSeek-Flash peak rates under minimax_cn.
	dsRule := catalog.findChatPricingRuleWithInferenceProvider("minimax_cn", "DeepSeek-Flash")
	if dsRule == nil || dsRule.PeakRates == nil || dsRule.PeakRates.CachedInputPerMillion == nil {
		t.Fatalf("missing minimax_cn DeepSeek-Flash peak rates: %#v", dsRule)
	}
	assertNearlyEqual(t, dsRule.PeakRates.InputPerMillion, 2.00)
	assertNearlyEqual(t, *dsRule.PeakRates.CachedInputPerMillion, 0.04)
	assertNearlyEqual(t, dsRule.PeakRates.OutputPerMillion, 8.00)
}

func TestIsMiniMaxChinaBase(t *testing.T) {
	for _, tt := range []struct {
		base string
		want bool
	}{
		{"https://api.minimax.cn/v1", true},
		{"https://api.minimax.cn/anthropic/v1", true},
		{"https://api.minimaxi.com/v1", true},
		{"https://api.minimax.chat/v1", true},
		{"https://API.MINIMAX.CN.:443/v1", true},
		{"https://api.minimax.io/v1", false},
		{"https://api.minimax.io/anthropic/v1", false},
		{"https://proxy.example.com/minimaxi.com/v1", false},
		{"https://notminimaxi.com/v1", false},
		{"", false},
	} {
		if got := modelcompat.IsMiniMaxChinaBase(tt.base); got != tt.want {
			t.Errorf("IsMiniMaxChinaBase(%q) = %v, want %v", tt.base, got, tt.want)
		}
	}
}

func TestClientChatMiniMaxChinaDomainRoutingAndOverride(t *testing.T) {
	openAIServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/chat/completions":
			var body struct {
				Model  string `json:"model"`
				Stream bool   `json:"stream"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.Stream {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprintf(w, "data: %s\n\n", `{"id":"1","object":"chat.completion.chunk","created":0,"model":"`+body.Model+`","choices":[{"index":0,"delta":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1000,"completion_tokens":200,"total_tokens":1200,"prompt_tokens_details":{"cached_tokens":400}}}`)
				fmt.Fprint(w, "data: [DONE]\n\n")
				return
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"id":"1","object":"chat.completion","created":0,"model":%q,"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":1000,"completion_tokens":200,"total_tokens":1200,"prompt_tokens_details":{"cached_tokens":400}}}`, body.Model)
		case "/v1/responses":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"resp_1","object":"response","status":"completed","model":"MiniMax-M4","output":[{"id":"msg_1","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":1000,"output_tokens":200,"total_tokens":1200,"input_tokens_details":{"cached_tokens":400}}}`))
		case "/anthropic/v1/messages":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"msg_1","type":"message","role":"assistant","model":"MiniMax-M4","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":600,"cache_read_input_tokens":400,"output_tokens":200}}`))
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer openAIServer.Close()

	origTransport := http.DefaultTransport
	t.Cleanup(func() {
		http.DefaultTransport = origTransport
	})
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		target := strings.TrimPrefix(openAIServer.URL, "http://")
		clone := req.Clone(req.Context())
		clone.URL.Scheme = "http"
		clone.URL.Host = target
		return origTransport.RoundTrip(clone)
	})

	const wantCNY = (600*5.00 + 400*0.30 + 200*20.00) / 1_000_000 // 0.00712 CNY
	const wantUSD = (600*0.80 + 400*0.05 + 200*3.10) / 1_000_000  // 0.00112 USD

	for _, tt := range []struct {
		name         string
		provider     string
		base         string
		hint         string
		stream       bool
		wantCurrency string
		wantTotal    float64
	}{
		{"openai minimax.cn auto CNY", "openai", "https://api.minimax.cn/v1", "", false, "CNY", wantCNY},
		{"openai minimaxi.com stream CNY", "openai", "https://api.minimaxi.com/v1", "", true, "CNY", wantCNY},
		{"openai minimax.chat auto CNY", "openai", "https://api.minimax.chat/v1", "", false, "CNY", wantCNY},
		{"openai minimax.io auto USD", "openai", "https://api.minimax.io/v1", "", false, "USD", wantUSD},
		{"openai custom proxy defaults USD", "openai", "https://gateway.example.com/v1", "", false, "USD", wantUSD},
		{"openai custom proxy explicit minimax_cn", "openai", "https://gateway.example.com/v1", "minimax_cn", false, "CNY", wantCNY},
		{"openai minimax.cn explicit minimax USD", "openai", "https://api.minimax.cn/v1", "minimax", false, "USD", wantUSD},
		{"openai_resp minimax.cn auto CNY", "openai_resp", "https://api.minimax.cn/v1", "", false, "CNY", wantCNY},
		{"anthropic minimax.cn auto CNY", "anthropic", "https://api.minimax.cn/anthropic/v1", "", false, "CNY", wantCNY},
		{"anthropic minimax.io auto USD", "anthropic", "https://api.minimax.io/anthropic/v1", "", false, "USD", wantUSD},
		{"minimax provider minimax.cn auto CNY", "minimax", "https://api.minimax.cn", "", false, "CNY", wantCNY},
		{"minimax provider minimax.io auto USD", "minimax", "https://api.minimax.io", "", false, "USD", wantUSD},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := Config{Provider: tt.provider, OpenAIAPIKey: "k", AnthropicAPIKey: "k", MiniMaxAPIKey: "k"}
			switch tt.provider {
			case "anthropic":
				cfg.AnthropicAPIBase = tt.base
			case "minimax":
				cfg.MiniMaxAPIBase = tt.base
			default:
				cfg.OpenAIAPIBase = tt.base
			}
			client := New(cfg)
			ctx := context.Background()

			opts := []chat.Option{chat.WithModel("MiniMax-M4"), chat.WithMessages(chat.User("hi"))}
			if tt.hint != "" {
				opts = append(opts, chat.WithInferenceProvider(tt.hint))
			}
			var streamCost *UsageCost
			if tt.stream {
				opts = append(opts, chat.WithOnStream(func(ev chat.StreamEvent) error {
					if ev.Done && ev.Usage != nil {
						streamCost = ev.Usage.Cost
					}
					return nil
				}))
			}
			resp, err := client.Chat(ctx, opts...)
			if err != nil {
				t.Fatalf("Chat: %v", err)
			}
			if resp.Usage.Cost == nil || resp.Usage.Cost.Currency != tt.wantCurrency {
				t.Fatalf("cost = %#v, want currency %s", resp.Usage.Cost, tt.wantCurrency)
			}
			assertNearlyEqual(t, resp.Usage.Cost.Total, tt.wantTotal)
			if tt.stream {
				if streamCost == nil || streamCost.Currency != tt.wantCurrency {
					t.Fatalf("stream cost = %#v, want currency %s", streamCost, tt.wantCurrency)
				}
				assertNearlyEqual(t, streamCost.Total, tt.wantTotal)
			}
		})
	}
}

func TestMultiCurrencyPricingValidationAndEstimation(t *testing.T) {
	catalog, err := ParsePricingYAML([]byte(`
chat:
  - inference_provider: ark
    currency: cny
    model: custom-cn-chat
    input_per_million: 4.0
    cached_input_per_million: 0.8
    cache_creation_input_per_million: 5.0
    cache_creation_input_detail_per_million:
      ephemeral_1h_input_tokens: 8.0
    output_per_million: 16.0
image:
  - inference_provider: custom
    currency: CNY
    model: custom-cn-image
    text_input_per_million: 15.0
    image_input_per_million: 10.0
    output_per_million: 25.0
audio:
  - inference_provider: custom
    currency: CNY
    model: custom-cn-asr-min
    per_minute: 0.05
  - inference_provider: custom
    currency: CNY
    model: custom-cn-asr-hour
    per_hour: 2.50
evaluate:
  - inference_provider: custom
    currency: CNY
    model: custom-cn-eval
    input_per_million: 0.70
    output_per_million: 0
`))
	if err != nil {
		t.Fatalf("ParsePricingYAML: %v", err)
	}
	cloned := catalog.Clone()

	chatCost, ok := cloned.EstimateChatCostWithInferenceProvider("ark", "custom-cn-chat", Usage{
		InputTokens: 1000, OutputTokens: 100,
		Cache: UsageCache{
			CachedInputTokens:        200,
			CacheCreationInputTokens: 300,
			Details:                  map[string]int{"ephemeral_1h_input_tokens": 100},
		},
	})
	if !ok || chatCost == nil || chatCost.Currency != "CNY" {
		t.Fatalf("chatCost = %#v, ok=%v", chatCost, ok)
	}
	assertNearlyEqual(t, chatCost.Input, 500*4.0/1e6)
	assertNearlyEqual(t, chatCost.CachedInput, 200*0.8/1e6)
	assertNearlyEqual(t, chatCost.CacheCreationInput, (200*5.0+100*8.0)/1e6)
	assertNearlyEqual(t, chatCost.Output, 100*16.0/1e6)

	imgCost, ok := cloned.EstimateImageCostWithInferenceProvider("custom", "custom-cn-image", image.CreateImageUsage{
		InputTokens: 1500, InputTextTokens: 1000, InputImageTokens: 500, OutputTokens: 2000,
	})
	if !ok || imgCost == nil || imgCost.Currency != "CNY" {
		t.Fatalf("imgCost = %#v, ok=%v", imgCost, ok)
	}
	assertNearlyEqual(t, imgCost.Total, (1000*15.0+500*10.0+2000*25.0)/1e6)

	minCost, ok := cloned.EstimateAudioCostWithInferenceProvider("custom", "custom-cn-asr-min", audio.Usage{Type: "duration", Seconds: 90})
	if !ok || minCost == nil || minCost.Currency != "CNY" {
		t.Fatalf("minCost = %#v, ok=%v", minCost, ok)
	}
	assertNearlyEqual(t, minCost.Total, 1.5*0.05)

	hourCost, ok := cloned.EstimateAudioCostWithInferenceProvider("custom", "custom-cn-asr-hour", audio.Usage{Type: "duration", Seconds: 1800})
	if !ok || hourCost == nil || hourCost.Currency != "CNY" {
		t.Fatalf("hourCost = %#v, ok=%v", hourCost, ok)
	}
	assertNearlyEqual(t, hourCost.Total, 1.25)

	inTok, outTok := 1000, 0
	evalCost, ok := cloned.EstimateEvaluateCost("custom", "custom-cn-eval", evaluate.Usage{InputTokens: &inTok, OutputTokens: &outTok})
	if !ok || evalCost == nil || evalCost.Currency != "CNY" {
		t.Fatalf("evalCost = %#v, ok=%v", evalCost, ok)
	}
	assertNearlyEqual(t, evalCost.Total, 0.0007)

	for _, bad := range []struct {
		name, yaml, wantErr string
	}{
		{
			"unknown currency",
			"chat:\n  - model: m\n    currency: RMB\n    input_per_million: 1\n    output_per_million: 2\n",
			"unsupported currency",
		},
		{
			"usd field on CNY chat rule",
			"chat:\n  - model: m\n    currency: CNY\n    input_usd_per_million: 1\n    output_per_million: 2\n",
			"cannot be used when currency is \"CNY\"",
		},
		{
			"usd pointer field on CNY chat rule",
			"chat:\n  - model: m\n    currency: CNY\n    input_per_million: 1\n    cached_input_usd_per_million: 0\n    output_per_million: 2\n",
			"cannot be used when currency is \"CNY\"",
		},
		{
			"both generic and usd fields on USD rule",
			"chat:\n  - model: m\n    input_per_million: 1\n    input_usd_per_million: 1\n    output_usd_per_million: 2\n",
			"cannot both be set",
		},
		{
			"flat generic fields mixed with tiers",
			"chat:\n  - model: m\n    currency: CNY\n    input_per_million: 1\n    tiers:\n      - input_per_million: 1\n        output_per_million: 2\n",
			"flat price fields and tiers cannot be mixed",
		},
		{
			"per_hour and per_minute together",
			"audio:\n  - model: a\n    currency: CNY\n    per_minute: 0.1\n    per_hour: 6.0\n",
			"per_hour cannot be combined",
		},
		{
			"usd_per_minute on CNY audio rule",
			"audio:\n  - model: a\n    currency: CNY\n    usd_per_minute: 0.1\n",
			"cannot be used when currency is \"CNY\"",
		},
	} {
		t.Run(bad.name, func(t *testing.T) {
			if _, err := ParsePricingYAML([]byte(bad.yaml)); err == nil || !strings.Contains(err.Error(), bad.wantErr) {
				t.Fatalf("expected error containing %q, got %v", bad.wantErr, err)
			}
		})
	}
}

func TestToolEmulationDropsCostWhenCurrenciesMismatch(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		switch calls {
		case 1:
			_, _ = w.Write([]byte(`{"id":"1","object":"chat.completion","created":0,"model":"usd-model","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"plain"}}],"usage":{"prompt_tokens":100,"completion_tokens":10,"total_tokens":110}}`))
		case 2:
			decision, _ := json.Marshal("JSON_BEGIN\n{\"tools\":[]}\nJSON_END")
			fmt.Fprintf(w, `{"id":"2","object":"chat.completion","created":0,"model":"cny-model","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":%s}}],"usage":{"prompt_tokens":100,"completion_tokens":10,"total_tokens":110}}`, decision)
		case 3:
			_, _ = w.Write([]byte(`{"id":"3","object":"chat.completion","created":0,"model":"cny-model","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"done"}}],"usage":{"prompt_tokens":100,"completion_tokens":10,"total_tokens":110}}`))
		}
	}))
	defer server.Close()

	client := New(Config{
		Provider:      "openai",
		OpenAIAPIKey:  "k",
		OpenAIAPIBase: server.URL + "/v1",
		OpenAIModel:   "usd-model",
		Pricing: &PricingCatalog{
			Chat: []ChatPricingRule{
				{Model: "usd-model", InputUSDPerMillion: 1, OutputUSDPerMillion: 2},
				{Model: "cny-model", Currency: "CNY", InputPerMillion: 5, OutputPerMillion: 10},
			},
		},
	})
	resp, err := client.Chat(context.Background(),
		WithMessages(chat.User("hello")),
		WithTools([]Tool{FunctionTool("get_weather", "", []byte(`{"type":"object"}`))}),
		WithToolsEmulationMode(ToolsEmulationFallback),
	)
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if calls != 3 || resp.Usage.InputTokens != 300 || resp.Usage.Cost != nil {
		t.Fatalf("calls=%d usage=%#v, want nil cost on mixed currencies", calls, resp.Usage)
	}
}

func TestMiniMaxParameterCompatibilityAcrossRoutes(t *testing.T) {
	var lastBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastBody = nil
		_ = json.NewDecoder(r.Body).Decode(&lastBody)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/chat/completions":
			_, _ = w.Write([]byte(`{"id":"1","object":"chat.completion","created":0,"model":"MiniMax-M4","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`))
		case "/v1/responses":
			_, _ = w.Write([]byte(`{"id":"resp_1","object":"response","status":"completed","model":"MiniMax-M4","output":[{"id":"msg_1","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15}}`))
		case "/v1/messages":
			_, _ = w.Write([]byte(`{"id":"msg_1","type":"message","role":"assistant","model":"MiniMax-M4","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":5}}`))
		}
	}))
	defer server.Close()

	client := New(Config{
		OpenAIAPIKey:     "k",
		OpenAIAPIBase:    server.URL + "/v1",
		AnthropicAPIKey:  "k",
		AnthropicAPIBase: server.URL + "/v1",
	})
	ctx := context.Background()

	// MiniMax-M4 rejects effort none on Chat Completions and Responses (Anthropic drops none),
	// and rejects forced tool_choice across all three routes.
	for _, provider := range []string{"openai", "openai_resp"} {
		if _, err := client.Chat(ctx, WithProvider(provider), WithModel("MiniMax-M4"), WithReasoningEffort(ReasoningEffortNone), WithMessages(User("hi"))); err == nil {
			t.Fatalf("%s: expected effort none rejection on MiniMax-M4", provider)
		}
	}
	for _, provider := range []string{"openai", "openai_resp", "anthropic"} {
		if _, err := client.Chat(ctx, WithProvider(provider), WithModel("MiniMax-M4"), WithTools([]Tool{FunctionTool("t", "", nil)}), WithToolChoice(ToolChoiceRequired()), WithMessages(User("hi"))); err == nil {
			t.Fatalf("%s: expected forced tool_choice rejection on MiniMax-M4", provider)
		}
	}

	// MiniMax-M4 on Chat Completions uses max_completion_tokens and drops temperature/top_p.
	if _, err := client.Chat(ctx, WithProvider("openai"), WithModel("MiniMax-M4"), WithMaxTokens(512), WithTemperature(0.3), WithTopP(0.8), WithReasoningEffort(ReasoningEffortHigh), WithMessages(User("hi"))); err != nil {
		t.Fatalf("openai MiniMax-M4: %v", err)
	}
	if lastBody["max_completion_tokens"] != float64(512) || lastBody["max_tokens"] != nil || lastBody["temperature"] != nil || lastBody["top_p"] != nil || lastBody["reasoning_effort"] != "high" {
		t.Fatalf("unexpected openai MiniMax-M4 body: %#v", lastBody)
	}

	// MiniMax-M4 on Anthropic sends output_config.effort and adaptive thinking without display, and preserves sampling.
	if _, err := client.Chat(ctx, WithProvider("anthropic"), WithModel("MiniMax-M4"), WithReasoningEffort(ReasoningEffortHigh), WithReasoningDetails(), WithTemperature(0.3), WithTopP(0.8), WithMessages(User("hi"))); err != nil {
		t.Fatalf("anthropic MiniMax-M4: %v", err)
	}
	thinking, _ := lastBody["thinking"].(map[string]any)
	outCfg, _ := lastBody["output_config"].(map[string]any)
	if thinking["type"] != "adaptive" || thinking["display"] != nil || outCfg["effort"] != "high" || lastBody["temperature"] != 0.3 || lastBody["top_p"] != 0.8 {
		t.Fatalf("unexpected anthropic MiniMax-M4 body: %#v", lastBody)
	}

	// MiniMax-M4 on Responses omits reasoning.summary when ReasoningDetails is requested.
	if _, err := client.Chat(ctx, WithProvider("openai_resp"), WithModel("MiniMax-M4"), WithReasoningDetails(), WithMessages(User("hi"))); err != nil {
		t.Fatalf("openai_resp MiniMax-M4: %v", err)
	}
	if lastBody["reasoning"] != nil {
		t.Fatalf("MiniMax-M4 on openai_resp should omit reasoning.summary: %#v", lastBody["reasoning"])
	}
}

func TestDefaultPricingCatalogDeepSeekChinaAndInternationalRates(t *testing.T) {
	catalog := DefaultPricingCatalog()
	usage := Usage{InputTokens: 1000, OutputTokens: 200, TotalTokens: 1200, Cache: UsageCache{CachedInputTokens: 400}}

	flashModels := []string{
		"deepseek-flash",
		"deepseek-v4.1-flash",
		"deepseek-v4.1-flash-1214",
		"deepseek-v4.1-flash-1017",
		"deepseek-v4-flash",
		"deepseek-v4-flash-vision-exp",
		"deepseek-ai/DeepSeek-V4.1-Flash-1214",
	}
	for _, model := range flashModels {
		cnyCost, ok := catalog.EstimateChatCostWithInferenceProvider("deepseek_cn", model, usage)
		if !ok || cnyCost == nil || cnyCost.Currency != "CNY" {
			t.Fatalf("deepseek_cn %s: expected CNY cost, got %#v (ok=%v)", model, cnyCost, ok)
		}
		assertNearlyEqual(t, cnyCost.Input, 600*1.00/1_000_000)
		assertNearlyEqual(t, cnyCost.CachedInput, 400*0.02/1_000_000)
		assertNearlyEqual(t, cnyCost.Output, 200*4.00/1_000_000)

		for _, provider := range []string{"", "deepseek"} {
			usdCost, ok := catalog.EstimateChatCostWithInferenceProvider(provider, model, usage)
			if !ok || usdCost == nil || usdCost.Currency != "USD" {
				t.Fatalf("%q %s: expected USD cost, got %#v (ok=%v)", provider, model, usdCost, ok)
			}
			assertNearlyEqual(t, usdCost.Input, 600*0.15/1_000_000)
			assertNearlyEqual(t, usdCost.CachedInput, 400*0.003/1_000_000)
			assertNearlyEqual(t, usdCost.Output, 200*0.60/1_000_000)
		}
	}

	// deepseek-v4-pro CNY vs USD.
	proCNY, ok := catalog.EstimateChatCostWithInferenceProvider("deepseek_cn", "deepseek-v4-pro", usage)
	if !ok || proCNY == nil || proCNY.Currency != "CNY" {
		t.Fatalf("deepseek_cn deepseek-v4-pro: expected CNY cost, got %#v", proCNY)
	}
	assertNearlyEqual(t, proCNY.Input, 600*4.50/1_000_000)
	assertNearlyEqual(t, proCNY.CachedInput, 400*0.15/1_000_000)
	assertNearlyEqual(t, proCNY.Output, 200*13.50/1_000_000)

	// Peak rates on deepseek_cn.
	for _, tt := range []struct {
		model          string
		in, cache, out float64
	}{
		{"deepseek-flash", 2.00, 0.04, 8.00},
		{"deepseek-v4-pro", 9.00, 0.30, 27.00},
	} {
		rule := catalog.findChatPricingRuleWithInferenceProvider("deepseek_cn", tt.model)
		if rule == nil || rule.PeakRates == nil || rule.PeakRates.CachedInputPerMillion == nil {
			t.Fatalf("missing deepseek_cn peak rates for %s: %#v", tt.model, rule)
		}
		assertNearlyEqual(t, rule.PeakRates.InputPerMillion, tt.in)
		assertNearlyEqual(t, *rule.PeakRates.CachedInputPerMillion, tt.cache)
		assertNearlyEqual(t, rule.PeakRates.OutputPerMillion, tt.out)
	}

	// Retired names remain unpriced under deepseek_cn as well.
	for _, retired := range []string{"deepseek-chat", "deepseek-reasoner"} {
		if cost, ok := catalog.EstimateChatCostWithInferenceProvider("deepseek_cn", retired, usage); ok || cost != nil {
			t.Fatalf("expected retired %s to stay unpriced under deepseek_cn, got %#v", retired, cost)
		}
	}
}

func TestClientDeepSeekChinaRouteAndAnthropicCompatibility(t *testing.T) {
	var lastBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastBody = nil
		_ = json.NewDecoder(r.Body).Decode(&lastBody)
		switch r.URL.Path {
		case "/chat/completions":
			stream, _ := lastBody["stream"].(bool)
			model, _ := lastBody["model"].(string)
			if stream {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprintf(w, "data: %s\n\n", `{"id":"1","object":"chat.completion.chunk","created":0,"model":"`+model+`","choices":[{"index":0,"delta":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1000,"completion_tokens":200,"total_tokens":1200,"prompt_tokens_details":{"cached_tokens":400}}}`)
				fmt.Fprint(w, "data: [DONE]\n\n")
				return
			}
			w.Header().Set("Content-Type", "application/json")
			// If Evaluate emulation sent its system prompt, return valid JSON judgment.
			rawJSON, _ := json.Marshal(lastBody["messages"])
			if strings.Contains(string(rawJSON), "Evaluate the questions below") {
				fmt.Fprintf(w, `{"id":"1","object":"chat.completion","created":0,"model":%q,"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"{\"q\":true}"}}],"usage":{"prompt_tokens":1000,"completion_tokens":200,"total_tokens":1200,"prompt_tokens_details":{"cached_tokens":400}}}`, model)
				return
			}
			fmt.Fprintf(w, `{"id":"1","object":"chat.completion","created":0,"model":%q,"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":1000,"completion_tokens":200,"total_tokens":1200,"prompt_tokens_details":{"cached_tokens":400}}}`, model)
		case "/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"deepseek-flash","object":"model","owned_by":"deepseek"}]}`))
		case "/v1/responses":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"resp_1","object":"response","status":"completed","model":"deepseek-flash","output":[{"id":"msg_1","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":1000,"output_tokens":200,"total_tokens":1200,"input_tokens_details":{"cached_tokens":400}}}`))
		case "/anthropic/v1/messages":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"msg_1","type":"message","role":"assistant","model":"deepseek-flash","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":600,"cache_read_input_tokens":400,"output_tokens":200}}`))
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	origTransport := http.DefaultTransport
	t.Cleanup(func() {
		http.DefaultTransport = origTransport
	})
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		target := strings.TrimPrefix(server.URL, "http://")
		clone := req.Clone(req.Context())
		clone.URL.Scheme = "http"
		clone.URL.Host = target
		return origTransport.RoundTrip(clone)
	})

	client := New(Config{
		Provider:         "deepseek_cn",
		OpenAIAPIKey:     "k",
		OpenAIAPIBase:    "https://api.deepseek.com/v1",
		OpenAIModel:      "deepseek-flash",
		AnthropicAPIKey:  "k",
		AnthropicAPIBase: "https://api.deepseek.com/anthropic/v1",
	})
	ctx := context.Background()

	if view := client.GetConfig(); view.Provider != "deepseek_cn" || view.APIBase != "https://api.deepseek.com" || view.Model != "deepseek-flash" {
		t.Fatalf("unexpected GetConfig view: %#v", view)
	}
	if client.SupportsCountTokens("") || client.SupportsCountTokens("deepseek_cn") {
		t.Fatal("deepseek_cn should not report local CountTokens support")
	}
	models, err := client.ListModels(ctx, "deepseek_cn")
	if err != nil || len(models) != 1 || models[0].ID != "deepseek-flash" {
		t.Fatalf("ListModels(deepseek_cn): models=%#v err=%v", models, err)
	}

	const wantCNY = (600*1.00 + 400*0.02 + 200*4.00) / 1_000_000  // 0.001408 CNY
	const wantUSD = (600*0.15 + 400*0.003 + 200*0.60) / 1_000_000 // 0.0002112 USD

	// Blocking & streaming on Provider: "deepseek_cn" default to CNY.
	resp, err := client.Chat(ctx, WithMessages(User("hi")))
	if err != nil || resp.Usage.Cost == nil || resp.Usage.Cost.Currency != "CNY" {
		t.Fatalf("deepseek_cn blocking: err=%v cost=%#v", err, resp.Usage.Cost)
	}
	assertNearlyEqual(t, resp.Usage.Cost.Total, wantCNY)

	var streamCost *UsageCost
	resp, err = client.Chat(ctx, WithMessages(User("hi")), WithOnStream(func(ev StreamEvent) error {
		if ev.Done && ev.Usage != nil {
			streamCost = ev.Usage.Cost
		}
		return nil
	}))
	if err != nil || streamCost == nil || streamCost.Currency != "CNY" {
		t.Fatalf("deepseek_cn stream: err=%v streamCost=%#v", err, streamCost)
	}
	assertNearlyEqual(t, streamCost.Total, wantCNY)

	// Explicit WithInferenceProvider("deepseek") on deepseek_cn selects USD, and
	// WithInferenceProvider("deepseek_cn") on deepseek / openai_resp / anthropic selects CNY.
	resp, err = client.Chat(ctx, WithInferenceProvider("deepseek"), WithMessages(User("hi")))
	if err != nil || resp.Usage.Cost == nil || resp.Usage.Cost.Currency != "USD" {
		t.Fatalf("deepseek_cn -> USD override: err=%v cost=%#v", err, resp.Usage.Cost)
	}
	assertNearlyEqual(t, resp.Usage.Cost.Total, wantUSD)

	for _, provider := range []string{"deepseek", "openai_resp", "anthropic"} {
		resp, err = client.Chat(ctx, WithProvider(provider), WithModel("deepseek-flash"), WithMessages(User("hi")))
		if err != nil || resp.Usage.Cost == nil || resp.Usage.Cost.Currency != "USD" {
			t.Fatalf("%s default USD: err=%v cost=%#v", provider, err, resp.Usage.Cost)
		}
		resp, err = client.Chat(ctx, WithProvider(provider), WithModel("deepseek-flash"), WithInferenceProvider("deepseek_cn"), WithMessages(User("hi")))
		if err != nil || resp.Usage.Cost == nil || resp.Usage.Cost.Currency != "CNY" {
			t.Fatalf("%s deepseek_cn CNY: err=%v cost=%#v", provider, err, resp.Usage.Cost)
		}
		assertNearlyEqual(t, resp.Usage.Cost.Total, wantCNY)
	}

	// Emulated Evaluate on deepseek_cn prices in CNY.
	evalRes, err := client.Evaluate(ctx, evaluate.Request{
		Provider:      "deepseek_cn",
		Model:         "deepseek-flash",
		EmulationMode: evaluate.EmulationForce,
		State:         "hello",
		Questions: map[string]evaluate.Question{
			"q": {Kind: evaluate.Boolean, Instructions: "Is this a greeting?"},
		},
	})
	if err != nil || evalRes.Usage == nil || evalRes.Usage.Cost == nil || evalRes.Usage.Cost.Currency != "CNY" {
		t.Fatalf("Evaluate(deepseek_cn): err=%v usage=%#v", err, evalRes.Usage)
	}
	assertNearlyEqual(t, evalRes.Usage.Cost.Total, wantCNY)

	// DeepSeek on Anthropic route: effort none -> thinking.type=disabled (no output_config);
	// effort high + ReasoningDetails -> thinking.type=enabled + output_config.effort=high;
	// manual budget and conflicting thinking_type=disabled + effort high are rejected.
	if _, err := client.Chat(ctx, WithProvider("anthropic"), WithModel("deepseek-flash"), WithReasoningEffort(ReasoningEffortNone), WithMessages(User("hi"))); err != nil {
		t.Fatalf("anthropic deepseek-flash effort none: %v", err)
	}
	thinking, _ := lastBody["thinking"].(map[string]any)
	if thinking["type"] != "disabled" || lastBody["output_config"] != nil {
		t.Fatalf("expected thinking.type=disabled and no output_config, got %#v", lastBody)
	}

	if _, err := client.Chat(ctx, WithProvider("anthropic"), WithModel("deepseek-v4.1-flash-1214"), WithReasoningEffort(ReasoningEffortHigh), WithReasoningDetails(), WithMessages(User("hi"))); err != nil {
		t.Fatalf("anthropic deepseek-v4.1-flash-1214 effort high: %v", err)
	}
	thinking, _ = lastBody["thinking"].(map[string]any)
	outCfg, _ := lastBody["output_config"].(map[string]any)
	if thinking["type"] != "enabled" || thinking["display"] != nil || outCfg["effort"] != "high" {
		t.Fatalf("unexpected anthropic deepseek thinking body: %#v", lastBody)
	}

	if _, err := client.Chat(ctx, WithProvider("anthropic"), WithModel("deepseek-flash"), WithReasoningBudgetTokens(2048), WithMessages(User("hi"))); err == nil {
		t.Fatal("expected manual reasoning budget rejection on anthropic deepseek-flash")
	}
	if _, err := client.Chat(ctx, WithProvider("anthropic"), WithModel("deepseek-flash"), WithReasoningEffort(ReasoningEffortHigh), WithAnthropicOptions(JSONMap{"thinking_type": "disabled"}), WithMessages(User("hi"))); err == nil {
		t.Fatal("expected conflict error for effort high + thinking_type=disabled on anthropic deepseek-flash")
	}
}
