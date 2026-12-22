package uniai

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/quailyquaily/uniai/audio"
)

func TestDefaultPricingCatalogAudioRates(t *testing.T) {
	catalog := DefaultPricingCatalog()
	tests := []struct {
		name   string
		model  string
		usage  audio.Usage
		input  float64
		cached float64
		output float64
	}{
		{
			// 1,000 text in (200 cached), 2,000 audio out, 100 text out.
			name:  "realtime mini speech",
			model: "gpt-realtime-2.1-mini",
			usage: audio.Usage{Type: "tokens", InputTokens: 1000, InputTextTokens: 1000, CachedInputTokens: 200, CachedTextTokens: 200,
				OutputTokens: 2100, OutputTextTokens: 100, OutputAudioTokens: 2000, TotalTokens: 3100},
			input:  800 * 0.60 / 1e6,
			cached: 200 * 0.06 / 1e6,
			output: 100*2.40/1e6 + 2000*20.00/1e6,
		},
		{
			name:   "realtime speech",
			model:  "gpt-realtime-2.1",
			usage:  audio.Usage{Type: "tokens", InputTokens: 500, InputTextTokens: 500, OutputTokens: 1200, OutputAudioTokens: 1200},
			input:  500 * 4.00 / 1e6,
			output: 1200 * 64.00 / 1e6,
		},
		{
			name:   "realtime 2 alias",
			model:  "gpt-realtime-2",
			usage:  audio.Usage{Type: "tokens", InputTokens: 500, InputTextTokens: 500, OutputTokens: 1200, OutputAudioTokens: 1200},
			input:  500 * 4.00 / 1e6,
			output: 1200 * 64.00 / 1e6,
		},
		{
			name:   "realtime 1.5 text and audio output",
			model:  "gpt-realtime-1.5",
			usage:  audio.Usage{Type: "tokens", InputTokens: 500, InputTextTokens: 500, OutputTokens: 1300, OutputTextTokens: 100, OutputAudioTokens: 1200},
			input:  500 * 4.00 / 1e6,
			output: 100*16.00/1e6 + 1200*64.00/1e6,
		},
		{
			name:   "realtime mini alias",
			model:  "gpt-realtime-mini",
			usage:  audio.Usage{Type: "tokens", InputTokens: 500, InputTextTokens: 500, OutputTokens: 1000, OutputAudioTokens: 1000},
			input:  500 * 0.60 / 1e6,
			output: 1000 * 20.00 / 1e6,
		},
		{
			name:   "transcribe with split input",
			model:  "gpt-4o-transcribe",
			usage:  audio.Usage{Type: "tokens", InputTokens: 1000, InputTextTokens: 10, InputAudioTokens: 990, OutputTokens: 200},
			input:  1000 * 2.50 / 1e6,
			output: 200 * 10.00 / 1e6,
		},
		{
			name:   "mini transcribe snapshot without split",
			model:  "gpt-4o-mini-transcribe-2025-12-15",
			usage:  audio.Usage{Type: "tokens", InputTokens: 1000, OutputTokens: 200},
			input:  1000 * 1.25 / 1e6,
			output: 200 * 5.00 / 1e6,
		},
		{
			name:  "whisper duration",
			model: "whisper-1",
			usage: audio.Usage{Type: "duration", Seconds: 90},
			input: 1.5 * 0.006,
		},
		{
			name:  "gpt-transcribe duration",
			model: "gpt-transcribe",
			usage: audio.Usage{Type: "duration", Seconds: 60},
			input: 0.0045,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cost, ok := catalog.EstimateAudioCostWithInferenceProvider("openai", tt.model, tt.usage)
			if !ok {
				t.Fatalf("no price for %s", tt.model)
			}
			for field, pair := range map[string][2]float64{
				"input": {cost.Input, tt.input}, "cached": {cost.CachedInput, tt.cached}, "output": {cost.Output, tt.output},
				"total": {cost.Total, tt.input + tt.cached + tt.output},
			} {
				if math.Abs(pair[0]-pair[1]) > 1e-9 {
					t.Errorf("%s = %v, want %v", field, pair[0], pair[1])
				}
			}
		})
	}
}

