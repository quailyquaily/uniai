package modelcompat

import "testing"

func TestNormalize(t *testing.T) {
	got := Normalize("openai/GPT-5.4")
	if got != "gpt-5-4" {
		t.Fatalf("unexpected normalized model: %q", got)
	}
}

func TestKimiUsesFixedSampling(t *testing.T) {
	if !KimiUsesFixedSampling("moonshotai/kimi-k2.6") {
		t.Fatalf("expected kimi-k2.6 to use fixed sampling")
	}
	if !KimiUsesFixedSampling("kimi-k3") {
		t.Fatalf("expected kimi-k3 to use fixed sampling")
	}
	if KimiUsesFixedSampling("kimi-k2-0905-preview") {
		t.Fatalf("expected kimi-k2-0905-preview not to match K2.5/K2.6 fixed sampling")
	}
}

func TestAnthropicSonnet5UsesAdaptiveThinkingWithoutSampling(t *testing.T) {
	model := "claude-sonnet-5"
	if !AnthropicPrefersReasoningEffort(model) {
		t.Fatalf("expected %q to prefer reasoning effort", model)
	}
	if !AnthropicSupportsReasoningEffort(model) {
		t.Fatalf("expected %q to support reasoning effort", model)
	}
	if !AnthropicDropsSamplingParameters(model) {
		t.Fatalf("expected %q to drop sampling parameters", model)
	}
	if AnthropicSummarizesThinkingDetails(model) {
		t.Fatalf("expected %q to keep standard thinking blocks", model)
	}
}

func TestOpenAIDropsSampling(t *testing.T) {
	if !OpenAIDropsSampling("gpt-5.2", "high", true) {
		t.Fatalf("expected gpt-5.2 with reasoning to drop sampling")
	}
	if OpenAIDropsSampling("gpt-5.2", "none", true) {
		t.Fatalf("expected gpt-5.2 with reasoning none to keep sampling")
	}
	if !OpenAIDropsSampling("gpt-5.5", "none", true) {
		t.Fatalf("expected gpt-5.5 to drop sampling")
	}
	if !OpenAIDropsSampling("gpt-5", "", false) {
		t.Fatalf("expected older gpt-5 to drop sampling")
	}
	if OpenAIDropsSampling("gpt-4.1", "high", true) {
		t.Fatalf("expected gpt-4.1 not to match GPT-5 sampling rules")
	}
}

func TestOpenAIRequires24hPromptCacheRetention(t *testing.T) {
	if !OpenAIRequires24hPromptCacheRetention("openai/gpt-5.5") {
		t.Fatalf("expected gpt-5.5 to require 24h prompt cache retention")
	}
	if OpenAIRequires24hPromptCacheRetention("gpt-5.4") {
		t.Fatalf("expected gpt-5.4 not to require 24h prompt cache retention")
	}
}

func TestOpenAIUsesPromptCacheOptions(t *testing.T) {
	for _, model := range []string{
		"gpt-5.6",
		"gpt-5.6-sol",
		"gpt-5.6-terra",
		"openai/gpt-5.6-luna",
		"gpt-6-sol",
		"openai/gpt-6-luna",
		"models/GPT-6-SOL-2026-09-22",
	} {
		if !OpenAIUsesPromptCacheOptions(model) {
			t.Fatalf("expected %q to use prompt_cache_options", model)
		}
	}
	for _, model := range []string{"gpt-5.5", "gpt-6-solar", "gpt-6-lunar", "gpt-6-unknown"} {
		if OpenAIUsesPromptCacheOptions(model) {
			t.Fatalf("unexpected prompt_cache_options mapping for %q", model)
		}
	}
}

func TestOpenAIReasoningEffortSupported(t *testing.T) {
	for _, effort := range []string{"none", "low", "medium", "high", "xhigh", "max"} {
		if !OpenAIReasoningEffortSupported("gpt-5.6", effort) {
			t.Fatalf("expected GPT-5.6 reasoning effort %q to be supported", effort)
		}
	}
	for _, effort := range []string{"minimal", "unknown", "HIGH"} {
		if OpenAIReasoningEffortSupported("gpt-5.6-sol", effort) {
			t.Fatalf("expected GPT-5.6 reasoning effort %q to be rejected", effort)
		}
	}
	if !OpenAIReasoningEffortSupported("gpt-5", "minimal") {
		t.Fatalf("expected legacy GPT-5 minimal reasoning effort to remain supported")
	}
}

