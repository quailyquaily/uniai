package uniai

import (
	"math"
	"os"
	"strings"
	"testing"

	"github.com/quailyquaily/uniai/chat"
	imagepkg "github.com/quailyquaily/uniai/image"
)

func TestParsePricingYAML(t *testing.T) {
	catalog, err := ParsePricingYAML([]byte(`
pricing_references:
  inference_providers:
    openai: https://platform.openai.com/docs/pricing/
chat:
  - inference_provider: openai
    model: gpt-5.2
    aliases:
      - gpt-5.2-20260401
    input_usd_per_million: 1.25
    output_usd_per_million: 10
    cached_input_usd_per_million: 0.125
image:
  - inference_provider: openai
    model: gpt-image-2
    aliases:
      - gpt-image-2-20260421
    text_input_usd_per_million: 5
    cached_text_input_usd_per_million: 1.25
    image_input_usd_per_million: 8
    cached_image_input_usd_per_million: 2
    output_usd_per_million: 30
`))
	if err != nil {
		t.Fatalf("parse pricing yaml: %v", err)
	}
	if len(catalog.Chat) != 1 {
		t.Fatalf("unexpected chat rule count: %d", len(catalog.Chat))
	}
	rule := catalog.Chat[0]
	if rule.InferenceProvider != "openai" || rule.Model != "gpt-5.2" {
		t.Fatalf("unexpected rule: %#v", rule)
	}
	if len(rule.Aliases) != 1 || rule.Aliases[0] != "gpt-5.2-20260401" {
		t.Fatalf("unexpected aliases: %#v", rule.Aliases)
	}
	if rule.CachedInputUSDPerMillion == nil || *rule.CachedInputUSDPerMillion != 0.125 {
		t.Fatalf("unexpected cached input price: %#v", rule.CachedInputUSDPerMillion)
	}
	if len(rule.Tiers) != 0 {
		t.Fatalf("unexpected tiers: %#v", rule.Tiers)
	}
	if len(catalog.Image) != 1 {
		t.Fatalf("unexpected image rule count: %d", len(catalog.Image))
	}
	imageRule := catalog.Image[0]
	if imageRule.InferenceProvider != "openai" || imageRule.Model != "gpt-image-2" {
		t.Fatalf("unexpected image rule: %#v", imageRule)
	}
	if len(imageRule.Aliases) != 1 || imageRule.Aliases[0] != "gpt-image-2-20260421" {
		t.Fatalf("unexpected image aliases: %#v", imageRule.Aliases)
	}
	if imageRule.CachedTextInputUSDPerMillion == nil || *imageRule.CachedTextInputUSDPerMillion != 1.25 {
		t.Fatalf("unexpected cached text input price: %#v", imageRule.CachedTextInputUSDPerMillion)
	}
	if imageRule.CachedImageInputUSDPerMillion == nil || *imageRule.CachedImageInputUSDPerMillion != 2 {
		t.Fatalf("unexpected cached image input price: %#v", imageRule.CachedImageInputUSDPerMillion)
	}
}

func TestParsePricingYAMLWithTiers(t *testing.T) {
	catalog, err := ParsePricingYAML([]byte(`
chat:
  - inference_provider: openai
    model: gpt-5.4
    tiers:
      - max_input_tokens: 270000
        input_usd_per_million: 2.5
        cached_input_usd_per_million: 0.25
        output_usd_per_million: 15
      - input_usd_per_million: 5
        cached_input_usd_per_million: 0.5
        output_usd_per_million: 22.5
`))
	if err != nil {
		t.Fatalf("parse pricing yaml: %v", err)
	}
	if len(catalog.Chat) != 1 {
		t.Fatalf("unexpected chat rule count: %d", len(catalog.Chat))
	}
	rule := catalog.Chat[0]
	if len(rule.Tiers) != 2 {
		t.Fatalf("unexpected tier count: %#v", rule.Tiers)
	}
	if rule.Tiers[0].MaxInputTokens == nil || *rule.Tiers[0].MaxInputTokens != 270000 {
		t.Fatalf("unexpected first tier max_input_tokens: %#v", rule.Tiers[0].MaxInputTokens)
	}
	if rule.Tiers[1].MaxInputTokens != nil {
		t.Fatalf("unexpected second tier max_input_tokens: %#v", rule.Tiers[1].MaxInputTokens)
	}
}

func TestParsePricingYAMLWithPeakRates(t *testing.T) {
	catalog, err := ParsePricingYAML([]byte(`
chat:
  - inference_provider: deepseek
    model: deepseek-v4-flash
    input_usd_per_million: 0.22
    cached_input_usd_per_million: 0.007
    output_usd_per_million: 0.66
    peak_rates:
      input_usd_per_million: 0.44
      cached_input_usd_per_million: 0.014
      output_usd_per_million: 1.32
`))
	if err != nil {
		t.Fatalf("parse pricing yaml: %v", err)
	}

	peakRates := catalog.Chat[0].PeakRates
	if peakRates == nil {
		t.Fatal("expected peak rates")
	}
	if peakRates.InputUSDPerMillion != 0.44 || peakRates.OutputUSDPerMillion != 1.32 {
		t.Fatalf("unexpected peak rates: %#v", peakRates)
	}
	if peakRates.CachedInputUSDPerMillion == nil || *peakRates.CachedInputUSDPerMillion != 0.014 {
		t.Fatalf("unexpected peak cached-input rate: %#v", peakRates.CachedInputUSDPerMillion)
	}
}

func TestPricingCatalogEstimateChatCost(t *testing.T) {
	catalog := &PricingCatalog{
		Chat: []ChatPricingRule{
			{
				InferenceProvider:        "openai",
				Model:                    "gpt-5.2",
				InputUSDPerMillion:       1.25,
				OutputUSDPerMillion:      10,
				CachedInputUSDPerMillion: float64Ptr(0.125),
				Aliases:                  []string{"gpt-5.2-20260401"},
			},
		},
	}

	cost, ok := catalog.EstimateChatCost("gpt-5.2-20260401", Usage{
		InputTokens:  100,
		OutputTokens: 25,
		TotalTokens:  125,
		Cache: UsageCache{
			CachedInputTokens: 40,
		},
	})
	if !ok {
		t.Fatal("expected cost estimate")
	}
	assertNearlyEqual(t, cost.Input, 0.000075)
	assertNearlyEqual(t, cost.CachedInput, 0.000005)
	assertNearlyEqual(t, cost.Output, 0.00025)
	assertNearlyEqual(t, cost.Total, 0.00033)
}

func TestPricingCatalogEstimateImageCost(t *testing.T) {
	catalog := &PricingCatalog{
		Image: []ImagePricingRule{
			{
				InferenceProvider:       "openai",
				Model:                   "gpt-image-2",
				Aliases:                 []string{"gpt-image-2-20260421"},
				TextInputUSDPerMillion:  5,
				ImageInputUSDPerMillion: 8,
				OutputUSDPerMillion:     30,
			},
		},
	}

	cost, ok := catalog.EstimateImageCost("gpt-image-2-20260421", imagepkg.CreateImageUsage{
		InputTokens:      15,
		InputTextTokens:  10,
		InputImageTokens: 5,
		OutputTokens:     196,
		TotalTokens:      211,
	})
	if !ok {
		t.Fatal("expected image cost estimate")
	}

	assertNearlyEqual(t, cost.Input, (10*5.00+5*8.00)/1_000_000)
	assertNearlyEqual(t, cost.Output, 196*30.00/1_000_000)
	assertNearlyEqual(t, cost.Total, 0.00597)
}

func TestPricingCatalogEstimateImageCostWithCachedInputs(t *testing.T) {
	catalog := &PricingCatalog{
		Image: []ImagePricingRule{
			{
				InferenceProvider:             "openai",
				Model:                         "gpt-image-2",
				TextInputUSDPerMillion:        5,
				ImageInputUSDPerMillion:       8,
				CachedTextInputUSDPerMillion:  float64Ptr(1.25),
				CachedImageInputUSDPerMillion: float64Ptr(2),
				OutputUSDPerMillion:           30,
			},
		},
	}

	cost, ok := catalog.EstimateImageCost("gpt-image-2", imagepkg.CreateImageUsage{
		InputTokens:       15,
		InputTextTokens:   10,
		InputImageTokens:  5,
		CachedTextTokens:  4,
		CachedImageTokens: 2,
		OutputTokens:      196,
		TotalTokens:       211,
	})
	if !ok {
		t.Fatal("expected image cost estimate")
	}

	assertNearlyEqual(t, cost.Input, (6*5.00+3*8.00)/1_000_000)
	assertNearlyEqual(t, cost.CachedInput, (4*1.25+2*2.00)/1_000_000)
	assertNearlyEqual(t, cost.Output, 196*30.00/1_000_000)
	assertNearlyEqual(t, cost.Total, 0.005943)
}

func TestPricingCatalogEstimateImageCostTreatsUnsplitInputAsText(t *testing.T) {
	catalog := &PricingCatalog{
		Image: []ImagePricingRule{
			{
				InferenceProvider:      "openai",
				Model:                  "gpt-image-2",
				TextInputUSDPerMillion: 5,
				OutputUSDPerMillion:    30,
			},
		},
	}

	cost, ok := catalog.EstimateImageCost("gpt-image-2", imagepkg.CreateImageUsage{
		InputTokens:  10,
		OutputTokens: 196,
		TotalTokens:  206,
	})
	if !ok {
		t.Fatal("expected image cost estimate")
	}

	assertNearlyEqual(t, cost.Input, 10*5.00/1_000_000)
	assertNearlyEqual(t, cost.Output, 196*30.00/1_000_000)
	assertNearlyEqual(t, cost.Total, 0.00593)
}

func TestPricingCatalogEstimateImageCostPreservesOutputBreakdownFallbacks(t *testing.T) {
	catalog := &PricingCatalog{
		Image: []ImagePricingRule{
			{
				Model:                   "gemini-image",
				OutputUSDPerMillion:     20,
				TextOutputUSDPerMillion: float64Ptr(2),
			},
		},
	}
	tests := []struct {
		name       string
		usage      imagepkg.CreateImageUsage
		wantOutput float64
	}{
		{
			name: "unclassified output uses image rate",
			usage: imagepkg.CreateImageUsage{
				OutputTokens:      100,
				OutputTextTokens:  10,
				OutputImageTokens: 70,
				ThoughtsTokens:    5,
			},
			wantOutput: (15*2 + 85*20) / 1_000_000.0,
		},
		{
			name: "details remain pricable without output total",
			usage: imagepkg.CreateImageUsage{
				OutputTextTokens:  10,
				OutputImageTokens: 80,
				ThoughtsTokens:    5,
			},
			wantOutput: (15*2 + 80*20) / 1_000_000.0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cost, ok := catalog.EstimateImageCost("gemini-image", tt.usage)
			if !ok {
				t.Fatal("expected image cost estimate")
			}
			assertNearlyEqual(t, cost.Output, tt.wantOutput)
			assertNearlyEqual(t, cost.Total, tt.wantOutput)
		})
	}
}

