package modelcompat

import (
	"net/url"
	"strings"
)

func Normalize(model string) string {
	model = strings.TrimSpace(strings.ToLower(model))
	model = strings.TrimPrefix(model, "models/")
	if idx := strings.LastIndex(model, "/"); idx >= 0 {
		model = model[idx+1:]
	}
	if !strings.Contains(model, ".") {
		return model
	}
	var b strings.Builder
	b.Grow(len(model))
	for i := 0; i < len(model); i++ {
		ch := model[i]
		if ch == '.' && i > 0 && i+1 < len(model) && isASCIIDigit(model[i-1]) && isASCIIDigit(model[i+1]) {
			b.WriteByte('-')
			continue
		}
		b.WriteByte(ch)
	}
	return b.String()
}

func IsKimiK3(model string) bool {
	return modelHasPrefix(Normalize(model), "kimi-k3")
}

func KimiUsesFixedSampling(model string) bool {
	model = Normalize(model)
	return IsKimiK3(model) ||
		modelHasPrefix(model, "kimi-k2-6") ||
		modelHasPrefix(model, "kimi-k2-5")
}

// IsGemini4 reports whether model is a Gemini 4 model with confirmed API rules.
// Rules were checked on 2026-12-21 against https://aistudio.google.com/docs/thinking,
// https://aistudio.google.com/docs/openai, and the per-model pages for Carbon,
// Argon, Neon, Hydrogen, and Helium. Unlisted Gemini 4 IDs are not covered.
func IsGemini4(model string) bool {
	model = Normalize(model)
	return modelHasPrefix(model, "gemini-4-carbon") ||
		modelHasPrefix(model, "gemini-4-argon") ||
		modelHasPrefix(model, "gemini-4-neon") ||
		modelHasPrefix(model, "gemini-4-hydrogen") ||
		modelHasPrefix(model, "gemini-helium")
}

// Gemini4ThinkingLevelSupported reports whether a native generateContent
// thinkingLevel is accepted. Gemini 4 models cannot disable thinking; only
// Helium accepts minimal, and Neon, Hydrogen, and Helium accept xhigh.
func Gemini4ThinkingLevelSupported(model, level string) bool {
	model = Normalize(model)
	switch level {
	case "minimal":
		return modelHasPrefix(model, "gemini-helium")
	case "low", "medium", "high":
		return IsGemini4(model)
	case "xhigh":
		return modelHasPrefix(model, "gemini-4-neon") ||
			modelHasPrefix(model, "gemini-4-hydrogen") ||
			modelHasPrefix(model, "gemini-helium")
	default:
		return false
	}
}

// Gemini4OpenAIReasoningEffortSupported reports whether the Gemini
// OpenAI-compatible endpoint accepts reasoning_effort for a Gemini 4 model.
// Per https://aistudio.google.com/docs/openai (checked 2026-12-21), minimal is
// supported on gemini-helium and returns HTTP 400 INVALID_ARGUMENT on Carbon,
// Neon, and Hydrogen; none is not supported on any Gemini 4 model.
func Gemini4OpenAIReasoningEffortSupported(model, effort string) bool {
	if effort == "" {
		return true
	}
	return Gemini4ThinkingLevelSupported(model, effort)
}

// museModels lists the Meta Model API chat model IDs with confirmed request
// rules. Contributor-mode IDs (`<id>-contributor`) match by prefix. Rules were
// checked on 2026-12-09 against https://dev.meta.ai/docs/reasoning.md,
// https://dev.meta.ai/docs/protocols/chat-completions.md,
// https://dev.meta.ai/docs/tool-calling.md, and
// https://dev.meta.ai/docs/choose-a-model.md. Other Muse IDs are not covered.
var museModels = []string{
	"muse-spark-1-3",
	"muse-spark-1-2",
	"muse-spark-1-1",
	"muse-wonder-1-0",
	"muse-ember-1-1",
	"muse-ember-1-0",
}

