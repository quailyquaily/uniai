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
// input and the generated speech as audio output. PerMinute / USDPerMinute and
// PerHour price usage reported as audio duration (Usage.Type "duration", e.g.
// whisper-1, Doubao Speech ASR, or MiniMax asr-1.0). PerMillionCharacters /
// USDPerMillionCharacters price usage reported in characters (Usage.Type
// "characters", e.g. MiniMax speech-2.8-hd). Currency defaults to "USD".
type AudioPricingRule struct {
	InferenceProvider string   `json:"inference_provider,omitempty" yaml:"inference_provider,omitempty"`
	Currency          string   `json:"currency,omitempty" yaml:"currency,omitempty"`
	Model             string   `json:"model" yaml:"model"`
	Aliases           []string `json:"aliases,omitempty" yaml:"aliases,omitempty"`

	TextInputPerMillion  float64 `json:"text_input_per_million,omitempty" yaml:"text_input_per_million,omitempty"`
	AudioInputPerMillion float64 `json:"audio_input_per_million,omitempty" yaml:"audio_input_per_million,omitempty"`

	CachedTextInputPerMillion  *float64 `json:"cached_text_input_per_million,omitempty" yaml:"cached_text_input_per_million,omitempty"`
	CachedAudioInputPerMillion *float64 `json:"cached_audio_input_per_million,omitempty" yaml:"cached_audio_input_per_million,omitempty"`

	TextOutputPerMillion  float64 `json:"text_output_per_million,omitempty" yaml:"text_output_per_million,omitempty"`
	AudioOutputPerMillion float64 `json:"audio_output_per_million,omitempty" yaml:"audio_output_per_million,omitempty"`

	// PerMinute and PerHour price duration usage in Currency. At most one of
	// PerMinute, PerHour, or USDPerMinute may be set on a rule.
	PerMinute *float64 `json:"per_minute,omitempty" yaml:"per_minute,omitempty"`
	PerHour   *float64 `json:"per_hour,omitempty" yaml:"per_hour,omitempty"`

	// PerMillionCharacters prices character usage (Usage.Type "characters") in
	// Currency. Mutually exclusive with USDPerMillionCharacters.
	PerMillionCharacters *float64 `json:"per_million_characters,omitempty" yaml:"per_million_characters,omitempty"`

	TextInputUSDPerMillion  float64 `json:"text_input_usd_per_million,omitempty" yaml:"text_input_usd_per_million,omitempty"`
	AudioInputUSDPerMillion float64 `json:"audio_input_usd_per_million,omitempty" yaml:"audio_input_usd_per_million,omitempty"`

	CachedTextInputUSDPerMillion  *float64 `json:"cached_text_input_usd_per_million,omitempty" yaml:"cached_text_input_usd_per_million,omitempty"`
	CachedAudioInputUSDPerMillion *float64 `json:"cached_audio_input_usd_per_million,omitempty" yaml:"cached_audio_input_usd_per_million,omitempty"`

	TextOutputUSDPerMillion  float64 `json:"text_output_usd_per_million,omitempty" yaml:"text_output_usd_per_million,omitempty"`
	AudioOutputUSDPerMillion float64 `json:"audio_output_usd_per_million,omitempty" yaml:"audio_output_usd_per_million,omitempty"`

	// USDPerMinute prices duration usage in USD. Nil means duration usage is
	// not priced by this field.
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

type resolvedAudioRates struct {
	currency                   string
	textInputPerMillion        float64
	audioInputPerMillion       float64
	cachedTextInputPerMillion  *float64
	cachedAudioInputPerMillion *float64
	textOutputPerMillion       float64
	audioOutputPerMillion      float64
	perMinute                  *float64
	perHour                    *float64
	perMillionCharacters       *float64
}

func resolveAudioPricingRule(rule AudioPricingRule) (resolvedAudioRates, error) {
	currency, err := normalizePricingCurrency(rule.Currency)
	if err != nil {
		return resolvedAudioRates{}, err
	}
	textIn, err := resolveFloatRate(currency, "text_input_per_million", rule.TextInputPerMillion, "text_input_usd_per_million", rule.TextInputUSDPerMillion)
	if err != nil {
		return resolvedAudioRates{}, err
	}
	audioIn, err := resolveFloatRate(currency, "audio_input_per_million", rule.AudioInputPerMillion, "audio_input_usd_per_million", rule.AudioInputUSDPerMillion)
	if err != nil {
		return resolvedAudioRates{}, err
	}
	cachedText, err := resolveOptionalFloatRate(currency, "cached_text_input_per_million", rule.CachedTextInputPerMillion, "cached_text_input_usd_per_million", rule.CachedTextInputUSDPerMillion)
	if err != nil {
		return resolvedAudioRates{}, err
	}
	cachedAudio, err := resolveOptionalFloatRate(currency, "cached_audio_input_per_million", rule.CachedAudioInputPerMillion, "cached_audio_input_usd_per_million", rule.CachedAudioInputUSDPerMillion)
	if err != nil {
		return resolvedAudioRates{}, err
	}
	textOut, err := resolveFloatRate(currency, "text_output_per_million", rule.TextOutputPerMillion, "text_output_usd_per_million", rule.TextOutputUSDPerMillion)
	if err != nil {
		return resolvedAudioRates{}, err
	}
	audioOut, err := resolveFloatRate(currency, "audio_output_per_million", rule.AudioOutputPerMillion, "audio_output_usd_per_million", rule.AudioOutputUSDPerMillion)
	if err != nil {
		return resolvedAudioRates{}, err
	}
	perMin, err := resolveOptionalFloatRate(currency, "per_minute", rule.PerMinute, "usd_per_minute", rule.USDPerMinute)
	if err != nil {
		return resolvedAudioRates{}, err
	}
	if rule.PerHour != nil {
		if err := validateFiniteNonNegativePrice("per_hour", *rule.PerHour); err != nil {
			return resolvedAudioRates{}, err
		}
		if perMin != nil {
			return resolvedAudioRates{}, fmt.Errorf("per_hour cannot be combined with per_minute or usd_per_minute")
		}
	}
	perMChars, err := resolveOptionalFloatRate(currency, "per_million_characters", rule.PerMillionCharacters, "usd_per_million_characters", rule.USDPerMillionCharacters)
	if err != nil {
		return resolvedAudioRates{}, err
	}
	return resolvedAudioRates{
		currency:                   currency,
		textInputPerMillion:        textIn,
		audioInputPerMillion:       audioIn,
		cachedTextInputPerMillion:  cachedText,
		cachedAudioInputPerMillion: cachedAudio,
		textOutputPerMillion:       textOut,
		audioOutputPerMillion:      audioOut,
		perMinute:                  perMin,
		perHour:                    rule.PerHour,
		perMillionCharacters:       perMChars,
	}, nil
}

func estimateAudioCostForRule(rule AudioPricingRule, usage audio.Usage) (*UsageCost, bool) {
	rates, err := resolveAudioPricingRule(rule)
	if err != nil {
		return nil, false
	}
	hasTokens := usage.InputTokens > 0 || usage.OutputTokens > 0 ||
		usage.InputTextTokens > 0 || usage.InputAudioTokens > 0 ||
		usage.OutputTextTokens > 0 || usage.OutputAudioTokens > 0
	if usage.Type == "characters" || (!hasTokens && usage.Type == "" && usage.Characters > 0) {
		if rates.perMillionCharacters == nil || usage.Characters <= 0 {
			return nil, false
		}
		cost := float64(usage.Characters) * *rates.perMillionCharacters / 1_000_000
		rounded := roundUSD(cost)
		return &UsageCost{Currency: rates.currency, Estimated: true, Input: rounded, Total: rounded}, true
	}
	if usage.Type == "duration" || (!hasTokens && usage.Seconds > 0) {
		if usage.Seconds <= 0 {
			return nil, false
		}
		var cost float64
		switch {
		case rates.perHour != nil:
			cost = usage.Seconds / 3600 * *rates.perHour
		case rates.perMinute != nil:
			cost = usage.Seconds / 60 * *rates.perMinute
		default:
			return nil, false
		}
		return &UsageCost{Currency: rates.currency, Estimated: true, Input: roundUSD(cost), Total: roundUSD(cost)}, true
	}
	if !hasTokens || !hasAudioTokenRates(rates) {
		return nil, false
	}

	// Tokens without a modality split can only be priced when both modalities
	// cost the same.
	textIn, audioIn := usage.InputTextTokens, usage.InputAudioTokens
	if rest := usage.InputTokens - textIn - audioIn; rest > 0 {
		if rates.textInputPerMillion != rates.audioInputPerMillion {
			return nil, false
		}
		textIn += rest
	}
	cachedText, cachedAudio := usage.CachedTextTokens, usage.CachedAudioTokens
	if rest := usage.CachedInputTokens - cachedText - cachedAudio; rest > 0 {
		if !sameOptionalRate(rates.cachedTextInputPerMillion, rates.cachedAudioInputPerMillion) {
			return nil, false
		}
		cachedText += rest
	}
	textOut, audioOut := usage.OutputTextTokens, usage.OutputAudioTokens
	if rest := usage.OutputTokens - textOut - audioOut; rest > 0 {
		// Transcription output is text; a rule without an audio output rate
		// has no other kind.
		if rates.audioOutputPerMillion != 0 && rates.audioOutputPerMillion != rates.textOutputPerMillion {
			return nil, false
		}
		textOut += rest
	}

	cachedCost := 0.0
	if cachedText > 0 {
		if rates.cachedTextInputPerMillion == nil {
			return nil, false
		}
		cachedCost += tokensCost(cachedText, *rates.cachedTextInputPerMillion)
	}
	if cachedAudio > 0 {
		if rates.cachedAudioInputPerMillion == nil {
			return nil, false
		}
		cachedCost += tokensCost(cachedAudio, *rates.cachedAudioInputPerMillion)
	}
	inputCost := tokensCost(max(textIn-cachedText, 0), rates.textInputPerMillion) +
		tokensCost(max(audioIn-cachedAudio, 0), rates.audioInputPerMillion)
	outputCost := tokensCost(textOut, rates.textOutputPerMillion) +
		tokensCost(audioOut, rates.audioOutputPerMillion)
	return &UsageCost{
		Currency:    rates.currency,
		Estimated:   true,
		Input:       roundUSD(inputCost),
		CachedInput: roundUSD(cachedCost),
		Output:      roundUSD(outputCost),
		Total:       roundUSD(inputCost + cachedCost + outputCost),
	}, true
}

func hasAudioTokenRates(rates resolvedAudioRates) bool {
	return rates.textInputPerMillion > 0 || rates.audioInputPerMillion > 0 ||
		rates.textOutputPerMillion > 0 || rates.audioOutputPerMillion > 0 ||
		rates.cachedTextInputPerMillion != nil || rates.cachedAudioInputPerMillion != nil
}

func sameOptionalRate(a, b *float64) bool {
	return a != nil && b != nil && *a == *b
}

func cloneAudioPricingRule(in AudioPricingRule) AudioPricingRule {
	out := in
	out.Aliases = append([]string(nil), in.Aliases...)
	for _, p := range []**float64{
		&out.CachedTextInputPerMillion,
		&out.CachedAudioInputPerMillion,
		&out.PerMinute,
		&out.PerHour,
		&out.PerMillionCharacters,
		&out.CachedTextInputUSDPerMillion,
		&out.CachedAudioInputUSDPerMillion,
		&out.USDPerMinute,
		&out.USDPerMillionCharacters,
	} {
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
	_, err := resolveAudioPricingRule(rule)
	return err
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