func TestPricingCatalogEstimateChatCostUsesShortTierAtBoundary(t *testing.T) {
	catalog := &PricingCatalog{
		Chat: []ChatPricingRule{
			{
				InferenceProvider: "openai",
				Model:             "gpt-5.4",
				Tiers: []ChatPricingTier{
					{
						MaxInputTokens:           intPtr(270000),
						InputUSDPerMillion:       2.50,
						CachedInputUSDPerMillion: float64Ptr(0.25),
						OutputUSDPerMillion:      15.00,
					},
					{
						InputUSDPerMillion:       5.00,
						CachedInputUSDPerMillion: float64Ptr(0.50),
						OutputUSDPerMillion:      22.50,
					},
				},
			},
		},
	}

	cost, ok := catalog.EstimateChatCost("gpt-5.4", Usage{
		InputTokens:  270000,
		OutputTokens: 1000,
		TotalTokens:  271000,
		Cache: UsageCache{
			CachedInputTokens: 1000,
		},
	})
	if !ok {
		t.Fatal("expected short-tier cost estimate")
	}
	assertNearlyEqual(t, cost.Input, 269000*2.50/1_000_000)
	assertNearlyEqual(t, cost.CachedInput, 1000*0.25/1_000_000)
	assertNearlyEqual(t, cost.Output, 1000*15.00/1_000_000)
	assertNearlyEqual(t, cost.Total, 0.68775)
}

func TestPricingCatalogEstimateChatCostUsesLongTierFromRawInputTokens(t *testing.T) {
	catalog := &PricingCatalog{
		Chat: []ChatPricingRule{
			{
				InferenceProvider: "openai",
				Model:             "gpt-5.4",
				Tiers: []ChatPricingTier{
					{
						MaxInputTokens:           intPtr(270000),
						InputUSDPerMillion:       2.50,
						CachedInputUSDPerMillion: float64Ptr(0.25),
						OutputUSDPerMillion:      15.00,
					},
					{
						InputUSDPerMillion:       5.00,
						CachedInputUSDPerMillion: float64Ptr(0.50),
						OutputUSDPerMillion:      22.50,
					},
				},
			},
		},
	}

	cost, ok := catalog.EstimateChatCost("gpt-5.4", Usage{
		InputTokens:  270001,
		OutputTokens: 1000,
		TotalTokens:  271001,
		Cache: UsageCache{
			CachedInputTokens: 1000,
		},
	})
	if !ok {
		t.Fatal("expected long-tier cost estimate")
	}
	assertNearlyEqual(t, cost.Input, 269001*5.00/1_000_000)
	assertNearlyEqual(t, cost.CachedInput, 1000*0.50/1_000_000)
	assertNearlyEqual(t, cost.Output, 1000*22.50/1_000_000)
	assertNearlyEqual(t, cost.Total, 1.368005)
}

func TestPricingCatalogEstimateChatCostWithInferenceProviderPrefersProviderMatch(t *testing.T) {
	catalog := &PricingCatalog{
		Chat: []ChatPricingRule{
			{
				InferenceProvider:   "openai",
				Model:               "gpt-5",
				InputUSDPerMillion:  1.25,
				OutputUSDPerMillion: 10,
			},
			{
				InferenceProvider:   "azure",
				Model:               "gpt-5",
				InputUSDPerMillion:  2.00,
				OutputUSDPerMillion: 12,
			},
		},
	}

	cost, ok := catalog.EstimateChatCostWithInferenceProvider("azure", "gpt-5", Usage{
		InputTokens:  100,
		OutputTokens: 25,
		TotalTokens:  125,
	})
	if !ok {
		t.Fatal("expected cost estimate")
	}
	assertNearlyEqual(t, cost.Input, 0.0002)
	assertNearlyEqual(t, cost.Output, 0.0003)
	assertNearlyEqual(t, cost.Total, 0.0005)
}

func TestPricingCatalogEstimateChatCostWithInferenceProviderFallsBackWhenProviderMissing(t *testing.T) {
	catalog := &PricingCatalog{
		Chat: []ChatPricingRule{
			{
				InferenceProvider:   "openai",
				Model:               "gpt-5",
				InputUSDPerMillion:  1.25,
				OutputUSDPerMillion: 10,
			},
		},
	}

	cost, ok := catalog.EstimateChatCostWithInferenceProvider("anthropic", "gpt-5", Usage{
		InputTokens:  100,
		OutputTokens: 25,
		TotalTokens:  125,
	})
	if !ok {
		t.Fatal("expected fallback cost estimate")
	}
	assertNearlyEqual(t, cost.Input, 0.000125)
	assertNearlyEqual(t, cost.Output, 0.00025)
	assertNearlyEqual(t, cost.Total, 0.000375)
}

func TestPricingCatalogValidateAllowsDuplicateModelNamesAcrossInferenceProviders(t *testing.T) {
	catalog := &PricingCatalog{
		Chat: []ChatPricingRule{
			{
				InferenceProvider:   "openai",
				Model:               "gpt-5",
				InputUSDPerMillion:  1.25,
				OutputUSDPerMillion: 10,
			},
			{
				InferenceProvider:   "azure",
				Model:               "gpt-5",
				InputUSDPerMillion:  2.00,
				OutputUSDPerMillion: 12,
			},
		},
	}

	if err := catalog.Validate(); err != nil {
		t.Fatalf("expected duplicate model names across inference providers to be valid: %v", err)
	}
}

func TestPricingCatalogEstimateChatCostNormalizesVendorPrefixedModelName(t *testing.T) {
	catalog := &PricingCatalog{
		Chat: []ChatPricingRule{
			{
				InferenceProvider:   "openai",
				Model:               "gpt-5",
				InputUSDPerMillion:  1.25,
				OutputUSDPerMillion: 10,
			},
		},
	}

	cost, ok := catalog.EstimateChatCost("ABC/gpt-5", Usage{
		InputTokens:  100,
		OutputTokens: 25,
		TotalTokens:  125,
	})
	if !ok {
		t.Fatal("expected vendor-prefixed model name to match")
	}
	assertNearlyEqual(t, cost.Input, 0.000125)
	assertNearlyEqual(t, cost.Output, 0.00025)
	assertNearlyEqual(t, cost.Total, 0.000375)
}

func TestPricingCatalogEstimateChatCostNormalizesNumericVersionDots(t *testing.T) {
	catalog := &PricingCatalog{
		Chat: []ChatPricingRule{
			{
				InferenceProvider:   "xai",
				Model:               "grok-4-1-fast-reasoning",
				InputUSDPerMillion:  0.20,
				OutputUSDPerMillion: 0.50,
			},
		},
	}

	cost, ok := catalog.EstimateChatCost("grok-4.1-fast-reasoning", Usage{
		InputTokens:  1000,
		OutputTokens: 300,
		TotalTokens:  1300,
	})
	if !ok {
		t.Fatal("expected numeric version dot model name to match")
	}
	assertNearlyEqual(t, cost.Input, 0.0002)
	assertNearlyEqual(t, cost.Output, 0.00015)
	assertNearlyEqual(t, cost.Total, 0.00035)
}

func TestPricingCatalogEstimateChatCostPrefersExactSlashModelMatch(t *testing.T) {
	catalog := &PricingCatalog{
		Chat: []ChatPricingRule{
			{
				InferenceProvider:   "openai",
				Model:               "gpt-oss-120b",
				InputUSDPerMillion:  9,
				OutputUSDPerMillion: 9,
			},
			{
				InferenceProvider:   "openai",
				Model:               "openai/gpt-oss-120b",
				InputUSDPerMillion:  0.15,
				OutputUSDPerMillion: 0.60,
			},
		},
	}

	cost, ok := catalog.EstimateChatCost("openai/gpt-oss-120b", Usage{
		InputTokens:  100,
		OutputTokens: 25,
		TotalTokens:  125,
	})
	if !ok {
		t.Fatal("expected exact slash model match")
	}
	assertNearlyEqual(t, cost.Input, 0.000015)
	assertNearlyEqual(t, cost.Output, 0.000015)
	assertNearlyEqual(t, cost.Total, 0.00003)
}

func TestPricingCatalogEstimateChatCostAnthropicCacheCreationDetails(t *testing.T) {
	catalog := &PricingCatalog{
		Chat: []ChatPricingRule{
			{
				InferenceProvider:               "anthropic",
				Model:                           "claude-sonnet-4-20250514",
				InputUSDPerMillion:              3,
				OutputUSDPerMillion:             15,
				CachedInputUSDPerMillion:        float64Ptr(0.30),
				CacheCreationInputUSDPerMillion: float64Ptr(3.75),
				CacheCreationInputDetailUSDPerMillion: map[string]float64{
					"ephemeral_5m_input_tokens": 3.75,
				},
			},
		},
	}

	cost, ok := catalog.EstimateChatCost("claude-sonnet-4-20250514", Usage{
		InputTokens:  160,
		OutputTokens: 10,
		TotalTokens:  170,
		Cache: UsageCache{
			CachedInputTokens:        80,
			CacheCreationInputTokens: 40,
			Details: map[string]int{
				"ephemeral_5m_input_tokens": 40,
			},
		},
	})
	if !ok {
		t.Fatal("expected cost estimate")
	}
	assertNearlyEqual(t, cost.Input, 0.00012)
	assertNearlyEqual(t, cost.CachedInput, 0.000024)
	assertNearlyEqual(t, cost.CacheCreationInput, 0.00015)
	assertNearlyEqual(t, cost.Output, 0.00015)
	assertNearlyEqual(t, cost.Total, 0.000444)
}

func TestPricingCatalogEstimateChatCostNoBuiltins(t *testing.T) {
	catalog := &PricingCatalog{}
	if _, ok := catalog.EstimateChatCost("gpt-5.2", Usage{
		InputTokens:  10,
		OutputTokens: 5,
		TotalTokens:  15,
	}); ok {
		t.Fatal("expected empty catalog to produce no cost")
	}
}

func TestDefaultPricingCatalog(t *testing.T) {
	catalog := DefaultPricingCatalog()
	if catalog == nil {
		t.Fatal("expected embedded default pricing catalog")
	}
	if !catalogHasRule(catalog, "gpt-5.5") {
		t.Fatal("expected embedded default pricing catalog to include gpt-5.5")
	}
	if !catalogHasRule(catalog, "gpt-5.6") {
		t.Fatal("expected embedded default pricing catalog to include gpt-5.6")
	}
	deepSeek := catalog.findChatPricingRule("deepseek-v4-flash")
	if deepSeek == nil || deepSeek.PeakRates == nil || deepSeek.PeakRates.CachedInputUSDPerMillion == nil {
		t.Fatal("expected embedded DeepSeek peak rates")
	}
	deepSeek.PeakRates.InputUSDPerMillion = 0
	*deepSeek.PeakRates.CachedInputUSDPerMillion = 0

	catalog.Chat = nil

	again := DefaultPricingCatalog()
	if again == nil {
		t.Fatal("expected cloned embedded default pricing catalog")
	}
	if !catalogHasRule(again, "gpt-5.5") {
		t.Fatal("expected embedded default pricing catalog clone to stay intact")
	}
	if !catalogHasRule(again, "gpt-5.6") {
		t.Fatal("expected embedded default pricing catalog clone to include gpt-5.6")
	}
	deepSeek = again.findChatPricingRule("deepseek-v4-flash")
	if deepSeek == nil || deepSeek.PeakRates == nil ||
		deepSeek.PeakRates.InputUSDPerMillion != 0.30 ||
		deepSeek.PeakRates.CachedInputUSDPerMillion == nil ||
		*deepSeek.PeakRates.CachedInputUSDPerMillion != 0.006 {
		t.Fatalf("expected embedded peak rates clone to stay intact: %#v", deepSeek)
	}
}