// IsMuse reports whether model is a Meta Muse Spark, Wonder, or Ember chat
// model with confirmed API rules. These models always reason, accept only
// tool_choice auto, reject stop, n above 1, logprobs, and logit_bias, do not
// support presence or frequency penalties, and take max_completion_tokens
// (reasoning included) as the output limit.
func IsMuse(model string) bool {
	model = Normalize(model)
	for _, id := range museModels {
		if modelHasPrefix(model, id) {
			return true
		}
	}
	return false
}

// MuseReasoningEffortSupported reports whether a Muse model accepts effort.
// Meta lists none, minimal, low, medium, high, xhigh, and max; none returns
// HTTP 400 on every Muse model, and max is available only on muse-wonder-1.0,
// muse-spark-1.3 in Standard mode, muse-ember-1.1, and muse-ember-1.0. An
// empty effort leaves the model default (high on Spark, max on Wonder and
// Ember).
func MuseReasoningEffortSupported(model, effort string) bool {
	switch effort {
	case "", "minimal", "low", "medium", "high", "xhigh":
		return true
	case "max":
		model = Normalize(model)
		return model == "muse-spark-1-3" ||
			modelHasPrefix(model, "muse-wonder-1-0") ||
			modelHasPrefix(model, "muse-ember-1-1") ||
			modelHasPrefix(model, "muse-ember-1-0")
	default:
		return false
	}
}

func DeepSeekUsesThinkingMode(model string) bool {
	model = Normalize(model)
	return modelHasPrefix(model, "deepseek-flash") ||
		modelHasPrefix(model, "deepseek-v4-1-flash") ||
		modelHasPrefix(model, "deepseek-v4-flash") || modelHasPrefix(model, "deepseek-v4-pro")
}

// arkSeedThinkingModels lists the Doubao / Seed model IDs on Volcengine Ark and
// BytePlus ModelArk that accept thinking.type=disabled on Chat Completions.
// They think by default. The set is explicit, not inferred from the family
// name, because some Seed models cannot think (doubao-seed-character-251128,
// doubao-seed-translation-250915). Ark-hosted GLM and DeepSeek models are out
// of scope and deliberately absent. Sources, checked 2026-12-16:
//   - Volcengine model list, https://docs.volcengine.com/docs/82379/1330310
//     (深度思考 label per model)
//   - Volcengine deep thinking, https://docs.volcengine.com/docs/82379/1449737
//     (thinking.type enabled (default) / disabled per model)
//   - BytePlus ModelArk deep thinking,
//     https://docs.byteplus.com/en/docs/modelark/deep-thinking (regional IDs)
var arkSeedThinkingModels = map[string]bool{
	// Volcengine Ark (cn-beijing).
	"doubao-seed-evolving":         true,
	"doubao-seed-2-2-turbo-261215": true,
	"doubao-seed-2-1-pro-260915":   true,
	"doubao-seed-2-1-lite-260915":  true,
	"doubao-seed-2-1-turbo-260628": true,
	"doubao-seed-2-1-pro-260628":   true,
	"doubao-seed-2-0-pro-260215":   true,
	"doubao-seed-2-0-lite-260428":  true,
	"doubao-seed-2-0-mini-260428":  true,
	"doubao-seed-character-260628": true,
	// BytePlus ModelArk regional IDs.
	"dola-seed-2-1-turbo-260628":   true,
	"seed-2-0-pro-260328":          true,
	"seed-2-0-lite-260428":         true,
	"seed-2-0-mini-260428":         true,
	"seed-2-0-code-preview-260328": true,
}

// ArkSeedUsesThinkingMode reports whether model is a Doubao / Seed model on
// Volcengine Ark or BytePlus ModelArk that accepts thinking.type=disabled.
// Matching is exact on the normalized model ID; the caller's ID is still the
// one sent. Ark endpoint IDs (ep-...) and unlisted models return false, so no
// thinking field is added for them.
func ArkSeedUsesThinkingMode(model string) bool {
	return arkSeedThinkingModels[Normalize(model)]
}