func TestDefaultPricingCatalogAudioDoesNotGuess(t *testing.T) {
	catalog := DefaultPricingCatalog()
	tests := []struct {
		name  string
		model string
		usage audio.Usage
	}{
		// The transcription reference shows token usage for gpt-transcribe,
		// which is priced per minute only.
		{"gpt-transcribe tokens", "gpt-transcribe", audio.Usage{Type: "tokens", InputTokens: 14, OutputTokens: 45}},
		// Diarize returns duration usage; its per-minute figure is an estimate.
		{"diarize duration", "gpt-4o-transcribe-diarize", audio.Usage{Type: "duration", Seconds: 27}},
		{"whisper tokens", "whisper-1", audio.Usage{Type: "tokens", InputTokens: 10}},
		// Text and audio input differ for Realtime, so unsplit input is ambiguous.
		{"realtime unsplit input", "gpt-realtime-2.1-mini", audio.Usage{InputTokens: 100, OutputAudioTokens: 10, OutputTokens: 10}},
		{"realtime unsplit output", "gpt-realtime-2.1-mini", audio.Usage{InputTextTokens: 100, InputTokens: 100, OutputTokens: 10}},
		{"deprecated tts", "gpt-4o-mini-tts", audio.Usage{InputTokens: 10, OutputTokens: 10}},
		{"empty usage", "gpt-4o-transcribe", audio.Usage{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if cost, ok := catalog.EstimateAudioCost(tt.model, tt.usage); ok {
				t.Fatalf("priced %s: %+v", tt.model, cost)
			}
		})
	}
}

func TestAudioPricingRuleProviderHintAndCache(t *testing.T) {
	cached := 0.5
	catalog := &PricingCatalog{Audio: []AudioPricingRule{
		{InferenceProvider: "openai", Model: "speech-x", TextInputUSDPerMillion: 1, AudioOutputUSDPerMillion: 10},
		{InferenceProvider: "other", Model: "speech-x", TextInputUSDPerMillion: 2, AudioOutputUSDPerMillion: 20, CachedTextInputUSDPerMillion: &cached},
	}}
	usage := audio.Usage{InputTokens: 1_000_000, InputTextTokens: 1_000_000, OutputTokens: 100_000, OutputAudioTokens: 100_000}
	if cost, ok := catalog.EstimateAudioCostWithInferenceProvider("other", "speech-x", usage); !ok || cost.Total != 4 {
		t.Fatalf("other = %+v, %v", cost, ok)
	}
	if cost, ok := catalog.EstimateAudioCostWithInferenceProvider("", "speech-x", usage); !ok || cost.Total != 2 {
		t.Fatalf("first match = %+v, %v", cost, ok)
	}
	usage.CachedInputTokens, usage.CachedTextTokens = 500_000, 500_000
	if _, ok := catalog.EstimateAudioCostWithInferenceProvider("openai", "speech-x", usage); ok {
		t.Fatal("cached tokens priced without a cached rate")
	}
	if cost, ok := catalog.EstimateAudioCostWithInferenceProvider("other", "speech-x", usage); !ok || cost.Input != 1 || cost.CachedInput != 0.25 {
		t.Fatalf("cached = %+v, %v", cost, ok)
	}

	clone := catalog.Clone()
	*clone.Audio[1].CachedTextInputUSDPerMillion = 9
	clone.Audio[0].Model = "changed"
	if cached != 0.5 || catalog.Audio[0].Model != "speech-x" {
		t.Fatal("Clone shares audio rules")
	}
}

