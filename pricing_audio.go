package uniai

import (
	"fmt"
	"strings"

	"github.com/quailyquaily/uniai/audio"
)

// AudioPricingRule defines one transcription or speech model price entry.
//
// Token rates are split by modality because audio models price text and audio
// differently: Realtime speech bills the instructions and input text as text
// input and the generated speech as audio output. USDPerMinute prices usage
// reported as audio duration (Usage.Type "duration", e.g. whisper-1, MiniMax
// asr-1.0). USDPerMillionCharacters prices usage reported in characters
// (Usage.Type "characters", e.g. MiniMax speech-2.8-hd).
type AudioPricingRule struct {
	InferenceProvider string   `json:"inference_provider,omitempty" yaml:"inference_provider,omitempty"`
	Model             string   `json:"model" yaml:"model"`
	Aliases           []string `json:"aliases,omitempty" yaml:"aliases,omitempty"`

	TextInputUSDPerMillion  float64 `json:"text_input_usd_per_million,omitempty" yaml:"text_input_usd_per_million,omitempty"`
	AudioInputUSDPerMillion float64 `json:"audio_input_usd_per_million,omitempty" yaml:"audio_input_usd_per_million,omitempty"`

	CachedTextInputUSDPerMillion  *float64 `json:"cached_text_input_usd_per_million,omitempty" yaml:"cached_text_input_usd_per_million,omitempty"`
	CachedAudioInputUSDPerMillion *float64 `json:"cached_audio_input_usd_per_million,omitempty" yaml:"cached_audio_input_usd_per_million,omitempty"`

	TextOutputUSDPerMillion  float64 `json:"text_output_usd_per_million,omitempty" yaml:"text_output_usd_per_million,omitempty"`
	AudioOutputUSDPerMillion float64 `json:"audio_output_usd_per_million,omitempty" yaml:"audio_output_usd_per_million,omitempty"`

	// USDPerMinute prices duration usage. Nil means duration usage is not
	// priced by this rule.
	USDPerMinute *float64 `json:"usd_per_minute,omitempty" yaml:"usd_per_minute,omitempty"`

	// USDPerMillionCharacters prices character usage (Usage.Type "characters").
	// Nil means character usage is not priced by this rule.
	USDPerMillionCharacters *float64 `json:"usd_per_million_characters,omitempty" yaml:"usd_per_million_characters,omitempty"`
}

// EstimateAudioCost derives a cost estimate for transcription or speech usage.
// It returns false when no rule matches or when the matched rule does not
// define the rates the usage needs.
func (c *PricingCatalog) EstimateAudioCost(model string, usage audio.Usage) (*UsageCost, bool) {
	return c.EstimateAudioCostWithInferenceProvider("", model, usage)
}

// EstimateAudioCostWithInferenceProvider is EstimateAudioCost with an
// inference provider hint, matched as for chat and image rules.
func (c *PricingCatalog) EstimateAudioCostWithInferenceProvider(inferenceProvider, model string, usage audio.Usage) (*UsageCost, bool) {
	if c == nil {
		return nil, false
	}
	if usage.Cost != nil {
		return usage.Cost, true
	}
	rule := c.findAudioPricingRuleWithInferenceProvider(inferenceProvider, model)
	if rule == nil {
		return nil, false
	}
	return estimateAudioCostForRule(*rule, usage)
}

func (c *PricingCatalog) findAudioPricingRuleWithInferenceProvider(inferenceProvider, model string) *AudioPricingRule {
	if c == nil {
		return nil
	}
	candidates := normalizeModelCandidates(model)
	if len(candidates) == 0 {
		return nil
	}
	inferenceProvider = normalizeInferenceProvider(inferenceProvider)
	scoped := inferenceProvider != "" && c.hasAudioInferenceProvider(inferenceProvider)
	for _, candidate := range candidates {
		for i := range c.Audio {
			rule := &c.Audio[i]
			if scoped && normalizeInferenceProvider(rule.InferenceProvider) != inferenceProvider {
				continue
			}
			if audioPricingRuleMatches(rule, candidate) {
				return rule
			}
		}
	}
	return nil
}

func (c *PricingCatalog) hasAudioInferenceProvider(inferenceProvider string) bool {
	for i := range c.Audio {
		if normalizeInferenceProvider(c.Audio[i].InferenceProvider) == inferenceProvider {
			return true
		}
	}
	return false
}

func audioPricingRuleMatches(rule *AudioPricingRule, model string) bool {
	if normalizeModel(rule.Model) == model {
		return true
	}
	for _, alias := range rule.Aliases {
		if normalizeModel(alias) == model {
			return true
		}
	}
	return false
}