// ArkSeedThinkingDisabled reports whether reasoning effort turns thinking off
// for a model in the ArkSeedUsesThinkingMode set. Volcengine's deep thinking
// guide (https://docs.volcengine.com/docs/82379/1449737, updated 2026-12-07,
// checked 2026-12-08) says, for every Doubao Seed model in that set, that
// minimal turns thinking off and none maps to minimal; the ark provider sends
// none as thinking.type=disabled. Other efforts, and no effort (the model's
// default), keep thinking on. The BytePlus regional IDs follow the same rule;
// BytePlus's guide maps none to minimal for Seed 2.0, but its body could not
// be read on 2026-12-08 to confirm the table per ID.
func ArkSeedThinkingDisabled(effort string) bool {
	return effort == "none" || effort == "minimal"
}

// arkSeedNoPenaltyModels lists the Ark / ModelArk IDs of the Doubao-Seed-2.0
// and later series. Volcengine's Chat API reference says of both
// frequency_penalty and presence_penalty: "Doubao-Seed-2.0 及后续系列 ... 都不支持该参数"
// (https://docs.volcengine.com/docs/82379/1494384, checked 2026-12-08). The
// rule names the series, so the set holds only IDs that belong to it by their
// model list entry: doubao-seed-evolving and the character and translation
// models are not named and are left out. The BytePlus regional IDs are the
// same series; BytePlus's own Chat API page could not be read to confirm.
var arkSeedNoPenaltyModels = map[string]bool{
	"doubao-seed-2-2-turbo-261215": true,
	"doubao-seed-2-1-pro-260915":   true,
	"doubao-seed-2-1-lite-260915":  true,
	"doubao-seed-2-1-turbo-260628": true,
	"doubao-seed-2-1-pro-260628":   true,
	"doubao-seed-2-0-pro-260215":   true,
	"doubao-seed-2-0-lite-260428":  true,
	"doubao-seed-2-0-mini-260428":  true,
	"dola-seed-2-1-turbo-260628":   true,
	"seed-2-0-pro-260328":          true,
	"seed-2-0-lite-260428":         true,
	"seed-2-0-mini-260428":         true,
	"seed-2-0-code-preview-260328": true,
}

// MiniMax M3 / M3.1-Flash / M4 compatibility rules, checked 2026-12-16 against
// https://platform.minimaxi.com/docs/guides/text-models-matrix,
// https://platform.minimaxi.com/docs/api-reference/text-chat-openai,
// https://platform.minimaxi.com/docs/api-reference/text-anthropic-api, and
// https://platform.minimaxi.com/docs/api-reference/responses-create:
//   - MiniMax-M4, MiniMax-M4-Highspeed, and MiniMax-M3.1-Flash always use
//     adaptive thinking (default effort max), accept efforts
//     low/medium/high/xhigh/max, and reject disabled/none.
//   - MiniMax-M3 supports adaptive or disabled thinking without depth tuning
//     (none disables thinking on OpenAI Chat/Responses; effort is not accepted
//     on Anthropic Messages).
//   - All four fix temperature (1) and top_p (0.95), accept only tool_choice
//     auto, and return raw reasoning text rather than reasoning.summary /
//     thinking.display.
var miniMaxAdaptiveModels = map[string]bool{
	"minimax-m4":           true,
	"minimax-m4-highspeed": true,
	"minimax-m3-1-flash":   true,
}

// IsMiniMaxM3OrLater reports whether model is a current MiniMax M3, M3.1-Flash,
// or M4 entry with confirmed API parameter rules.
func IsMiniMaxM3OrLater(model string) bool {
	m := Normalize(model)
	return miniMaxAdaptiveModels[m] || m == "minimax-m3"
}

// IsMiniMaxAdaptive reports whether model is a MiniMax model that requires
// adaptive thinking and supports effort low..max.
func IsMiniMaxAdaptive(model string) bool {
	return miniMaxAdaptiveModels[Normalize(model)]
}

// ResponsesOmitsReasoningSummary reports whether model returns raw reasoning
// text on the Responses API and does not accept reasoning.summary
// (MiniMax M3 / M3.1-Flash / M4).
func ResponsesOmitsReasoningSummary(model string) bool {
	return IsMiniMaxM3OrLater(model)
}

// IsMiniMaxChinaBase reports whether base points at an official MiniMax China
// API host (minimaxi.com, minimax.cn, or minimax.chat, including subdomains).
func IsMiniMaxChinaBase(base string) bool {
	base = strings.TrimSpace(base)
	if base == "" {
		return false
	}
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	for _, domain := range []string{"minimaxi.com", "minimax.cn", "minimax.chat"} {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			return true
		}
	}
	return false
}