func TestParsePricingYAMLAudioValidation(t *testing.T) {
	catalog, err := ParsePricingYAML([]byte("audio:\n  - model: whisper-x\n    usd_per_minute: 0.01\n"))
	if err != nil || len(catalog.Audio) != 1 || catalog.Audio[0].USDPerMinute == nil || *catalog.Audio[0].USDPerMinute != 0.01 {
		t.Fatalf("catalog = %+v, err = %v", catalog, err)
	}
	for yaml, want := range map[string]string{
		"audio:\n  - model: x\n    usd_per_minute: -1\n":                       "usd_per_minute must be >= 0",
		"audio:\n  - model: x\n    usd_per_million_characters: -1\n":           "usd_per_million_characters must be >= 0",
		"audio:\n  - model: x\n    usd_per_million_characters: .nan\n":         "finite",
		"audio:\n  - model: \"\"\n":                                            "model is required",
		"audio:\n  - model: x\n  - model: y\n    aliases: [X]\n":               "conflicts with audio[0]",
		"audio:\n  - model: x\n    cached_audio_input_usd_per_million: .nan\n": "finite",
	} {
		if _, err := ParsePricingYAML([]byte(yaml)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: err = %v, want %q", yaml, err, want)
		}
	}
}

func TestClientAudioUsesDefaultPricing(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"text":  "hi",
			"usage": map[string]any{"type": "tokens", "input_tokens": 1000, "output_tokens": 100, "total_tokens": 1100},
		})
	}))
	defer server.Close()
	client := New(Config{OpenAIAPIKey: "k", OpenAIAPIBase: server.URL})
	resp, err := client.Audio(context.Background(),
		WithAudioModel("gpt-4o-mini-transcribe"),
		WithAudioFile([]byte("RIFF....WAVE"), "a.wav", "audio/wav"),
	)
	if err != nil {
		t.Fatalf("Audio: %v", err)
	}
	want := 1000*1.25/1e6 + 100*5.00/1e6
	if resp.Usage == nil || resp.Usage.Cost == nil || math.Abs(resp.Usage.Cost.Total-want) > 1e-9 {
		t.Fatalf("usage = %+v", resp.Usage)
	}
}