func TestParsePricingYAMLRejectsNonFinitePrices(t *testing.T) {
	_, err := ParsePricingYAML([]byte(`
chat:
  - inference_provider: openai
    model: gpt-5.4
    input_usd_per_million: .nan
    output_usd_per_million: 15
`))
	if err == nil {
		t.Fatal("expected non-finite price to be rejected")
	}
	if !strings.Contains(err.Error(), "finite number") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestPricingCatalogValidateRejectsNonFinitePointerAndDetailPrices(t *testing.T) {
	catalog := &PricingCatalog{
		Chat: []ChatPricingRule{
			{
				InferenceProvider:        "anthropic",
				Model:                    "claude-sonnet-4-6",
				InputUSDPerMillion:       3,
				OutputUSDPerMillion:      15,
				CachedInputUSDPerMillion: float64Ptr(math.Inf(1)),
				CacheCreationInputDetailUSDPerMillion: map[string]float64{
					"ephemeral_5m_input_tokens": math.NaN(),
				},
			},
		},
	}

	if err := catalog.Validate(); err == nil {
		t.Fatal("expected validation error for non-finite pricing")
	}
}

func TestPricingCatalogValidateRejectsMixedFlatRatesAndTiers(t *testing.T) {
	catalog := &PricingCatalog{
		Chat: []ChatPricingRule{
			{
				InferenceProvider:   "openai",
				Model:               "gpt-5.4",
				InputUSDPerMillion:  2.50,
				OutputUSDPerMillion: 15.00,
				Tiers: []ChatPricingTier{
					{
						MaxInputTokens:      intPtr(270000),
						InputUSDPerMillion:  2.50,
						OutputUSDPerMillion: 15.00,
					},
				},
			},
		},
	}

	if err := catalog.Validate(); err == nil {
		t.Fatal("expected validation error for mixed flat rates and tiers")
	}
}

func TestPricingCatalogValidateRejectsInvalidTierOrder(t *testing.T) {
	catalog := &PricingCatalog{
		Chat: []ChatPricingRule{
			{
				InferenceProvider: "openai",
				Model:             "gpt-5.4",
				Tiers: []ChatPricingTier{
					{
						MaxInputTokens:      intPtr(300000),
						InputUSDPerMillion:  2.50,
						OutputUSDPerMillion: 15.00,
					},
					{
						MaxInputTokens:      intPtr(270000),
						InputUSDPerMillion:  5.00,
						OutputUSDPerMillion: 22.50,
					},
				},
			},
		},
	}

	if err := catalog.Validate(); err == nil {
		t.Fatal("expected validation error for decreasing tier max_input_tokens")
	}
}

func TestPricingCatalogValidateRejectsInvalidPeakRates(t *testing.T) {
	catalog := &PricingCatalog{
		Chat: []ChatPricingRule{
			{
				Model:               "peak-priced-model",
				InputUSDPerMillion:  1,
				OutputUSDPerMillion: 2,
				PeakRates: &ChatPricingRates{
					InputUSDPerMillion:  -1,
					OutputUSDPerMillion: 4,
				},
			},
		},
	}

	err := catalog.Validate()
	if err == nil || !strings.Contains(err.Error(), "peak_rates.input_usd_per_million must be >= 0") {
		t.Fatalf("unexpected validation error: %v", err)
	}
}

func TestPricingCatalogEstimateChatCostWithoutUsageReturnsNoCost(t *testing.T) {
	catalog := &PricingCatalog{
		Chat: []ChatPricingRule{
			{
				InferenceProvider:   "openai",
				Model:               "gpt-5.2",
				InputUSDPerMillion:  1.25,
				OutputUSDPerMillion: 10,
			},
		},
	}

	if cost, ok := catalog.EstimateChatCost("gpt-5.2", Usage{}); ok || cost != nil {
		t.Fatalf("expected no cost for empty usage, got %#v ok=%v", cost, ok)
	}
}

func TestPricingCatalogEstimateChatCostNormalizesDetailRateKeysAtLookup(t *testing.T) {
	catalog, err := ParsePricingYAML([]byte(`
chat:
  - inference_provider: anthropic
    model: claude-sonnet-4-6
    input_usd_per_million: 3
    output_usd_per_million: 15
    cached_input_usd_per_million: 0.30
    cache_creation_input_usd_per_million: 3.75
    cache_creation_input_detail_usd_per_million:
      " Ephemeral_1H_Input_Tokens ": 6
`))
	if err != nil {
		t.Fatalf("parse pricing yaml: %v", err)
	}

	cost, ok := catalog.EstimateChatCost("claude-sonnet-4-6", Usage{
		InputTokens:  80,
		OutputTokens: 10,
		TotalTokens:  90,
		Cache: UsageCache{
			CacheCreationInputTokens: 20,
			Details: map[string]int{
				"ephemeral_1h_input_tokens": 20,
			},
		},
	})
	if !ok {
		t.Fatal("expected cost estimate")
	}

	assertNearlyEqual(t, cost.Input, 60*3.0/1_000_000)
	assertNearlyEqual(t, cost.CacheCreationInput, 20*6.0/1_000_000)
	assertNearlyEqual(t, cost.Output, 10*15.0/1_000_000)
	assertNearlyEqual(t, cost.Total, 0.00045)
}

func TestPricingCatalogEstimateChatCostRejectsOverlappingCacheCreationDetails(t *testing.T) {
	catalog := &PricingCatalog{
		Chat: []ChatPricingRule{
			{
				InferenceProvider:               "anthropic",
				Model:                           "claude-sonnet-4-6",
				InputUSDPerMillion:              3,
				OutputUSDPerMillion:             15,
				CacheCreationInputUSDPerMillion: float64Ptr(3.75),
				CacheCreationInputDetailUSDPerMillion: map[string]float64{
					"ephemeral_5m_input_tokens": 3.75,
					"ephemeral_1h_input_tokens": 6,
				},
			},
		},
	}

	if cost, ok := catalog.EstimateChatCost("claude-sonnet-4-6", Usage{
		InputTokens:  40,
		OutputTokens: 10,
		TotalTokens:  50,
		Cache: UsageCache{
			CacheCreationInputTokens: 20,
			Details: map[string]int{
				"ephemeral_5m_input_tokens": 15,
				"ephemeral_1h_input_tokens": 15,
			},
		},
	}); ok || cost != nil {
		t.Fatalf("expected inconsistent cache creation details to return no cost, got %#v ok=%v", cost, ok)
	}
}

func TestPricingCatalogValidateRejectsAmbiguousModelNamesWithinInferenceProvider(t *testing.T) {
	catalog := &PricingCatalog{
		Chat: []ChatPricingRule{
			{
				InferenceProvider:   "openai",
				Model:               "gpt-5.2",
				InputUSDPerMillion:  1.25,
				OutputUSDPerMillion: 10,
			},
			{
				InferenceProvider:   "openai",
				Model:               "gpt-5.2",
				InputUSDPerMillion:  1.75,
				OutputUSDPerMillion: 14,
			},
		},
	}

	if err := catalog.Validate(); err == nil {
		t.Fatal("expected duplicate model validation error")
	}
}

func TestPricingCatalogValidateAllowsSameRuleAliasAfterNormalization(t *testing.T) {
	catalog := &PricingCatalog{
		Chat: []ChatPricingRule{
			{
				InferenceProvider:   "anthropic",
				Model:               "claude-opus-4-7",
				Aliases:             []string{"claude-opus-4.7"},
				InputUSDPerMillion:  5,
				OutputUSDPerMillion: 25,
			},
		},
	}

	if err := catalog.Validate(); err != nil {
		t.Fatalf("expected same-rule normalized alias to be valid: %v", err)
	}
}

func TestPricingCatalogValidateRejectsAmbiguousNumericVersionSeparators(t *testing.T) {
	catalog := &PricingCatalog{
		Chat: []ChatPricingRule{
			{
				InferenceProvider:   "xai",
				Model:               "grok-4.1-fast-reasoning",
				InputUSDPerMillion:  0.20,
				OutputUSDPerMillion: 0.50,
			},
			{
				InferenceProvider:   "xai",
				Model:               "grok-4-1-fast-reasoning",
				InputUSDPerMillion:  0.20,
				OutputUSDPerMillion: 0.50,
			},
		},
	}

	if err := catalog.Validate(); err == nil {
		t.Fatal("expected numeric version separator validation error")
	}
}

func TestPricingExampleYAML(t *testing.T) {
	catalog := loadExamplePricingCatalog(t)

	mustHave := []string{
		"gpt-6.3-astra",
		"gpt-6.2-cyber",
		"gpt-6-cyber",
		"gpt-5.6-cyber",
		"gpt-6-astra",
		"gpt-5.6",
		"gpt-5.6-sol",
		"gpt-5.6-terra",
		"gpt-5.6-luna",
		"gpt-5.5",
		"gpt-5.5-pro",
		"gpt-5.4",
		"gpt-5.4-pro",
		"gpt-5.2",
		"gpt-5",
		"gpt-4o",
		"gpt-4o-mini",
		"gpt-5.4-mini",
		"gpt-5.4-nano",
		"claude-fable-5-2",
		"claude-mythos-5-2",
		"claude-fable-5",
		"claude-fable-5-1",
		"claude-mythos-5-1",
		"claude-mythos-5",
		"claude-opus-5-6",
		"claude-opus-5-5",
		"claude-opus-5",
		"claude-opus-4-8",
		"claude-opus-4-7",
		"claude-opus-4-5",
		"claude-opus-4-5-20250929",
		"claude-opus-4-6",
		"claude-sonnet-4-5",
		"claude-sonnet-4-6-20260201",
		"claude-sonnet-4-6",
		"claude-sonnet-5-6",
		"claude-sonnet-5-5",
		"claude-sonnet-5",
		"claude-haiku-4-5",
		"gemini-4-carbon",
		"gemini-4-argon",
		"gemini-4-neon",
		"gemini-helium",
		"gemini-4-hydrogen",
		"gemini-3.7-flash",
		"gemini-3.8-flash",
		"gemini-3.6-flash",
		"gemini-3.5-flash",
		"gemini-3.5-flash-lite",
		"gemini-3.1-flash-lite",
		"gemini-3-pro-preview",
		"gemini-3.0-pro",
		"gemini-3-flash-preview",
		"gemini-3.0-flash",
		"gemini-2.5-pro",
		"gemini-2.5-flash",
		"gemini-2.5-flash-lite",
		"mistral-5-flash",
		"mistral-5-0-flash",
		"mistral-5-nano",
		"mistral-5-0-nano",
		"mistral-large-4",
		"mistral-large-4-0",
		"mistral-large-2512",
		"mistral-large-latest",
		"mistral-medium-latest",
		"mistral-small-2603",
		"mistral-small-latest",
		"zai-glm-5-4",
		"devstral-latest",
		"command-a-03-2025",
		"command-r7b-12-2024",
		"command-r-08-2024",
		"command-r-plus-08-2024",
		"glm-5.4",
		"glm-5.3-flashx-legal",
		"glm-5.2",
		"glm-5.3",
		"glm-5.3-flash",
		"glm-5.1",
		"glm-5",
		"glm-4.5-air",
		"kimi-k3",
		"kimi-k2.7-code",
		"kimi-k2.7-code-highspeed",
		"kimi-k2.6",
		"kimi-k2.5",
		"kimi-k2-0905-preview",
		"MiniMax-M4",
		"MiniMax-M4-Highspeed",
		"MiniMax-M3.1-Flash",
		"MiniMax-M2.7",
		"MiniMax-M3",
		"MiniMax-M2.5-highspeed",
		"deepseek-v4-flash",
		"deepseek-v4-flash-vision-exp",
		"deepseek-v4-pro",
		"grok-4.7",
		"grok-4.6",
		"grok-4.6-latest",
		"grok-4.5",
		"grok-4.5-latest",
		"grok-4.3",
		"grok-4.3-latest",
		"grok-latest",
		"grok-4.20-0309-reasoning",
		"grok-4.20-reasoning",
		"grok-4.20-reasoning-latest",
		"grok-4.20",
		"grok-4.2",
		"grok-4.2-reasoning",
		"grok-4.20-0309",
		"grok-4.20-multi-agent-0309",
		"grok-4.20-multi-agent",
		"grok-4.20-multi-agent-latest",
		"grok-4.20-0309-non-reasoning",
		"grok-4.20-non-reasoning",
		"grok-4.20-non-reasoning-latest",
		"grok-4.2-non-reasoning",
		"grok-4.1-fast-reasoning",
		"grok-4-1-fast-reasoning",
		"muse-spark-1.1",
		"muse-spark-1.2",
		"muse-spark-1.3",
		"muse-spark-1.2-contributor",
		"muse-spark-1.3-contributor",
		"muse-wonder-1.0",
		"muse-ember-1.1",
		"muse-ember-1.0",
		"fugu-max-v2.0",
		"fugu-max",
		"fugu-max-v1.0",
		"fugu-ultra",
		"fugu-ultra-v2.0",
		"fugu-ultra-20260615",
		"fugu-ultra-v1.0",
		"fugu-ultra-v1.1",
		"sakana-namazu-v1.0",
		"sakana-namazu",
		"qwen4-max",
		"qwen/qwen3.8-27b",
	}
	for _, model := range mustHave {
		if !catalogHasRule(catalog, model) {
			t.Fatalf("pricing.example.yaml missing rule %s", model)
		}
	}

	mustNotHave := []string{
		"gpt-5-pro",
		"claude-sonnet-4-20250514",
		"claude-3-7-sonnet-20250219",
		"claude-3-5-haiku-20241022",
		"gemini-3.1-flash-lite-preview",
	}
	for _, model := range mustNotHave {
		if catalogHasRule(catalog, model) {
			t.Fatalf("pricing.example.yaml should not contain rule %s", model)
		}
	}
}

func TestPricingExampleYAMLEstimateChatCostMatchesMetaMuseSpark11PriceMath(t *testing.T) {
	catalog := loadExamplePricingCatalog(t)

	usage := Usage{
		InputTokens:  1000,
		OutputTokens: 300,
		TotalTokens:  1300,
	}

	cost, ok := catalog.EstimateChatCostWithInferenceProvider("meta", "muse-spark-1.1", usage)
	if !ok {
		t.Fatal("expected Meta Muse Spark 1.1 cost estimate from pricing.example.yaml")
	}

	assertNearlyEqual(t, cost.Input, 1000*1.25/1_000_000)
	assertNearlyEqual(t, cost.Output, 300*4.25/1_000_000)
	assertNearlyEqual(t, cost.Total, 0.002525)
}

func TestPricingExampleYAMLEstimateChatCostMatchesMetaMusePriceMath(t *testing.T) {
	catalog := loadExamplePricingCatalog(t)
	tests := []struct {
		model  string
		input  int
		cached int
		output int
		want   float64
	}{
		// 800 uncached + 200 cached input, 300 output.
		{"muse-spark-1.3", 1000, 200, 300, (800*1.25 + 200*0.15 + 300*4.25) / 1_000_000},
		{"muse-spark-1.1", 1000, 200, 300, (800*1.25 + 200*0.15 + 300*4.25) / 1_000_000},
		{"muse-spark-1.2-contributor", 1000, 200, 300, (800*0.10 + 200*0.002 + 300*0.20) / 1_000_000},
		{"muse-wonder-1.0", 1000, 200, 300, (800*4.00 + 200*0.20 + 300*20.00) / 1_000_000},
		{"muse-ember-1.1", 300000, 0, 300, (300000*0.07 + 300*0.35) / 1_000_000},
		// Ember 1.0: 200K input is the short tier; one token more bills the
		// whole request, cached tokens included, at the long-context rates.
		{"muse-ember-1.0", 200000, 50000, 100, (150000*0.10 + 50000*0.004 + 100*0.50) / 1_000_000},
		{"muse-ember-1.0", 200001, 50000, 100, (150001*0.30 + 50000*0.012 + 100*1.50) / 1_000_000},
	}
	for _, tt := range tests {
		usage := Usage{InputTokens: tt.input, OutputTokens: tt.output, TotalTokens: tt.input + tt.output}
		usage.Cache.CachedInputTokens = tt.cached
		cost, ok := catalog.EstimateChatCostWithInferenceProvider("meta", tt.model, usage)
		if !ok {
			t.Fatalf("%s: expected cost estimate", tt.model)
		}
		assertNearlyEqual(t, cost.Total, tt.want)
	}
}

func TestPricingExampleYAMLMetaProviderDoesNotMatchGroqLlama(t *testing.T) {
	catalog := loadExamplePricingCatalog(t)

	_, ok := catalog.EstimateChatCostWithInferenceProvider("meta", "llama-3.3-70b-versatile", Usage{
		InputTokens:  1000,
		OutputTokens: 300,
		TotalTokens:  1300,
	})
	if ok {
		t.Fatal("Meta provider pricing should not match Groq-hosted Llama pricing")
	}
}

func TestPricingExampleYAMLEstimateChatCostMatchesGPT52PriceMath(t *testing.T) {
	catalog := loadExamplePricingCatalog(t)

	usage := Usage{
		InputTokens:  1000,
		OutputTokens: 300,
		TotalTokens:  1300,
		Cache: UsageCache{
			CachedInputTokens: 200,
		},
	}

	cost, ok := catalog.EstimateChatCost("gpt-5.2", usage)
	if !ok {
		t.Fatal("expected cost estimate from pricing.example.yaml")
	}

	assertNearlyEqual(t, cost.Input, 800*1.75/1_000_000)
	assertNearlyEqual(t, cost.CachedInput, 200*0.175/1_000_000)
	assertNearlyEqual(t, cost.Output, 300*14.00/1_000_000)
	assertNearlyEqual(t, cost.CacheCreationInput, 0)
	assertNearlyEqual(t, cost.Total, 0.005635)
}

func TestPricingExampleYAMLEstimateChatCostMatchesGPT55PriceMath(t *testing.T) {
	catalog := loadExamplePricingCatalog(t)

	usage := Usage{
		InputTokens:  1000,
		OutputTokens: 300,
		TotalTokens:  1300,
		Cache: UsageCache{
			CachedInputTokens: 200,
		},
	}

	cost, ok := catalog.EstimateChatCost("gpt-5.5", usage)
	if !ok {
		t.Fatal("expected cost estimate from pricing.example.yaml")
	}

	assertNearlyEqual(t, cost.Input, 800*5.00/1_000_000)
	assertNearlyEqual(t, cost.CachedInput, 200*0.50/1_000_000)
	assertNearlyEqual(t, cost.Output, 300*30.00/1_000_000)
	assertNearlyEqual(t, cost.CacheCreationInput, 0)
	assertNearlyEqual(t, cost.Total, 0.0131)
}

func TestPricingExampleYAMLEstimateChatCostMatchesGPT56PriceMath(t *testing.T) {
	catalog := loadExamplePricingCatalog(t)

	usage := Usage{
		InputTokens:  1000,
		OutputTokens: 300,
		TotalTokens:  1300,
		Cache: UsageCache{
			CachedInputTokens:        200,
			CacheCreationInputTokens: 100,
		},
	}

	cost, ok := catalog.EstimateChatCost("gpt-5.6", usage)
	if !ok {
		t.Fatal("expected cost estimate from pricing.example.yaml")
	}

	assertNearlyEqual(t, cost.Input, 700*5.00/1_000_000)
	assertNearlyEqual(t, cost.CachedInput, 200*0.50/1_000_000)
	assertNearlyEqual(t, cost.CacheCreationInput, 100*6.25/1_000_000)
	assertNearlyEqual(t, cost.Output, 300*30.00/1_000_000)
	assertNearlyEqual(t, cost.Total, 0.013225)
}

func TestPricingExampleYAMLEstimateChatCostUsesGPT6AndGPT56LongContextBoundary(t *testing.T) {
	catalog := loadExamplePricingCatalog(t)

	tests := []struct {
		model                                            string
		shortInput, shortCached, shortWrite, shortOutput float64
		longInput, longCached, longWrite, longOutput     float64
	}{
		{
			model:       "gpt-6-astra",
			shortInput:  10.00,
			shortCached: 1.00,
			shortWrite:  12.50,
			shortOutput: 50.00,
			longInput:   20.00,
			longCached:  2.00,
			longWrite:   25.00,
			longOutput:  75.00,
		},
		{
			model:      "gpt-6-sol",
			shortInput: 2, shortCached: 0.20, shortWrite: 2.50, shortOutput: 10,
			longInput: 4, longCached: 0.40, longWrite: 5, longOutput: 15,
		},
		{
			model:      "gpt-6-luna",
			shortInput: 0.10, shortCached: 0.01, shortWrite: 0.125, shortOutput: 0.50,
			longInput: 0.20, longCached: 0.02, longWrite: 0.25, longOutput: 0.75,
		},
		{
			model:       "gpt-6.2-cyber",
			shortInput:  40.00,
			shortCached: 2.00,
			shortWrite:  50.00,
			shortOutput: 200.00,
			longInput:   80.00,
			longCached:  4.00,
			longWrite:   100.00,
			longOutput:  300.00,
		},
		{
			model:       "gpt-6-cyber",
			shortInput:  20.00,
			shortCached: 2.00,
			shortWrite:  25.00,
			shortOutput: 100.00,
			longInput:   40.00,
			longCached:  4.00,
			longWrite:   50.00,
			longOutput:  150.00,
		},
		{
			model:       "gpt-5.6-cyber",
			shortInput:  12.50,
			shortCached: 1.25,
			shortWrite:  15.625,
			shortOutput: 75.00,
			longInput:   25.00,
			longCached:  2.50,
			longWrite:   31.25,
			longOutput:  112.50,
		},
		{
			model:       "gpt-5.6",
			shortInput:  5.00,
			shortCached: 0.50,
			shortWrite:  6.25,
			shortOutput: 30.00,
			longInput:   10.00,
			longCached:  1.00,
			longWrite:   12.50,
			longOutput:  45.00,
		},
		{
			model:       "gpt-5.6-sol",
			shortInput:  5.00,
			shortCached: 0.50,
			shortWrite:  6.25,
			shortOutput: 30.00,
			longInput:   10.00,
			longCached:  1.00,
			longWrite:   12.50,
			longOutput:  45.00,
		},
		{
			model:       "gpt-5.6-terra",
			shortInput:  2.00,
			shortCached: 0.20,
			shortWrite:  2.50,
			shortOutput: 12.00,
			longInput:   4.00,
			longCached:  0.40,
			longWrite:   5.00,
			longOutput:  18.00,
		},
		{
			model:       "gpt-5.6-luna",
			shortInput:  0.20,
			shortCached: 0.02,
			shortWrite:  0.25,
			shortOutput: 1.20,
			longInput:   0.40,
			longCached:  0.04,
			longWrite:   0.50,
			longOutput:  1.80,
		},
	}

	for _, tt := range tests {
		t.Run(tt.model, func(t *testing.T) {
			shortCost, ok := catalog.EstimateChatCost(tt.model, Usage{
				InputTokens:  272000,
				OutputTokens: 100,
				TotalTokens:  272100,
				Cache: UsageCache{
					CachedInputTokens:        1000,
					CacheCreationInputTokens: 1000,
				},
			})
			if !ok {
				t.Fatal("expected short-context cost estimate from pricing.example.yaml")
			}
			assertNearlyEqual(t, shortCost.Input, 270000*tt.shortInput/1_000_000)
			assertNearlyEqual(t, shortCost.CachedInput, 1000*tt.shortCached/1_000_000)
			assertNearlyEqual(t, shortCost.CacheCreationInput, 1000*tt.shortWrite/1_000_000)
			assertNearlyEqual(t, shortCost.Output, 100*tt.shortOutput/1_000_000)

			longCost, ok := catalog.EstimateChatCost(tt.model, Usage{
				InputTokens:  272001,
				OutputTokens: 100,
				TotalTokens:  272101,
				Cache: UsageCache{
					CachedInputTokens:        1000,
					CacheCreationInputTokens: 1000,
				},
			})
			if !ok {
				t.Fatal("expected long-context cost estimate from pricing.example.yaml")
			}
			assertNearlyEqual(t, longCost.Input, 270001*tt.longInput/1_000_000)
			assertNearlyEqual(t, longCost.CachedInput, 1000*tt.longCached/1_000_000)
			assertNearlyEqual(t, longCost.CacheCreationInput, 1000*tt.longWrite/1_000_000)
			assertNearlyEqual(t, longCost.Output, 100*tt.longOutput/1_000_000)
		})
	}
}

func TestPricingExampleYAMLEstimateChatCostMatchesSakanaFuguUltraPriceMath(t *testing.T) {
	catalog := loadExamplePricingCatalog(t)

	usage := Usage{
		InputTokens:  140,
		OutputTokens: 110,
		TotalTokens:  250,
		Cache: UsageCache{
			CachedInputTokens: 15,
		},
	}

	cost, ok := catalog.EstimateChatCostWithInferenceProvider("sakana", "fugu-ultra-20260615", usage)
	if !ok {
		t.Fatal("expected cost estimate from pricing.example.yaml")
	}

	assertNearlyEqual(t, cost.Input, 125*5.00/1_000_000)
	assertNearlyEqual(t, cost.CachedInput, 15*0.50/1_000_000)
	assertNearlyEqual(t, cost.Output, 110*30.00/1_000_000)
	assertNearlyEqual(t, cost.CacheCreationInput, 0)
	assertNearlyEqual(t, cost.Total, 0.0039325)

	longUsage := Usage{
		InputTokens:  272001,
		OutputTokens: 100,
		TotalTokens:  272101,
		Cache: UsageCache{
			CachedInputTokens: 1,
		},
	}

	longCost, ok := catalog.EstimateChatCost("fugu-ultra", longUsage)
	if !ok {
		t.Fatal("expected alias cost estimate from pricing.example.yaml")
	}

	assertNearlyEqual(t, longCost.Input, 272000*10.00/1_000_000)
	assertNearlyEqual(t, longCost.CachedInput, 1*1.00/1_000_000)
	assertNearlyEqual(t, longCost.Output, 100*45.00/1_000_000)
	assertNearlyEqual(t, longCost.CacheCreationInput, 0)
	assertNearlyEqual(t, longCost.Total, 2.724501)
}

func TestPricingExampleYAMLEstimateChatCostMatchesClaudeFableAndMythos5PriceMath(t *testing.T) {
	catalog := loadExamplePricingCatalog(t)

	usage := Usage{
		InputTokens:  1000,
		OutputTokens: 300,
		TotalTokens:  1300,
		Cache: UsageCache{
			CachedInputTokens:        200,
			CacheCreationInputTokens: 100,
			Details: map[string]int{
				"ephemeral_1h_input_tokens": 40,
			},
		},
	}

	for _, tt := range []struct {
		model      string
		cachedRate float64
		wantTotal  float64
	}{
		{"claude-fable-5", 1.00, 0.02375},
		{"claude-mythos-5", 1.00, 0.02375},
		{"claude-fable-5-1", 0.25, 0.0236},
		{"claude-fable-5.1", 0.25, 0.0236},
		{"claude-mythos-5-1", 0.25, 0.0236},
		{"claude-mythos-5.1", 0.25, 0.0236},
	} {
		t.Run(tt.model, func(t *testing.T) {
			cost, ok := catalog.EstimateChatCost(tt.model, usage)
			if !ok {
				t.Fatalf("expected cost estimate from pricing.example.yaml for %s", tt.model)
			}

			assertNearlyEqual(t, cost.Input, 700*10.00/1_000_000)
			assertNearlyEqual(t, cost.CachedInput, 200*tt.cachedRate/1_000_000)
			assertNearlyEqual(t, cost.CacheCreationInput, (40*20.00+60*12.50)/1_000_000)
			assertNearlyEqual(t, cost.Output, 300*50.00/1_000_000)
			assertNearlyEqual(t, cost.Total, tt.wantTotal)
		})
	}
}

func TestPricingExampleYAMLEstimateChatCostMatchesClaudeSonnet5PriceMath(t *testing.T) {
	catalog := loadExamplePricingCatalog(t)

	usage := Usage{
		InputTokens:  1000,
		OutputTokens: 300,
		TotalTokens:  1300,
		Cache: UsageCache{
			CachedInputTokens:        200,
			CacheCreationInputTokens: 100,
			Details: map[string]int{
				"ephemeral_1h_input_tokens": 40,
			},
		},
	}

	cost, ok := catalog.EstimateChatCost("claude-sonnet-5", usage)
	if !ok {
		t.Fatal("expected cost estimate from pricing.example.yaml")
	}

	assertNearlyEqual(t, cost.Input, 700*2.00/1_000_000)
	assertNearlyEqual(t, cost.CachedInput, 200*0.20/1_000_000)
	assertNearlyEqual(t, cost.CacheCreationInput, (40*4.00+60*2.50)/1_000_000)
	assertNearlyEqual(t, cost.Output, 300*10.00/1_000_000)
	assertNearlyEqual(t, cost.Total, 0.00475)
}

func TestPricingExampleYAMLEstimateChatCostMatchesClaudeOpus5And48PriceMath(t *testing.T) {
	catalog := loadExamplePricingCatalog(t)

	usage := Usage{
		InputTokens:  1000,
		OutputTokens: 300,
		TotalTokens:  1300,
		Cache: UsageCache{
			CachedInputTokens:        200,
			CacheCreationInputTokens: 100,
			Details: map[string]int{
				"ephemeral_1h_input_tokens": 40,
			},
		},
	}

	for _, model := range []string{"claude-opus-5", "claude-opus-4.8"} {
		cost, ok := catalog.EstimateChatCost(model, usage)
		if !ok {
			t.Fatalf("expected cost estimate from pricing.example.yaml for %s", model)
		}

		assertNearlyEqual(t, cost.Input, 700*5.00/1_000_000)
		assertNearlyEqual(t, cost.CachedInput, 200*0.50/1_000_000)
		assertNearlyEqual(t, cost.CacheCreationInput, (40*10.00+60*6.25)/1_000_000)
		assertNearlyEqual(t, cost.Output, 300*25.00/1_000_000)
		assertNearlyEqual(t, cost.Total, 0.011875)
	}
}

func TestPricingExampleYAMLEstimateChatCostMatchesMoonshotPriceMath(t *testing.T) {
	catalog := loadExamplePricingCatalog(t)

	usage := Usage{
		InputTokens:  1000,
		OutputTokens: 300,
		TotalTokens:  1300,
		Cache: UsageCache{
			CachedInputTokens: 200,
		},
	}

	cost, ok := catalog.EstimateChatCost("kimi-k2.5", usage)
	if !ok {
		t.Fatal("expected model-based cost estimate from pricing.example.yaml")
	}

	assertNearlyEqual(t, cost.Input, 800*0.60/1_000_000)
	assertNearlyEqual(t, cost.CachedInput, 200*0.10/1_000_000)
	assertNearlyEqual(t, cost.Output, 300*3.00/1_000_000)
	assertNearlyEqual(t, cost.CacheCreationInput, 0)
	assertNearlyEqual(t, cost.Total, 0.0014)
}

func TestPricingExampleYAMLEstimateChatCostMatchesMoonshotK26PriceMath(t *testing.T) {
	catalog := loadExamplePricingCatalog(t)

	usage := Usage{
		InputTokens:  1000,
		OutputTokens: 300,
		TotalTokens:  1300,
		Cache: UsageCache{
			CachedInputTokens: 200,
		},
	}

	cost, ok := catalog.EstimateChatCost("kimi-k2.6", usage)
	if !ok {
		t.Fatal("expected model-based cost estimate from pricing.example.yaml")
	}

	assertNearlyEqual(t, cost.Input, 800*0.95/1_000_000)
	assertNearlyEqual(t, cost.CachedInput, 200*0.16/1_000_000)
	assertNearlyEqual(t, cost.Output, 300*4.00/1_000_000)
	assertNearlyEqual(t, cost.CacheCreationInput, 0)
	assertNearlyEqual(t, cost.Total, 0.001992)
}

func TestPricingExampleYAMLEstimateChatCostMatchesKimiK3FlatPriceMath(t *testing.T) {
	catalog := loadExamplePricingCatalog(t)

	rule := catalog.findChatPricingRule("kimi-k3")
	if rule == nil {
		t.Fatal("expected kimi-k3 pricing rule")
	}
	if len(rule.Tiers) != 0 {
		t.Fatalf("expected kimi-k3 to use flat pricing, got %d tiers", len(rule.Tiers))
	}

	usage := Usage{
		InputTokens:  1_000_000,
		OutputTokens: 20_000,
		TotalTokens:  1_020_000,
		Cache: UsageCache{
			CachedInputTokens: 200_000,
		},
	}

	cost, ok := catalog.EstimateChatCost("kimi-k3", usage)
	if !ok {
		t.Fatal("expected model-based cost estimate from pricing.example.yaml")
	}

	assertNearlyEqual(t, cost.Input, 800_000*3.00/1_000_000)
	assertNearlyEqual(t, cost.CachedInput, 200_000*0.30/1_000_000)
	assertNearlyEqual(t, cost.Output, 20_000*15.00/1_000_000)
	assertNearlyEqual(t, cost.CacheCreationInput, 0)
	assertNearlyEqual(t, cost.Total, 2.76)
}

func TestPricingExampleYAMLContainsDeepSeekV4OffPeakAndPeakRates(t *testing.T) {
	catalog := loadExamplePricingCatalog(t)

	usage := Usage{
		InputTokens:  1000,
		OutputTokens: 300,
		TotalTokens:  1300,
		Cache: UsageCache{
			CachedInputTokens: 200,
		},
	}

	flash, ok := catalog.EstimateChatCost("deepseek-v4-flash", usage)
	if !ok {
		t.Fatal("expected flash cost estimate from pricing.example.yaml")
	}
	assertNearlyEqual(t, flash.Input, 800*0.15/1_000_000)
	assertNearlyEqual(t, flash.CachedInput, 200*0.003/1_000_000)
	assertNearlyEqual(t, flash.Output, 300*0.60/1_000_000)
	assertNearlyEqual(t, flash.Total, 0.0003006)

	flashRule := catalog.findChatPricingRule("deepseek-v4-flash")
	if flashRule == nil || flashRule.PeakRates == nil || flashRule.PeakRates.CachedInputUSDPerMillion == nil {
		t.Fatal("expected flash peak rates")
	}
	assertNearlyEqual(t, flashRule.PeakRates.InputUSDPerMillion, 0.30)
	assertNearlyEqual(t, *flashRule.PeakRates.CachedInputUSDPerMillion, 0.006)
	assertNearlyEqual(t, flashRule.PeakRates.OutputUSDPerMillion, 1.20)

	pro, ok := catalog.EstimateChatCost("deepseek-v4-pro", usage)
	if !ok {
		t.Fatal("expected pro cost estimate from pricing.example.yaml")
	}
	assertNearlyEqual(t, pro.Input, 800*0.66/1_000_000)
	assertNearlyEqual(t, pro.CachedInput, 200*0.022/1_000_000)
	assertNearlyEqual(t, pro.Output, 300*1.98/1_000_000)
	assertNearlyEqual(t, pro.Total, 0.0011264)

	proRule := catalog.findChatPricingRule("deepseek-v4-pro")
	if proRule == nil || proRule.PeakRates == nil || proRule.PeakRates.CachedInputUSDPerMillion == nil {
		t.Fatal("expected pro peak rates")
	}
	assertNearlyEqual(t, proRule.PeakRates.InputUSDPerMillion, 1.32)
	assertNearlyEqual(t, *proRule.PeakRates.CachedInputUSDPerMillion, 0.044)
	assertNearlyEqual(t, proRule.PeakRates.OutputUSDPerMillion, 3.96)
}

func TestPricingExampleYAMLDoesNotMatchRetiredDeepSeekAliases(t *testing.T) {
	catalog := loadExamplePricingCatalog(t)

	for _, model := range []string{"deepseek-chat", "deepseek-reasoner"} {
		if rule := catalog.findChatPricingRule(model); rule != nil {
			t.Errorf("expected retired DeepSeek model %q not to match current pricing, got %q", model, rule.Model)
		}
	}
}

func TestPricingExampleYAMLEstimateChatCostNormalizesXAIVersionSeparator(t *testing.T) {
	catalog := loadExamplePricingCatalog(t)

	usage := Usage{
		InputTokens:  1000,
		OutputTokens: 300,
		TotalTokens:  1300,
	}

	cost, ok := catalog.EstimateChatCost("grok-4.1-fast-reasoning", usage)
	if !ok {
		t.Fatal("expected xAI version separator cost estimate from pricing.example.yaml")
	}

	assertNearlyEqual(t, cost.Input, 1000*0.20/1_000_000)
	assertNearlyEqual(t, cost.Output, 300*0.50/1_000_000)
	assertNearlyEqual(t, cost.Total, 0.00035)
}

func TestPricingExampleYAMLEstimateChatCostMatchesGrok46And47PriceBoundary(t *testing.T) {
	catalog := loadExamplePricingCatalog(t)

	tests := []struct {
		name        string
		model       string
		inputTokens int
		inputRate   float64
		cachedRate  float64
		outputRate  float64
	}{
		{
			name:        "grok 4.7 short context",
			model:       "grok-4.7",
			inputTokens: 199999,
			inputRate:   2.00,
			cachedRate:  0.50,
			outputRate:  6.00,
		},
		{
			name:        "grok 4.7 long context starts at 200k",
			model:       "grok-4.7",
			inputTokens: 200000,
			inputRate:   4.00,
			cachedRate:  1.00,
			outputRate:  12.00,
		},
		{
			name:        "short context through latest alias",
			model:       "grok-4.6-latest",
			inputTokens: 199999,
			inputRate:   2.00,
			cachedRate:  0.50,
			outputRate:  6.00,
		},
		{
			name:        "long context starts at 200k",
			model:       "grok-4.6",
			inputTokens: 200000,
			inputRate:   4.00,
			cachedRate:  1.00,
			outputRate:  12.00,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			usage := Usage{
				InputTokens:  tt.inputTokens,
				OutputTokens: 300,
				TotalTokens:  tt.inputTokens + 300,
				Cache: UsageCache{
					CachedInputTokens: 1000,
				},
			}

			cost, ok := catalog.EstimateChatCost(tt.model, usage)
			if !ok {
				t.Fatalf("expected %s cost estimate from pricing.example.yaml", tt.model)
			}
			assertNearlyEqual(t, cost.Input, float64(tt.inputTokens-1000)*tt.inputRate/1_000_000)
			assertNearlyEqual(t, cost.CachedInput, 1000*tt.cachedRate/1_000_000)
			assertNearlyEqual(t, cost.Output, 300*tt.outputRate/1_000_000)
			assertNearlyEqual(t, cost.Total, cost.Input+cost.CachedInput+cost.Output)
		})
	}
}