// ArkSeedDropsPenalties reports whether model rejects frequency_penalty and
// presence_penalty on Ark Chat Completions.
func ArkSeedDropsPenalties(model string) bool {
	return arkSeedNoPenaltyModels[Normalize(model)]
}

// ArkSeedDropsLogprobs reports whether model rejects logprobs, top_logprobs,
// and logit_bias on Ark Chat Completions. Volcengine's Chat API reference says
// deep-thinking models (capability tag 深度思考 on the model list) do not
// support them (https://docs.volcengine.com/docs/82379/1494384, checked
// 2026-12-08). That is the set behind ArkSeedUsesThinkingMode, and the rule
// holds whether thinking is enabled or disabled for the request.
func ArkSeedDropsLogprobs(model string) bool {
	return arkSeedThinkingModels[Normalize(model)]
}

// MiniMaxRequiresAdaptiveThinking reports whether model is a MiniMax model that
// requires adaptive thinking and rejects thinking-disable flags
// (output_config.effort="none" or thinking.type="disabled") with HTTP 400.
// Checked 2026-12-15 against https://platform.minimax.io/docs/guides/text-generation.md.
func MiniMaxRequiresAdaptiveThinking(model string) bool {
	model = Normalize(model)
	return model == "minimax-m4" ||
		model == "minimax-m4-highspeed" ||
		model == "minimax-m3-1-flash"
}

func AnthropicDropsSamplingParameters(model string) bool {
	model = Normalize(model)
	return strings.Contains(model, "fable-5") ||
		strings.Contains(model, "haiku-5-5") ||
		strings.Contains(model, "mythos-5") ||
		strings.Contains(model, "opus-5") ||
		strings.Contains(model, "sonnet-5") ||
		strings.Contains(model, "opus-4-8") ||
		strings.Contains(model, "opus-4-7")
}

func AnthropicSupportsReasoningEffort(model string) bool {
	if IsMiniMaxM3OrLater(model) || DeepSeekUsesThinkingMode(model) {
		return true
	}
	model = strings.ToLower(model)
	return strings.Contains(model, "opus-4-5") || AnthropicPrefersReasoningEffort(model)
}

func AnthropicPrefersReasoningEffort(model string) bool {
	if IsMiniMaxAdaptive(model) || DeepSeekUsesThinkingMode(model) {
		return true
	}
	model = Normalize(model)
	return strings.Contains(model, "fable-5") ||
		strings.Contains(model, "haiku-5-5") ||
		strings.Contains(model, "mythos-5") ||
		strings.Contains(model, "opus-5") ||
		strings.Contains(model, "sonnet-5") ||
		strings.Contains(model, "opus-4-8") ||
		strings.Contains(model, "opus-4-7") ||
		strings.Contains(model, "opus-4-6") ||
		strings.Contains(model, "sonnet-4-6") ||
		MiniMaxRequiresAdaptiveThinking(model)
}

func anthropicBaseModel(model string) string {
	model = Normalize(model)
	// Bedrock IDs may include an inference profile and the anthropic namespace.
	if idx := strings.LastIndex(model, "."); idx >= 0 {
		model = model[idx+1:]
	}
	return model
}

// anthropicAlwaysOnAdaptiveModel reports whether model runs adaptive thinking
// with no off switch (rejecting thinking.type "disabled", "between_tools", and
// manual "enabled" budgets, rejecting effort "none"/"minimal", and rejecting
// forced tool_choice "any"/"tool"). Checked 2026-12-22 against the Claude Opus
// 5.6, Sonnet 5.6, Opus 5.5, and Fable/Mythos 5.2 migration guides.
func anthropicAlwaysOnAdaptiveModel(model string) bool {
	base := anthropicBaseModel(model)
	return modelHasPrefix(base, "claude-fable-5-2") ||
		modelHasPrefix(base, "claude-mythos-5-2") ||
		modelHasPrefix(base, "claude-fable-5-1") ||
		modelHasPrefix(base, "claude-mythos-5-1") ||
		modelHasPrefix(base, "claude-opus-5-6") ||
		modelHasPrefix(base, "claude-opus-5-5") ||
		modelHasPrefix(base, "claude-sonnet-5-6")
}