func TestDefaultPricingCatalogMiniMaxAudioRates(t *testing.T) {
	catalog := DefaultPricingCatalog()

	charTests := []struct {
		model      string
		characters int
		seconds    float64
		wantUSD    float64
		wantCNY    float64
	}{
		{"speech-2.8-hd", 12345, 9.5, roundUSD(12345 * 100.0 / 1_000_000), roundUSD(12345 * 350.0 / 1_000_000)},
		{"speech-2.8-turbo", 50000, 30.0, 3.0, 10.0},
		{"speech-2.6-hd", 1, 0.2, 0.0001, 0.00035},
		{"speech-2.6-turbo", 333333, 120.0, roundUSD(333333 * 60.0 / 1_000_000), roundUSD(333333 * 200.0 / 1_000_000)},
	}
	for _, tt := range charTests {
		t.Run(tt.model, func(t *testing.T) {
			// Both Characters and Seconds are set; Type="characters" must price by character rate.
			cost, ok := catalog.EstimateAudioCostWithInferenceProvider("minimax", tt.model, audio.Usage{
				Type:       "characters",
				Characters: tt.characters,
				Seconds:    tt.seconds,
			})
			if !ok {
				t.Fatalf("no USD price for %s", tt.model)
			}
			if cost.Input != tt.wantUSD || cost.Total != tt.wantUSD || cost.Currency != "USD" || !cost.Estimated {
				t.Fatalf("USD cost = %+v, want %v", cost, tt.wantUSD)
			}

			cnyCost, ok := catalog.EstimateAudioCostWithInferenceProvider("minimax_cn", tt.model, audio.Usage{
				Type:       "characters",
				Characters: tt.characters,
				Seconds:    tt.seconds,
			})
			if !ok {
				t.Fatalf("no CNY price for %s", tt.model)
			}
			if cnyCost.Input != tt.wantCNY || cnyCost.Total != tt.wantCNY || cnyCost.Currency != "CNY" || !cnyCost.Estimated {
				t.Fatalf("CNY cost = %+v, want %v", cnyCost, tt.wantCNY)
			}
		})
	}

	// asr-1.0: $0.38 / audio hour (USD) and ¥2.50 / audio hour (CNY).
	cost, ok := catalog.EstimateAudioCostWithInferenceProvider("minimax", "asr-1.0", audio.Usage{
		Type:    "duration",
		Seconds: 3600,
	})
	if !ok || math.Abs(cost.Total-0.38) > 1e-9 || math.Abs(cost.Input-0.38) > 1e-9 {
		t.Fatalf("asr-1.0 1h USD cost = %+v, ok=%v, want 0.38", cost, ok)
	}
	cnyASR, ok := catalog.EstimateAudioCostWithInferenceProvider("minimax_cn", "asr-1.0", audio.Usage{
		Type:    "duration",
		Seconds: 3600,
	})
	if !ok || cnyASR.Currency != "CNY" || math.Abs(cnyASR.Total-2.50) > 1e-9 || math.Abs(cnyASR.Input-2.50) > 1e-9 {
		t.Fatalf("asr-1.0 1h CNY cost = %+v, ok=%v, want 2.50 CNY", cnyASR, ok)
	}

	// Does not guess mismatched usage types or zero characters.
	if c, ok := catalog.EstimateAudioCostWithInferenceProvider("minimax", "speech-2.8-hd", audio.Usage{Type: "characters", Characters: 0, Seconds: 10}); ok {
		t.Fatalf("zero characters priced: %+v", c)
	}
	if c, ok := catalog.EstimateAudioCostWithInferenceProvider("minimax", "speech-2.8-hd", audio.Usage{Type: "duration", Seconds: 60}); ok {
		t.Fatalf("duration usage priced on char-only rule: %+v", c)
	}
	if c, ok := catalog.EstimateAudioCostWithInferenceProvider("minimax", "asr-1.0", audio.Usage{Type: "characters", Characters: 1000}); ok {
		t.Fatalf("characters usage priced on duration-only rule: %+v", c)
	}

	// USDPerMillionCharacters YAML parsing, rounding, and Clone deep copy.
	parsed, err := ParsePricingYAML([]byte("audio:\n  - inference_provider: minimax\n    model: speech-custom\n    usd_per_million_characters: 33.333333333333\n"))
	if err != nil || len(parsed.Audio) != 1 || parsed.Audio[0].USDPerMillionCharacters == nil {
		t.Fatalf("parsed = %+v, err = %v", parsed, err)
	}
	cost, ok = parsed.EstimateAudioCostWithInferenceProvider("minimax", "speech-custom", audio.Usage{Characters: 3})
	want := roundUSD(3 * 33.333333333333 / 1_000_000)
	if !ok || cost.Total != want {
		t.Fatalf("custom char cost = %+v (ok=%v), want %v", cost, ok, want)
	}
	cloned := parsed.Clone()
	*cloned.Audio[0].USDPerMillionCharacters = 999
	if *parsed.Audio[0].USDPerMillionCharacters == 999 {
		t.Fatal("Clone shares USDPerMillionCharacters pointer")
	}
}

func TestDefaultPricingCatalogDoubaoSpeechCNYRates(t *testing.T) {
	catalog := DefaultPricingCatalog()
	for _, tt := range []struct {
		model   string
		perHour float64
	}{
		{"volc.seedasr.auc", 0.80},
		{"volc.bigasr.auc", 2.30},
		{"volc.bigasr.auc_turbo", 4.50},
	} {
		t.Run(tt.model, func(t *testing.T) {
			cost, ok := catalog.EstimateAudioCostWithInferenceProvider("doubao_speech", tt.model, audio.Usage{Type: "duration", Seconds: 3600})
			if !ok || cost == nil {
				t.Fatalf("no price for %s", tt.model)
			}
			if cost.Currency != "CNY" || !cost.Estimated {
				t.Fatalf("unexpected cost metadata: %+v", cost)
			}
			if math.Abs(cost.Input-tt.perHour) > 1e-9 || math.Abs(cost.Total-tt.perHour) > 1e-9 {
				t.Errorf("cost = %+v, want %v CNY", cost, tt.perHour)
			}
		})
	}
}