func TestPricingExampleYAMLEstimateChatCostMatchesGrok43PriceMath(t *testing.T) {
	catalog := loadExamplePricingCatalog(t)

	usage := Usage{
		InputTokens:  1000,
		OutputTokens: 300,
		TotalTokens:  1300,
		Cache: UsageCache{
			CachedInputTokens: 200,
		},
	}

	cost, ok := catalog.EstimateChatCost("grok-4.3", usage)
	if !ok {
		t.Fatal("expected grok-4.3 cost estimate from pricing.example.yaml")
	}

	assertNearlyEqual(t, cost.Input, 800*1.25/1_000_000)
	assertNearlyEqual(t, cost.CachedInput, 200*0.20/1_000_000)
	assertNearlyEqual(t, cost.Output, 300*2.50/1_000_000)
	assertNearlyEqual(t, cost.Total, 0.00179)
}

func TestPricingExampleYAMLEstimateChatCostMatchesGrok45PriceMath(t *testing.T) {
	catalog := loadExamplePricingCatalog(t)

	usage := Usage{
		InputTokens:  1000,
		OutputTokens: 300,
		TotalTokens:  1300,
		Cache: UsageCache{
			CachedInputTokens: 200,
		},
	}

	cost, ok := catalog.EstimateChatCost("grok-4.5-latest", usage)
	if !ok {
		t.Fatal("expected grok-4.5 cost estimate from pricing.example.yaml")
	}

	assertNearlyEqual(t, cost.Input, 800*2.00/1_000_000)
	assertNearlyEqual(t, cost.CachedInput, 200*0.30/1_000_000)
	assertNearlyEqual(t, cost.Output, 300*6.00/1_000_000)
	assertNearlyEqual(t, cost.Total, 0.00346)
}