func AnthropicSummarizesThinkingDetails(model string) bool {
	norm := Normalize(model)
	base := anthropicBaseModel(model)
	return strings.Contains(norm, "opus-5") ||
		strings.Contains(norm, "opus-4-8") ||
		strings.Contains(norm, "opus-4-7") ||
		strings.Contains(norm, "haiku-5-5") ||
		strings.Contains(norm, "fable-5") ||
		strings.Contains(norm, "mythos-5") ||
		modelHasPrefix(base, "claude-sonnet-5-6") ||
		AnthropicSupportsBetweenTools(model)
}

func AnthropicSupportsBetweenTools(model string) bool {
	return modelHasPrefix(anthropicBaseModel(model), "claude-sonnet-5-5")
}

func AnthropicRejectsForcedToolChoice(model string) bool {
	return anthropicAlwaysOnAdaptiveModel(model) || AnthropicSupportsBetweenTools(model)
}

func AnthropicSupportsOnlyAutoToolChoice(model string) bool {
	return IsMiniMaxM3OrLater(model)
}

func AnthropicReasoningEffortSupported(model, effort string) bool {
	if IsMiniMaxAdaptive(model) {
		switch effort {
		case "", "low", "medium", "high", "xhigh", "max":
			return true
		default:
			return false
		}
	}
	if Normalize(model) == "minimax-m3" {
		return effort == "" || effort == "none"
	}
	if DeepSeekUsesThinkingMode(model) {
		switch effort {
		case "", "none", "minimal", "low", "medium", "high", "xhigh", "max":
			return true
		default:
			return false
		}
	}
	if !strings.Contains(Normalize(model), "claude-haiku-5-5") &&
		!anthropicAlwaysOnAdaptiveModel(model) &&
		!AnthropicSupportsBetweenTools(model) {
		return true
	}
	switch effort {
	case "", "low", "medium", "high", "xhigh", "max":
		return true
	default:
		return false
	}
}

// AnthropicThinkingTypeSupported validates explicit thinking modes across
// the native API and Bedrock inference profile IDs.
func AnthropicThinkingTypeSupported(model, mode string) bool {
	if DeepSeekUsesThinkingMode(model) {
		return mode == "enabled" || mode == "disabled" || mode == "adaptive"
	}
	if IsMiniMaxAdaptive(model) {
		return mode == "adaptive"
	}
	if Normalize(model) == "minimax-m3" {
		return mode == "adaptive" || mode == "disabled"
	}
	if strings.Contains(Normalize(model), "claude-haiku-5-5") {
		return mode == "adaptive" || mode == "disabled"
	}
	if MiniMaxRequiresAdaptiveThinking(model) || anthropicAlwaysOnAdaptiveModel(model) {
		return mode == "adaptive"
	}
	return AnthropicSupportsBetweenTools(model) && (mode == "adaptive" || mode == "between_tools")
}

func NormalizeKimiReasoningEffort(model, effort string) (string, bool) {
	if !IsKimiK3(model) {
		return effort, true
	}

	effort = strings.TrimSpace(strings.ToLower(effort))
	switch effort {
	case "", "low", "high", "max":
		return effort, true
	case "xhigh":
		return "max", true
	default:
		return effort, false
	}
}

func OpenAIDropsSampling(model, reasoningEffort string, reasoningRequested bool) bool {
	model = Normalize(model)
	if IsGPT62(model) || IsGPT63(model) {
		// Both reject effort none, so sampling and logprobs are never accepted.
		return true
	}
	if IsGPT6(model) {
		return IsGPT6Astra(model) || strings.TrimSpace(strings.ToLower(reasoningEffort)) != "none"
	}
	if !strings.HasPrefix(model, "gpt-5") {
		return false
	}
	if modelHasPrefix(model, "gpt-5-5") {
		return true
	}
	if openAIGPT5AllowsSamplingWithNoReasoning(model) {
		effort := strings.TrimSpace(strings.ToLower(reasoningEffort))
		return reasoningRequested && effort != "none"
	}
	return true
}