func estimateAudioCostForRule(rule AudioPricingRule, usage audio.Usage) (*UsageCost, bool) {
	hasTokens := usage.InputTokens > 0 || usage.OutputTokens > 0 ||
		usage.InputTextTokens > 0 || usage.InputAudioTokens > 0 ||
		usage.OutputTextTokens > 0 || usage.OutputAudioTokens > 0
	if usage.Type == "characters" || (!hasTokens && usage.Type == "" && usage.Characters > 0) {
		if rule.USDPerMillionCharacters == nil || usage.Characters <= 0 {
			return nil, false
		}
		cost := float64(usage.Characters) * *rule.USDPerMillionCharacters / 1_000_000
		rounded := roundUSD(cost)
		return &UsageCost{Currency: "USD", Estimated: true, Input: rounded, Total: rounded}, true
	}
	if usage.Type == "duration" || (!hasTokens && usage.Seconds > 0) {
		if rule.USDPerMinute == nil || usage.Seconds <= 0 {
			return nil, false
		}
		cost := usage.Seconds / 60 * *rule.USDPerMinute
		return &UsageCost{Currency: "USD", Estimated: true, Input: roundUSD(cost), Total: roundUSD(cost)}, true
	}
	if !hasTokens || !hasAudioTokenRates(rule) {
		return nil, false
	}

	// Tokens without a modality split can only be priced when both modalities
	// cost the same.
	textIn, audioIn := usage.InputTextTokens, usage.InputAudioTokens
	if rest := usage.InputTokens - textIn - audioIn; rest > 0 {
		if rule.TextInputUSDPerMillion != rule.AudioInputUSDPerMillion {
			return nil, false
		}
		textIn += rest
	}
	cachedText, cachedAudio := usage.CachedTextTokens, usage.CachedAudioTokens
	if rest := usage.CachedInputTokens - cachedText - cachedAudio; rest > 0 {
		if !sameOptionalRate(rule.CachedTextInputUSDPerMillion, rule.CachedAudioInputUSDPerMillion) {
			return nil, false
		}
		cachedText += rest
	}
	textOut, audioOut := usage.OutputTextTokens, usage.OutputAudioTokens
	if rest := usage.OutputTokens - textOut - audioOut; rest > 0 {
		// Transcription output is text; a rule without an audio output rate
		// has no other kind.
		if rule.AudioOutputUSDPerMillion != 0 && rule.AudioOutputUSDPerMillion != rule.TextOutputUSDPerMillion {
			return nil, false
		}
		textOut += rest
	}

	cachedCost := 0.0
	if cachedText > 0 {
		if rule.CachedTextInputUSDPerMillion == nil {
			return nil, false
		}
		cachedCost += tokensCost(cachedText, *rule.CachedTextInputUSDPerMillion)
	}
	if cachedAudio > 0 {
		if rule.CachedAudioInputUSDPerMillion == nil {
			return nil, false
		}
		cachedCost += tokensCost(cachedAudio, *rule.CachedAudioInputUSDPerMillion)
	}
	inputCost := tokensCost(max(textIn-cachedText, 0), rule.TextInputUSDPerMillion) +
		tokensCost(max(audioIn-cachedAudio, 0), rule.AudioInputUSDPerMillion)
	outputCost := tokensCost(textOut, rule.TextOutputUSDPerMillion) +
		tokensCost(audioOut, rule.AudioOutputUSDPerMillion)
	return &UsageCost{
		Currency:    "USD",
		Estimated:   true,
		Input:       roundUSD(inputCost),
		CachedInput: roundUSD(cachedCost),
		Output:      roundUSD(outputCost),
		Total:       roundUSD(inputCost + cachedCost + outputCost),
	}, true
}

func hasAudioTokenRates(rule AudioPricingRule) bool {
	return rule.TextInputUSDPerMillion > 0 || rule.AudioInputUSDPerMillion > 0 ||
		rule.TextOutputUSDPerMillion > 0 || rule.AudioOutputUSDPerMillion > 0 ||
		rule.CachedTextInputUSDPerMillion != nil || rule.CachedAudioInputUSDPerMillion != nil
}

func sameOptionalRate(a, b *float64) bool {
	return a != nil && b != nil && *a == *b
}

func cloneAudioPricingRule(in AudioPricingRule) AudioPricingRule {
	out := in
	out.Aliases = append([]string(nil), in.Aliases...)
	for _, p := range []**float64{&out.CachedTextInputUSDPerMillion, &out.CachedAudioInputUSDPerMillion, &out.USDPerMinute, &out.USDPerMillionCharacters} {
		if *p != nil {
			v := **p
			*p = &v
		}
	}
	return out
}

func validateAudioPricingRule(rule AudioPricingRule) error {
	if strings.TrimSpace(rule.Model) == "" {
		return fmt.Errorf("model is required")
	}
	rates := []struct {
		field string
		value *float64
	}{
		{"text_input_usd_per_million", &rule.TextInputUSDPerMillion},
		{"audio_input_usd_per_million", &rule.AudioInputUSDPerMillion},
		{"cached_text_input_usd_per_million", rule.CachedTextInputUSDPerMillion},
		{"cached_audio_input_usd_per_million", rule.CachedAudioInputUSDPerMillion},
		{"text_output_usd_per_million", &rule.TextOutputUSDPerMillion},
		{"audio_output_usd_per_million", &rule.AudioOutputUSDPerMillion},
		{"usd_per_minute", rule.USDPerMinute},
		{"usd_per_million_characters", rule.USDPerMillionCharacters},
	}
	for _, rate := range rates {
		if rate.value == nil {
			continue
		}
		if err := validateFinitePrice(rate.field, *rate.value); err != nil {
			return err
		}
		if *rate.value < 0 {
			return fmt.Errorf("%s must be >= 0", rate.field)
		}
	}
	return nil
}

func validateUniqueAudioPricingRuleModels(rules []AudioPricingRule) error {
	seen := make(map[string]int, len(rules))
	for i, rule := range rules {
		inferenceProvider := normalizeInferenceProvider(rule.InferenceProvider)
		for _, name := range append([]string{rule.Model}, rule.Aliases...) {
			normalized := normalizeModel(name)
			if normalized == "" {
				continue
			}
			key := inferenceProvider + "\x00" + normalized
			if prev, ok := seen[key]; ok && prev != i {
				if inferenceProvider == "" {
					return fmt.Errorf("audio[%d]: model or alias %q conflicts with audio[%d]", i, name, prev)
				}
				return fmt.Errorf("audio[%d]: model or alias %q conflicts with audio[%d] under inference_provider %q", i, name, prev, rule.InferenceProvider)
			}
			seen[key] = i
		}
	}
	return nil
}