func TestPricingExampleYAMLEstimateChatCostMatchesGrok45LongContextPriceMath(t *testing.T) {
	catalog := loadExamplePricingCatalog(t)

	usage := Usage{
		InputTokens:  200000,
		OutputTokens: 300,
		TotalTokens:  200300,
		Cache: UsageCache{
			CachedInputTokens: 1000,
		},
	}

	cost, ok := catalog.EstimateChatCost("grok-4.5", usage)
	if !ok {
		t.Fatal("expected grok-4.5 long-context cost estimate from pricing.example.yaml")
	}

	assertNearlyEqual(t, cost.Input, 199000*4.00/1_000_000)
	assertNearlyEqual(t, cost.CachedInput, 1000*0.60/1_000_000)
	assertNearlyEqual(t, cost.Output, 300*12.00/1_000_000)
	assertNearlyEqual(t, cost.Total, 0.8002)
}

func TestPricingExampleYAMLEstimateChatCostMatchesGrok43LongContextPriceMath(t *testing.T) {
	catalog := loadExamplePricingCatalog(t)

	usage := Usage{
		InputTokens:  200001,
		OutputTokens: 300,
		TotalTokens:  200301,
		Cache: UsageCache{
			CachedInputTokens: 1000,
		},
	}

	cost, ok := catalog.EstimateChatCost("grok-4.3", usage)
	if !ok {
		t.Fatal("expected grok-4.3 long-context cost estimate from pricing.example.yaml")
	}

	assertNearlyEqual(t, cost.Input, 199001*2.50/1_000_000)
	assertNearlyEqual(t, cost.CachedInput, 1000*0.40/1_000_000)
	assertNearlyEqual(t, cost.Output, 300*5.00/1_000_000)
	assertNearlyEqual(t, cost.Total, 0.4994025)
}

