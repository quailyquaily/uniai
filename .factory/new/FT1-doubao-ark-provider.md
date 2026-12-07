# Doubao (Volcengine Ark) chat provider

## lyricat · 2026-12-07 23:02
Add ByteDance Doubao as a chat provider. Doubao is served by Volcengine Ark, which has an OpenAI-compatible Chat Completions API, so it should go through the existing `providers/openai` route like `deepseek`, `xai`, `groq` and `meta`.

What I want:

- A provider named `ark`, with `doubao` accepted as an alias. Ark also hosts GLM, Kimi and DeepSeek models, so the provider is named after the host.
- Default base `https://ark.cn-beijing.volces.com/api/v3`, auth `Authorization: Bearer <key>` from `OpenAIAPIKey`. Setting `OpenAIAPIBase` points it at another region, such as BytePlus ModelArk `https://ark.ap-southeast.bytepluses.com/api/v3`. Follow `resolveMetaAPIBase` / `resolveSakanaAPIBase`.
- Wire it everywhere the other OpenAI-compatible providers are listed: `chatOnce` in `client.go`, `GetConfig` in `client_config.go`, `ListModels` in `models.go` (if Ark has a models endpoint), Evaluate in `evaluate.go`, and the `cmd/` tools (`stream`, `speedtest`, `evalbench`, `modelcheck`).
- First pass: Doubao Seed text models on Chat Completions only. Leave Ark-hosted GLM, Kimi and DeepSeek, the Responses API, explicit context caching, and the image, embedding and video endpoints for later items; list them as not supported in the README.

Thinking: Seed models think by default. Chat Completions turns it off with `thinking: {"type": "disabled"}`, which `providers/openai/openai.go` already sends for DeepSeek when reasoning effort is `none` (`modelcompat.DeepSeekUsesThinkingMode`). Extend that to the Seed models that support deep thinking, per model, not by family name. `reasoning_content` is already parsed (`internal/oaicompat/result.go`) and replayed (`internal/oaicompat/convert.go`); check that Ark needs it replayed on tool-call turns and that it works.

Follow the New Model Compatibility Checks in AGENTS.md for every model added, with source links and the check date. What I already found on 2026-12-07 (verify it, and fill in what is missing):

- Models (https://docs.volcengine.com/docs/82379/1330310): `doubao-seed-2-1-pro-260915`, `doubao-seed-2-1-lite-260915`, `doubao-seed-2-1-turbo-260628`, `doubao-seed-2-1-pro-260628`, `doubao-seed-2-0-pro-260215` (marked going offline), `doubao-seed-2-0-lite-260428`, `doubao-seed-2-0-mini-260428`, `doubao-seed-character-260628`, `doubao-seed-character-251128` (no deep thinking), `doubao-seed-translation-250915`. Default max output is 4K for all of them.
- Chat API (https://docs.volcengine.com/docs/ark/chat-api): not yet checked: `max_tokens` vs `max_completion_tokens`, sampling limits for thinking models, `response_format` and `json_schema`, `tools` and forced `tool_choice`, `stream_options.include_usage`, and the reasoning token usage field. Check these before mapping them.
- Caching (https://docs.volcengine.com/docs/ark/context-cache): implicit caching is automatic and reports `usage.prompt_tokens_details.cached_tokens`; explicit caching is Responses-only (out of scope).
- Pricing (https://docs.volcengine.com/docs/82379/1544106, CNY per 1M tokens): Seed 2.1 pro 6.00 in / 1.20 cache hit / 30.00 out; 2.1 lite 0.80 / 0.16 / 2.70; 2.1 turbo 3.00 / 0.60 / 15.00; Seed 2.0 pro, lite, mini and character are tiered by input length (0-32K, 32-128K, 128-256K). There is also a cache storage fee of 0.017 per 1M tokens per hour; the docs disagree on whether it applies to implicit caching.

Pricing decision: the catalog is USD only. Price Ark models in the default catalog only from official USD prices (BytePlus ModelArk pricing), under `inference_provider: ark`, using `tiers` for input-length tiers. If the USD prices for a model cannot be found on an official page, leave it unpriced and document that in `docs/pricing.md`. Do not convert CNY. The cache storage fee is not modelled; say so.

Region decision: Beijing is the default; BytePlus works through `OpenAIAPIBase`. Where BytePlus model IDs differ from Volcengine ones, add them as aliases only when an official BytePlus page lists them.

Tests: offline request and response mapping tests, as in the existing provider tests: base URL resolution, the thinking field for reasoning effort `none`, `reasoning_content` round trip, cached token usage, and pricing tiers at their boundaries. Update the README provider list and configuration section, `docs/pricing.md`, `pricing.example.yaml` and `env.example.sh` (`TEST_ARK_API_KEY`, `TEST_ARK_MODEL`, with an env-gated integration test like the other providers).