func TestOpenAIReasoningEffortModelBoundaries(t *testing.T) {
	for _, tt := range []struct {
		model, effort string
		want          bool
	}{
		{"gpt-6-astra", "", true},
		{"gpt-6-astra", "none", false},
		{"gpt-6-astra", "minimal", false},
		{"gpt-6-astra", "max", true},
		{"gpt-6-astra", "HIGH", false},
		{"models/GPT-6-ASTRA", "none", false},
		{"openai/gpt-6-astra-preview", "none", false},
		{"gpt-6-astral", "none", true},
		{"gpt-6-sol", "none", true},
		{"gpt-6-luna", "minimal", false},
		{"models/GPT-6-SOL-2026-09-22", "minimal", false},
		{"openai/gpt-6-luna", "max", true},
		{"gpt-6-solar", "minimal", true},
		{"openai/gpt-5.6-sol", "none", true},
		{"gpt-5.5", "none", true},
		{"gpt-6.2-astra", "none", false},
		{"gpt-6.2-sol", "none", false},
		{"openai/gpt-6-2-sol-2026-11-17", "none", false},
		{"gpt-6.2-astra", "", true},
		{"gpt-6.2-sol", "minimal", true},
		{"gpt-6.2-sol", "max", true},
		{"gpt-6.2-solar", "none", true},
		{"gpt-6.3-astra", "", true},
		{"gpt-6.3-astra", "none", false},
		{"gpt-6.3-astra", "minimal", false},
		{"gpt-6.3-astra", "low", true},
		{"gpt-6.3-astra", "max", true},
		{"openai/gpt-6-3-astra-2026-12-01", "none", false},
		{"gpt-6.3-astral", "none", true},
		{"gpt-6.3-sol", "none", true},
	} {
		t.Run(tt.model+"/"+tt.effort, func(t *testing.T) {
			if got := OpenAIReasoningEffortSupported(tt.model, tt.effort); got != tt.want {
				t.Fatalf("supported = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestOpenAIReasoningModeSupported(t *testing.T) {
	for _, mode := range []string{"", "standard", "pro"} {
		if !OpenAIReasoningModeSupported("gpt-5.6", mode) {
			t.Fatalf("expected GPT-5.6 reasoning mode %q to be supported", mode)
		}
	}
	for _, mode := range []string{"automatic", "PRO"} {
		if OpenAIReasoningModeSupported("gpt-5.6", mode) {
			t.Fatalf("expected GPT-5.6 reasoning mode %q to be rejected", mode)
		}
	}
}

func TestOpenAIReasoningContextSupported(t *testing.T) {
	for _, context := range []string{"", "auto", "current_turn", "all_turns"} {
		if !OpenAIReasoningContextSupported("gpt-5.6", context) {
			t.Fatalf("expected GPT-5.6 reasoning context %q to be supported", context)
		}
	}
	for _, context := range []string{"conversation", "ALL_TURNS"} {
		if OpenAIReasoningContextSupported("gpt-5.6", context) {
			t.Fatalf("expected GPT-5.6 reasoning context %q to be rejected", context)
		}
	}
}

func TestOpenAIPromptCachePolicy(t *testing.T) {
	for _, tc := range []struct {
		model   string
		options bool
		rejects bool
	}{
		{"gpt-5.6", true, false},
		{"gpt-5.6-sol", true, false},
		{"gpt-6-astra", true, false},
		{"gpt-6-luna", true, false},
		{"gpt-6.1-sol", true, false},
		{"openai/gpt-6.1-sol", true, false},
		{"GPT-6.1-Sol-2026-09-30", true, false},
		{"gpt-6.2-astra", true, false},
		{"openai/gpt-6.2-sol", true, false},
		{"gpt-6.2-solar", false, false},
		{"gpt-6.3-astra", true, false},
		{"openai/gpt-6-3-astra-2026-12-01", true, false},
		{"gpt-6.3-astral", false, false},
		{"gpt-6.2-cyber", true, false},
		{"openai/gpt-6-2-cyber", true, false},
		{"gpt-6-cyber", true, false},
		{"gpt-5.6-cyber", true, false},
		{"gpt-6.2-cybernetic", false, false},
		{"gpt-6-cybernetic", false, false},
		{"gpt-5.5", false, true},
		{"gpt-5.5-pro", false, true},
		{"openai/gpt-5.4", false, true},
		{"gpt-4.1", false, false},
		{"gpt-6.1-solar", false, false},
		{"my-gateway-alias", false, false},
	} {
		if got := OpenAIUsesPromptCacheOptions(tc.model); got != tc.options {
			t.Errorf("OpenAIUsesPromptCacheOptions(%q) = %v", tc.model, got)
		}
		if got := OpenAIRejectsPromptCacheOptions(tc.model); got != tc.rejects {
			t.Errorf("OpenAIRejectsPromptCacheOptions(%q) = %v", tc.model, got)
		}
	}
	// GPT-6.1 Sol shares the cache policy but not, yet, the GPT-6 reasoning checks.
	if IsGPT6("gpt-6.1-sol") || !OpenAIReasoningEffortSupported("gpt-6.1-sol", "minimal") {
		t.Fatalf("gpt-6.1-sol should not inherit GPT-6 reasoning validation")
	}
}

func TestIsOfficialOpenAIBase(t *testing.T) {
	for base, want := range map[string]bool{
		"":                               true,
		"  ":                             true,
		"https://api.openai.com/v1":      true,
		"https://API.OPENAI.COM/v1/":     true,
		"https://api.openai.com":         true,
		"https://openrouter.ai/api/v1":   false,
		"https://api.openai.com.evil.io": false,
		"http://localhost:11434/v1":      false,
		"api.openai.com/v1":              false,
	} {
		if got := IsOfficialOpenAIBase(base); got != want {
			t.Errorf("IsOfficialOpenAIBase(%q) = %v, want %v", base, got, want)
		}
	}
}

func TestGPT62Rules(t *testing.T) {
	for _, model := range []string{"gpt-6.2-astra", "gpt-6.2-sol", "models/GPT-6.2-SOL"} {
		if !IsGPT62(model) || IsGPT6(model) {
			t.Errorf("%s: IsGPT62=%v IsGPT6=%v", model, IsGPT62(model), IsGPT6(model))
		}
		if !OpenAIDropsSampling(model, "", false) || !OpenAIRequiresResponsesForTools(model) {
			t.Errorf("%s: expected sampling drop and Responses-only tools", model)
		}
		if !OpenAIReasoningModeSupported(model, "pro") || OpenAIReasoningModeSupported(model, "invalid") {
			t.Errorf("%s: wrong reasoning mode validation", model)
		}
		if !OpenAIReasoningContextSupported(model, "anything") {
			t.Errorf("%s: reasoning context is not documented and should not be validated", model)
		}
	}
	if IsGPT62("gpt-6.2-astral") || IsGPT62("gpt-6.2") || IsGPT62("gpt-6.2-terra") {
		t.Fatal("unexpected GPT-6.2 match")
	}
}

func TestGPT63Rules(t *testing.T) {
	for _, model := range []string{"gpt-6.3-astra", "gpt-6.3-astra-2026-12-01", "openai/gpt-6-3-astra", "models/GPT-6.3-ASTRA"} {
		if !IsGPT63(model) || IsGPT62(model) || IsGPT6(model) {
			t.Errorf("%s: IsGPT63=%v IsGPT62=%v IsGPT6=%v", model, IsGPT63(model), IsGPT62(model), IsGPT6(model))
		}
		if !OpenAIDropsSampling(model, "", false) || !OpenAIRequiresResponsesForTools(model) {
			t.Errorf("%s: expected sampling drop and Responses-only tools", model)
		}
		// Unlike GPT-6.2, GPT-6.3 Astra does not support Pro mode.
		for mode, want := range map[string]bool{"": true, "standard": true, "pro": false, "invalid": false} {
			if got := OpenAIReasoningModeSupported(model, mode); got != want {
				t.Errorf("%s: mode %q supported = %v, want %v", model, mode, got, want)
			}
		}
		if !OpenAIReasoningContextSupported(model, "anything") {
			t.Errorf("%s: reasoning context is not documented and should not be validated", model)
		}
	}
	if IsGPT63("gpt-6.3-astral") || IsGPT63("gpt-6.3") || IsGPT63("gpt-6.3-sol") {
		t.Fatal("unexpected GPT-6.3 match")
	}
}

func TestMuseRules(t *testing.T) {
	for _, model := range []string{
		"muse-spark-1.3", "muse-spark-1.2", "muse-spark-1.1",
		"muse-spark-1.3-contributor", "muse-spark-1.2-contributor",
		"muse-wonder-1.0", "muse-ember-1.1", "muse-ember-1.0", "meta/Muse-Spark-1.3",
	} {
		if !IsMuse(model) {
			t.Errorf("%s: expected IsMuse", model)
		}
		if OpenAIReasoningEffortSupported(model, "none") || OpenAIReasoningEffortSupported(model, "ultra") {
			t.Errorf("%s: none and unknown efforts must be rejected", model)
		}
		for _, effort := range []string{"", "minimal", "low", "medium", "high", "xhigh"} {
			if !OpenAIReasoningEffortSupported(model, effort) {
				t.Errorf("%s: effort %q should be accepted", model, effort)
			}
		}
	}
	for model, want := range map[string]bool{
		"muse-spark-1.3":             true,
		"muse-wonder-1.0":            true,
		"muse-ember-1.1":             true,
		"muse-ember-1.0":             true,
		"muse-spark-1.3-contributor": false,
		"muse-spark-1.2":             false,
		"muse-spark-1.2-contributor": false,
		"muse-spark-1.1":             false,
	} {
		if got := OpenAIReasoningEffortSupported(model, "max"); got != want {
			t.Errorf("%s: max supported = %v, want %v", model, got, want)
		}
	}
	for _, model := range []string{"muse-spark-1.4", "muse-spark", "muse-image-1.0", "muse-spark-open", "muse-wonder-1.01"} {
		if IsMuse(model) {
			t.Errorf("%s: unexpected IsMuse match", model)
		}
	}
}

func TestMiniMaxAdaptiveThinkingRules(t *testing.T) {
	for _, model := range []string{
		"MiniMax-M4",
		"MiniMax-M4-Highspeed",
		"MiniMax-M3.1-Flash",
		"minimax/MiniMax-M3.1-Flash",
		"models/MiniMax-M4",
	} {
		if !MiniMaxRequiresAdaptiveThinking(model) {
			t.Errorf("%s: expected MiniMaxRequiresAdaptiveThinking", model)
		}
		if !AnthropicSupportsReasoningEffort(model) || !AnthropicPrefersReasoningEffort(model) {
			t.Errorf("%s: expected reasoning effort support", model)
		}
		if AnthropicDropsSamplingParameters(model) || AnthropicSummarizesThinkingDetails(model) || AnthropicRejectsForcedToolChoice(model) {
			t.Errorf("%s: should not inherit Claude-only sampling/summary/tool restrictions", model)
		}
		for _, effort := range []string{"", "low", "medium", "high", "xhigh", "max"} {
			if !AnthropicReasoningEffortSupported(model, effort) {
				t.Errorf("%s: effort %q should be supported", model, effort)
			}
		}
		for _, effort := range []string{"none", "minimal", "invalid"} {
			if AnthropicReasoningEffortSupported(model, effort) {
				t.Errorf("%s: effort %q should not be supported", model, effort)
			}
		}
		if !AnthropicThinkingTypeSupported(model, "adaptive") {
			t.Errorf("%s: adaptive thinking_type should be supported", model)
		}
		for _, mode := range []string{"disabled", "between_tools", "enabled"} {
			if AnthropicThinkingTypeSupported(model, mode) {
				t.Errorf("%s: thinking_type %q should not be supported", model, mode)
			}
		}
	}
	for _, model := range []string{"MiniMax-M3", "MiniMax-M2.7", "MiniMax-M4-Preview", "MiniMax-M3.1"} {
		if MiniMaxRequiresAdaptiveThinking(model) {
			t.Errorf("%s: unexpected MiniMaxRequiresAdaptiveThinking match", model)
		}
	}
}

func TestOpenAICyberAndClaude56Rules(t *testing.T) {
	for _, model := range []string{"gpt-6.2-cyber", "openai/gpt-6-2-cyber", "gpt-6-cyber", "gpt-5.6-cyber", "models/GPT-6.2-CYBER"} {
		if !IsOpenAICyber(model) || !OpenAIRequiresResponsesEndpoint(model) || !OpenAIUsesPromptCacheOptions(model) {
			t.Errorf("%s: expected Cyber Responses-only and prompt_cache_options rules", model)
		}
		if IsGPT6(model) || IsGPT62(model) || IsGPT63(model) {
			t.Errorf("%s: should not inherit sibling GPT-6/6.2/6.3 classification", model)
		}
		for _, effort := range []string{"", "none", "minimal", "low", "medium", "high", "xhigh", "max"} {
			if !OpenAIReasoningEffortSupported(model, effort) {
				t.Errorf("%s: should not reject undocumented effort %q locally", model, effort)
			}
		}
		if !OpenAIReasoningModeSupported(model, "pro") || !OpenAIReasoningContextSupported(model, "anything") {
			t.Errorf("%s: should not reject undocumented mode/context locally", model)
		}
	}
	for _, model := range []string{"gpt-6.2-cybernetic", "gpt-6-cybernetic", "gpt-5.5-cyber-preview", "gpt-6.2-astra"} {
		if IsOpenAICyber(model) || OpenAIRequiresResponsesEndpoint(model) {
			t.Errorf("%s: unexpected IsOpenAICyber match", model)
		}
	}

	for _, model := range []string{
		"claude-opus-5-6",
		"anthropic/claude-opus-5.6",
		"global.anthropic.claude-opus-5-6",
		"claude-sonnet-5-6",
		"anthropic/claude-sonnet-5.6",
		"global.anthropic.claude-sonnet-5-6",
		"claude-fable-5-2",
		"global.anthropic.claude-fable-5-2",
		"claude-mythos-5-2",
		"global.anthropic.claude-mythos-5-2",
	} {
		if !AnthropicDropsSamplingParameters(model) ||
			!AnthropicPrefersReasoningEffort(model) ||
			!AnthropicSummarizesThinkingDetails(model) ||
			!AnthropicRejectsForcedToolChoice(model) {
			t.Errorf("%s: missing Claude 5.2/5.6 sampling, summary, or forced tool_choice rules", model)
		}
		if AnthropicSupportsBetweenTools(model) {
			t.Errorf("%s: unexpected between_tools support", model)
		}
		for _, effort := range []string{"", "low", "medium", "high", "xhigh", "max"} {
			if !AnthropicReasoningEffortSupported(model, effort) {
				t.Errorf("%s: effort %q should be supported", model, effort)
			}
		}
		for _, effort := range []string{"none", "minimal", "invalid"} {
			if AnthropicReasoningEffortSupported(model, effort) {
				t.Errorf("%s: effort %q should be rejected", model, effort)
			}
		}
		if !AnthropicThinkingTypeSupported(model, "adaptive") {
			t.Errorf("%s: adaptive thinking_type should be supported", model)
		}
		for _, mode := range []string{"disabled", "between_tools", "enabled", "invalid"} {
			if AnthropicThinkingTypeSupported(model, mode) {
				t.Errorf("%s: thinking_type %q should be rejected", model, mode)
			}
		}
	}
}