func TestPricingExampleYAMLEstimateChatCostMatchesGrok420PriceMath(t *testing.T) {
	catalog := loadExamplePricingCatalog(t)

	usage := Usage{
		InputTokens:  1000,
		OutputTokens: 300,
		TotalTokens:  1300,
		Cache: UsageCache{
			CachedInputTokens: 200,
		},
	}

	cost, ok := catalog.EstimateChatCost("grok-4.2", usage)
	if !ok {
		t.Fatal("expected grok-4.2 cost estimate from pricing.example.yaml")
	}

	assertNearlyEqual(t, cost.Input, 800*1.25/1_000_000)
	assertNearlyEqual(t, cost.CachedInput, 200*0.20/1_000_000)
	assertNearlyEqual(t, cost.Output, 300*2.50/1_000_000)
	assertNearlyEqual(t, cost.Total, 0.00179)

	nonReasoningCost, ok := catalog.EstimateChatCost("grok-4.20-0309-non-reasoning", usage)
	if !ok {
		t.Fatal("expected grok-4.20 non-reasoning cost estimate from pricing.example.yaml")
	}
	assertNearlyEqual(t, nonReasoningCost.Total, cost.Total)

	multiAgentCost, ok := catalog.EstimateChatCost("grok-4.20-multi-agent", usage)
	if !ok {
		t.Fatal("expected grok-4.20 multi-agent cost estimate from pricing.example.yaml")
	}
	assertNearlyEqual(t, multiAgentCost.Total, cost.Total)
}

func TestPricingExampleYAMLEstimateChatCostMatchesGrok420MultiAgentLongContextPriceMath(t *testing.T) {
	catalog := loadExamplePricingCatalog(t)

	usage := Usage{
		InputTokens:  200001,
		OutputTokens: 300,
		TotalTokens:  200301,
		Cache: UsageCache{
			CachedInputTokens: 1000,
		},
	}

	cost, ok := catalog.EstimateChatCost("grok-4.20-multi-agent", usage)
	if !ok {
		t.Fatal("expected grok-4.20 multi-agent long-context cost estimate from pricing.example.yaml")
	}

	assertNearlyEqual(t, cost.Input, 199001*2.50/1_000_000)
	assertNearlyEqual(t, cost.CachedInput, 1000*0.40/1_000_000)
	assertNearlyEqual(t, cost.Output, 300*5.00/1_000_000)
	assertNearlyEqual(t, cost.Total, 0.4994025)
}

func TestPricingExampleYAMLEstimateChatCostMatchesMistralPriceMath(t *testing.T) {
	catalog := loadExamplePricingCatalog(t)

	usage := Usage{
		InputTokens:  1000,
		OutputTokens: 300,
		TotalTokens:  1300,
	}

	cost, ok := catalog.EstimateChatCost("mistral-large-latest", usage)
	if !ok {
		t.Fatal("expected mistral alias cost estimate from pricing.example.yaml")
	}

	assertNearlyEqual(t, cost.Input, 1000*0.70/1_000_000)
	assertNearlyEqual(t, cost.CachedInput, 0)
	assertNearlyEqual(t, cost.Output, 300*2.10/1_000_000)
	assertNearlyEqual(t, cost.CacheCreationInput, 0)
	assertNearlyEqual(t, cost.Total, 0.00133)
}

func TestPricingExampleYAMLEstimateChatCostMatchesOpenAIPriceMath(t *testing.T) {
	catalog := loadExamplePricingCatalog(t)

	usage := Usage{
		InputTokens:  1000,
		OutputTokens: 300,
		TotalTokens:  1300,
		Cache: UsageCache{
			CachedInputTokens: 200,
		},
	}

	cost, ok := catalog.EstimateChatCost("gpt-5.4-mini", usage)
	if !ok {
		t.Fatal("expected cost estimate from pricing.example.yaml")
	}

	assertNearlyEqual(t, cost.Input, 800*0.75/1_000_000)
	assertNearlyEqual(t, cost.CachedInput, 200*0.075/1_000_000)
	assertNearlyEqual(t, cost.Output, 300*4.50/1_000_000)
	assertNearlyEqual(t, cost.CacheCreationInput, 0)
	assertNearlyEqual(t, cost.Total, 0.001965)
	if cost.Currency != "USD" {
		t.Fatalf("unexpected currency: %q", cost.Currency)
	}
	if !cost.Estimated {
		t.Fatal("expected estimated cost")
	}
}

