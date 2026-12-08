package uniai

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/quailyquaily/uniai/chat"
)

// Volcengine Ark doubao-* IDs have only CNY prices, so the USD-only default
// catalog must leave them unpriced (no currency conversion).
var arkVolcengineModels = []string{
	"doubao-seed-evolving", "doubao-seed-2-1-pro-260915", "doubao-seed-2-1-lite-260915",
	"doubao-seed-2-1-turbo-260628", "doubao-seed-2-1-pro-260628", "doubao-seed-2-0-pro-260215",
	"doubao-seed-2-0-lite-260428", "doubao-seed-2-0-mini-260428", "doubao-seed-character-260628",
	"doubao-seed-character-251128", "doubao-seed-translation-250915",
}

func TestDefaultPricingCatalogLeavesVolcengineDoubaoUnpriced(t *testing.T) {
	catalog := DefaultPricingCatalog()
	usage := Usage{InputTokens: 1000, OutputTokens: 100, TotalTokens: 1100}
	for _, model := range arkVolcengineModels {
		for _, provider := range []string{"", "ark"} {
			if cost, ok := catalog.EstimateChatCostWithInferenceProvider(provider, model, usage); ok {
				t.Errorf("%s/%s: unexpected default price %#v", provider, model, cost)
			}
		}
	}
}

// BytePlus ModelArk standard USD rates per million tokens,
// https://docs.byteplus.com/en/docs/modelark/model-pricing (checked
// 2026-12-08). The tier boundary is 128K = 131072 input tokens, inclusive.
func TestDefaultPricingCatalogBytePlusSeedRates(t *testing.T) {
	type rates struct{ in, cached, out float64 }
	catalog := DefaultPricingCatalog()
	for _, tt := range []struct {
		model     string
		low, high rates
	}{
		{"seed-2-0-lite-260428", rates{0.25, 0.05, 2.00}, rates{0.50, 0.10, 4.00}},
		{"seed-2-0-mini-260428", rates{0.10, 0.02, 0.40}, rates{0.20, 0.04, 0.80}},
		{"seed-2-0-pro-260328", rates{0.50, 0.10, 3.00}, rates{1.00, 0.20, 6.00}},
		{"seed-2-0-code-preview-260328", rates{0.50, 0.10, 3.00}, rates{1.00, 0.20, 6.00}},
		// A single [0, 256K] tier.
		{"dola-seed-2-1-turbo-260628", rates{0.50, 0.10, 2.50}, rates{0.50, 0.10, 2.50}},
	} {
		for _, c := range []struct {
			input int
			want  rates
		}{
			{1000, tt.low}, {131071, tt.low}, {131072, tt.low}, {131073, tt.high}, {262144, tt.high},
		} {
			for _, provider := range []string{"ark", ""} {
				t.Run(fmt.Sprintf("%s/%q/%d", tt.model, provider, c.input), func(t *testing.T) {
					cost, ok := catalog.EstimateChatCostWithInferenceProvider(provider, tt.model, Usage{
						InputTokens: c.input, OutputTokens: 200, TotalTokens: c.input + 200,
						Cache: UsageCache{CachedInputTokens: 500},
					})
					if !ok {
						t.Fatal("expected a default price")
					}
					assertNearlyEqual(t, cost.Input, float64(c.input-500)*c.want.in/1_000_000)
					assertNearlyEqual(t, cost.CachedInput, 500*c.want.cached/1_000_000)
					assertNearlyEqual(t, cost.Output, 200*c.want.out/1_000_000)
				})
			}
		}
	}
}

// arkTierPricingYAML has the shape of an Ark override: input-length tiers under
// inference_provider ark. The rates are placeholders for the test only.
const arkTierPricingYAML = `
chat:
  - inference_provider: ark
    model: doubao-seed-2-1-pro-260915
    tiers:
      - max_input_tokens: 32768
        input_usd_per_million: 1
        cached_input_usd_per_million: 0.1
        output_usd_per_million: 10
      - max_input_tokens: 131072
        input_usd_per_million: 2
        cached_input_usd_per_million: 0.2
        output_usd_per_million: 20
      - input_usd_per_million: 3
        cached_input_usd_per_million: 0.3
        output_usd_per_million: 30
`