func OpenAIRequires24hPromptCacheRetention(model string) bool {
	model = Normalize(model)
	return modelHasPrefix(model, "gpt-5-5")
}

// OpenAIUsesPromptCacheOptions reports whether model uses
// prompt_cache_options.ttl and explicit prompt_cache_breakpoint markers instead
// of the legacy prompt_cache_retention field. Keep in sync with docs/cache.md.
func OpenAIUsesPromptCacheOptions(model string) bool {
	model = Normalize(model)
	return openAIUsesGPT6Parameters(model) || modelHasPrefix(model, "gpt-6-1-sol") || IsGPT62(model) || IsGPT63(model) || IsOpenAICyber(model)
}

// IsOpenAICyber reports whether model is an OpenAI Daybreak Cyber model with
// confirmed API rules (gpt-6.2-cyber, gpt-6-cyber, gpt-5.6-cyber). Checked
// 2026-12-22 against https://developers.openai.com/api/docs/models/gpt-6.2-cyber,
// https://developers.openai.com/api/docs/models/gpt-6-cyber,
// https://developers.openai.com/api/docs/models/gpt-5.6-cyber, and
// https://developers.openai.com/api/docs/guides/daybreak. All three support
// only the Responses API (/v1/responses) and use prompt_cache_options; OpenAI
// does not publish reasoning effort/mode/context constraints for them, so they
// do not inherit sibling Astra/Sol reasoning checks.
func IsOpenAICyber(model string) bool {
	model = Normalize(model)
	return modelHasPrefix(model, "gpt-6-2-cyber") ||
		modelHasPrefix(model, "gpt-6-cyber") ||
		modelHasPrefix(model, "gpt-5-6-cyber")
}

// OpenAIRequiresResponsesEndpoint reports whether model is supported only on
// OpenAI's Responses API (/v1/responses) and not on Chat Completions
// (/v1/chat/completions) when talking to api.openai.com.
func OpenAIRequiresResponsesEndpoint(model string) bool {
	return IsOpenAICyber(model)
}

// OpenAIRejectsPromptCacheOptions reports whether model is known to use only the
// legacy prompt_cache_retention field. Unknown models are not rejected.
func OpenAIRejectsPromptCacheOptions(model string) bool {
	model = Normalize(model)
	return modelHasPrefix(model, "gpt-5-4") || modelHasPrefix(model, "gpt-5-5")
}

func IsGPT6(model string) bool {
	model = Normalize(model)
	return modelHasPrefix(model, "gpt-6-astra") ||
		modelHasPrefix(model, "gpt-6-1-terra") ||
		modelHasPrefix(model, "gpt-6-sol") || modelHasPrefix(model, "gpt-6-luna")
}

func OpenAIRequiresResponsesForTools(model string) bool {
	return IsGPT6Astra(model) || modelHasPrefix(Normalize(model), "gpt-6-1-terra") || IsGPT62(model) || IsGPT63(model)
}

// IsGPT62 reports whether model is GPT-6.2 Astra or Sol. Rules were checked on
// 2026-11-18 against https://developers.openai.com/api/docs/models/gpt-6.2-astra,
// https://developers.openai.com/api/docs/models/gpt-6.2-sol, and the
// latest-model, reasoning, and prompt-caching guides. Both reject effort none,
// require omitting sampling and logprob fields, require the Responses API for
// tool calling, and use prompt_cache_options. OpenAI does not yet publish their
// full effort list or reasoning.context support, so only none is rejected
// locally and context is not validated. GPT-6.2 does not inherit the GPT-6
// parameter checks.
func IsGPT62(model string) bool {
	model = Normalize(model)
	return modelHasPrefix(model, "gpt-6-2-astra") || modelHasPrefix(model, "gpt-6-2-sol")
}