func TestPricingExampleYAMLEstimateChatCostMatchesOpenAILongContextTier(t *testing.T) {
	catalog := loadExamplePricingCatalog(t)

	usage := Usage{
		InputTokens:  272001,
		OutputTokens: 300,
		TotalTokens:  272301,
		Cache: UsageCache{
			CachedInputTokens: 200,
		},
	}

	cost, ok := catalog.EstimateChatCost("gpt-5.4", usage)
	if !ok {
		t.Fatal("expected tiered cost estimate from pricing.example.yaml")
	}

	assertNearlyEqual(t, cost.Input, 271801*5.00/1_000_000)
	assertNearlyEqual(t, cost.CachedInput, 200*0.50/1_000_000)
	assertNearlyEqual(t, cost.Output, 300*22.50/1_000_000)
	assertNearlyEqual(t, cost.Total, 1.365855)
}

func TestPricingExampleYAMLEstimateChatCostMatchesGeminiLongContextTier(t *testing.T) {
	catalog := loadExamplePricingCatalog(t)

	usage := Usage{
		InputTokens:  200001,
		OutputTokens: 300,
		TotalTokens:  200301,
		Cache: UsageCache{
			CachedInputTokens: 200,
		},
	}

	cost, ok := catalog.EstimateChatCost("gemini-2.5-pro", usage)
	if !ok {
		t.Fatal("expected tiered gemini cost estimate from pricing.example.yaml")
	}

	assertNearlyEqual(t, cost.Input, 199801*2.50/1_000_000)
	assertNearlyEqual(t, cost.CachedInput, 200*0.25/1_000_000)
	assertNearlyEqual(t, cost.Output, 300*15.00/1_000_000)
	assertNearlyEqual(t, cost.Total, 0.5040525)
}

func TestPricingExampleYAMLEstimateChatCostMatchesGemini35FlashPriceMath(t *testing.T) {
	catalog := loadExamplePricingCatalog(t)

	usage := Usage{
		InputTokens:  1000,
		OutputTokens: 300,
		TotalTokens:  1300,
		Cache: UsageCache{
			CachedInputTokens: 200,
		},
	}

	cost, ok := catalog.EstimateChatCost("gemini-3.5-flash", usage)
	if !ok {
		t.Fatal("expected gemini 3.5 flash cost estimate from pricing.example.yaml")
	}

	assertNearlyEqual(t, cost.Input, 800*1.50/1_000_000)
	assertNearlyEqual(t, cost.CachedInput, 200*0.15/1_000_000)
	assertNearlyEqual(t, cost.Output, 300*9.00/1_000_000)
	assertNearlyEqual(t, cost.Total, 0.00393)
}

func TestPricingExampleYAMLEstimateChatCostMatchesNewGeminiFlashPrices(t *testing.T) {
	catalog := loadExamplePricingCatalog(t)
	usage := Usage{
		InputTokens:  1000,
		OutputTokens: 300,
		TotalTokens:  1300,
		Cache: UsageCache{
			CachedInputTokens: 200,
		},
	}

	tests := []struct {
		model       string
		inputRate   float64
		cachedRate  float64
		outputRate  float64
		expectedSum float64
	}{
		{model: "gemini-3.7-flash", inputRate: 0.75, cachedRate: 0.075, outputRate: 3.75, expectedSum: 0.00174},
		{model: "gemini-3.8-flash", inputRate: 0.75, cachedRate: 0.075, outputRate: 3.75, expectedSum: 0.00174},
		{model: "gemini-3.6-flash", inputRate: 0.75, cachedRate: 0.075, outputRate: 3.75, expectedSum: 0.00174},
		{model: "gemini-3.5-flash-lite", inputRate: 0.30, cachedRate: 0.03, outputRate: 2.50, expectedSum: 0.000996},
		{model: "gemini-3.1-flash-lite", inputRate: 0.25, cachedRate: 0.025, outputRate: 1.50, expectedSum: 0.000655},
		{model: "gemini-2.5-flash-lite", inputRate: 0.10, cachedRate: 0.01, outputRate: 0.40, expectedSum: 0.000202},
	}

	for _, tt := range tests {
		t.Run(tt.model, func(t *testing.T) {
			cost, ok := catalog.EstimateChatCost(tt.model, usage)
			if !ok {
				t.Fatalf("expected %s cost estimate from pricing.example.yaml", tt.model)
			}

			assertNearlyEqual(t, cost.Input, 800*tt.inputRate/1_000_000)
			assertNearlyEqual(t, cost.CachedInput, 200*tt.cachedRate/1_000_000)
			assertNearlyEqual(t, cost.Output, 300*tt.outputRate/1_000_000)
			assertNearlyEqual(t, cost.Total, tt.expectedSum)
		})
	}
}

func TestPricingExampleYAMLEstimateChatCostMatchesNewGLMPrices(t *testing.T) {
	catalog := loadExamplePricingCatalog(t)
	usage := Usage{
		InputTokens:  1000,
		OutputTokens: 300,
		TotalTokens:  1300,
		Cache: UsageCache{
			CachedInputTokens: 200,
		},
	}

	for _, model := range []string{"glm-5.3", "glm-5.2", "glm-5.1"} {
		t.Run(model, func(t *testing.T) {
			cost, ok := catalog.EstimateChatCost(model, usage)
			if !ok {
				t.Fatalf("expected %s cost estimate from pricing.example.yaml", model)
			}

			assertNearlyEqual(t, cost.Input, 800*1.40/1_000_000)
			assertNearlyEqual(t, cost.CachedInput, 200*0.26/1_000_000)
			assertNearlyEqual(t, cost.Output, 300*4.40/1_000_000)
			assertNearlyEqual(t, cost.Total, 0.002492)
		})
	}
}

func TestPricingExampleYAMLAnnotateChatResultCostMatchesAnthropicPriceMath(t *testing.T) {
	client := New(Config{
		Provider:       "anthropic",
		AnthropicModel: "claude-sonnet-4-6",
		Pricing:        loadExamplePricingCatalog(t),
	})
	req := &chat.Request{
		Messages: []chat.Message{chat.User("hello")},
	}
	resp := &chat.Result{
		Model: "claude-sonnet-4-6",
		Usage: chat.Usage{
			InputTokens:  210,
			OutputTokens: 25,
			TotalTokens:  235,
			Cache: chat.UsageCache{
				CachedInputTokens:        80,
				CacheCreationInputTokens: 50,
				Details: map[string]int{
					"ephemeral_1h_input_tokens": 20,
				},
			},
		},
	}

	client.annotateChatResultCost("anthropic", req, resp)
	if resp.Usage.Cost == nil {
		t.Fatal("expected response usage cost from pricing.example.yaml")
	}

	assertNearlyEqual(t, resp.Usage.Cost.Input, 80*3.00/1_000_000)
	assertNearlyEqual(t, resp.Usage.Cost.CachedInput, 80*0.30/1_000_000)
	assertNearlyEqual(t, resp.Usage.Cost.CacheCreationInput, (20*6.00+30*3.75)/1_000_000)
	assertNearlyEqual(t, resp.Usage.Cost.Output, 25*15.00/1_000_000)
	assertNearlyEqual(t, resp.Usage.Cost.Total, 0.0008715)
	if resp.Usage.Cost.Currency != "USD" {
		t.Fatalf("unexpected currency: %q", resp.Usage.Cost.Currency)
	}
	if !resp.Usage.Cost.Estimated {
		t.Fatal("expected estimated cost")
	}
}

func TestPricingExampleYAMLAnnotateImageResultCostMatchesOpenAIPriceMath(t *testing.T) {
	client := New(Config{
		Pricing: loadExamplePricingCatalog(t),
	})
	resp := &imagepkg.Result{
		Usage: imagepkg.CreateImageUsage{
			InputTokens:  10,
			OutputTokens: 196,
			TotalTokens:  206,
		},
	}

	client.annotateImageResultCost("", "gpt-image-2", resp)
	if resp.Usage.Cost == nil {
		t.Fatal("expected image usage cost from pricing.example.yaml")
	}

	assertNearlyEqual(t, resp.Usage.Cost.Input, 10*5.00/1_000_000)
	assertNearlyEqual(t, resp.Usage.Cost.Output, 196*30.00/1_000_000)
	assertNearlyEqual(t, resp.Usage.Cost.Total, 0.00593)
	if resp.Usage.Cost.Currency != "USD" {
		t.Fatalf("unexpected currency: %q", resp.Usage.Cost.Currency)
	}
	if !resp.Usage.Cost.Estimated {
		t.Fatal("expected estimated cost")
	}
}

func TestPricingExampleYAMLAnnotateImageResultCostMatchesGPTImage1PriceMath(t *testing.T) {
	client := New(Config{
		Pricing: loadExamplePricingCatalog(t),
	})
	resp := &imagepkg.Result{
		Usage: imagepkg.CreateImageUsage{
			InputTokens:       15,
			InputTextTokens:   10,
			InputImageTokens:  5,
			CachedTextTokens:  2,
			CachedImageTokens: 1,
			OutputTokens:      100,
			TotalTokens:       115,
		},
	}

	client.annotateImageResultCost("openai", "gpt-image-1", resp)
	if resp.Usage.Cost == nil {
		t.Fatal("expected gpt-image-1 image usage cost from pricing.example.yaml")
	}

	assertNearlyEqual(t, resp.Usage.Cost.Input, (8*5.00+4*10.00)/1_000_000)
	assertNearlyEqual(t, resp.Usage.Cost.CachedInput, (2*1.25+1*2.50)/1_000_000)
	assertNearlyEqual(t, resp.Usage.Cost.Output, 100*40.00/1_000_000)
	assertNearlyEqual(t, resp.Usage.Cost.Total, 0.004085)
}

func TestPricingExampleYAMLAnnotateImageResultCostMatchesGPTImage15ImageOutputPriceMath(t *testing.T) {
	client := New(Config{
		Pricing: loadExamplePricingCatalog(t),
	})
	resp := &imagepkg.Result{
		Usage: imagepkg.CreateImageUsage{
			InputTokens:       15,
			InputTextTokens:   10,
			InputImageTokens:  5,
			CachedTextTokens:  2,
			CachedImageTokens: 1,
			OutputTokens:      100,
			TotalTokens:       115,
		},
	}

	client.annotateImageResultCost("openai", "gpt-image-1.5", resp)
	if resp.Usage.Cost == nil {
		t.Fatal("expected gpt-image-1.5 image usage cost from pricing.example.yaml")
	}

	assertNearlyEqual(t, resp.Usage.Cost.Input, (8*5.00+4*8.00)/1_000_000)
	assertNearlyEqual(t, resp.Usage.Cost.CachedInput, (2*1.25+1*2.00)/1_000_000)
	assertNearlyEqual(t, resp.Usage.Cost.Output, 100*32.00/1_000_000)
	assertNearlyEqual(t, resp.Usage.Cost.Total, 0.0032765)
}

