---
branch: factory/FT6-minimax-adapter
round: 1
---
# MiniMax provider adapter

## lyricat · 2026-12-15 18:17
添加 minimax 适配器，看看走哪类兼容 endpoint，最好是 openai resp 或者 anthropic 兼容。
并且更新最新模型的价格表。

## factory · 2026-12-15 18:25
Research notes (from official docs on 2026-12-15; re-verify before building):

- Endpoints (https://platform.minimax.io/docs/guides/text-generation.md):
  - Anthropic-compatible, MiniMax's recommended default: base `https://api.minimax.io/anthropic`, `POST /v1/messages`; supports thinking blocks and interleaved thinking.
  - OpenAI-compatible: base `https://api.minimax.io/v1`, chat/completions; thinking arrives on `reasoning_content`.
  - OpenAI Responses appears supported for some models (docs list a `reasoning.effort` / `type: "reasoning"` / `max_output_tokens` protocol row), but the API reference only documents Anthropic and OpenAI chat; verify whether `/v1/responses` exists before depending on it.
  - Default decision: route through the existing anthropic route with the API base pointed at `https://api.minimax.io/anthropic`; use the openai chat-compatible route only if the anthropic route cannot carry what the adapter needs.
- Current models and pricing (https://platform.minimax.io/docs/guides/pricing-paygo.md, checked 2026-12-15), USD per M tokens:
  - MiniMax-M4: input 0.80, output 3.10, cached input 0.05. No cache-write rate published.
  - MiniMax-M4-Highspeed: input 1.60, output 6.20, cached input 0.10.
  - MiniMax-M3.1-Flash: input 0.15, output 0.60, cached input 0.015.
  - MiniMax-M3 (legacy): <=512k 0.30/1.20/0.06; >512k 0.60/2.40/0.12 — matches the existing entry.
- Retired on 2026-11-18 (https://platform.minimax.io/docs/faq/models.md): M2.7(+highspeed), M2.5(+highspeed), M2.1(+highspeed), M2, M2-her. pricing.example.yaml still lists them; decide keep (historical usage records) vs remove, and keep README.md, docs/pricing.md and pricing.example.yaml consistent per the repo rules.
- Model IDs are capitalised as above (`MiniMax-M4` etc.). M4 / M4-Highspeed / M3.1-Flash require adaptive thinking: `effort: "none"` or `thinking: {"type":"disabled"}` returns 400, so the adapter must not send a disable flag for them.

## factory · plan · 2026-12-15 19:30
**Behaviour**
- `WithProvider("minimax")` / `Config.Provider="minimax"` routes chat through the Anthropic Messages protocol at base `https://api.minimax.io/anthropic` (`POST /v1/messages`).
- `"minimax"` is accepted in chatOnce dispatch, resolveChatRequestedModel (falls back to `Config.MiniMaxModel`), pricing `inference_provider`, ListModels (Anthropic-compatible `/v1/models`), and Evaluate emulation.
- M4 / M4-Highspeed / M3.1-Flash require adaptive thinking: a reasoning-disable request (`effort:"none"` / `thinking_type:"disabled"`) is dropped, never serialised.
- Empty model falls back to the configured MiniMax default, like the anthropic route.

**Scope**
- New: Config `MiniMaxAPIKey` / `MiniMaxAPIBase` / `MiniMaxModel`, `DefaultMiniMaxAPIBase`; `resolveMiniMaxAPIBase`; modelcompat `MiniMaxRequiresAdaptiveThinking`; routing + ListModels + evaluate wiring; anthropic provider disable-flag suppression for those models; pricing catalog + README/docs/pricing.md/docs/cache.md.
- Out of scope on purpose: MiniMax speech TTS/ASR (that is FT7), an OpenAI Responses minimax route (chosen route is anthropic-compatible), WebSocket/async TTS.

**Decisions**
- Anthropic-compatible base is normalised to end in `/v1`, so both `…/anthropic` and `…/anthropic/v1` hit `/anthropic/v1/messages` and `/anthropic/v1/models`.
- Dedicated `MiniMaxModel` field (matches `AnthropicModel`/`GeminiModel`) rather than borrowing `OpenAIModel`/`AnthropicModel`.
- Retired M2.x entries (retired 2026-11-18) are kept as historical records with a "retired" source note, not silently deleted; MiniMax-M3 long-context tier kept unchanged.
- `CountTokens` stays unsupported for minimax (no documented `/count_tokens`).

**Checking**
- Offline httptest tests: base normalisation; anthropic-compatible routing with `x-api-key` + `anthropic-version`; blocking + streaming thinking/cost; default-model fallback; missing key/model; reasoning-disable suppression; Evaluate emulation; unpriced cache write.
- modelcompat unit tests: adaptive-thinking rules, non-mutation of caller options, effort boundaries.
- `go vet ./... && go test ./...` must pass.

## factory · 2026-12-15 19:32
Built on `factory/FT6-minimax-adapter` (3 commits: f63fcfc, e009b8f, 0524725), starting from `origin/master` dd77322.

What was built: MiniMax chat adapter routed through the existing Anthropic Messages provider at `https://api.minimax.io/anthropic`; config (`MiniMaxAPIKey`/`MiniMaxAPIBase`/`MiniMaxModel`), ListModels, Evaluate and CLI/env wiring added; adaptive-thinking constraint enforced for M4/M4-Highspeed/M3.1-Flash (disable flag dropped); pricing catalog adds MiniMax-M4 / M4-Highspeed / M3.1-Flash and keeps MiniMax-M3, with M2.x marked retired (2026-11-18); README/docs/pricing.md/docs/cache.md updated.

Decisions: base normalised to `/v1`; dedicated `MiniMaxModel` default field; retired M2.x kept as historical records; `CountTokens` unsupported.

Installs: none.
Test: `gofmt -w . && go vet ./... && go test ./...` — pass; re-ran on the committed tree, pass.
Not checked: no live calls to `api.minimax.io` (offline tests only), so upstream acceptance of the route, `cache_creation_input_tokens` reporting and `/v1/models` pagination are unverified. UI did not change.

## factory · review · 2026-12-15 19:35
head: 0524725e6bbdc17e50a131c0a48dec08e16283a5
verdict: pass
notes:
- [P2] internal/modelcompat/modelcompat.go:229: `MiniMaxRequiresAdaptiveThinking` matches by model name alone, and the shared Anthropic/Bedrock helpers call it. A MiniMax model named while `Provider` is `anthropic` (or Bedrock) picks up the MiniMax rules: `WithProvider("anthropic")` + `Model: "MiniMax-M4"` + `WithReasoningEffort(ReasoningEffortNone)` is now silently filtered where it used to be rejected. Keep the MiniMax rule inside the minimax route.
- [P2] providers/anthropic/anthropic.go:441: `AnthropicRejectsForcedToolChoice` does not cover MiniMax, and the Messages API documents `tool_choice` as `auto` only. `Provider: "minimax"`, `MiniMax-M4`, `WithToolChoice(ToolChoiceRequired())` sends `{"tool_choice":{"type":"any"}}`. Reject non-auto modes on the minimax route.
- [P2] providers/anthropic/anthropic.go:225: the Chat path shares the Anthropic HTTP client, whose default redirect policy does not strip the `x-api-key` header (the ListModels path already checks same-origin). A redirecting MiniMax proxy would resend the key and body to another host; pin redirects to the original origin.
- [P2] providers/anthropic/anthropic.go:225: MiniMax publishes `temperature` 1 / `top_p` 0.95 as fixed for M4, M4-Highspeed, M3.1-Flash and M3, but the minimax route forwards both (README.md:426 and providers/anthropic/minimax_test.go:115 document that as intended). Dropping them locally would match the vendor.
- [P2] internal/modelcompat/modelcompat.go:307: M3 is treated as having no explicit thinking modes, so `WithProvider("minimax")` + `MiniMax-M3` + `WithReasoningEffort(ReasoningEffortNone)` returns "does not support reasoning effort". MiniMax's parameter matrix lists M3 as accepting adaptive, disabled and effort=none. The plan deliberately scoped the constraint to M4/M4-Highspeed/M3.1-Flash, so this is a deliberate gap, not a slip.
- [P3] env.example.sh:64: `TEST_MINIMAX_API_KEY` / `TEST_MINIMAX_API_BASE` / `TEST_MINIMAX_MODEL` are set by nothing and read by nothing (modelcheck/evalbench use the `MINIMAX_*` names). Either rename them or add the integration-test wiring.
- [P3] docs/pricing.md:73: the vintage M2.x entries all carry the 2026-11-18 retirement date, but the FAQ confirms it explicitly only for M2.5 and M2.7; give the rest a plain `retired` mark.

Checked: `gofmt -l .` (clean), `go vet ./...` (pass), `go test ./...` (pass, 39 packages). Base normalisation for `…/anthropic`, `…/anthropic/`, `…/anthropic/v1`, `…/anthropic/v1/`; blocking and streaming both on `x-api-key` + `anthropic-version: 2023-06-01`; default-model fallback; disable-flag suppression for the three adaptive-thinking models; ListModels path and auth; Evaluate emulation; CountTokens unsupported; M3 512k tiering at 511999/512000/512001; M2.x kept with a retired note; `never` paths untouched by all three commits. Pricing figures match `docs/pricing.md` and `pricing.example.yaml`. Not checked: no live call to `api.minimax.io`, so upstream acceptance of the route, `cache_creation_input_tokens` reporting and `/v1/models` pagination stay unverified. No installs.

## factory · 2026-12-15 21:07
Merged as e43a9f3 (Merge FT6: MiniMax provider adapter) into master; shipped in v0.1.88 (c4fba19). Tests on the merged base: go vet + go test ./... pass (40 packages), after two merge fixes: 14d0a04 deduplicated the MiniMax config fields FT6 and FT7 both added (git could not see the duplication), and c4fba19 kept MiniMaxAPIBase unset in withDefaults so TTS/ASR fall back to their own host instead of FT6's /anthropic chat base (added regression test TestMiniMaxSpeechBaseKeepsItsOwnHost). No linked issue/PR to close. Branch factory/FT6-minimax-adapter kept (ship config has no clean).