// IsGPT63 reports whether model is GPT-6.3 Astra. Rules were checked on
// 2026-12-12 against:
//   - https://developers.openai.com/api/docs/models/gpt-6.3-astra and
//     https://developers.openai.com/api/docs/guides/reasoning: effort is low,
//     medium, high, xhigh, or max, and reasoning.mode pro is not supported.
//   - https://developers.openai.com/api/docs/guides/prompt-caching: it uses
//     prompt_cache_options, like every model from GPT-5.6 on.
//   - https://developers.openai.com/api/docs/guides/latest-model/gpt-6.3-astra:
//     other GPT-6.2 Astra settings stay the same when migrating.
//
// The sampling, logprob, and Responses-only tool calling rules come from that
// last statement and the GPT-6.2 guide
// (https://developers.openai.com/api/docs/guides/latest-model/gpt-6.2-astra);
// OpenAI does not yet publish them for GPT-6.3 by name. It also does not
// publish the default effort or reasoning.context support, so context is not
// validated. Other GPT-6.3 IDs are not covered.
func IsGPT63(model string) bool {
	return modelHasPrefix(Normalize(model), "gpt-6-3-astra")
}

// IsOfficialOpenAIBase reports whether a Chat Completions base URL points at
// OpenAI's own API. An empty base means the SDK default, which is official.
// The Responses-routing rules for GPT-6 (tool calling must go through
// /v1/responses) describe api.openai.com; an OpenAI-compatible gateway serving
// GPT-6 model IDs over Chat Completions handles that translation itself, so
// those rules are not applied to it.
func IsOfficialOpenAIBase(base string) bool {
	base = strings.TrimSpace(base)
	if base == "" {
		return true
	}
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return false
	}
	return strings.EqualFold(u.Hostname(), "api.openai.com")
}

func IsGPT6Astra(model string) bool {
	return modelHasPrefix(Normalize(model), "gpt-6-astra")
}

func OpenAIReasoningEffortSupported(model, effort string) bool {
	if IsGemini4(model) {
		return Gemini4OpenAIReasoningEffortSupported(model, effort)
	}
	if IsMiniMaxAdaptive(model) {
		switch effort {
		case "", "low", "medium", "high", "xhigh", "max":
			return true
		default:
			return false
		}
	}
	if Normalize(model) == "minimax-m3" {
		return effort == "" || effort == "none"
	}
	if IsGPT62(model) {
		return effort != "none"
	}
	if IsMuse(model) {
		return MuseReasoningEffortSupported(model, effort)
	}
	if !openAIUsesGPT6Parameters(Normalize(model)) && !IsGPT63(model) {
		return true
	}
	switch effort {
	case "none":
		return !IsGPT6Astra(model) && !IsGPT63(model)
	case "", "low", "medium", "high", "xhigh", "max":
		return true
	default:
		return false
	}
}

func OpenAIReasoningModeSupported(model, mode string) bool {
	if IsGPT63(model) {
		return mode == "" || mode == "standard"
	}
	if !openAIUsesGPT6Parameters(Normalize(model)) && !IsGPT62(model) {
		return true
	}
	switch mode {
	case "", "standard", "pro":
		return true
	default:
		return false
	}
}

func OpenAIReasoningContextSupported(model, context string) bool {
	if !openAIUsesGPT6Parameters(Normalize(model)) {
		return true
	}
	switch context {
	case "", "auto", "current_turn", "all_turns":
		return true
	default:
		return false
	}
}

// openAIUsesGPT6Parameters reports whether model uses the GPT-5.6/GPT-6
// reasoning parameter set. GPT-6.1 Sol and Daybreak Cyber models are not
// included until their reasoning rules are confirmed separately from their
// cache policy.
func openAIUsesGPT6Parameters(model string) bool {
	return (modelHasPrefix(model, "gpt-5-6") && !IsOpenAICyber(model)) || IsGPT6(model)
}

func openAIGPT5AllowsSamplingWithNoReasoning(model string) bool {
	return modelHasPrefix(model, "gpt-5-1") ||
		modelHasPrefix(model, "gpt-5-2") ||
		modelHasPrefix(model, "gpt-5-4")
}

func modelHasPrefix(model, prefix string) bool {
	return model == prefix || strings.HasPrefix(model, prefix+"-")
}

func isASCIIDigit(ch byte) bool {
	return ch >= '0' && ch <= '9'
}