func TestPricingExampleYAMLEstimateImageCostMatchesGeminiImagePriceMath(t *testing.T) {
	catalog := loadExamplePricingCatalog(t)
	tests := []struct {
		name            string
		model           string
		inputRate       float64
		textOutputRate  float64
		imageOutputRate float64
		expectedCost    float64
	}{
		{
			name:            "nano banana 2 alias",
			model:           "nano-banana-2",
			inputRate:       0.50,
			textOutputRate:  3.00,
			imageOutputRate: 60.00,
			expectedCost:    0.06726,
		},
		{
			name:            "nano banana 2 lite",
			model:           "gemini-3.1-flash-lite-image",
			inputRate:       0.25,
			textOutputRate:  1.50,
			imageOutputRate: 30.00,
			expectedCost:    0.03363,
		},
		{
			name:            "nano banana pro alias",
			model:           "nano-banana-pro",
			inputRate:       2.00,
			textOutputRate:  12.00,
			imageOutputRate: 120.00,
			expectedCost:    0.13464,
		},
		{
			name:            "nano banana 3 alias",
			model:           "nano-banana-3",
			inputRate:       1.50,
			textOutputRate:  7.50,
			imageOutputRate: 30.00,
			expectedCost:    0.0337575,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			usage := imagepkg.CreateImageUsage{
				InputTokens:       30,
				InputTextTokens:   10,
				InputImageTokens:  20,
				OutputTokens:      1135,
				OutputTextTokens:  10,
				OutputImageTokens: 1120,
				ThoughtsTokens:    5,
				TotalTokens:       1165,
			}
			cost, ok := catalog.EstimateImageCostWithInferenceProvider("gemini", tt.model, usage)
			if !ok {
				t.Fatal("expected gemini image usage cost from pricing.example.yaml")
			}

			assertNearlyEqual(t, cost.Input, (10*tt.inputRate+20*tt.inputRate)/1_000_000)
			assertNearlyEqual(t, cost.Output, (15*tt.textOutputRate+1120*tt.imageOutputRate)/1_000_000)
			assertNearlyEqual(t, cost.Total, tt.expectedCost)
		})
	}
}

func TestClientImageCostUsesEmbeddedDefaultPricing(t *testing.T) {
	client := New(Config{})
	resp := &imagepkg.Result{
		Usage: imagepkg.CreateImageUsage{
			InputTokens:  10,
			OutputTokens: 196,
			TotalTokens:  206,
		},
	}

	client.annotateImageResultCost("", "gpt-image-2-2026-04-21", resp)
	if resp.Usage.Cost == nil {
		t.Fatal("expected embedded default pricing to annotate image usage")
	}
	assertNearlyEqual(t, resp.Usage.Cost.Total, 0.00593)
}

func TestWrapChatStreamCostUsesEmbeddedDefaultPricing(t *testing.T) {
	client := New(Config{
		Provider:    "openai",
		OpenAIModel: "gpt-5.4",
	})
	req := &chat.Request{
		Messages: []chat.Message{chat.User("hello")},
	}

	var got *Usage
	wrapped := client.wrapChatStreamCost("openai", req, func(ev chat.StreamEvent) error {
		got = ev.Usage
		return nil
	})

	if err := wrapped(chat.StreamEvent{
		Done: true,
		Usage: &Usage{
			InputTokens:  100,
			OutputTokens: 25,
			TotalTokens:  125,
		},
	}); err != nil {
		t.Fatalf("wrapped stream: %v", err)
	}
	if got == nil {
		t.Fatal("expected usage")
	}
	if got.Cost == nil {
		t.Fatalf("expected embedded default pricing to annotate usage, got %#v", got)
	}
	assertNearlyEqual(t, got.Cost.Total, 0.000625)
}

func TestWrapChatStreamCostEmptyCatalogDisablesDefaultPricing(t *testing.T) {
	client := New(Config{
		Provider:    "openai",
		OpenAIModel: "gpt-5.4",
		Pricing:     &PricingCatalog{},
	})
	req := &chat.Request{
		Messages: []chat.Message{chat.User("hello")},
	}

	var got *Usage
	wrapped := client.wrapChatStreamCost("openai", req, func(ev chat.StreamEvent) error {
		got = ev.Usage
		return nil
	})

	if err := wrapped(chat.StreamEvent{
		Done: true,
		Usage: &Usage{
			InputTokens:  100,
			OutputTokens: 25,
			TotalTokens:  125,
		},
	}); err != nil {
		t.Fatalf("wrapped stream: %v", err)
	}
	if got == nil {
		t.Fatal("expected usage")
	}
	if got.Cost != nil {
		t.Fatalf("expected empty catalog to disable default pricing, got %#v", got.Cost)
	}
}

func TestWrapChatStreamCostAnnotatesFinalUsage(t *testing.T) {
	client := New(Config{
		Provider:    "openai",
		OpenAIModel: "gpt-5.2",
		Pricing: &PricingCatalog{
			Chat: []ChatPricingRule{
				{
					InferenceProvider:        "openai",
					Model:                    "gpt-5.2",
					InputUSDPerMillion:       1.25,
					OutputUSDPerMillion:      10,
					CachedInputUSDPerMillion: float64Ptr(0.125),
				},
			},
		},
	})
	req := &chat.Request{
		Messages: []chat.Message{chat.User("hello")},
	}

	var got *Usage
	wrapped := client.wrapChatStreamCost("openai", req, func(ev chat.StreamEvent) error {
		got = ev.Usage
		return nil
	})

	if err := wrapped(chat.StreamEvent{
		Done: true,
		Usage: &Usage{
			InputTokens:  100,
			OutputTokens: 25,
			TotalTokens:  125,
		},
	}); err != nil {
		t.Fatalf("wrapped stream: %v", err)
	}
	if got == nil || got.Cost == nil {
		t.Fatalf("expected stream usage cost, got %#v", got)
	}
	assertNearlyEqual(t, got.Cost.Total, 0.000375)
}

func TestAnnotateChatResultCost(t *testing.T) {
	client := New(Config{
		Provider:    "openai",
		OpenAIModel: "gpt-5.2",
		Pricing: &PricingCatalog{
			Chat: []ChatPricingRule{
				{
					InferenceProvider:        "openai",
					Model:                    "gpt-5.2",
					InputUSDPerMillion:       1.25,
					OutputUSDPerMillion:      10,
					CachedInputUSDPerMillion: float64Ptr(0.125),
				},
			},
		},
	})
	req := &chat.Request{
		Messages: []chat.Message{chat.User("hello")},
	}
	resp := &chat.Result{
		Model: "gpt-5.2",
		Usage: chat.Usage{
			InputTokens:  100,
			OutputTokens: 25,
			TotalTokens:  125,
		},
	}

	client.annotateChatResultCost("openai", req, resp)
	if resp.Usage.Cost == nil {
		t.Fatal("expected response usage cost")
	}
	assertNearlyEqual(t, resp.Usage.Cost.Total, 0.000375)
}

func TestAnnotateChatResultCostUsesRequestInferenceProvider(t *testing.T) {
	client := New(Config{
		Provider:    "openai",
		OpenAIModel: "gpt-5",
		Pricing: &PricingCatalog{
			Chat: []ChatPricingRule{
				{
					InferenceProvider:   "openai",
					Model:               "gpt-5",
					InputUSDPerMillion:  1.25,
					OutputUSDPerMillion: 10,
				},
				{
					InferenceProvider:   "azure",
					Model:               "gpt-5",
					InputUSDPerMillion:  2.00,
					OutputUSDPerMillion: 12,
				},
			},
		},
	})
	req := &chat.Request{
		Model:             "gpt-5",
		InferenceProvider: "azure",
		Messages:          []chat.Message{chat.User("hello")},
	}
	resp := &chat.Result{
		Model: "gpt-5",
		Usage: chat.Usage{
			InputTokens:  100,
			OutputTokens: 25,
			TotalTokens:  125,
		},
	}

	client.annotateChatResultCost("openai", req, resp)
	if resp.Usage.Cost == nil {
		t.Fatal("expected response usage cost")
	}
	assertNearlyEqual(t, resp.Usage.Cost.Input, 0.0002)
	assertNearlyEqual(t, resp.Usage.Cost.Output, 0.0003)
	assertNearlyEqual(t, resp.Usage.Cost.Total, 0.0005)
}

func TestAnnotateChatResultCostIgnoresDriverProvider(t *testing.T) {
	client := New(Config{
		Provider:    "openai_resp",
		OpenAIModel: "gpt-5.2",
		Pricing: &PricingCatalog{
			Chat: []ChatPricingRule{
				{
					InferenceProvider:        "openai",
					Model:                    "gpt-5.2",
					InputUSDPerMillion:       1.25,
					OutputUSDPerMillion:      10,
					CachedInputUSDPerMillion: float64Ptr(0.125),
				},
			},
		},
	})
	req := &chat.Request{
		Messages: []chat.Message{chat.User("hello")},
	}
	resp := &chat.Result{
		Model: "gpt-5.2",
		Usage: chat.Usage{
			InputTokens:  100,
			OutputTokens: 25,
			TotalTokens:  125,
		},
	}

	client.annotateChatResultCost("openai_resp", req, resp)
	if resp.Usage.Cost == nil {
		t.Fatal("expected response usage cost")
	}
	assertNearlyEqual(t, resp.Usage.Cost.Total, 0.000375)
}

func TestWrapChatStreamCostUsesRequestInferenceProvider(t *testing.T) {
	client := New(Config{
		Provider:    "openai",
		OpenAIModel: "gpt-5",
		Pricing: &PricingCatalog{
			Chat: []ChatPricingRule{
				{
					InferenceProvider:   "openai",
					Model:               "gpt-5",
					InputUSDPerMillion:  1.25,
					OutputUSDPerMillion: 10,
				},
				{
					InferenceProvider:   "azure",
					Model:               "gpt-5",
					InputUSDPerMillion:  2.00,
					OutputUSDPerMillion: 12,
				},
			},
		},
	})
	req := &chat.Request{
		Model:             "gpt-5",
		InferenceProvider: "azure",
		Messages:          []chat.Message{chat.User("hello")},
	}

	var got *Usage
	wrapped := client.wrapChatStreamCost("openai", req, func(ev chat.StreamEvent) error {
		got = ev.Usage
		return nil
	})

	if err := wrapped(chat.StreamEvent{
		Done: true,
		Usage: &Usage{
			InputTokens:  100,
			OutputTokens: 25,
			TotalTokens:  125,
		},
	}); err != nil {
		t.Fatalf("wrapped stream: %v", err)
	}
	if got == nil || got.Cost == nil {
		t.Fatalf("expected priced final usage, got %#v", got)
	}
	assertNearlyEqual(t, got.Cost.Input, 0.0002)
	assertNearlyEqual(t, got.Cost.Output, 0.0003)
	assertNearlyEqual(t, got.Cost.Total, 0.0005)
}

func TestAnnotateChatResultCostWithoutUsageDoesNotAnnotate(t *testing.T) {
	client := New(Config{
		Provider:    "openai",
		OpenAIModel: "gpt-5.2",
		Pricing: &PricingCatalog{
			Chat: []ChatPricingRule{
				{
					InferenceProvider:   "openai",
					Model:               "gpt-5.2",
					InputUSDPerMillion:  1.25,
					OutputUSDPerMillion: 10,
				},
			},
		},
	})
	req := &chat.Request{
		Messages: []chat.Message{chat.User("hello")},
	}
	resp := &chat.Result{
		Model: "gpt-5.2",
	}

	client.annotateChatResultCost("openai", req, resp)
	if resp.Usage.Cost != nil {
		t.Fatalf("expected no response usage cost for empty usage, got %#v", resp.Usage.Cost)
	}
}

func assertNearlyEqual(t *testing.T, got, want float64) {
	t.Helper()
	const epsilon = 1e-12
	diff := got - want
	if diff < 0 {
		diff = -diff
	}
	if diff > epsilon {
		t.Fatalf("got %.12f want %.12f", got, want)
	}
}

func float64Ptr(v float64) *float64 {
	return &v
}

func intPtr(v int) *int {
	return &v
}

func loadExamplePricingCatalog(t *testing.T) *PricingCatalog {
	t.Helper()

	data, err := os.ReadFile("pricing.example.yaml")
	if err != nil {
		t.Fatalf("read pricing.example.yaml: %v", err)
	}

	catalog, err := ParsePricingYAML(data)
	if err != nil {
		t.Fatalf("parse pricing.example.yaml: %v", err)
	}
	return catalog
}

func catalogHasRule(catalog *PricingCatalog, model string) bool {
	if catalog == nil {
		return false
	}
	return catalog.findChatPricingRule(model) != nil
}