func TestArkPricingOverrideTierBoundaries(t *testing.T) {
	catalog, err := ParsePricingYAML([]byte(arkTierPricingYAML))
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		input                 int
		inRate, cached, outRt float64
	}{
		{32767, 1, 0.1, 10}, {32768, 1, 0.1, 10}, {32769, 2, 0.2, 20},
		{131071, 2, 0.2, 20}, {131072, 2, 0.2, 20}, {131073, 3, 0.3, 30},
	} {
		for _, provider := range []string{"ark", ""} {
			t.Run(fmt.Sprintf("%q/%d", provider, tt.input), func(t *testing.T) {
				cost, ok := catalog.EstimateChatCostWithInferenceProvider(provider, "doubao-seed-2-1-pro-260915", Usage{
					InputTokens: tt.input, OutputTokens: 100, TotalTokens: tt.input + 100,
					Cache: UsageCache{CachedInputTokens: 1000},
				})
				if !ok {
					t.Fatal("expected tiered cost estimate")
				}
				assertNearlyEqual(t, cost.Input, float64(tt.input-1000)*tt.inRate/1_000_000)
				assertNearlyEqual(t, cost.CachedInput, 1000*tt.cached/1_000_000)
				assertNearlyEqual(t, cost.Output, 100*tt.outRt/1_000_000)
			})
		}
	}
	// The ark provider hint keeps matching inside ark entries.
	if _, ok := catalog.EstimateChatCostWithInferenceProvider("ark", "gpt-6-sol", Usage{InputTokens: 1, OutputTokens: 1}); ok {
		t.Fatal("ark hint matched a model outside the ark entries")
	}
}

// client.Chat on the ark provider prices by model name, so an ark override
// applies without an explicit inference provider hint.
func TestClientChatArkUsesPricingOverride(t *testing.T) {
	catalog, err := ParsePricingYAML([]byte(arkTierPricingYAML))
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"x","object":"chat.completion","created":0,"model":"doubao-seed-2-1-pro-260915",
			"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}],
			"usage":{"prompt_tokens":40000,"completion_tokens":100,"total_tokens":40100,"prompt_tokens_details":{"cached_tokens":1000}}}`))
	}))
	defer server.Close()

	client := New(Config{Provider: "doubao", OpenAIAPIKey: "k", OpenAIAPIBase: server.URL + "/api/v3", OpenAIModel: "doubao-seed-2-1-pro-260915", Pricing: catalog})
	resp, err := client.Chat(context.Background(), chat.WithMessages(chat.User("hi")))
	if err != nil {
		t.Fatal(err)
	}
	if resp.Usage.Cost == nil {
		t.Fatal("expected a cost from the ark override")
	}
	// 40,000 input tokens fall in the second tier.
	assertNearlyEqual(t, resp.Usage.Cost.Input, 39000*2.0/1_000_000)
	assertNearlyEqual(t, resp.Usage.Cost.CachedInput, 1000*0.2/1_000_000)
	assertNearlyEqual(t, resp.Usage.Cost.Output, 100*20.0/1_000_000)
}

// The default catalog holds BytePlus standard rates only, so an ark request
// on another service tier (requested or returned) gets no estimate.
func TestClientChatArkSkipsEstimateOffStandardTier(t *testing.T) {
	for _, tt := range []struct {
		name, requestTier, responseTier string
		stream, wantCost                bool
	}{
		{"standard", "", "default", false, true},
		{"auto", "auto", "default", false, true},
		{"requested fast", "fast", "fast", false, false},
		{"requested flex", "flex", "default", false, false},
		{"returned fast", "", "fast", false, false},
		{"streamed standard", "", "default", true, true},
		{"streamed fast", "fast", "fast", true, false},
		{"streamed returned fast", "", "fast", true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				usage := `"usage":{"prompt_tokens":1000,"completion_tokens":100,"total_tokens":1100}`
				if tt.stream {
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprintf(w, "data: %s\n\n", `{"id":"x","object":"chat.completion.chunk","created":0,"model":"seed-2-0-lite-260428","service_tier":"`+tt.responseTier+`","choices":[{"index":0,"delta":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
					fmt.Fprintf(w, "data: %s\n\n", `{"id":"x","object":"chat.completion.chunk","created":0,"model":"seed-2-0-lite-260428","service_tier":"`+tt.responseTier+`","choices":[],`+usage+`}`)
					fmt.Fprint(w, "data: [DONE]\n\n")
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"x","object":"chat.completion","created":0,"model":"seed-2-0-lite-260428","service_tier":"` + tt.responseTier + `",
					"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}],` + usage + `}`))
			}))
			defer server.Close()

			client := New(Config{Provider: "ark", OpenAIAPIKey: "k", OpenAIAPIBase: server.URL + "/api/v3", OpenAIModel: "seed-2-0-lite-260428", Pricing: DefaultPricingCatalog()})
			opts := []chat.Option{chat.WithMessages(chat.User("hi"))}
			if tt.requestTier != "" {
				opts = append(opts, chat.WithOpenAIOptions(map[string]any{"service_tier": tt.requestTier}))
			}
			var doneUsage *chat.Usage
			if tt.stream {
				opts = append(opts, chat.WithOnStream(func(ev chat.StreamEvent) error {
					if ev.Done {
						doneUsage = ev.Usage
					}
					return nil
				}))
			}
			resp, err := client.Chat(context.Background(), opts...)
			if err != nil {
				t.Fatal(err)
			}
			// Both the done event and the final result are checked, so a
			// failure reports each one.
			if tt.stream {
				if doneUsage == nil {
					t.Error("no usage on the done event")
				} else if got := doneUsage.Cost != nil; got != tt.wantCost {
					t.Errorf("done event cost present = %v, want %v (%#v)", got, tt.wantCost, doneUsage.Cost)
				}
			}
			if got := resp.Usage.Cost != nil; got != tt.wantCost {
				t.Fatalf("result cost present = %v, want %v (%#v)", got, tt.wantCost, resp.Usage.Cost)
			}
			if tt.wantCost {
				// 1,000 uncached input and 100 output tokens at $0.25 / $2.00 per million.
				assertNearlyEqual(t, resp.Usage.Cost.Total, 0.00045)
			}
		})
	}
}

