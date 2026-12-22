# Pricing Catalog And Cost Estimation

This document describes how `uniai` derives `Usage.Cost` from its embedded default pricing catalog or from a caller-provided override.

## What This Feature Does

`uniai` ships an embedded default pricing catalog for common chat, image generation, audio (transcription and Realtime speech), and native Evaluate models.

By default, `uniai` calculates a local cost estimate from:

- model
- token or duration usage attached to the `Client.Chat()`, `Client.Image()`, `Client.Audio()`, `Client.AudioTask()`, `Client.Speech()`, or `Client.Evaluate()` result
- the embedded default price table

If you provide a `PricingCatalog` through `Config.Pricing`, `uniai` uses your override instead:

- model
- token or duration usage attached to the `Client.Chat()`, `Client.Image()`, `Client.Audio()`, `Client.AudioTask()`, `Client.Speech()`, or `Client.Evaluate()` result
- your own price table

When a rule matches:

- blocking `Chat()` responses populate `resp.Usage.Cost`
- the final streaming event populates `ev.Usage.Cost`
- `Image()` responses populate `resp.Usage.Cost`
- `Audio()` transcription responses populate `resp.Usage.Cost`
- `Speech()` results populate `resp.Usage().Cost` once `resp.Audio` has been read to the end
- `Evaluate()` responses populate `resp.Usage.Cost` when the applicable native or Chat rule and usage are available

When no rule matches, `Usage.Cost` stays `nil`.

When tool emulation triggers, `Usage` and `Usage.Cost` are aggregated across the internal chat requests used to satisfy that single `Client.Chat()` call. If internal requests match rules with different currencies (for example `USD` and `CNY`), `Usage.Cost` stays `nil` rather than summing across currencies.

## Scope

Current scope is intentionally narrow:

- supported: chat, image generation, audio transcription, Realtime speech, and Evaluate cost estimation
- not supported: embeddings, rerank, classify, audio tokens of chat models
- currencies: `USD` (default when `currency` is omitted) and `CNY` (China-site rules such as Volcengine Ark `doubao-*`, Doubao Speech ASR, MiniMax China `minimax_cn`, and DeepSeek China `deepseek_cn`); no automatic exchange-rate conversion is performed
- price unit: currency units (`USD` or `CNY`) per 1 million tokens; audio rules may also price per minute (`per_minute` / `usd_per_minute`), per hour (`per_hour`), or per 1 million characters (`per_million_characters` / `usd_per_million_characters`)

`Usage.Cost` is a local derived value. It is not an upstream billing record.

Chat input usage includes cached reads and writes. Cost calculation subtracts
those breakdowns once to price uncached input, then applies the cache rates.
Anthropic and Bedrock usage is normalized to this convention before calculating
cost or selecting an input-length tier. `CountTokens` estimates do not populate
`Usage.Cost` and are not added to inference usage.


## Current Catalog Rates

The latest catalog refresh is dated 2026-12-22. Model rates and official sources
are recorded in [`pricing.example.yaml`](../pricing.example.yaml). All new and
refreshed entries use published standard (list) rates rather than temporary
promotional discounts.

The 2026-12-22 refresh covers:

- **Anthropic (`anthropic`):**
  - `claude-opus-5-6` (released 2026-12-21): $4.00 input / $0.20 cached input
    (0.05x) / $5.00 five-minute cache write / $8.00 one-hour cache write /
    $20.00 output per million tokens, flat across the full 1M context window.
  - `claude-sonnet-5-6` (released 2026-12-21): $2.00 input / $0.10 cached input
    (0.05x) / $2.50 five-minute cache write / $4.00 one-hour cache write /
    $10.00 output per million tokens, flat across the full 1M context window.
  - Fast mode ($8/$40 on Opus 5.6, $16/$80 on Fable/Mythos 5.2), `inference_geo:
    "us"` (1.1x), and partner-operated regional endpoints (such as Bedrock or
    Google Cloud regional endpoints with a 10% uplift) are not modelled and
    require a `Config.Pricing` override.
  - Sources: [Anthropic pricing](https://platform.claude.com/docs/en/about-claude/pricing),
    [Claude Opus 5.6](https://platform.claude.com/docs/en/models/opus-5-6/overview), and
    [Claude Sonnet 5.6](https://platform.claude.com/docs/en/models/sonnet-5-6/overview).
- **OpenAI (`openai`, `chat` and `audio`):**
  - `gpt-6.2-cyber` (released 2026-12-21, Daybreak Red, Responses API only):
    up to 272,000 input tokens at $40.00 input / $2.00 cached input / $50.00
    30-minute cache write / $200.00 output; above 272,000 input tokens at
    $80.00 / $4.00 / $100.00 / $300.00 per million tokens.
  - `gpt-6-cyber` (Daybreak Red, Responses API only): up to 272,000 input tokens
    at $20.00 / $2.00 / $25.00 / $100.00; above 272,000 input tokens at
    $40.00 / $4.00 / $50.00 / $150.00 per million tokens.
  - `gpt-5.6-cyber` (Daybreak Red, Responses API only): up to 272,000 input
    tokens at $12.50 / $1.25 / $15.625 / $75.00 per million tokens (with 2x
    input / 1.5x output fallback rates above 272,000 tokens per the model page).
  - `gpt-5.6-sol` (alias `gpt-5.6`): updated from expired pre-2026-11-21
    promotional rates to official standard rates ($5.00 / $0.50 / $6.25 / $30.00
    up to 272,000 input tokens; $10.00 / $1.00 / $12.50 / $45.00 above 272,000).
  - `audio`: added `gpt-realtime-1.5` (alias `gpt-realtime`, $4.00 text input /
    $0.40 cached text / $32.00 audio input / $0.40 cached audio / $16.00 text
    output / $64.00 audio output), plus `gpt-realtime-2` alias on
    `gpt-realtime-2.1` and `gpt-realtime-mini` alias on `gpt-realtime-2.1-mini`.
  - Limits and exclusions: 12-hour cache writes cost twice the 30-minute write
    rate and require an override; OpenAI Voyager (`GPT-Ada`, announced
    2026-12-21) is an invite-only partnership program with no public API model
    ID or published pricing; `gpt-live-1.2` (released 2026-12-18, $0.05/min
    audio, $0.07/min audio+video, $0.02/min standby) uses the unimplemented
    GPT-Live session API; specialized Law, Healthcare, and Rosalind
    configurations currently carry promotional pricing and are omitted.
  - Sources: [OpenAI pricing](https://developers.openai.com/api/docs/pricing),
    [GPT-6.2 Cyber](https://developers.openai.com/api/docs/models/gpt-6.2-cyber),
    [GPT-6 Cyber](https://developers.openai.com/api/docs/models/gpt-6-cyber),
    [GPT-5.6 Cyber](https://developers.openai.com/api/docs/models/gpt-5.6-cyber), and
    [GPT-5.6 Sol](https://developers.openai.com/api/docs/models/gpt-5.6-sol).

The 2026-12-21 refresh covers:

- **Google Gemini (`gemini`):**
  - `gemini-4-carbon` and deprecated `gemini-4-argon` (routes to
    `gemini-4-carbon` since 2026-12-15): $4.00 input / $0.20 cached input /
    $20.00 output per million tokens (standard rates after the 2026-11-30
    introductory promo ended).
  - `gemini-4-neon`: $3.00 input / $0.15 cached input / $15.00 output per
    million tokens (paid tier only; implicit caching only).
  - `gemini-helium` (GA 2026-12-18): $1.50 input / $0.075 cached input / $7.50
    output per million tokens (paid tier; free tier is not modelled; implicit
    caching only).
  - `gemini-decision-2` (`evaluate`): $0.10 input / $0 output per million tokens
    across all modalities on the paid tier (free tier is not modelled).
  - `gemini-nano-banana-2.1` (`image`, alias `nano-banana-2.1`): $1.50
    text/image input, $7.50 text/thinking output, $30.00 image output per
    million tokens.
  - Google's announced 2027-01-12 Gemini 4 cache-write billing change (1.25x
    base input rate for cache writes with minimum 5-minute TTL) is not yet
    active and is not modelled.
  - Sources: [Gemini pricing](https://aistudio.google.com/docs/pricing),
    [Helium](https://aistudio.google.com/docs/models/gemini-helium),
    [Neon](https://aistudio.google.com/docs/models/gemini-4-neon),
    [Decision 2](https://aistudio.google.com/docs/models/gemini-decision-2), and
    [Nano Banana 2.1](https://aistudio.google.com/docs/models/gemini-nano-banana-2.1).
- **TypeSafe / Jev (`typesafe`, `evaluate`):** `jev-1.16.0` (LTSafe, alias
  `jev-preview`) and `jev-1.14.0` (alias `jev-latest`) added alongside
  `jev-1.13.0` at the standard $0.042 input / $0 output per million tokens. The
  temporary 50%-off introductory promo on `jev-1.16.0` ($0.021 through
  2026-12-31 UTC) and US-only `api.us.typesafe.ai` 1.1x multiplier are not
  applied. Source: [TypeSafe models](https://docs.typesafe.ai/models).
- **Mistral (`mistral`):** `mistral-5-flash` (alias `mistral-5-0-flash`, $0.21
  in / $0.025 cached / $0.60 out), `mistral-5-nano` (alias `mistral-5-0-nano`,
  $0.105 / $0.0125 / $0.30), `mistral-large-4` (aliases `mistral-large-4-0`,
  `mistral-large`, `mistral-large-latest`, $0.70 / $0.07 / $2.10), `zai-glm-5-4`
  ($1.40 / $0.18 / $4.40), and `mistral-small-4-0-26-03` /
  `mistral-small-latest` aliases on `mistral-small-2603`. Source:
  [Mistral pricing](https://docs.mistral.ai/inference/pricing).
- **Z.AI (`zai`):** `GLM-5.4` ($1.40 in / $0.26 cached / $4.40 out) and
  `GLM-5.3-FlashX-Legal` ($0.37 / $0.075 / $1.25). Source:
  [Z.AI pricing](https://docs.z.ai/guides/overview/pricing).
- **Sakana AI (`sakana`):** `fugu-max-v2.0` (alias `fugu-max`, $1.00 in / $0.10
  cached / $4.50 out), `fugu-max-v1.0` ($2.00 / $0.25 / $6.00),
  `fugu-ultra-v2.0` alias on `fugu-ultra-20260615`, and `sakana-namazu` alias on
  `sakana-namazu-v1.0`. Built-in `web_search` / `web_fetch` tool charges
  ($0.007/call) are not modelled. Sources:
  [Sakana pricing](https://console.sakana.ai/pricing) and
  [Sakana Code & Fugu Max v2](https://sakana.ai/sakana-code-release/).
- **Alibaba Qwen (`qwen`) and Groq (`groq`):** `qwen4-max` (alias
  `qwen4-max-preview`) at Model Studio Singapore (International) standard rates
  ($1.50 input / $4.50 output; public English pages defer `qwen4-max` USD cache
  rates to the Model Studio console, so cache hits require a `Config.Pricing`
  override; Global/Beijing $1.413 / $4.24 and Batch rates are not modelled), and
  Groq `qwen/qwen3.8-27b` ($0.80 input / $4.00 output). Sources:
  [Qwen4-Max](https://www.alibabacloud.com/help/en/model-studio/qwen4-max) and
  [Groq models](https://console.groq.com/docs/models).

The 2026-12-15 refresh covers MiniMax (`inference_provider: minimax`), checked
against [MiniMax PAYG pricing](https://platform.minimax.io/docs/guides/pricing-paygo.md)
and the [MiniMax model FAQ](https://platform.minimax.io/docs/faq/models.md):

| Model | Input | Cached input | Output | Note |
| --- | --- | --- | --- | --- |
| `MiniMax-M4` | $0.80 | $0.05 | $3.10 | Flat across context window |
| `MiniMax-M4-Highspeed` | $1.60 | $0.10 | $6.20 | Flat across context window |
| `MiniMax-M3.1-Flash` | $0.15 | $0.015 | $0.60 | Flat across context window |
| `MiniMax-M3`, up to 512,000 input tokens | $0.30 | $0.06 | $1.20 | Legacy |
| `MiniMax-M3`, above 512,000 input tokens | $0.60 | $0.12 | $2.40 | Legacy |

Limits of the MiniMax entries:

- Prices are USD per million tokens; thinking tokens count toward output tokens.
- MiniMax publishes no cache-write rate for `MiniMax-M4`, `MiniMax-M4-Highspeed`,
  `MiniMax-M3.1-Flash`, or `MiniMax-M3`. If an upstream response reports
  `cache_creation_input_tokens > 0`, `Usage.Cost` stays `nil` unless you supply
  a `Config.Pricing` override with a cache-creation rate.
- `MiniMax-M2.7`, `MiniMax-M2.7-highspeed`, `MiniMax-M2.5`,
  `MiniMax-M2.5-highspeed`, `M2-her`, `MiniMax-M2.1`, `MiniMax-M2.1-highspeed`,
  and `MiniMax-M2` were retired on 2026-11-18
  ([model FAQ](https://platform.minimax.io/docs/faq/models.md), checked
  2026-12-15). Their catalog entries are retained as historical records only.

The 2026-12-09 refresh also covers Meta Muse, from
[Meta's pricing page](https://dev.meta.ai/docs/pricing-rate-limits):

| Model | Input | Cached input | Output |
| --- | --- | --- | --- |
| `muse-spark-1.3`, `muse-spark-1.2`, `muse-spark-1.1` | $1.25 | $0.15 | $4.25 |
| `muse-spark-1.3-contributor`, `muse-spark-1.2-contributor` | $0.10 | $0.002 | $0.20 |
| `muse-wonder-1.0` | $4.00 | $0.20 | $20.00 |
| `muse-ember-1.1` | $0.07 | $0.002 | $0.35 |
| `muse-ember-1.0`, up to 200K input tokens | $0.10 | $0.004 | $0.50 |
| `muse-ember-1.0`, above 200K input tokens | $0.30 | $0.012 | $1.50 |

Limits of the Muse entries:

- `muse-ember-1.0` bills the whole request at the higher rates once input,
  cached tokens included, passes 200K. Meta writes "200K"; the catalog uses
  200000.
- `muse-ember-1.1` is free until 23:59 Pacific on 2026-12-15. The catalog holds
  its list rates, so estimates overstate cost during the promotion.
- Meta does not document whether a response echoes the `-contributor` ID. If it
  returns the Standard ID, Contributor requests are estimated at Standard
  rates; supply an override in that case.
- Caching is automatic, with no write or storage charge. Reasoning tokens are
  part of the output total. Web search ($2.50 per 1,000 queries) is not
  modelled.
- `muse-image-1.0` ($0.01 per image) and `muse-voice-transcribe-1.0` ($0.18 per
  hour) have no entry; `uniai` does not call those endpoints.

The same refresh covers three other releases, all checked that day:

- Gemini Nano Banana 3 (`gemini-nano-banana-3`, alias `nano-banana-3`) uses
  $1.50 input for text and images, $7.50 text and thinking output, and $30
  image output per million tokens. Google publishes no cached-input rate and
  no free tier for it. Batch costs half and needs an override. See the
  [model page](https://aistudio.google.com/docs/models/gemini-nano-banana-3).
- Qwen4-35B-A3B (`qwen4-35b-a3b`, `inference_provider: qwen`) uses the Model
  Studio Singapore (International) rates: $0.06 input, $0.36 output, and
  $0.003 cache hits per million tokens, the same in thinking and non-thinking
  mode. The other regions list $0.057 / $0.339. Explicit cache creation
  ($0.075 for five minutes, $0.12 for one hour) and Beijing half-price batch
  are not modelled; supply an override for these or for another region. See
  the [model page](https://www.alibabacloud.com/help/en/model-studio/qwen4-35b-a3b).
- Gemini 4 Live (`gemini-4-live`) and Gemini 4 Live Translate
  (`gemini-4-live-translate`) have no entry. Google lists them for the Live
  API over WebSocket only, which `uniai` does not call. Their published rates
  are recorded in the catalog header.

The `audio` section was added on 2026-12-07 from the OpenAI pricing, model, and
deprecation pages. `gpt-realtime-2.1-mini` costs $0.60 text input ($0.06
cached), $10 audio input ($0.30 cached), $2.40 text output, and $20 audio output
per million tokens; `gpt-realtime-2.1` costs $4 / $0.40, $32 / $0.40, $24, and
$64. `gpt-4o-transcribe` (and `-diarize`) cost $2.50 input and $10 output, and
`gpt-4o-mini-transcribe` $1.25 and $5. OpenAI publishes one input rate for these
transcription models, so text and audio input use the same rate. `whisper-1`
costs $0.006 per minute and `gpt-transcribe` $0.0045 per minute.

Limits of the audio entries:

- `gpt-transcribe` is priced only when usage reports a duration. The
  transcription reference shows it returning token usage, which stays unpriced.
- `gpt-4o-transcribe-diarize` returns duration usage. OpenAI lists only an
  estimated $0.006 per minute for it, not a billed rate, so that usage stays
  unpriced.
- Realtime speech costs include the read-aloud instructions `uniai` sends as
  text input. Audio output runs at about 1 token per 50 ms, per OpenAI's
  latency and cost guide.
- `tts-1`, `tts-1-hd`, and `gpt-4o-mini-tts` have no entries. `uniai` does not
  call `/v1/audio/speech`, and these models shut down on 2027-01-06.
- Doubao Speech TTS (`doubao_speech`, `Client.Speech`) is unpriced. Volcengine bills
  `doubao-seed-tts-3.0` at 1.5 CNY per 10,000 characters pay-as-you-go
  (cheaper prepaid packs), counting each Chinese character as 2 characters
  ([billing](https://docs.volcengine.com/docs/doubao-voice/billing-instructions),
  updated 2026-11-23, checked 2026-12-16). The catalog prices in tokens or audio
  duration, and the TTS 3.0 stream events report no usage, so `resp.Usage()`
  stays nil and no cost is estimated. `resp.InputCharacters` counts code points,
  not billed characters.
- Doubao Speech file recognition (`Client.Audio` and `Client.AudioTask`,
  provider `doubao_speech`) is priced in `CNY` using pay-as-you-go `per_hour`
  rates from Volcengine's
  [billing page](https://docs.volcengine.com/docs/doubao-voice/billing-instructions)
  (updated 2026-11-23, checked 2026-12-16): `volc.seedasr.auc` (ASR 2.0 standard)
  at ¥0.80/hour, `volc.bigasr.auc` (ASR 1.0 standard) at ¥2.30/hour, and
  `volc.bigasr.auc_turbo` (flash/turbo) at ¥4.50/hour. Prepaid resource packs
  are cheaper and require a `Config.Pricing` override.
- MiniMax speech and ASR (`inference_provider: minimax` in `USD`, checked
  2026-12-15 against [MiniMax International pricing](https://platform.minimax.io/docs/guides/pricing-paygo),
  and `inference_provider: minimax_cn` in `CNY`, checked 2026-12-16 against
  [MiniMax China pricing](https://platform.minimaxi.com/docs/guides/pricing-paygo);
  `Client.Speech` / `Client.Audio` / `Client.AudioTask` automatically select
  `minimax_cn` when `MiniMaxAPIBase` points at `minimaxi.com`, `minimax.cn`, or
  `minimax.chat`):
  - `speech-2.8-hd` and `speech-2.6-hd`: $100 / ¥350 per 1 million characters
  - `speech-2.8-turbo` and `speech-2.6-turbo`: $60 / ¥200 per 1 million characters
  - `asr-1.0`: $0.38 / ¥2.50 per audio hour
  - MiniMax TTS bills by the server's reported `extra_info.usage_characters`
    (`Usage.Type: "characters"`), not local rune counting. Older
    `speech-02-hd` and `speech-02-turbo` models and prepaid voice packs are not
    modelled; supply an override if you use them.

GPT-6 Sol and Luna include standard input, output, cache-read, and cache-write
rates, with higher rates for requests above 272,000 input tokens. Claude Opus
5.5 uses $4 input / $20 output per million tokens across its full context
window, $0.20 cache reads, $5 five-minute cache writes, and $8 one-hour cache
writes. These entries cover standard processing; service-tier and regional
pricing modifiers are not included.

Claude Sonnet 5.5 uses $2 input / $10 output per million tokens, $0.10 cache
reads, $2.50 five-minute cache writes, and $4 one-hour cache writes. These rates
apply across its context window; thinking tokens count as output.
See [Anthropic pricing](https://platform.claude.com/docs/en/about-claude/pricing).

Claude Haiku 5.5 uses $0.10 input / $0.50 output per million tokens up to
100,000 input tokens; above that threshold all token rates increase fivefold.
Cache reads cost $0.01, five-minute writes $0.125, and one-hour writes $0.20
at the lower tier. See [Haiku 5.5](https://platform.claude.com/docs/en/models/haiku-5-5/overview).

GPT-6.1 Sol uses $2 input / $10 output, $0.10 cached input, and $2.50
cache writes per million tokens for 30-minute retention. Above 272,000 input
tokens, input and cache rates double and output costs $15.
See [Sol pricing](https://developers.openai.com/api/docs/models/gpt-6.1-sol).

GPT-6.1 Terra uses $1 input / $5 output, $0.05 cached input, and $1.25
cache writes per million tokens for 30-minute retention. Above 272,000 input
tokens, input and cache rates double and output costs $7.50.
See [Terra pricing](https://developers.openai.com/api/docs/models/gpt-6.1-terra).

GPT-6.3 Astra keeps the GPT-6.2 Astra rates: $8 input / $40 output, $0.40
cached input, and $10 cache writes per million tokens for 30-minute retention.
Above 272,000 input tokens the whole request uses $16 input / $60 output, $0.80
cached input, and $20 cache writes. OpenAI bills audio input to this model at
the text input rate, as 1,200 tokens per minute; its guide does not say whether
the reported usage already uses that count, so check audio estimates against
your bill. See
[GPT-6.3 Astra pricing](https://developers.openai.com/api/docs/models/gpt-6.3-astra)
and [audio understanding](https://developers.openai.com/api/docs/guides/audio-understanding),
checked on 2026-12-12.

GPT-6.2 Astra uses $8 input / $40 output, $0.40 cached input, and $10
cache writes per million tokens for 30-minute retention. GPT-6.2 Sol uses
$2 input / $10 output, $0.10 cached input, and $2.50 cache writes. Above
272,000 input tokens, input and cache rates double and output costs 1.5x
($60 for Astra, $15 for Sol). See [Astra pricing](https://developers.openai.com/api/docs/models/gpt-6.2-astra)
and [Sol pricing](https://developers.openai.com/api/docs/models/gpt-6.2-sol),
checked on 2026-11-18.

The GPT-6.1, GPT-6.2, and GPT-6.3 models also offer 12-hour cache retention at
twice the 30-minute write rate. The Responses API reports writes per TTL in
`input_tokens_details.cache_write_tokens_details`, but `uniai` does not read that
field, so the catalog charges the 30-minute rate; supply a pricing override for
12-hour caching.

GPT-6.3 Astra, GPT-6.2 Astra and Sol, GPT-6.1 Terra, and GPT-6 Luna also have
beta background completion windows on the Responses API, at 30% (two-hour) or 40%
(eight-hour) below Standard. The catalog prices Standard only; supply an override for
these windows, Batch, fast, or Ultrafast modes.

GPT Image 2.6 Sunburst and Flare use the same token rates as GPT Image 2.5:
$5 text input, $1.25 cached text input, $8 image input, $2 cached image input,
and $30 image output per million tokens. For SVG output OpenAI also bills the
authoring model's tokens, which the image usage payload does not break out, so
local SVG cost estimates cover only the reported image-model tokens.

Kimi K3.1 Pro uses $2 input / $10 output per million tokens; Highspeed uses
$4 / $20. Both charge $0.20 for cache reads. Five-minute writes cost the same
as input; one-hour writes cost twice as much. The catalog includes five-minute
write rates for both new models and K3. Chat Completions usage does not expose
the write TTL, so supply a pricing override when using one-hour caching.
See [Kimi pricing](https://platform.kimi.ai/docs/pricing/chat) and
[cache billing](https://platform.kimi.ai/docs/guide/context-caching).

Gemini 4 Carbon and Argon use their standard $4.00 input / $20.00 output and
$0.20 cached input per million tokens (their $2 / $10 / $0.10 introductory promo
ended 2026-11-30; `gemini-4-argon` was deprecated 2026-12-15 and routes to
`gemini-4-carbon`). Gemini 4 Neon uses $3.00 input / $15.00 output and $0.15
cached input. Gemini Helium and Gemini 4 Hydrogen use $1.50 input / $7.50 output
and $0.075 cached input. Thinking tokens count as output. None publishes a
long-context tier, and all use implicit caching only, so there is currently no
cache-storage or cache-write price (Google announced a 1.25x cache-write rate
starting 2027-01-12, which is not yet active). The catalog prices the standard
paid tier; free-tier (on Helium), Batch, Flex, Priority, and Contributor rates
differ and need an override. See
[Gemini pricing](https://aistudio.google.com/docs/pricing), checked on
2026-12-21.

Some embedded rates have time limits:

- GPT-5.6 Sol promotional rates apply at least through 2026-11-21.
- Gemini 3.8, 3.7, and 3.6 Flash introductory rates apply through 2026-12-31.

These are static prices; the catalog does not switch rates by date. Update the
catalog or supply an override when a promotion ends. Claude Sonnet 5 keeps
$2 input / $10 output per million tokens as its standard price; Anthropic
cancelled the previously announced September price increase.

GLM-5.3-Flash now uses standard rates after its September 9 promotion ended.
GLM-5.3-FlashX and GPT Image 2.5 Sunburst/Flare are also included.
DeepSeek V4.1 Flash-1214 (updated 2026-12-14) uses `deepseek-flash`; the legacy
`deepseek-v4-flash` and `deepseek-v4-flash-vision-exp` names share its current
rates, and so do `deepseek-v4.1-flash`, `deepseek-v4.1-flash-1214`, and
`deepseek-v4.1-flash-1017` (including `deepseek-ai/DeepSeek-V4.1-Flash`).
Cloudflare model IDs retain their separate hosted rates.

### DeepSeek (`deepseek` USD and `deepseek_cn` CNY)

DeepSeek serves both USD-balance and CNY-balance accounts from the same API
endpoints (`https://api.deepseek.com` and `https://api.deepseek.com/anthropic`)
with the same model IDs (`deepseek-flash` and `deepseek-v4-pro`). Rates were
checked on 2026-12-16 against DeepSeek's
[USD pricing page](https://api-docs.deepseek.com/quick_start/pricing) and
[CNY pricing page](https://api-docs.deepseek.com/zh-cn/quick_start/pricing):

| Provider (`currency`) | Model | Period | Input (cache miss) | Cached input (cache hit) | Output |
| --- | --- | --- | --- | --- | --- |
| `deepseek` (`USD`) | `deepseek-flash` | Off-peak (`flat`) | $0.15 | $0.003 | $0.60 |
| | | Peak (`peak_rates`) | $0.30 | $0.006 | $1.20 |
| `deepseek` (`USD`) | `deepseek-v4-pro` | Off-peak (`flat`) | $0.66 | $0.022 | $1.98 |
| | | Peak (`peak_rates`) | $1.32 | $0.044 | $3.96 |
| `deepseek_cn` (`CNY`) | `deepseek-flash` | Off-peak (`flat`) | ¥1.00 | ¥0.02 | ¥4.00 |
| | | Peak (`peak_rates`) | ¥2.00 | ¥0.04 | ¥8.00 |
| `deepseek_cn` (`CNY`) | `deepseek-v4-pro` | Off-peak (`flat`) | ¥4.50 | ¥0.15 | ¥13.50 |
| | | Peak (`peak_rates`) | ¥9.00 | ¥0.30 | ¥27.00 |

Routing and limits:

- **Selecting CNY vs. USD.** Because `api.deepseek.com` is shared by CNY and USD
  accounts, `Provider: "deepseek"` and unhinted `EstimateChatCost(...)` keep
  `USD` (`inference_provider: deepseek`) for backward compatibility. Use
  `Provider: "deepseek_cn"` (which sends Chat Completions / `ListModels`
  requests to `https://api.deepseek.com` and selects `deepseek_cn` pricing
  automatically) or pass `uniai.WithInferenceProvider("deepseek_cn")` on
  `"deepseek"`, `"openai"`, `"openai_resp"`, or `"anthropic"` requests to price
  in `CNY`.
- **Peak vs. off-peak.** Peak hours are Monday–Friday 09:00–12:00 and
  14:00–18:00 Beijing Time (01:00–04:00 and 06:00–10:00 UTC), excluding Chinese
  public holidays; all other times are off-peak (50% of peak). Automatic cost
  estimation uses the flat off-peak fields and stores peak prices in
  `peak_rates`, because holiday and billing-clock evaluation belongs to the
  caller.
- **Aliases and retired IDs.** `deepseek-flash` includes aliases
  `deepseek-v4.1-flash`, `deepseek-v4.1-flash-1214`, `deepseek-v4.1-flash-1017`,
  `deepseek-v4-flash`, and `deepseek-v4-flash-vision-exp` under both `deepseek`
  and `deepseek_cn`. Retired `deepseek-chat` and `deepseek-reasoner` remain
  unpriced. On DeepSeek's Anthropic endpoint, `claude-*` request aliases are
  priced only if the response echoes the mapped `deepseek-flash` /
  `deepseek-v4-pro` model ID or if you add an alias in `Config.Pricing`.
- **Server-side search and standalone APIs.** Since 2026-11-18 12:00 UTC+8,
  server-side web search/fetch triggered inside model calls (`deepseek_web_search`,
  `deepseek_read_url`, or `web_search` on Responses/Anthropic) has no per-call
  tool charge and is billed only via context tokens. Standalone Search/Fetch
  APIs (¥5 / $0.75 per 1,000 requests), File Parsing/OCR (¥1.5 per 1,000 pages),
  and DeepSeek TTS/ASR are separate endpoints that `uniai` does not call.

### MiniMax International (`minimax`) and MiniMax China (`minimax_cn`)

MiniMax operates two separate billing sites with non-convertible rates:
[MiniMax International](https://platform.minimax.io/docs/guides/pricing-paygo)
(`inference_provider: minimax`, `USD`) and
[MiniMax China](https://platform.minimaxi.com/docs/guides/pricing-paygo)
(`inference_provider: minimax_cn`, `CNY`), both checked on 2026-12-16.

| Provider (`currency`) | Model | Prompt length | Input | Cached input | Output |
| --- | --- | --- | --- | --- | --- |
| `minimax` (`USD`) | `MiniMax-M4` | Full context | $0.80 | $0.05 | $3.10 |
| `minimax` (`USD`) | `MiniMax-M4-Highspeed` | Full context | $1.60 | $0.10 | $6.20 |
| `minimax` (`USD`) | `MiniMax-M3.1-Flash` | Full context | $0.15 | $0.015 | $0.60 |
| `minimax` (`USD`) | `MiniMax-M3` | ≤ 512K | $0.30 | $0.06 | $1.20 |
| | | > 512K | $0.60 | $0.12 | $2.40 |
| `minimax_cn` (`CNY`) | `MiniMax-M4` | Full context | ¥5.00 | ¥0.30 | ¥20.00 |
| `minimax_cn` (`CNY`) | `MiniMax-M4-Highspeed` | Full context | ¥10.00 | ¥0.60 | ¥40.00 |
| `minimax_cn` (`CNY`) | `MiniMax-M3.1-Flash` | Full context | ¥1.00 | ¥0.10 | ¥4.00 |
| `minimax_cn` (`CNY`) | `MiniMax-M3` | ≤ 512K | ¥2.10 | ¥0.42 | ¥8.40 |
| | | > 512K | ¥4.20 | ¥0.84 | ¥16.80 |
| `minimax_cn` (`CNY`) | `DeepSeek-Flash` | Off-peak (`peak_rates` 2×) | ¥1.00 | ¥0.02 | ¥4.00 |

Routing and limits:

- **Automatic China-host selection.** When `WithInferenceProvider(...)` is not set on a `Client.Chat()` request using `"openai"`, `"openai_resp"`, or `"anthropic"`, `uniai` inspects the effective API base hostname: `minimaxi.com`, `minimax.cn`, and `minimax.chat` (and their subdomains, such as `api.minimax.cn` or `api.minimaxi.com`) automatically select `minimax_cn` (`CNY`). Other hosts (`api.minimax.io`, custom proxies) and unhinted `EstimateChatCost(...)` calls fall back to catalog order, matching `minimax` (`USD`) or first-party `deepseek` (`USD` for `DeepSeek-Flash`).
- **Explicit override.** Pass `uniai.WithInferenceProvider("minimax_cn")` to force `CNY` pricing on a custom proxy, or `uniai.WithInferenceProvider("minimax")` to force `USD` pricing regardless of hostname.
- **Retired M2.x models.** MiniMax retired the `MiniMax-M2.7*`, `MiniMax-M2.5*`, `MiniMax-M2.1*`, `MiniMax-M2`, and `M2-her` models on 2026-11-18 and removed them from both pay-as-you-go pages ([models FAQ](https://platform.minimaxi.com/docs/faq/models)). Legacy `minimax` (`USD`) entries remain for backward compatibility; `minimax_cn` intentionally omits retired M2.x IDs so requests against China hosts return `nil` rather than falling back to `USD`.
- **Unmodelled modifiers.** `MiniMax-M3` `service_tier: "priority"` (1.5× standard rates), `web_search` tool calls (¥0.03 per call on China), and M Plan subscriptions are not modelled locally; supply a `Config.Pricing` override when needed.

### Volcengine Ark (Doubao) and BytePlus ModelArk

`inference_provider: ark` contains two distinct sets of model IDs without overlapping names:

1. **Volcengine Ark (`doubao-*`, `currency: CNY`)** — standard online inference rates from Volcengine's
   [model pricing page](https://docs.volcengine.com/docs/82379/1544106) and
   [model list](https://docs.volcengine.com/docs/82379/1330310) (updated 2026-12-15, checked 2026-12-16):

| Model | Prompt length | Input | Cached input | Output |
| --- | --- | --- | --- | --- |
| `doubao-seed-evolving` | [0, 1024K] | ¥3.00 | ¥0.15 | ¥15.00 |
| `doubao-seed-2-2-turbo-261215` | [0, 1024K] | ¥3.00 | ¥0.15 | ¥15.00 |
| `doubao-seed-2-1-pro-260915`, `doubao-seed-2-1-pro-260628` | [0, 256K] | ¥6.00 | ¥1.20 | ¥30.00 |
| `doubao-seed-2-1-lite-260915` | [0, 256K] | ¥0.80 | ¥0.16 | ¥2.70 |
| `doubao-seed-2-1-turbo-260628` | [0, 256K] | ¥3.00 | ¥0.60 | ¥15.00 |
| `doubao-seed-2-0-pro-260215` | [0, 32K] | ¥3.20 | ¥0.64 | ¥16.00 |
| | (32K, 128K] | ¥4.80 | ¥0.96 | ¥24.00 |
| | (128K, 256K] | ¥9.60 | ¥1.92 | ¥48.00 |
| `doubao-seed-2-0-lite-260428` | [0, 32K] | ¥0.60 | ¥0.12 | ¥3.60 |
| | (32K, 128K] | ¥0.90 | ¥0.18 | ¥5.40 |
| | (128K, 256K] | ¥1.80 | ¥0.36 | ¥10.80 |
| `doubao-seed-2-0-mini-260428` | [0, 32K] | ¥0.20 | ¥0.04 | ¥2.00 |
| | (32K, 128K] | ¥0.40 | ¥0.08 | ¥4.00 |
| | (128K, 256K] | ¥0.80 | ¥0.16 | ¥8.00 |
| `doubao-seed-character-260628`, `doubao-seed-character-251128` | [0, 32K] | ¥0.80 | ¥0.16 | ¥2.00 |
| | (32K, 256K] | ¥1.20 | ¥0.16 | ¥6.00 |
| `doubao-seed-translation-250915` | [0, 1K] | ¥1.20 | — | ¥3.60 |

2. **BytePlus ModelArk (`seed-*` / `dola-seed-*`, `currency: USD`)** — standard online rates from BytePlus ModelArk's
   [Model pricing](https://docs.byteplus.com/en/docs/modelark/model-pricing)
   (last updated 2026-12-05, checked 2026-12-08):

| Model | Prompt length | Input | Cached input | Output |
| --- | --- | --- | --- | --- |
| `seed-2-0-lite-260428` | [0, 128K] | $0.25 | $0.05 | $2.00 |
| | (128K, 256K] | $0.50 | $0.10 | $4.00 |
| `seed-2-0-mini-260428` | [0, 128K] | $0.10 | $0.02 | $0.40 |
| | (128K, 256K] | $0.20 | $0.04 | $0.80 |
| `seed-2-0-pro-260328` | [0, 128K] | $0.50 | $0.10 | $3.00 |
| | (128K, 256K] | $1.00 | $0.20 | $6.00 |
| `seed-2-0-code-preview-260328` | [0, 128K] | $0.50 | $0.10 | $3.00 |
| | (128K, 256K] | $1.00 | $0.20 | $6.00 |
| `dola-seed-2-1-turbo-260628` | [0, 256K] | $0.50 | $0.10 | $2.50 |

Prices are `CNY` or `USD` per million tokens according to the rule. Limits of the local estimate:

- **Tier boundary.** Both pages label bands in "K tokens" and select the band
  by the request's prompt length. Neither page states whether K is 1,000 or
  1,024 in billing formulas, while Ark's Models API reports "1024K" context
  windows as 1,048,576 tokens (`1024 × 1024`). The catalog therefore uses
  `32,768` (`32 × 1,024`) and `131,072` (`128 × 1,024`), inclusive. If upstream
  billing counts K as 1,000, requests in `32,001..32,768` or `128,001..131,072`
  input tokens are underestimated at the lower band. The band is chosen from
  `Usage.InputTokens`, cached tokens included.
- **Open-ended top band.** The last band in each rule is open-ended.
- **Cache storage** (¥0.017 per million tokens per hour on Volcengine Ark;
  $0.0083 per million tokens per hour on BytePlus ModelArk) cannot be expressed
  in this schema and is not modelled. Cache hits are priced at the cached-input
  rate when the response reports `prompt_tokens_details.cached_tokens`.
  `doubao-seed-translation-250915` publishes no online cached-input rate, so a
  response with `cached_tokens > 0` stays `nil`.
- **Audio / video modality rates** (for example higher audio input rates on
  `doubao-seed-2-0-lite-260428`, `doubao-seed-2-0-mini-260428`, and their
  BytePlus counterparts) are not broken out in Chat usage and are not modelled.
- **Service tiers.** The rules hold standard (online) rates only. **Fast**
  (billed above standard), **Flex** (about 50% of standard input and output),
  and **Batch** have their own rates, and the schema has no per-tier rule. On
  the `ark` provider, `Client.Chat` therefore makes no estimate
  (`Usage.Cost` stays nil, on the result and on the stream's done event) when
  raw `service_tier` is set to anything other than `default` or `auto`, or
  when the response reports such a `service_tier`: the blocking response, or
  any received stream frame (read before the done event's estimate). Each
  internal request of tool emulation is checked the same way, so an emulated
  call on a non-standard tier also has no `Usage.Cost`. Compute tier costs
  from `Usage` yourself. `PricingCatalog.EstimateChatCost` does not see the tier
  and always applies the standard rule. Coding Plan / Agent Plan subscriptions
  and free trial quotas are also outside local cost estimation.

Still unpriced on `ark`:

- Older Doubao 1.5 / 1.6 / legacy models not in the Seed table above.
- Ark-hosted third-party models (GLM, DeepSeek, Kimi, etc.), which have
  different Ark model IDs and CNY rates and are outside the current `ark` scope.

To price custom Ark endpoints (`ep-...`) or additional Ark models in `CNY`,
supply a `Config.Pricing` catalog using `currency: CNY` and generic
`*_per_million` fields. Each tier's `max_input_tokens` is inclusive:

```yaml
chat:
  - inference_provider: ark
    currency: CNY
    model: ep-20261216-custom
    tiers:
      - max_input_tokens: 32768
        input_per_million: 3.20
        cached_input_per_million: 0.64
        output_per_million: 16.00
      - input_per_million: 4.80   # open-ended last band
        cached_input_per_million: 0.96
        output_per_million: 24.00
```

`Client.Chat` on `ark` passes `"ark"` as the pricing provider hint, and
`EstimateChatCostWithInferenceProvider("ark", ...)` keeps matching within `ark`
rules. Requests that use an Ark endpoint ID (`ep-...`) are priced automatically
if the response echoes one of the priced model IDs in `model`, or if you add an
alias / rule for the `ep-...` ID.

## Main API

Relevant types and functions:

- `uniai.PricingCatalog`
- `uniai.ChatPricingRule`
- `uniai.ChatPricingRates`
- `uniai.ImagePricingRule`
- `uniai.AudioPricingRule`
- `uniai.EvaluationPricingRule`
- `uniai.DefaultPricingCatalog()`
- `uniai.ParsePricingYAML([]byte)`
- `uniai.WithInferenceProvider(...)`
- `(*uniai.PricingCatalog).EstimateChatCostWithInferenceProvider(...)`
- `(*uniai.PricingCatalog).EstimateImageCostWithInferenceProvider(...)`
- `(*uniai.PricingCatalog).EstimateAudioCostWithInferenceProvider(...)`
- `(*uniai.PricingCatalog).EstimateEvaluateCost(provider, model, usage)`
- `Config.Pricing`

Example:

```go
client := uniai.New(uniai.Config{
	Provider: "openai",
})
```

Override example:

```go
pricing, err := uniai.ParsePricingYAML(yamlBytes)
if err != nil {
	return err
}

client := uniai.New(uniai.Config{
	Provider: "openai",
	Pricing:  pricing,
})
```

Disable example:

```go
client := uniai.New(uniai.Config{
	Provider: "openai",
	Pricing:  &uniai.PricingCatalog{},
})
```

## Evaluate pricing

Native Evaluate uses the `evaluate` price group. Each rule requires an
`inference_provider` and a model; aliases are explicit. Matching uses normalized
names, including numeric version normalization, but never tries arbitrary slash
suffixes or another provider. A missing provider or an unknown response model
leaves Cost nil. The request model is not substituted for the response model.

Both input and output token pointers must be present and non-negative. Zero
counts and zero rates are valid. Missing counts leave Cost nil, even when the
missing output would have a zero price. Rates must be finite and non-negative;
model and alias conflicts within the same provider are rejected across rules.

```yaml
evaluate:
  - inference_provider: openai
    model: gpt-6-luna
    input_usd_per_million: 0.10
    output_usd_per_million: 0
  - inference_provider: gemini
    model: gemini-decision-2
    input_usd_per_million: 0.10
    output_usd_per_million: 0
  - inference_provider: gemini
    model: gemini-decision-1
    input_usd_per_million: 0.10
    output_usd_per_million: 0
  - inference_provider: typesafe
    model: jev-1.16.0
    aliases: [jev-preview]
    input_usd_per_million: 0.042
    output_usd_per_million: 0
  - inference_provider: typesafe
    model: jev-1.14.0
    aliases: [jev-latest]
    input_usd_per_million: 0.042
    output_usd_per_million: 0
  - inference_provider: typesafe
    model: jev-1.13.0
    input_usd_per_million: 0.042
    output_usd_per_million: 0
```

These TypeSafe rates and aliases were checked on 2026-12-21 against the
[official model list](https://docs.typesafe.ai/models). All three Jev entries
use the standard $0.042 per million input token rate (`jev-1.16.0`'s temporary
50%-off $0.021 introductory promo through 2026-12-31 UTC and the US-only
`api.us.typesafe.ai` 1.1x multiplier are excluded). An empty catalog disables
estimation. Existing YAML with only `chat` and `image` remains valid.

The OpenAI Decisions standard rates were checked on 2026-10-13 against the
[official guide](https://developers.openai.com/api/docs/guides/decisions#pricing-and-availability).
This estimate excludes regional processing and long-context multipliers. Set a
custom Evaluate rule when those rates apply; the Chat rate for the same model
does not affect Decisions pricing.

The Gemini Decision 2 and Decision 1 rates were checked on 2026-12-21 against the
[pricing page](https://aistudio.google.com/docs/pricing#gemini-decision-2), the
[Decision 2 model page](https://aistudio.google.com/docs/models/gemini-decision-2#pricing),
and the [Decision 1 model page](https://aistudio.google.com/docs/models/gemini-decision-1#pricing).
The paid tier charges $0.10 per million input tokens for text, image, video,
audio, and PDF input alike. The API generates no output tokens, so the output
rate is 0. Shared input is billed once per request; each question adds its own
instructions and criteria. There is no context caching, Batch, Flex, Priority,
or long-context rate for these models, and Google lists no alias or dated ID, so
the rules match `gemini-decision-2` and `gemini-decision-1` on provider `gemini`
only. The estimate does not model the free tier, where the same call is free of
charge; override or clear the Evaluate rule when a key is on the free tier. The
models are not in the `chat` group, because they do not serve Chat.

Chat-emulated Evaluate uses the `chat` group and the existing Chat cache rates.
Its `Request.InferenceProvider` is a Chat pricing hint; it does not change the
HTTP target. Native Evaluate rejects that hint and prices against the actual
provider. Native and emulated results never use each other's price groups.
See [Evaluate](evaluate.md) for usage and missing-count semantics. The remaining
matching and tier examples below concern Chat and Image pricing.

## YAML Format

Example:

```yaml
chat:
  - inference_provider: openai
    model: gpt-5.4
    tiers:
      - max_input_tokens: 272000
        input_usd_per_million: 2.50
        cached_input_usd_per_million: 0.25
        output_usd_per_million: 15.00
      - input_usd_per_million: 5.00
        cached_input_usd_per_million: 0.50
        output_usd_per_million: 22.50

  - inference_provider: anthropic
    model: claude-sonnet-4-6
    input_usd_per_million: 3.00
    cached_input_usd_per_million: 0.30
    cache_creation_input_usd_per_million: 3.75
    cache_creation_input_detail_usd_per_million:
      ephemeral_5m_input_tokens: 3.75
      ephemeral_1h_input_tokens: 6.00
    output_usd_per_million: 15.00

  - inference_provider: deepseek
    model: deepseek-flash
    aliases:
      - deepseek-v4.1-flash
      - deepseek-v4.1-flash-1017
      - deepseek-v4-flash
      - deepseek-v4-flash-vision-exp
    input_usd_per_million: 0.15
    cached_input_usd_per_million: 0.003
    output_usd_per_million: 0.60
    peak_rates:
      input_usd_per_million: 0.30
      cached_input_usd_per_million: 0.006
      output_usd_per_million: 1.20

image:
  - inference_provider: openai
    model: gpt-image-2
    aliases:
      - gpt-image-2-2026-04-21
    text_input_usd_per_million: 5.00
    cached_text_input_usd_per_million: 1.25
    image_input_usd_per_million: 8.00
    cached_image_input_usd_per_million: 2.00
    output_usd_per_million: 30.00
  - inference_provider: openai
    model: gpt-image-1
    text_input_usd_per_million: 5.00
    cached_text_input_usd_per_million: 1.25
    image_input_usd_per_million: 10.00
    cached_image_input_usd_per_million: 2.50
    output_usd_per_million: 40.00
  - inference_provider: gemini
    model: gemini-nano-banana-3
    aliases:
      - nano-banana-3
    text_input_usd_per_million: 1.50
    image_input_usd_per_million: 1.50
    text_output_usd_per_million: 7.50
    output_usd_per_million: 30.00
  - inference_provider: gemini
    model: gemini-3.1-flash-image
    aliases:
      - nano-banana-2
    text_input_usd_per_million: 0.50
    image_input_usd_per_million: 0.50
    text_output_usd_per_million: 3.00
    output_usd_per_million: 60.00
  - inference_provider: gemini
    model: gemini-3-pro-image
    aliases:
      - nano-banana-pro
    text_input_usd_per_million: 2.00
    image_input_usd_per_million: 2.00
    text_output_usd_per_million: 12.00
    output_usd_per_million: 120.00
```

See [`pricing.example.yaml`](../pricing.example.yaml) for the embedded default catalog source and a fuller example.

## Rule Fields

Every rule section (`chat`, `image`, `audio`, `evaluate`) supports an optional
`currency` field (`"USD"` or `"CNY"`, case-insensitive; defaults to `"USD"` when
omitted) and currency-neutral rate fields (`*_per_million`, `per_minute`,
`per_hour`). Existing `*_usd_per_million` and `usd_per_minute` fields remain
supported for `USD` rules; setting both the generic and `*_usd_*` forms of the
same rate on one rule, or using `*_usd_*` fields when `currency` is not `"USD"`,
is rejected during `Validate()` / `ParsePricingYAML()`. The matched rule's
normalized currency is written to `Usage.Cost.Currency`.

Each `chat` entry supports these fields:

- `inference_provider`: optional metadata for the underlying model vendor, such as `openai`, `anthropic`, `gemini`, `ark`, `minimax`, `minimax_cn`
- `currency`: optional currency code (`USD` by default, or `CNY`)
- `model`: required model name
- `aliases`: optional extra model names that should reuse the same price
- `input_per_million` (or `input_usd_per_million` for `USD`): base input token price for flat rules
- `output_per_million` (or `output_usd_per_million` for `USD`): output token price for flat rules
- `cached_input_per_million` (or `cached_input_usd_per_million` for `USD`): optional cached-input token price
- `cache_creation_input_per_million` (or `cache_creation_input_usd_per_million` for `USD`): optional cache-write token price
- `cache_creation_input_detail_per_million` (or `cache_creation_input_detail_usd_per_million` for `USD`): optional per-counter override map for provider-specific cache-write counters
- `tiers`: optional request-level price tiers for models whose rates depend on the raw `input_tokens` count of one upstream request
- `peak_rates`: optional alternate peak-period rates; callers decide when these rates apply

Each rule must use either flat price fields or `tiers`, not both. All prices must be non-negative.

Automatic cost estimation uses the flat fields or `tiers`. It does not select
`peak_rates`, because the applicable time period belongs to the caller's billing
context.

Each `image` entry supports these fields:

- `inference_provider`: optional metadata for the underlying model vendor, such as `openai` or `gemini`
- `currency`: optional currency code (`USD` by default, or `CNY`)
- `model`: required model name
- `aliases`: optional extra model names that should reuse the same price
- `text_input_per_million` (or `text_input_usd_per_million`): prompt text input token price
- `image_input_per_million` (or `image_input_usd_per_million`): input image token price, used by edit/reference-image workflows when the provider reports image input tokens
- `output_per_million` (or `output_usd_per_million`): generated image output token price
- `text_output_per_million` (or `text_output_usd_per_million`): optional text and thinking output token price; when absent, `output_per_million` is used
- `cached_text_input_per_million` (or `cached_text_input_usd_per_million`): optional cached text input token price
- `cached_image_input_per_million` (or `cached_image_input_usd_per_million`): optional cached image input token price

All prices must be non-negative.

Each `audio` entry prices transcription (`Client.Audio`, `Client.AudioTask`) and speech
(`Client.Speech`) and supports these fields:

- `inference_provider`, `currency`, `model`, `aliases`: as for chat rules; the provider hint is the audio request's provider (`openai`, `minimax` / `minimax_cn`, or `doubao_speech` for Doubao Speech, whose model is the `X-Api-Resource-Id`: `volc.bigasr.auc_turbo` for `Client.Audio` unless set)
- `text_input_per_million` (or `text_input_usd_per_million`): text input token price (Realtime instructions and input text, transcription prompts)
- `audio_input_per_million` (or `audio_input_usd_per_million`): audio input token price
- `cached_text_input_per_million`, `cached_audio_input_per_million` (or `*_usd_per_million`): optional cached input prices
- `text_output_per_million` (or `text_output_usd_per_million`): text output token price (transcripts, Realtime text tokens)
- `audio_output_per_million` (or `audio_output_usd_per_million`): audio output token price (Realtime speech)
- `per_minute` (or `usd_per_minute`) / `per_hour`: optional duration price for usage reported as audio duration (`usage.type: duration`); `per_hour` and `per_minute` / `usd_per_minute` are mutually exclusive on the same rule
- `per_million_characters` (or `usd_per_million_characters`): optional price for usage reported in characters (`usage.type: characters`, e.g. MiniMax TTS)

All prices must be non-negative.

## Matching Rules

Matching is conservative:

1. model is normalized and matched exactly
2. aliases are checked explicitly
3. if you call `EstimateChatCostWithInferenceProvider(...)` or `EstimateImageCostWithInferenceProvider(...)` and that `inference_provider` exists in the relevant catalog section, matching stays within that provider only
4. if no provider hint is passed, or the hinted provider does not exist in the catalog, matching falls back to model-only lookup
5. if the runtime model looks like `vendor/model`, lookup first tries the full name, then falls back to the suffix `model`
6. for chat pricing only, if nothing has matched yet, two coding-CLI suffixes are removed and the base model is tried: Claude Code's `[1m]` context marker (`claude-sonnet-5-5[1m]` -> `claude-sonnet-5-5`) and Antigravity CLI's `-low` / `-medium` / `-high` effort marker on `gemini-` models (`gemini-3.8-flash-high` -> `gemini-3.8-flash`)
7. model and alias names in YAML must be unique within the same `inference_provider`
8. if multiple rules share the same model across different `inference_provider` values and no usable hint is provided, the first match in YAML order wins

Normalization lowercases names, strips a leading `models/`, and treats `.` between digits as `-`. This lets `grok-4.1-fast-reasoning` match a `grok-4-1-fast-reasoning` rule.

The suffix fallback in step 6 is the only non-exact step. A rule or alias that
names the suffixed ID always wins over it, and the base model must itself be in
the catalog. The matched rule is applied unchanged, so a `[1m]` ID still uses
that rule's `tiers` by the request's input tokens (for example Claude Haiku 5.5
above 100,000 input tokens). Effort suffixes on non-Gemini models, dated IDs,
and other variants are not stripped. Image and Evaluate pricing do not use this
fallback.

`uniai` does not guess prices from model family names.

That means:

- if the model name is different, no cost is calculated
- if you use deployment names or custom aliases, add them explicitly

If you need to pass an explicit model-vendor hint at runtime, use:

```go
cost, ok := pricing.EstimateChatCostWithInferenceProvider("openai", "gpt-5", usage)
```

For automatic `Client.Chat()` cost annotation, pass the same hint on the request:

```go
resp, err := client.Chat(ctx,
	uniai.WithModel("gpt-5"),
	uniai.WithInferenceProvider("openai"),
	uniai.WithMessages(uniai.User("hello")),
)
```

For automatic `Client.Image()` cost annotation, `WithImageProvider(...)` is used as the image pricing provider hint when it is set. If it is not set, image pricing falls back to model-only matching.

## Go Construction Example

You can build an override catalog directly in Go instead of YAML:

```go
pricing := &uniai.PricingCatalog{
	Chat: []uniai.ChatPricingRule{
		{
			InferenceProvider:        "openai",
			Model:                    "gpt-5.4-mini",
			InputUSDPerMillion:       0.75,
			CachedInputUSDPerMillion: ptr(0.075),
			OutputUSDPerMillion:      4.50,
		},
		{
			InferenceProvider:  "openai",
			Model:              "my-gpt-5-4-deployment",
			InputUSDPerMillion: 2.50,
			OutputUSDPerMillion: 15.00,
		},
	},
}
```

```go
func ptr(v float64) *float64 { return &v }
```

## Extending The Default Catalog

A non-nil `Config.Pricing` replaces the embedded catalog; it is not merged
automatically. To keep the default rules and change only selected prices, start
with `DefaultPricingCatalog()`. It returns a deep copy that the caller can edit.

For example, add a separate DeepSeek V4 Pro price for Fireworks while keeping
the embedded DeepSeek price:

```go
pricing := uniai.DefaultPricingCatalog()
cached := fireworksCachedInputRate

pricing.Chat = append(pricing.Chat, uniai.ChatPricingRule{
	InferenceProvider:        "fireworks",
	Model:                    "deepseek-v4-pro",
	InputUSDPerMillion:       fireworksInputRate,
	CachedInputUSDPerMillion: &cached,
	OutputUSDPerMillion:      fireworksOutputRate,
})
```

To change an existing rule, edit its fields before calling `Validate()`:

```go
for i := range pricing.Chat {
	rule := &pricing.Chat[i]
	if rule.InferenceProvider == "deepseek" && rule.Model == "deepseek-v4-pro" {
		rule.OutputUSDPerMillion = customOutputRate
		break
	}
}
```

After applying additions or changes, validate once and pass the catalog to the
client:

```go
if err := pricing.Validate(); err != nil {
	return err
}

client := uniai.New(uniai.Config{Provider: "openai", Pricing: pricing})
```

Pass `uniai.WithInferenceProvider("fireworks")` on Fireworks requests to select
the added rule. The embedded DeepSeek rule remains available under `deepseek`.
Do not append a duplicate with the same normalized provider and model.

## Cost Formula

For a matched chat rule:

- base input cost = `(input_tokens - cached_input_tokens - cache_creation_input_tokens) * input_price`
- cached input cost = `cached_input_tokens * cached_input_price`
- cache creation cost = `cache_creation_input_tokens * cache_creation_price`
- output cost = `output_tokens * output_price`

All prices above are divided by `1_000_000`.

If `cache_creation_input_detail_usd_per_million` is present, matching detail counters are priced first, and only the remaining cache-creation tokens fall back to `cache_creation_input_usd_per_million`.

For a matched image rule:

- text input cost = `(input_text_tokens - cached_text_tokens) * text_input_price`
- image input cost = `(input_image_tokens - cached_image_tokens) * image_input_price`
- cached text input cost = `cached_text_tokens * cached_text_input_price`
- cached image input cost = `cached_image_tokens * cached_image_input_price`
- text and thinking output cost = `(output_text_tokens + thoughts_tokens) * text_output_price`
- image output cost = `output_image_tokens * output_price`

All prices above are divided by `1_000_000`.

If an image generation response reports no output detail split, `uniai` applies `output_usd_per_million` to all output tokens. If it reports only `input_tokens` without a text/image detail split, `uniai` treats those input tokens as prompt text tokens. Edit/reference-image calls should use provider detail fields when available so image input and cached input tokens can be priced separately.

For a matched audio rule and token usage:

- text input cost = `(input_text_tokens - cached_text_tokens) * text_input_price`
- audio input cost = `(input_audio_tokens - cached_audio_tokens) * audio_input_price`
- cached input cost = `cached_text_tokens * cached_text_input_price + cached_audio_tokens * cached_audio_input_price`
- output cost = `output_text_tokens * text_output_price + output_audio_tokens * audio_output_price`

All prices above are divided by `1_000_000`. Input tokens without a text/audio
split are priced only when the text and audio input rates are equal. Output
tokens without a split are priced as text only when the rule has no separate
audio output rate. Otherwise the cost stays `nil`.

For duration usage, cost = `seconds / 60 * per_minute` (or `seconds / 3600 * per_hour` when `per_hour` is set), reported as input in the rule's currency.

For character usage (`usage.type: characters`), cost = `characters * usd_per_million_characters / 1_000_000`, reported as input.

## End-To-End Example

```go
pricing, err := uniai.ParsePricingYAML([]byte(`
chat:
  - inference_provider: openai
    model: gpt-5.4-mini
    input_usd_per_million: 0.75
    cached_input_usd_per_million: 0.075
    output_usd_per_million: 4.50
image:
  - inference_provider: openai
    model: gpt-image-2
    text_input_usd_per_million: 5.00
    image_input_usd_per_million: 8.00
    output_usd_per_million: 30.00
`))
if err != nil {
	return err
}

client := uniai.New(uniai.Config{
	Provider: "openai",
	Pricing:  pricing,
})

resp, err := client.Chat(ctx,
	uniai.WithModel("gpt-5.4-mini"),
	uniai.WithMessages(uniai.User("hello")),
)
if err != nil {
	return err
}

if resp.Usage.Cost != nil {
	fmt.Printf("input=%f output=%f total=%f\n",
		resp.Usage.Cost.Input,
		resp.Usage.Cost.Output,
		resp.Usage.Cost.Total,
	)
}
```

For image generation:

```go
resp, err := client.Image(ctx,
	uniai.Image("gpt-image-2", "a minimal line-art cat"),
)
if err != nil {
	return err
}

if resp.Usage.Cost != nil {
	fmt.Printf("input=%f output=%f total=%f\n",
		resp.Usage.Cost.Input,
		resp.Usage.Cost.Output,
		resp.Usage.Cost.Total,
	)
}
```

## Common Cases

### Azure deployment names

If your runtime model name is an Azure deployment name, price that deployment name directly:

```yaml
chat:
  - inference_provider: openai
    model: my-gpt-5-4-deployment
    input_usd_per_million: 2.50
    output_usd_per_million: 15.00
```

### Provider-specific aliases

If your upstream returns a dated or custom alias, add it to `aliases`:

```yaml
chat:
  - inference_provider: gemini
    model: gemini-3.1-pro-preview
    aliases:
      - gemini-3.1-pro-preview-customtools
    input_usd_per_million: 2.00
    cached_input_usd_per_million: 0.20
    output_usd_per_million: 12.00
```

## Failure Modes

`Usage.Cost` stays `nil` when:

- no rule matches the current model
- usage contains cached-input tokens but the matched rule has no `cached_input_per_million` / `cached_input_usd_per_million`
- usage contains cache-creation tokens but the matched rule has no suitable cache-creation price
- image usage contains cached text or image input tokens but the matched image rule lacks the corresponding cached-input rate
- image usage has no input or output token counts
- audio usage reports a duration but the matched rule has no `per_minute` / `usd_per_minute` or `per_hour`, or reports tokens but the rule has only a duration rate
- audio usage has cached tokens without the matching cached rate, or tokens without a modality split that the rule prices differently
- tool emulation aggregates internal chat calls whose matched rules use different currencies (for example `USD` and `CNY`)
- a `Speech()` result is asked for `Usage()` before `resp.Audio` was read to the end
- the speech provider is `doubao_speech`, which reports no usage
- you explicitly pass an empty `Config.Pricing`, such as `&uniai.PricingCatalog{}`

YAML parsing fails when:

- required fields are missing
- a numeric price is negative

## Related Files

- User-facing example: [`pricing.example.yaml`](../pricing.example.yaml)
- Design note: [`docs/feat/feat_20260409_external_pricing_catalog_for_cost_estimation.md`](feat/feat_20260409_external_pricing_catalog_for_cost_estimation.md)
