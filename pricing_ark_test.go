package uniai

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/quailyquaily/uniai/chat"
)

var arkOwnerModels = []string{
	"doubao-seed-2-1-pro-260915", "doubao-seed-2-1-lite-260915", "doubao-seed-2-1-turbo-260628",
	"doubao-seed-2-1-pro-260628", "doubao-seed-2-0-pro-260215", "doubao-seed-2-0-lite-260428",
	"doubao-seed-2-0-mini-260428", "doubao-seed-character-260628", "doubao-seed-character-251128",
	"doubao-seed-translation-250915",
}

// No official BytePlus USD price could be confirmed, so the default catalog
// must not estimate Ark Seed costs (and must not convert CNY prices).
func TestDefaultPricingCatalogLeavesArkSeedUnpriced(t *testing.T) {
	catalog := DefaultPricingCatalog()
	usage := Usage{InputTokens: 1000, OutputTokens: 100, TotalTokens: 1100}
	for _, model := range arkOwnerModels {
		for _, provider := range []string{"", "ark"} {
			if cost, ok := catalog.EstimateChatCostWithInferenceProvider(provider, model, usage); ok {
				t.Errorf("%s/%s: unexpected default price %#v", provider, model, cost)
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