// Forced tool emulation prices each internal request, so each one is checked
// for the service tier: on fast, the emulated tool call has no estimate.
func TestClientChatArkEmulationSkipsEstimateOffStandardTier(t *testing.T) {
	for _, tt := range []struct {
		name, requestTier, responseTier string
		wantCost                        bool
	}{
		{"standard", "", "default", true},
		{"requested fast", "fast", "fast", false},
		{"returned fast", "", "fast", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				decision, _ := json.Marshal("JSON_BEGIN\n{\"tools\":[{\"tool\":\"get_weather\",\"arguments\":{}}]}\nJSON_END")
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"id":"x","object":"chat.completion","created":0,"model":"seed-2-0-lite-260428","service_tier":%q,
					"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":%s}}],
					"usage":{"prompt_tokens":1000,"completion_tokens":100,"total_tokens":1100}}`, tt.responseTier, decision)
			}))
			defer server.Close()

			client := New(Config{Provider: "ark", OpenAIAPIKey: "k", OpenAIAPIBase: server.URL + "/api/v3", OpenAIModel: "seed-2-0-lite-260428", Pricing: DefaultPricingCatalog()})
			opts := []chat.Option{
				chat.WithMessages(chat.User("weather?")),
				chat.WithTools([]chat.Tool{chat.FunctionTool("get_weather", "", []byte(`{"type":"object"}`))}),
				chat.WithToolsEmulationMode(chat.ToolsEmulationForce),
			}
			if tt.requestTier != "" {
				opts = append(opts, chat.WithOpenAIOptions(map[string]any{"service_tier": tt.requestTier}))
			}
			resp, err := client.Chat(context.Background(), opts...)
			if err != nil {
				t.Fatal(err)
			}
			if len(resp.ToolCalls) != 1 {
				t.Fatalf("tool calls: %#v", resp.ToolCalls)
			}
			if got := resp.Usage.Cost != nil; got != tt.wantCost {
				t.Fatalf("cost present = %v, want %v (%#v)", got, tt.wantCost, resp.Usage.Cost)
			}
			if tt.wantCost {
				assertNearlyEqual(t, resp.Usage.Cost.Total, 0.00045)
			}
		})
	}
}
