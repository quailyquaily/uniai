# uniai

[![Go Reference](https://pkg.go.dev/badge/github.com/quailyquaily/uniai.svg)](https://pkg.go.dev/github.com/quailyquaily/uniai)

`uniai` is a small Go client that unifies chat, embeddings, image generation, audio transcription, speech synthesis, reranking, and classification across multiple providers. It wraps provider-specific clients and normalizes request/response types.

## Features

- Chat routing with OpenAI-compatible providers (OpenAI, DeepSeek, xAI, Groq, Meta Model API, Volcengine Ark / Doubao), OpenAI Responses and Codex, Sakana AI, Azure OpenAI, Anthropic, MiniMax (Anthropic-compatible), AWS Bedrock, and Cloudflare Workers AI.
- Input token counting through `CountTokens` for Anthropic, Gemini, OpenAI Responses, and supported Bedrock models.
- Live model discovery through `ListModels` for OpenAI-compatible APIs, Anthropic, Gemini, and Cloudflare Workers AI.
- Multimodal chat input via `Message.Parts` (`text`, `image_url`, `image_base64`) with provider-aware validation.
- Streaming support via callback — same `Chat()` signature, opt-in with `WithOnStream`.
- Embedding, image, audio transcription, speech synthesis, rerank, and classify helpers with provider-specific options.
- Structured judgments with native TypeSafe/Jev, OpenAI Decisions, Gemini Decisions, and Chat emulation, including self-hosted Qwen (see [`docs/evaluate.md`](docs/evaluate.md)).
- Optional OpenAI-compatible adapter to reuse the official `github.com/openai/openai-go/v3` request types.
- Tool calling with emulation, to support models which do not natively support tool calling (see [`docs/tool_emulation.md`](docs/tool_emulation.md)).
- Prompt-cache usage reporting and explicit cache boundaries for supported providers (see [`docs/cache.md`](docs/cache.md)).

## Install

This package is intended to live in a Go module that provides `go.mod`.

```bash
go get github.com/quailyquaily/uniai
```

If your code also imports the optional `github.com/quailyquaily/uniai/chat/openai` adapter, add `github.com/openai/openai-go/v3` as a direct requirement in your `go.mod` as well (see [OpenAI-compatible adapter](#openai-compatible-adapter) and [`docs/dependencies.md`](docs/dependencies.md)).

## Build the subscription proxy

Build the example proxy for Linux ARM64 from the repository root:

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 \
  go build -trimpath -o subscriptionproxy-linux-arm64 ./cmd/subscriptionproxy
```

For 32-bit Linux ARMv7:

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 \
  go build -trimpath -o subscriptionproxy-linux-armv7 ./cmd/subscriptionproxy
```

See [`cmd/subscriptionproxy/README.md`](cmd/subscriptionproxy/README.md) for native and macOS ARM64 builds, login, explicit token-file configuration, and server usage.

## Count input tokens

```go
count, err := client.CountTokens(ctx,
    uniai.WithProvider("anthropic"),
    uniai.WithModel("claude-sonnet-5-5"),
    uniai.WithMessages(uniai.System("Be concise."), uniai.User("Explain a mutex.")),
)
if errors.Is(err, uniai.ErrTokenCountUnsupported) {
    // Fall back to your application's estimate.
} else if err != nil {
    return err
} else {
    fmt.Println(count.InputTokens)
}
```

`CountTokens` reuses Chat input mapping and accepts partial inputs such as tools
or a history prefix. It does not generate output, invoke stream callbacks, or
add to `Usage` or `Cost`. Counts are upstream estimates, not billing records.
`SupportsCountTokens(provider)` checks local adapter support without a request.

Supported adapters are `anthropic`, `gemini`, `openai_resp`, API-key-backed
`openai_codex`, and `bedrock`. Chat Completions and subscription credentials are
unsupported; model, region and input restrictions still apply. See
[Counting input tokens](docs/token-counting.md) for configuration, errors and
partial-request behavior.

## List models

```go
models, err := client.ListModels(ctx, "") // Config.Provider; defaults to openai
if err != nil {
    return err
}
for _, model := range models {
    fmt.Println(model.ID, model.DisplayName)
}

// Select another provider using its credentials from the same Config.
claudeModels, err := client.ListModels(ctx, "anthropic")
```

`ListModels(ctx, provider)` returns `[]uniai.ModelInfo`. It fetches the live
catalog and follows Anthropic, Gemini, and Cloudflare pagination automatically.
An HTTP, decoding, or pagination error returns `nil, err`, including failures
after earlier pages succeeded. An empty catalog returns an empty slice.

| Provider | Endpoint | Configuration |
| --- | --- | --- |
| `openai`, `openai_resp` | `GET {OpenAIAPIBase}/models` | `OpenAIAPIKey`, `OpenAIAPIBase` |
| `deepseek`, `deepseek_cn`, `xai`, `groq`, `meta`, `sakana` | OpenAI-compatible `/models` at the same base used for Chat | `OpenAIAPIKey`; custom bases follow Chat routing |
| `ark` (alias `doubao`) | `GET {Ark base}/models`, Ark Beijing by default | `OpenAIAPIKey`; `OpenAIAPIBase` selects another region as for Chat |
| `anthropic` | `GET {AnthropicAPIBase}/models` | `AnthropicAPIKey`, `AnthropicAPIBase` |
| `minimax` | `GET {base}/anthropic/v1/models` (normalizes bare host, and official `/anthropic`, `/anthropic/v1`, `/v1` in any case; custom `/v1` proxies stay as-is) | `MiniMaxAPIKey`, `MiniMaxAPIBase` (one base serves Chat, `ListModels`, TTS, and ASR; official hosts: `api.minimax.io`, `api.minimax.cn`, `api.minimaxi.com`, checked 2026-12-15) |
| `gemini` | `GET {GeminiAPIBase}/v1beta/models` | `GeminiAPIKey`, falling back to `OpenAIAPIKey` |
| `cloudflare` | `GET {CloudflareAPIBase}/accounts/{account}/ai/models/search` | `CloudflareAccountID`, `CloudflareAPIToken` |

Custom OpenAI-compatible services use `openai` and `OpenAIAPIBase`; they must
implement the OpenAI model-list response with a `data` array. `openai_codex`
also uses `/models` when configured with an API key, but subscription-backed
Codex, `claude_oauth`, `xai_oauth`, Azure, and Bedrock are not supported by
this method. Unsupported providers return an error before any request.

`ModelInfo.ID` is the callable model name: Gemini's `models/` prefix is removed,
and Cloudflare's `name` is used rather than its internal UUID. The result also
includes `DisplayName`, `Description`, `OwnedBy`, `InputTokenLimit`, and
`OutputTokenLimit` when provided. `Raw` preserves the original model JSON,
including capabilities, supported methods, and other provider-specific fields.
Missing metadata remains empty or zero.

The catalog can contain chat, embedding, image, and other models. Entries are
not filtered or supplemented from the price catalog, and do not guarantee
access or support for a particular task. Listing does not make an inference
request or change model compatibility and pricing rules.

`Config.ModelsHeaders` supplies custom headers for listing only, and
`Config.ModelsHTTPClient` can override its HTTP client (falling back to
`Config.HTTPClient` when unset). `ChatHeaders` and
subscription credentials are not used. No additional SDK dependency is needed.
Redirects must preserve the configured URL's scheme and host (including port)
and must not contain URL credentials. The caller's `CheckRedirect` policy still
applies to allowed redirects; listing does not modify the supplied HTTP client.

References: [OpenAI Docs](https://developers.openai.com/api/reference/resources/models/methods/list),
[Anthropic Models API](https://platform.claude.com/docs/en/api/models/list),
[Gemini Models API](https://ai.google.dev/api/models#method:-models.list),
[Cloudflare model search](https://developers.cloudflare.com/api/resources/ai/subresources/models/methods/list/).

## Chat

```go
package main

import (
    "context"
    "log"

    "github.com/quailyquaily/uniai"
)

func main() {
    client := uniai.New(uniai.Config{
        Provider:     "openai",
        OpenAIAPIKey: "...",
        OpenAIModel:  "gpt-5.2",
    })

    resp, err := client.Chat(context.Background(),
        uniai.WithModel("gpt-5.2"),
        uniai.WithMessages(
	        uniai.System("You are a helpful assistant."),
	        uniai.User("Say hello."),
        ),
        uniai.WithTemperature(0.7),
    )
    if err != nil {
        log.Fatal(err)
    }

    log.Println(resp.Text)
}
```

### Provider selection

`Chat` chooses the provider in this order:

1. `uniai.WithProvider(...)`
2. `Config.Provider`
3. default: `"openai"`

Supported provider names:

- `openai` (default)
- `openai_resp` (native OpenAI Responses API)
- `openai_codex` (Responses API with Codex request compatibility)
- `deepseek` (OpenAI-compatible, `USD` pricing by default)
- `deepseek_cn` (OpenAI-compatible DeepSeek route using `CNY` pricing by default)
- `xai` (OpenAI-compatible)
- `groq` (OpenAI-compatible)
- `meta` (Meta Model API, OpenAI-compatible)
- `ark` (Volcengine Ark / BytePlus ModelArk, OpenAI-compatible Chat Completions; `doubao` is accepted as an alias)
- `sakana` (Sakana AI Responses-compatible)
- `gemini` (native Gemini API)
- `azure`
- `anthropic`
- `minimax` (MiniMax Anthropic-compatible Messages API)
- `claude_oauth` (Claude subscription with a Claude Code HTTP request profile)
- `bedrock`
- `cloudflare`

For custom OpenAI-compatible endpoints, use provider `openai` with `Config.OpenAIAPIBase`.

For custom Anthropic-compatible endpoints, use provider `anthropic` with `Config.AnthropicAPIBase`. Set it to the provider's Messages API base, for example `https://api.anthropic.com/v1`; uniai appends `/messages`.

### Claude subscriptions

Use `claude_oauth` with a caller-owned `subscription.CredentialSource`:

```go
client := uniai.New(uniai.Config{
    Provider:           "claude_oauth",
    AnthropicModel:     "claude-sonnet-4-6",
    ClaudeSubscription: source,
})
```

The source supplies the Claude OAuth access token and account ID, and serializes
refresh-token rotation. `subscription/claude` provides stateless PKCE login and
refresh helpers. The library does not read credential files or start a CLI.

`subscription/claude/claudecode` owns the HTTP compatibility profile: OAuth and
CLI headers, an added Claude Code identity system block, and account-bound
`metadata.user_id`. It preserves other system blocks and tool names, IDs, and
arguments. Optional `Config.ClaudeCode` fields select the version, device ID, and
conversation UUID; otherwise each Chat call gets a fresh session. This is not a
complete client fingerprint or billing-signature implementation.

The upstream URL is fixed. `AnthropicAPIKey` and `AnthropicAPIBase` are not used
by `claude_oauth`; a missing subscription source is an error. A 401 triggers one
refresh and retry; other upstream errors do not switch credentials or providers.
`SubscriptionHTTPClient` can supply a custom transport (falling back to
`Config.HTTPClient` when unset). Redirects are disabled
to keep credentials on the intended upstream.

The [subscription proxy](cmd/subscriptionproxy/README.md) implements credential
storage, browser login, automatic refresh, and OpenAI-compatible Chat Completions
for Claude, including streaming and tool calls. Claude does not support the
proxy's `/v1/responses` endpoint. Tests use a simulated upstream; live account
compatibility has not been verified. `Usage.Cost`, when present, is an API-price
estimate, not an additional subscription charge.

### `openai`, `openai_resp`, and `openai_codex`

Use `openai` when you want Chat Completions behavior or compatibility with OpenAI-like providers.

Use `openai_resp` when you want native OpenAI Responses API behavior.

Use `openai_codex` for a Responses-compatible Codex endpoint that rejects sampling, token-limit, and cache TTL fields.

Practical differences:

- `openai` uses `/v1/chat/completions`
- `openai_resp` uses `/v1/responses`
- `openai_codex` also uses `/v1/responses`, with the same response and streaming parser as `openai_resp`
- `openai` is the safer choice for Chat Completions-compatible endpoints such as DeepSeek, xAI, Groq, Meta, Ark, or custom compatible bases
- `openai_resp` is the right choice for Responses-only features and models such as `previous_response_id`, Daybreak `access_programs` (`gpt-6.2-cyber`, `gpt-6-cyber`, `gpt-5.6-cyber`), and requesting reasoning summaries
- `openai_resp` is stricter about unsupported Chat Completions-only options such as `stop`, `presence_penalty`, and `frequency_penalty`
- `openai_codex` omits `temperature`, token limits, reasoning budget, `access_programs`, `prompt_cache_retention`, and `prompt_cache_options`; it preserves reasoning effort and `prompt_cache_key`
- In JSON object mode, `openai_codex` sends `text.format.type=json_object` and adds a user input instruction containing `JSON` when the input messages do not contain it
- `sakana` uses Sakana's Responses-compatible endpoint through the same request path as `openai_resp`

Important GPT-5.4 edge case:

- `openai` can fail on `gpt-5.4` when function tools are combined with reasoning effort, returning a 400 like:
  `Function tools with reasoning_effort are not supported for gpt-5.4 in /v1/chat/completions. Please use /v1/responses instead.`
- `openai_resp` exists specifically to handle that native Responses path.

For Codex session cache routing, pass a stable session ID on each request:

```go
uniai.WithOpenAIOptions(uniai.JSONMap{
    "prompt_cache_key": sessionID,
})
```

In `openai_codex`, including subscription requests, this single option sets the
body's `prompt_cache_key` and both `session-id` and `x-client-request-id` headers.
The request value overrides matching `ChatHeaders` defaults without modifying
the caller's options, headers, or shared client. Leading and trailing whitespace
is trimmed. Keys longer than 64 Unicode characters return an error; they are not
truncated. An omitted or blank key adds no cache key or session headers and leaves
configured headers unchanged. No random session ID is generated.

The caller owns session ID generation, reuse across turns, and separation between
sessions and independent subtasks. Subscription requests still use `store: false`,
and both TTL options remain filtered. Ordinary `openai_resp` requests retain their
existing cache behavior and do not derive session headers from the cache key.

Current model compatibility (Anthropic Claude 5.6 and OpenAI Daybreak Cyber checked 2026-12-22; Gemini Helium, Neon, Carbon, and Decision 2 checked 2026-12-21; DeepSeek V4.1 Flash-1214, Volcengine Doubao-Seed-2.2-Turbo, and MiniMax M3/M4 checked 2026-12-16; OpenAI GPT-6.3 Astra checked 2026-12-12; OpenAI GPT-6.2 checked 2026-11-18; OpenAI Terra, Claude 5.5, and Kimi checked 2026-10-27):

- `gpt-6.2-cyber`, `gpt-6-cyber`, and `gpt-5.6-cyber`: Daybreak Red Cyber
  models are supported only on `/v1/responses` (`provider: "openai_resp"`).
  Calling them through `openai` against `api.openai.com` returns a local error
  even without tools; custom OpenAI-compatible gateways (`BaseURL` not pointing
  at `api.openai.com`) are left untouched. Pass Daybreak selection via
  `WithOpenAIOptions(uniai.JSONMap{"access_programs": map[string]any{"cyber": "daybreak_red"}})`
  (or `"daybreak_blue"` / `"standard"` on compatible general-purpose GPT-5.6+
  and GPT-6.x models); `null` or blank `access_programs` / `cyber` values fail
  validation locally, and `openai_codex` strips `access_programs`. Cache
  retention and text breakpoints use `prompt_cache_options` (`ttl: "30m"`).
  OpenAI does not publish reasoning effort/mode/context or sampling constraints
  for the Cyber models, so they do not inherit sibling Astra/Sol restrictions.
  Upstream access still requires an approved Daybreak Red API project (plus
  separate model approval for `gpt-6.2-cyber`, and Private Safety Processing
  under ZDR). Note: OpenAI Voyager (`GPT-Ada`, announced 2026-12-21) is an
  invite-only partnership program with no public API model ID or published
  pricing. See [GPT-6.2 Cyber](https://developers.openai.com/api/docs/models/gpt-6.2-cyber),
  [GPT-6 Cyber](https://developers.openai.com/api/docs/models/gpt-6-cyber),
  [GPT-5.6 Cyber](https://developers.openai.com/api/docs/models/gpt-5.6-cyber), and
  the [Daybreak guide](https://developers.openai.com/api/docs/guides/daybreak).
- `gpt-6.3-astra`: accepts `low`, `medium`, `high`, `xhigh`, and `max`
  reasoning effort; `none` and `minimal` return a local error on `openai` and
  `openai_resp`. OpenAI does not publish the default effort, so an omitted
  effort is left to the API. `reasoning.mode` accepts only `standard`: unlike
  GPT-6.2 Astra, this model has no Pro mode, so `pro` returns a local error.
  `reasoning.context` is not validated locally. Sampling and logprob fields are
  always omitted, tool calling requires `openai_resp`, and cache retention and
  text breakpoints use the GPT-6 mapping, all as for GPT-6.2 Astra: OpenAI's
  migration guide says to keep other settings the same, but does not restate
  the sampling and tool rules for this model. `service_tier: "ultrafast"` is
  not supported upstream and is not checked locally; use `"fast"`.
  Known gaps on `openai_resp`: persistent reasoning does not work, because
  `reasoning.experimental` is dropped from raw options without an error and the
  hosted `clock` tool is rejected locally. The hosted `video_read` tool is also
  rejected locally. Audio has no shared message part; raw `input` items of type
  `input_audio` are forwarded unchanged. See
  [GPT-6.3 Astra](https://developers.openai.com/api/docs/models/gpt-6.3-astra),
  the [reasoning guide](https://developers.openai.com/api/docs/guides/reasoning), and
  the [migration guide](https://developers.openai.com/api/docs/guides/latest-model/gpt-6.3-astra).
- `gpt-6.2-astra` and `gpt-6.2-sol`: both reject reasoning effort `none`
  locally on `openai` and `openai_resp`. OpenAI has not published the full
  effort list or default, so other values, including `minimal`, are sent
  unchanged and the API decides. Sampling and logprob fields (and the
  Responses `message.output_text.logprobs` include) are always omitted. Tool
  calling always requires `openai_resp`. `reasoning.mode` accepts `standard`
  or `pro`; `reasoning.context` is not validated locally. Cache retention and
  text breakpoints use the GPT-6 mapping. These models do not inherit the
  other GPT-6 parameter checks. See [GPT-6.2 Astra](https://developers.openai.com/api/docs/models/gpt-6.2-astra),
  [GPT-6.2 Sol](https://developers.openai.com/api/docs/models/gpt-6.2-sol), and
  the [migration guide](https://developers.openai.com/api/docs/guides/latest-model).
- `gpt-6.1-terra`: the published Terra API ID. Supports `none`, `low`,
  `medium` (default), `high`, `xhigh`, and `max`; rejects `minimal`.
  Sampling and logprob fields are omitted unless effort is `none`.
  Tool calling always requires `openai_resp`, including at `none`.
  Uses the existing GPT-6 cache options and text breakpoints.
  See [GPT-6.1 Terra](https://developers.openai.com/api/docs/models/gpt-6.1-terra).
- `gpt-6-astra`: use `openai_resp` for tools. `openai` rejects requests with
  tools before sending them. Both paths omit unsupported sampling and logprob
  fields, accept `low` through `max` reasoning effort, and reject `none` and
  `minimal`. Legacy cache retention maps to `prompt_cache_options.ttl="30m"`;
  explicit cache options take precedence. Cache breakpoints are supported on
  system, user, and assistant text parts.
  See [OpenAI's migration guide](https://developers.openai.com/api/docs/guides/latest-model).
- `gpt-6-sol` and `gpt-6-luna`: accept `none`, `low`, `medium`, `high`,
  `xhigh`, and `max` reasoning effort. Both paths drop sampling and logprob
  fields unless effort is explicitly `none`; omitted effort uses the model's
  `medium` default. Chat Completions tools require `none`; other effort levels
  return a local error directing callers to `openai_resp`. Cache retention and
  text breakpoints use the same mapping as Astra. See
  [OpenAI's parameter migration guide](https://developers.openai.com/api/docs/guides/latest-model#update-api-and-model-parameters).
- The GPT-6 "tools require `openai_resp`" rules above apply only when the
  `openai` provider talks to `api.openai.com` (the default `BaseURL`). With a
  custom `BaseURL`, such as an OpenAI-compatible gateway that lists GPT-6
  model IDs, tool requests are sent as-is and the gateway is responsible for
  routing them; its own error is returned if it cannot. Model capability
  rules (which effort levels a model accepts, dropped sampling fields) still
  apply regardless of endpoint.
- `claude-opus-5-6` and `claude-sonnet-5-6` (and Bedrock
  `global.anthropic.claude-opus-5-6` / `global.anthropic.claude-sonnet-5-6`):
  omit `temperature`, `top_p`, and `top_k`; run always-on adaptive thinking;
  and accept `low`, `medium`, `high`, `xhigh`, and `max` effort. Omitted effort
  preserves the models' `medium` API default (note that `claude-sonnet-5-6`
  defaults to `medium`, one level lower than `claude-sonnet-5-5`'s `high`).
  `none`, `minimal`, manual thinking budgets, `thinking_type: "disabled"`,
  `thinking_type: "between_tools"` (removed in Sonnet 5.6), and forced
  `tool_choice` (`required` or named function) return local errors; explicit
  `thinking_type: "adaptive"` and `tool_choice` `auto`/`none` are accepted.
  `WithReasoningDetails()` adds `display: "summarized"`, and streaming ignores
  empty `thinking_delta` keepalives while preserving signed blocks in
  `AssistantReplayMessages(result)`. Responses ending with Claude 5.6's
  `stop_reason: "schema_enforcement_failed"` return an error on both
  `anthropic` (blocking and streaming) and `bedrock` rather than surfacing
  schema-invalid output as a normal completion. Upstream constraints not
  checked locally: `claude-opus-5-6` is a Covered Model requiring 30-day data
  retention on Legacy ZDR workspaces unless authorized, prefix checks reject
  replayed thinking blocks if earlier messages/system/tools are edited, and
  strict tool schemas reject non-standard JSON Schema keywords such as
  `nullable` (`uniai` forwards caller `ParametersJSONSchema` verbatim). See
  [Claude Opus 5.6 migration](https://platform.claude.com/docs/en/models/opus-5-6/migration-guide)
  and [Claude Sonnet 5.6 migration](https://platform.claude.com/docs/en/models/sonnet-5-6/migration-guide).
- `claude-opus-5-5`: omits `temperature`, `top_p`, and `top_k`; accepts `low`,
  `medium`, `high`, `xhigh`, and `max` effort. Omitted effort preserves the
  model's `medium` default with always-on adaptive thinking. `none`, `minimal`,
  manual thinking budgets, and forced tool choice return local errors.
  `WithReasoningDetails()` requests summarized thinking, including progress
  between tool calls. See
  [Claude Opus 5.5 migration](https://platform.claude.com/docs/en/models/opus-5-5/migration-guide).
- `claude-sonnet-5-5`: accepts `low`, `medium`, `high`, `xhigh`, and `max`;
  omitted effort preserves adaptive thinking at the model's `high` default.
  Sampling parameters are omitted. Manual thinking budgets, `none`, `minimal`,
  and forced tool choice return local errors. `WithReasoningDetails()` requests
  summarized thinking. To skip up-front thinking while retaining thinking
  between tool calls, use
  `WithAnthropicOptions(uniai.JSONMap{"thinking_type": "between_tools"})`.
  This mode accepts only `low`, `medium`, or `high`; it is not a complete
  thinking-off switch. `thinking_type: "adaptive"` selects the default mode
  explicitly. Bedrock accepts the same option via `WithBedrockOptions` with
  model ID `global.anthropic.claude-sonnet-5-5`; its existing tool limitations
  still apply. See [Sonnet 5.5 migration](https://platform.claude.com/docs/en/models/sonnet-5-5/migration-guide).
  For native Anthropic tool loops, append `AssistantReplayMessages(result)`
  before tool results. These messages carry opaque `AnthropicContent` that
  preserves signed blocks, including empty thinking blocks, in their original
  order even without `WithReasoningDetails()`. Keep that content and earlier
  conversation history unchanged; `AnthropicContent` takes precedence over
  the message's normalized text, parts, and tool calls.
- `claude-fable-5-2`, `claude-mythos-5-2`, `claude-fable-5-1`, and
  `claude-mythos-5-1` (and Bedrock `global.anthropic.claude-fable-5-2` /
  `global.anthropic.claude-mythos-5-2`): always-on adaptive thinking (default
  effort `high`); sampling parameters are omitted; `low` through `max` effort
  and explicit `thinking_type: "adaptive"` are accepted, while `none`,
  `minimal`, manual budgets, and `thinking_type: "disabled"`/`"between_tools"`
  return local errors. Tool choice supports `auto` and `none`; `required` and a
  named function return a local error. Function tool `Strict` values are
  forwarded. `WithReasoningDetails()` requests summarized thinking. See
  [Claude Fable 5.2 migration](https://platform.claude.com/docs/en/models/fable-5-2/migration-guide)
  and [Claude 5.1 API changes](https://platform.claude.com/docs/en/models/fable-5-1/whats-new-fable-5-1).
- `claude-haiku-5-5`: supports `low`, `medium` (default), `high`, `xhigh`,
  and `max` effort with adaptive thinking. Sampling parameters are omitted;
  manual thinking budgets, `none`, and `minimal` return local errors.
  `WithReasoningDetails()` requests summarized thinking. To disable thinking,
  set `thinking_type: "disabled"` in `WithAnthropicOptions` or
  `WithBedrockOptions`, at `high` effort or below. Explicit `adaptive` is also
  accepted; `between_tools` is not. Native Anthropic forced tool choice remains
  supported. Use `AssistantReplayMessages(result)` to preserve signed blocks.
  See [Haiku 5.5 migration](https://platform.claude.com/docs/en/models/haiku-5-5/migration-guide).
- `kimi-k3.1-pro` and `kimi-k3.1-pro-highspeed`: use the `openai` provider
  with Moonshot's API base. Like K3, they accept `low`, `high`, and `max`
  (default) effort; the library maps `xhigh` to `max`. Fixed sampling fields
  are omitted and output limits use `max_completion_tokens`. Preserve
  assistant reasoning when replaying tool conversations. Cache options accept
  `mode: "implicit"` with `ttl: "5m"` or `"1h"`.
  See [Kimi K3.1 Pro](https://platform.kimi.ai/docs/guide/kimi-k3-1-pro-quickstart).
- `deepseek-flash` and `deepseek-v4-pro`: `deepseek-flash` selects V4.1
  Flash-1214 (updated 2026-12-14; includes image inputs and tools; legacy
  `deepseek-v4-flash` and `deepseek-v4-flash-vision-exp` and versioned
  `deepseek-v4.1-flash` / `deepseek-v4.1-flash-1214` / `deepseek-v4.1-flash-1017`
  share its rates), and `deepseek-v4-pro` selects V4-Pro-0813 (text and tools,
  no image understanding). Supported across `deepseek` / `deepseek_cn` / `openai`
  (Chat Completions), `openai_resp` (Responses at `https://api.deepseek.com/v1`),
  and `anthropic` (Messages at `https://api.deepseek.com/anthropic/v1`).
  `WithReasoningEffort(ReasoningEffortNone)` sends `thinking.type="disabled"` on
  Chat Completions and Anthropic and `reasoning.effort="none"` on Responses;
  other effort levels send `reasoning_effort` / `output_config.effort` /
  `reasoning.effort` (DeepSeek maps `minimal->low` and `medium/xhigh->high`
  upstream). On Anthropic, manual reasoning budgets are rejected and
  `thinking_type` accepts `enabled`, `disabled`, or `adaptive`. Forced
  `tool_choice` (`required` / `any` / named function) is rejected upstream by
  DeepSeek on Chat Completions and Anthropic while thinking is enabled unless
  server-side web tools are declared. Preserve assistant `ReasoningContent` (or
  `AssistantReplayMessages` on Anthropic) when replaying tool conversations. Use
  `Provider: "deepseek_cn"` or `WithInferenceProvider("deepseek_cn")` for CNY
  account pricing (`deepseek` defaults to USD). Checked on 2026-12-16 against
  DeepSeek's [thinking guide](https://api-docs.deepseek.com/zh-cn/guides/thinking_mode),
  [Anthropic API guide](https://api-docs.deepseek.com/zh-cn/guides/anthropic_api),
  [Responses API guide](https://api-docs.deepseek.com/zh-cn/guides/responses_api),
  [pricing](https://api-docs.deepseek.com/zh-cn/quick_start/pricing), and
  [change log](https://api-docs.deepseek.com/zh-cn/updates).
- `gemini-3.8-flash`: supports `low`, `medium`, and `high` effort; `minimal`
  returns a local error. See [model details](https://ai.google.dev/gemini-api/docs/models/gemini-3.8-flash).
- `gemini-4-carbon`, `gemini-4-argon` (deprecated 2026-12-15; routes to
  `gemini-4-carbon`), `gemini-4-neon`, `gemini-4-hydrogen`, and `gemini-helium`:
  Carbon and Argon support `low`, `medium` (default), and `high` effort. Neon
  and Hydrogen support `low`, `medium`, `high` (default), and `xhigh`. Helium
  supports `minimal` (near-off thinking), `low`, `medium`, `high` (default), and
  `xhigh`. Thinking cannot be disabled (`none` is rejected). On both the native
  `gemini` provider and Gemini's OpenAI-compatible endpoint (`openai` /
  `openai_resp`), `none`, `max`, `minimal` on non-Helium Gemini 4 models
  (Carbon, Argon, Neon, Hydrogen), `xhigh` on Carbon or Argon, and manual
  reasoning budgets return local errors. Both routes omit `temperature` and
  `top_p`, which these models ignore; the `gemini` provider also omits `top_k`.
  Synchronous responses stop at 65,536 tokens, including thinking. Explicit
  caching is not supported; see [cache notes](docs/cache.md). Function calls
  still require replayed thought signatures; preserve `resp.ToolCalls` as-is.
  Checked on 2026-12-21 against
  [thinking levels](https://aistudio.google.com/docs/thinking),
  [OpenAI compatibility](https://aistudio.google.com/docs/openai), and the
  model pages for [Carbon](https://aistudio.google.com/docs/whats-new-gemini-4-carbon),
  [Neon](https://aistudio.google.com/docs/whats-new-gemini-4-neon),
  [Helium](https://aistudio.google.com/docs/whats-new-gemini-helium),
  [Argon](https://aistudio.google.com/docs/whats-new-gemini-4-argon), and
  [Hydrogen](https://aistudio.google.com/docs/whats-new-gemini-4-hydrogen).
- `MiniMax-M4`, `MiniMax-M4-Highspeed`, and `MiniMax-M3.1-Flash` (and legacy
  `MiniMax-M3`): use `Provider: "minimax"` with `MiniMaxAPIKey`, optional
  `MiniMaxModel`, and optional `MiniMaxAPIBase` (one `MiniMaxAPIBase` works for
  Chat, `ListModels`, TTS, and ASR across all three official hosts:
  `https://api.minimax.io` international default, `https://api.minimax.cn`, and
  `https://api.minimaxi.com` for China; bare hosts (including bare custom
  proxies) and official `/anthropic`, `/anthropic/v1`, or `/v1` (any case) all
  resolve to `POST /anthropic/v1/messages` over the Anthropic Messages protocol,
  while custom proxies ending in `/v1` are kept as-is and other custom paths
  append `/v1`), or call MiniMax's OpenAI-compatible Chat Completions /
  Responses endpoints via `openai` / `openai_resp`. Model IDs are capitalised as
  published (`MiniMax-M4`, etc.). `MiniMax-M4`, `MiniMax-M4-Highspeed`, and
  `MiniMax-M3.1-Flash` require adaptive thinking (`low`, `medium`, `high`,
  `xhigh`, `max`, default `max`): on `minimax` / `anthropic`, `uniai` drops
  reasoning-disable flags (`WithReasoningEffort(ReasoningEffortNone)` or raw
  `thinking_type: "disabled"`) rather than serializing a rejected value, while
  on `openai` / `openai_resp`, `none` returns a local error; all three routes
  reject `minimal`, manual `WithReasoningBudgetTokens(...)`, and non-`auto`
  `tool_choice`, and omit `thinking.display` / `reasoning.summary`. On `openai`
  and `openai_resp`, fixed `temperature` (1.0) and `top_p` (0.95) are dropped
  and `openai` sends output limits as `max_completion_tokens`. Automatic cost
  estimation selects `minimax_cn` (`CNY`) across Chat, TTS, and ASR when the
  configured base points at `minimaxi.com`, `minimax.cn`, or `minimax.chat`, and
  `minimax` (`USD`) elsewhere; pass `WithInferenceProvider("minimax_cn")` or
  `WithInferenceProvider("minimax")` on Chat to override. `CountTokens` is not
  enabled for `minimax` (see [MiniMax speech](#minimax-minimax-speech) and
  [MiniMax transcription](#minimax-minimax-transcription) for TTS and ASR). M2.x
  models were retired on 2026-11-18 and remain under `minimax` (`USD`) as
  historical records only. Checked on 2026-12-16 against MiniMax's
  [model matrix](https://platform.minimaxi.com/docs/guides/text-models-matrix),
  [text generation guide](https://platform.minimax.io/docs/guides/text-generation.md),
  [China pricing](https://platform.minimaxi.com/docs/guides/pricing-paygo),
  [International pricing](https://platform.minimax.io/docs/guides/pricing-paygo),
  and [model FAQ](https://platform.minimax.io/docs/faq/models.md). Passing local
  offline tests does not confirm live upstream API acceptance.

The native Anthropic, Gemini, and Bedrock providers use HTTP directly, without
their vendor SDKs. Sonnet 5.5 uses the existing Messages API and version header;
`between_tools` needs no beta header. Bedrock uses the Runtime `InvokeModel`
and `InvokeModelWithResponseStream` HTTP endpoints. No Go dependency upgrade is
needed for this update.

### Ark (Doubao)

`ark` sends OpenAI-compatible Chat Completions requests to Volcengine Ark;
`doubao` is an alias that resolves to `ark` in `Chat`, `GetConfig`,
`ListModels`, `Evaluate`, and the `cmd/` tools. The default base is Ark Beijing,
`https://ark.cn-beijing.volces.com/api/v3`, so requests go to
`{base}/chat/completions` with `Authorization: Bearer <OpenAIAPIKey>`. An empty
`OpenAIAPIBase`, or any value whose requests reach the same endpoint as the
OpenAI default base, selects Beijing, so an Ark key is never sent to OpenAI.
The check builds the request URL the way the OpenAI SDK does (it appends `/`
to the base and resolves `chat/completions` against it, removing dot
segments) and the way `ListModels` does, then compares scheme, host
(case-insensitive), effective port, and path; a path that reaches the default
endpoint only after a server removes dot segments or folds repeated slashes
also counts. So `https://api.openai.com:443/v1/`,
`https://api.openai.com/v1/.`, and `https://api.openai.com/v1//..` (the `..`
removes only the empty segment) select Beijing, while
`https://api.openai.com/v1/..` is another endpoint. Any other value is used
as-is, for example BytePlus ModelArk at
`https://ark.ap-southeast.bytepluses.com/api/v3`. The same resolution applies
to a direct `providers/openai.New(Config{Ark: true, ...})` caller. On the Ark
route the SDK client does not read the `OPENAI_*` environment
(`OPENAI_BASE_URL`, `OPENAI_CUSTOM_HEADERS`, `OPENAI_ORG_ID`,
`OPENAI_PROJECT_ID`, `OPENAI_ADMIN_KEY`), so a request carries only the Ark
key and `ChatHeaders`.

```go
client := uniai.New(uniai.Config{
    Provider:     "ark", // or "doubao"
    OpenAIAPIKey: os.Getenv("ARK_API_KEY"),
    OpenAIModel:  "doubao-seed-2-1-lite-260915",
})
```

This first pass covers Doubao / Seed text models on Chat Completions. Model
capabilities were checked on 2026-12-16 against the
[Volcengine model list](https://docs.volcengine.com/docs/82379/1330310), the
[Volcengine deep thinking guide](https://docs.volcengine.com/docs/82379/1449737)
(last updated 2026-12-16), and the
[BytePlus ModelArk deep thinking guide](https://docs.byteplus.com/en/docs/modelark/deep-thinking)
(last updated 2026-12-07). Volcengine models:

| Model | Deep thinking (thinking toggle sent) | Default / max output | Note |
| --- | --- | --- | --- |
| `doubao-seed-evolving` | yes | 4K / 256K | 1024K context |
| `doubao-seed-2-2-turbo-261215` | yes | 4K / 256K | 1024K context |
| `doubao-seed-2-1-pro-260915` | yes | 4K / 256K | |
| `doubao-seed-2-1-lite-260915` | yes | 4K / 256K | |
| `doubao-seed-2-1-turbo-260628` | yes | 4K / 256K | |
| `doubao-seed-2-1-pro-260628` | yes | 4K / 256K | |
| `doubao-seed-2-0-pro-260215` | yes | 4K / 128K | marked as going offline |
| `doubao-seed-2-0-lite-260428` | yes | 4K / 128K | |
| `doubao-seed-2-0-mini-260428` | yes | 4K / 128K | |
| `doubao-seed-character-260628` | yes | 4K / 32K | |
| `doubao-seed-character-251128` | no | 4K / 32K | no deep thinking |
| `doubao-seed-translation-250915` | no | 3K / 3K | translation; no deep thinking, 1K max input |

BytePlus ModelArk regional IDs that accept `thinking.type=disabled`:
`dola-seed-2-1-turbo-260628`, `seed-2-0-pro-260328`, `seed-2-0-lite-260428`,
`seed-2-0-mini-260428`, and `seed-2-0-code-preview-260328`. The caller's model
ID is always sent as given; no ID is rewritten between regions.

Thinking: these models think by default. With
`WithReasoningEffort(ReasoningEffortNone)` (or raw `reasoning_effort: "none"`), a
listed thinking model gets `thinking: {"type": "disabled"}` and no
`reasoning_effort`, as for DeepSeek. The rule is per model ID
(`modelcompat.ArkSeedUsesThinkingMode`), not per family. Other efforts are sent
unchanged as `reasoning_effort` without local validation. BytePlus documents
`none`, `minimal`, `low`, `medium`, `high`, `xhigh`, and `max` and maps some of
them per model (for Seed 2.0, `none` maps to `minimal`, which turns reasoning
off). Unlisted models, non-thinking models, and Ark endpoint IDs (`ep-...`) get
no `thinking` field, so `none` is sent as `reasoning_effort: "none"` and the API
decides. The Seed rules in this section (the thinking toggle, `stop`, and the
dropped sampling fields) apply only on the `ark` provider. The `openai` provider
with a custom `OpenAIAPIBase` (a gateway serving the same model IDs) sends these
fields as the caller set them.

`stop`: Volcengine's
[Chat API reference](https://docs.volcengine.com/docs/82379/1494384) (checked
2026-12-08) says deep-thinking models other than the DeepSeek-V4, Kimi, and GLM
series accept `stop` only when thinking is disabled. For a listed thinking
model, `WithStop` or `WithStopWords` is therefore refused locally unless the
effective reasoning effort (raw options override public ones) turns thinking
off: `none`, which sends `thinking: {"type": "disabled"}`, or `minimal`, which
is sent as `reasoning_effort: "minimal"`. The
[deep thinking guide](https://docs.volcengine.com/docs/82379/1449737) (updated
2026-12-07, checked 2026-12-08) says `minimal` turns thinking off on every
listed Doubao Seed model and `none` maps to `minimal`. The BytePlus regional
IDs are assumed to follow the same rule; BytePlus's guide body could not be
read on 2026-12-08. Non-thinking models, unlisted models, and endpoint IDs
send `stop` unchanged.

Reasoning replay: `reasoning_content` is returned in
`Result.Messages[i].ReasoningContent` (and streamed as reasoning deltas). When a
model returns a thinking summary, Ark puts the summary in `reasoning_content`
and the encrypted thinking in `message.encrypted_content`. That value is kept
verbatim in `Result.Messages[i].EncryptedContent`. It is not emitted as a stream
event. BytePlus describes each `encrypted_content` value as a complete
ciphertext, so when a stream carries more than one, the last non-empty value
replaces the earlier ones; values are never concatenated. Streamed reasoning,
ciphertext, and tool calls are kept per `choice.index`, so with `n > 1` each
choice's message holds only its own content and replay fields, including a
choice restored from a frame the SDK accumulator dropped (for example after a
changed chunk id); stream events are emitted for choice 0 only, because
`StreamEvent` has no choice index. A multi-choice result also lists each
choice, with its message and finish reason, in `Result.Choices`.
`chat.AssistantReplayMessages` and the request builder send both fields back on
the assistant turn. The `chat/openai` adapter's `CreateChatCompletion` and
`ToOpenAIResponse` return one SDK choice per choice of a multi-choice
(`n > 1`) result, each with its own message, replay fields, and finish reason,
and one choice with the full text and tool calls otherwise (a Responses turn
with several assistant messages is one answer). They keep both fields as
extra fields on the returned SDK message
(`Message.RawJSON()`, `Message.JSON.ExtraFields`); pass the message through
`AssistantMessageParam` from `chat/openai`, not the SDK's `ToParam`, to replay
them on the next turn. A plain `json.Marshal` of the SDK response struct does
not write extra fields. Ark's guides say that in multi-turn tool calls the encrypted content must be passed
back unchanged: it takes priority over `reasoning_content`, and omitting it
degrades inference quality. When streaming, BytePlus describes the order as:
the reasoning summary (`delta.reasoning_content`) ends, then a standalone chunk
carries `choices[].delta.encrypted_content` (its content and summary may be
empty), then the answer content follows. The stream parser does not depend on
that order.
`prompt_tokens_details.cached_tokens` is reported as
`Usage.Cache.CachedInputTokens`.

Output tokens use `max_tokens`. On Seed models, Volcengine's Chat API reference
(checked 2026-12-08) says `max_tokens` caps only the answer, not the chain of
thought, while `max_completion_tokens` caps answer plus reasoning; the two
cannot be sent together. So `WithMaxTokens(100)` on `seed-2-0-lite-260428`
sends `max_tokens: 100`, and total generation (with reasoning) can exceed 100
tokens. `WithMaxCompletionTokens(100)` sends `max_completion_tokens: 100`
alone on `ark`, capping answer plus reasoning (range 1 to 65536 per the
reference; not validated locally), for any model ID; Ark decides for models
whose support the docs do not list. The `chat/openai` adapter maps the SDK's
`MaxCompletionTokens` to `WithMaxCompletionTokens` and `MaxTokens` to
`WithMaxTokens`. Other providers treat `WithMaxCompletionTokens` as
`WithMaxTokens`.

Unsupported sampling fields are removed from the final `ark` request after
public and raw options are merged, so neither kind of option can send them. Volcengine's
[Chat API reference](https://docs.volcengine.com/docs/82379/1494384) (checked
2026-12-08) says:

- `frequency_penalty` and `presence_penalty` are not supported by the
  Doubao-Seed-2.0 and later series. They are dropped for the Seed 2.0 / 2.1 /
  2.2 IDs in the table above and the BytePlus regional IDs, not for
  `doubao-seed-evolving` or the character and translation models.
- `logprobs`, `top_logprobs`, and `logit_bias` are not supported by
  deep-thinking models. They are dropped for every model with deep thinking
  above, whether or not thinking is disabled for the request.

The page does not say whether Ark rejects or ignores these fields; dropping
them follows the library's handling of other fixed-sampling models. BytePlus's
own Chat API page could not be read, so the regional IDs follow the Volcengine
series rule. `doubao-seed-2-2-turbo-261215` and `doubao-seed-2-0-pro-260215`
also fix `temperature` (1.0) and `top_p` (0.95) and ignore sent values; they
are still forwarded.

`ListModels("ark")` calls `GET {base}/models` with the same Bearer key
([Volcengine](https://docs.volcengine.com/docs/ark/models-api),
[BytePlus](https://docs.byteplus.com/en/docs/modelark/models-api), checked
2026-12-08). The response is unpaginated. `token_limits.max_input_token_length`
and `token_limits.max_output_token_length` are mapped to `InputTokenLimit` and
`OutputTokenLimit` (zero when absent). The full entry, including
`context_window`, `max_reasoning_token_length`, `features`, and `effort`, stays
in `ModelInfo.Raw`.

Pricing: the default catalog prices Volcengine `doubao-*` IDs above in `CNY`
from Volcengine's pricing page and BytePlus `seed-*` IDs in `USD` from
BytePlus's USD page, using input-length tiers, at standard rates only: an `ark`
request with raw `service_tier` other than `default` or `auto` (for example
`fast`, `flex`), or a response reporting one (blocking, or in any stream
frame), gets no `Usage.Cost`, on the result or the stream's done event. Tool
emulation checks each internal request the same way. See
[`docs/pricing.md`](docs/pricing.md#volcengine-ark-doubao-and-byteplus-modelark)
for the 32K / 128K tier boundaries and other limits.

Not supported yet:

- Ark-hosted GLM, Kimi, and DeepSeek models. Requests are passed through
  unchanged, but whether rules written for those vendors' own model IDs (such
  as the DeepSeek or Kimi overlays) match or suit Ark's IDs has not been checked.
- The Ark Responses API.
- Explicit (session or prefix) context caching. Implicit cache hits are still
  reported in usage. Raw `prompt_cache_options` (in any mode) is refused
  locally on `ark`, and no request is sent.
- Ark image, embedding, and video endpoints.

Passing local tests does not show that the upstream API accepts these
requests.

### Reasoning

Reasoning-related chat interfaces:

- `uniai.WithReasoningEffort(...)`
- `uniai.WithReasoningBudgetTokens(...)`
- `uniai.WithReasoningDetails()`
- `resp.Reasoning`

Available effort constants:

- `uniai.ReasoningEffortNone`
- `uniai.ReasoningEffortMinimal`
- `uniai.ReasoningEffortLow`
- `uniai.ReasoningEffortMedium`
- `uniai.ReasoningEffortHigh`
- `uniai.ReasoningEffortMax`
- `uniai.ReasoningEffortXHigh`

Behavior notes:

- If you do not call any reasoning interface, `uniai` does not send reasoning-related request fields.
- `WithReasoningEffort(...)` controls reasoning level when the selected provider/model supports effort-style controls.
- `WithReasoningBudgetTokens(...)` controls reasoning token budget when the selected provider/model supports budget-style controls.
- `WithReasoningDetails()` opts in to retrieving provider reasoning details into `resp.Reasoning`.
- Reasoning details are read from returned protocol fields without a model-name allowlist. A response without reasoning fields still succeeds and leaves `resp.Reasoning` empty. Effort and budget request mappings remain provider-specific.

Provider guidance:

- OpenAI Chat Completions (`openai`) and compatible endpoints: `WithReasoningDetails()` captures returned `reasoning_content`, including for custom model names. It does not add a reasoning request field or require the server to return reasoning.
- Azure: `WithReasoningDetails()` captures returned `reasoning_content` in blocking and streaming responses.
- OpenAI Responses (`openai_resp`): use `WithReasoningEffort(...)`. `WithReasoningDetails()` is supported. For `gpt-5.6-luna`, normalized reasoning details are provider-generated summaries, not raw chain-of-thought.
- OpenAI Codex (`openai_codex`): use `WithReasoningEffort(...)`; `WithReasoningBudgetTokens(...)` is ignored. Reasoning output and streaming use the `openai_resp` parser.
- Gemini 3.x: use `WithReasoningEffort(...)`.
- Gemini 2.5: use `WithReasoningBudgetTokens(...)`.
- Anthropic Claude Fable/Mythos 5.1, Sonnet 5, and Claude 4.6 adaptive-thinking models: use
  `WithReasoningEffort(...)`.
- Anthropic manual-thinking models: use `WithReasoningBudgetTokens(...)`.
- Gemini, Anthropic, and Bedrock also accept `WithReasoningDetails()` alone for custom model names. Gemini requests thought summaries; Anthropic and Bedrock capture returned thinking blocks without inventing a manual budget. Details may be absent if the server does not produce them.

Example:

```go
resp, err := client.Chat(ctx,
	uniai.WithProvider("gemini"),
	uniai.WithModel("gemini-2.5-pro"),
	uniai.WithMessages(uniai.User("Solve this step by step.")),
	uniai.WithReasoningBudgetTokens(4096),
	uniai.WithReasoningDetails(),
)
if err != nil {
	log.Fatal(err)
}
log.Println(resp.Text)
if resp.Reasoning != nil {
	log.Printf("reasoning summary: %+v", resp.Reasoning.Summary)
}
```

### Multimodal chat input (V1)

`uniai` supports structured chat content with `Message.Parts`.

Supported part types:

- `text`
- `image_url`
- `image_base64`

Role constraints:

- `user` can use `text`, `image_url`, and `image_base64`.
- `system` / `assistant` / `tool` are text-only.

Example:

```go
resp, err := client.Chat(ctx,
    uniai.WithProvider("openai"),
    uniai.WithModel("gpt-5.2"),
    uniai.WithMessages(
        uniai.UserParts(
            uniai.TextPart("Describe this image."),
            uniai.ImageURLPart("https://example.com/cat.png"),
        ),
    ),
)
if err != nil {
    log.Fatal(err)
}
log.Println(resp.Text)
```

With base64 image input:

```go
resp, err := client.Chat(ctx,
    uniai.WithProvider("openai"),
    uniai.WithModel("gpt-5.2"),
    uniai.WithMessages(
        uniai.UserParts(
            uniai.TextPart("What do you see?"),
            uniai.ImageBase64Part("image/png", base64PNG),
        ),
    ),
)
```

Behavior notes:

- `Parts` takes precedence over legacy `Content`.
- If `Parts` is empty and `Content` is set, `Content` is treated as one `text` part.
- `Result.Text` remains the compatibility field; `Result.Parts` is also populated (currently text parts in V1).
- Cloudflare native `messages` models such as `@cf/moonshotai/kimi-k2.5` support `image_url` and `image_base64`; the current `gpt-oss` responses-style path remains text-only.

Provider support details and examples: [`docs/multimodal_chat.md`](docs/multimodal_chat.md).

### Tool calling

```go
resp, err := client.Chat(ctx,
    uniai.WithModel("gpt-5.2"),
    uniai.WithMessages(uniai.User("What's the weather in Tokyo?")),
    uniai.WithTools([]uniai.Tool{
    uniai.FunctionTool("get_weather", "Get current weather", []byte(`{
            "type": "object",
            "properties": { "city": { "type": "string" } },
            "required": ["city"]
        }`)),
    }),
    uniai.WithToolChoice(uniai.ToolChoiceAuto()),
)
```

For multi-turn tool execution, preserve complete assistant replay messages from `resp.Messages`. `resp.ToolCalls` tells you which tools to run; it is not a lossless assistant history because some providers attach replay fields such as `reasoning_content` to the assistant message itself.

```go
messages := []uniai.Message{
	uniai.User("Use the echo tool to repeat: hello"),
}

resp, err := client.Chat(ctx,
	uniai.WithMessages(messages...),
	uniai.WithTools(tools),
)
if err != nil {
	return err
}

messages = append(messages, uniai.AssistantReplayMessages(resp)...)
for _, call := range resp.ToolCalls {
	messages = append(messages, uniai.ToolResult(call.ID, runTool(call)))
}
```

`AssistantReplayMessages` preserves provider-specific replay state such as Gemini thought signatures and OpenAI-compatible `reasoning_content`. Some providers need this state in follow-up tool rounds; see [`docs/workarounds.md`](docs/workarounds.md).

### Tool calling emulation

Some models may not support native tool calling. You can enable tools emulation with:

```go
resp, err := client.Chat(ctx,
    uniai.WithModel("your-model"),
    uniai.WithMessages(uniai.User("What's the weather in Tokyo?")),
    uniai.WithTools([]uniai.Tool{
        uniai.FunctionTool("get_weather", "Get current weather", []byte(`{
            "type": "object",
            "properties": { "city": { "type": "string" } },
            "required": ["city"]
        }`)),
        uniai.FunctionTool("get_direction", "Get a route from 2 addresses", []byte(`{
            "type": "object",
            "properties": { "address_from": { "type": "string" }, "address_to": { "type": "string" } },
            "required": ["address_from", "address_to"]
        }`)),
    }),
    uniai.WithToolChoice(uniai.ToolChoiceAuto()),
    uniai.WithToolsEmulationMode(uniai.ToolsEmulationForce),
)
```

See [`docs/tool_emulation.md`](docs/tool_emulation.md) for other emulation options and detailed behaviors.

### Streaming

Pass `WithOnStream` to receive tokens incrementally. The `Chat()` signature stays the same — it still returns the complete `Result` after the stream ends.

On providers that expose readable reasoning, combine it with `WithReasoningDetails()`. Reasoning continues through the same callback; there is no separate streaming method.

```go
resp, err := client.Chat(ctx,
    uniai.WithProvider("openai_resp"),
    uniai.WithModel("gpt-5.6-luna"),
    uniai.WithMessages(uniai.User("Tell me a story.")),
    uniai.WithReasoningEffort(uniai.ReasoningEffortHigh),
    uniai.WithReasoningDetails(),
    uniai.WithOnStream(func(ev uniai.StreamEvent) error {
        if ev.Done {
            // stream finished; ev.Usage contains final token counts and, when known, cost
            // ev.Raw contains provider-specific raw stream data when available
            return nil
        }
        if ev.ReasoningDelta != nil {
            fmt.Print(ev.ReasoningDelta.Delta) // provider-exposed reasoning text
        }
        if ev.Delta != "" {
            fmt.Print(ev.Delta) // incremental text
        }
        if ev.ToolCallDelta != nil {
            // incremental tool call (index, id, name, args chunk)
        }
        return nil // return non-nil error to cancel the stream
    }),
)
// resp.Text contains the full accumulated text
```

`StreamEvent` fields:

| Field | Description |
|---|---|
| `Delta` | Incremental text content |
| `ReasoningDelta` | Incremental provider-exposed reasoning (`Index`, `Type`, `Delta`) |
| `ToolCallDelta` | Incremental tool call update (`Index`, `ID`, `Name`, `ArgsChunk`) |
| `Usage` | Token usage, populated on the final event |
| `Raw` | Provider-specific raw stream event or raw stream response when available |
| `Done` | `true` for the last event |

`ReasoningDelta.Type` is `summary` for provider-labeled summaries and `thinking` for readable thinking or `reasoning_content`. Opaque signatures, encrypted content, and redacted data are kept out of this field.

Use the [stream reasoning test](cmd/stream/README.md) to verify live
`ReasoningDelta` events with API keys supplied through environment variables.

Text streaming is implemented for OpenAI (`openai`, `openai_resp`, `openai_codex`), OpenAI-compatible (`deepseek`, `xai`, `groq`, `meta`, `ark`), Sakana (`sakana`), Azure, Anthropic, MiniMax (`minimax`), Gemini, and Bedrock. Cloudflare ignores streaming and falls back to blocking. This list does not mean that every provider or model exposes readable reasoning.

For OpenAI Chat Completions, Responses, Anthropic, and Gemini, stream errors and premature EOF return an error without a final `Done` event. Completion is checked against the protocol: Chat Completions accepts `[DONE]` or finish reasons for all received choices, Responses requires a terminal response, Anthropic requires `message_stop`, and Gemini requires a finish reason or prompt-block feedback. Chat Completions and Gemini preserve trailing usage chunks before the stream ends.

`Result.FinishReason` and the final event's `FinishReason` distinguish `stop`, `length`, `tool_calls`, and `content_filter` when the provider reports them. `Done` alone does not mean that the answer is complete: token limits and filtering can also end a response. Responses API `failed` and `incomplete` states continue to return errors. A compatible Chat Completions endpoint that sends `[DONE]` without a finish reason leaves `FinishReason` empty.

The bundled live reasoning test contains cases for DeepSeek V4 Pro, Kimi K3, Claude Sonnet 5, and GPT-5.6 Luna. A case passes only when its callback receives a non-empty `ReasoningDelta` and a final `Done` event.

For OpenAI Chat Completions streaming providers (`openai`, OpenAI-compatible providers, and Azure), `StreamEvent.Raw` is a `json.RawMessage` containing the current SSE event's trimmed JSON payload on delta events (with the `data:` prefix and surrounding whitespace/newlines stripped). On the final `Done` event, `StreamEvent.Raw` and the returned `Result.Raw` contain the complete `[]json.RawMessage` slice of chunk payloads in arrival order. Non-streaming Chat Completions calls set `Result.Raw` to a `json.RawMessage` containing the exact HTTP response body JSON bytes (or `[]json.RawMessage` if an upstream endpoint responds with `Content-Type: text/event-stream`).

For OpenAI Responses routes (`openai_resp`, `openai_codex`, `sakana`, and `xai_oauth`), `Raw` carries plain `encoding/json.RawMessage` bytes with no vendor SDK types: blocking `Result.Raw` is the exact HTTP response body JSON, each non-terminal `StreamEvent.Raw` is the exact SSE event JSON, and both the final `Done` `StreamEvent.Raw` and streaming `Result.Raw` contain the terminal `"response"` JSON object.

When combined with tool emulation (`WithToolsEmulationMode`), only the final text response streams. The final `Usage` / `Usage.Cost` values reflect the whole `Client.Chat()` call, including internal tool-emulation requests.

### Provider HTTP errors and migrating off `*openai.Error`

OpenAI Chat Completions and OpenAI Responses failures can be inspected with `errors.As` against `*uniai.HTTPError` (alias of `*chat.HTTPError`) without importing `github.com/openai/openai-go/v3`.

Callers such as `mistermorph` that previously matched `*openai.Error` for HTTP status checks, rate-limit backoff, or unsupported-parameter recovery can migrate from:

```go
// Old: requires importing github.com/openai/openai-go/v3
var sdkErr *openai.Error
if errors.As(err, &sdkErr) {
    status := sdkErr.StatusCode
    code, param, msg := sdkErr.Code, sdkErr.Param, sdkErr.Message
    raw := sdkErr.RawJSON()
    _ = status
    _, _, _, _ = code, param, msg, raw
}
```

to:

```go
// New: no vendor SDK import needed
var httpErr *uniai.HTTPError // or *chat.HTTPError
if errors.As(err, &httpErr) {
    status := httpErr.StatusCode
    code, param, msg := httpErr.Code, httpErr.Param, httpErr.Message
    detail := httpErr.Body         // bounded raw JSON / body bytes for parameter recovery
    retryAfter := httpErr.RetryAfter
    _, _, _, _, _, _ = status, code, param, msg, detail, retryAfter
}
```

Covered routes:

- `providers/openai` (`Provider: "openai"`, plus OpenAI-compatible Chat Completions routes `deepseek`, `deepseek_cn`, `xai`, `groq`, `meta`, and `ark` / `doubao`) and `providers/azure` (`Provider: "azure"`) send Chat Completions requests over native `net/http` and `internal/sse` without `github.com/openai/openai-go/v3`, mapping HTTP failures to `*chat.HTTPError` (`Provider: "openai"` or `"azure"`) on both blocking and streaming `Chat` calls.
- `providers/openai_resp` (`Provider: "openai_resp"`, API-key `openai_codex`, and `sakana`) runs on native `net/http` + `encoding/json` and returns `*chat.HTTPError` directly with `Provider: "openai_resp"` on blocking and streaming `Chat` calls and on `CountTokens` (HTTP `405`/`501` still match `errors.Is(err, uniai.ErrTokenCountUnsupported)` while keeping `*uniai.HTTPError` in the error chain).
- Subscription routes (`providers/codex` for subscription-backed `openai_codex`, and `providers/xaioauth` for `xai_oauth`) consume `*chat.HTTPError` internally for status and `Retry-After` handling and continue to surface sanitized sentinel, status-only, or generic inference errors (including for mid-stream status-0 SSE `error` events) externally without exposing `*chat.HTTPError` or `*openai.Error` or leaking upstream error messages, codes, response bodies, or credentials (`cmd/subscriptionproxy` likewise translates backend errors into OpenAI-shaped proxy error responses without importing `openai-go`).
- Native Chat Completions and Responses routes no longer construct `*openai.Error` (including when `Client.Chat` is called through `github.com/quailyquaily/uniai/chat/openai`). Use `errors.As` with `*uniai.HTTPError` or `*chat.HTTPError` instead. Non-HTTP failures (`context.Canceled`, `context.DeadlineExceeded`, transport errors, and local validation errors) are returned unchanged and do not match `*uniai.HTTPError`.

Contract semantics:

- `HTTPError.Error()` formats `<provider>: HTTP <status> [<code>: ]<message>` (safe on zero or `nil` values), redacts credential-shaped substrings echoed in `Code` or `Message`, caps the rendered `Code`/`Message` detail at 512 UTF-8 runes (`Code` at 128 runes) while keeping the struct fields intact for parameter recovery, and never includes `Body`.
- `Body` is an independent copy capped at `uniai.MaxHTTPErrorBodyBytes` (`chat.MaxHTTPErrorBodyBytes`, `64 KiB`, no separate truncation flag; longer error bodies are truncated to 64 KiB, and `Body` is `nil` when unavailable). Chat Completions routes store the unwrapped top-level `"error"` JSON object when present. Otherwise they store the bounded raw response bytes. Responses routes always store the bounded raw HTTP error response bytes.
- `Code`, `Param`, `Type`, and `Message` are parsed from `{"error":{...}}` (and flat/string-error gateway JSON envelopes on `openai_resp`), and may be empty on non-JSON or non-standard upstream error payloads where only `StatusCode` and `Body` are populated.
- `RetryAfter` preserves the `Retry-After` response header when present, falling back to `Retry-After-Ms` (normalized with an `ms` suffix when numeric).
- Mid-stream OpenAI Responses SSE `error` events (emitted after a `200 OK` stream has started) map to `*chat.HTTPError` with `Provider: "openai_resp"`, `StatusCode: 0`, and `Code` / `Param` / `Message` from the event while preserving the `"openai responses stream error"` message prefix. `200 OK` `response.failed` and `response.incomplete` payloads remain unchanged and do not match `*uniai.HTTPError`.
- `Result.Raw` and `StreamEvent.Raw` on OpenAI Responses routes (`providers/openai_resp`, `sakana`, `providers/codex`, `providers/xaioauth`) are `encoding/json.RawMessage` values (exact blocking HTTP response JSON, exact per-event SSE JSON, and the terminal `"response"` JSON object on `Done` / streaming `Result.Raw`), and `cmd/subscriptionproxy` handles `/v1/responses`, `/v1/images/generations`, and `/v1/chat/completions` natively without `github.com/openai/openai-go/v3` types.

### `Raw` response payloads and migrating off SDK response types

Both Chat Completions and OpenAI Responses routes represent `Result.Raw` and `StreamEvent.Raw` with standard-library `encoding/json` types instead of `github.com/openai/openai-go/v3` structs:

- **Chat Completions routes** (`openai`, `deepseek`, `deepseek_cn`, `xai`, `groq`, `meta`, `ark` / `doubao`, and `azure`):
  - **Blocking `Result.Raw`**: `json.RawMessage` containing the exact HTTP response body bytes (validated as JSON; previously `*openai.ChatCompletion`). If an upstream endpoint responds to a blocking request with `Content-Type: text/event-stream`, the SSE fallback returns `[]json.RawMessage` as in streaming mode.
  - **Streaming delta `StreamEvent.Raw`**: `json.RawMessage` containing that SSE event's JSON payload with the `data:` prefix (and optional single leading space) removed by the SSE reader and surrounding ASCII whitespace / trailing newlines trimmed via `bytes.TrimSpace` (previously `openai.ChatCompletionChunk`). Terminal `[DONE]` markers are not included.
  - **Streaming `Done` `StreamEvent.Raw` and `Result.Raw`**: `[]json.RawMessage` containing all parsed chunk JSON payloads in arrival order (previously `[]openai.ChatCompletionChunk`).
- **OpenAI Responses routes** (`openai_resp`, `openai_codex`, `sakana`, and `xai_oauth`):
  - **Blocking `Result.Raw`**: `json.RawMessage` containing the exact HTTP response body JSON (previously `*responses.Response`).
  - **Non-terminal streaming `StreamEvent.Raw`**: `json.RawMessage` containing that SSE event's exact JSON payload (previously `responses.ResponseStreamEventUnion`).
  - **Streaming `Done` `StreamEvent.Raw` and `Result.Raw`**: `json.RawMessage` containing the terminal `"response"` JSON object (previously `*responses.Response`).

Migration notes for downstream consumers:

- **Type switches on SDK types break**: downstream code matching `result.Raw.(*openai.ChatCompletion)`, `ev.Raw.(openai.ChatCompletionChunk)`, `result.Raw.([]openai.ChatCompletionChunk)`, `result.Raw.(*responses.Response)`, or `ev.Raw.(responses.ResponseStreamEventUnion)` will no longer match. Match `json.RawMessage` and `[]json.RawMessage` instead, and decode with `json.Unmarshal` into your own struct or `map[string]any`:

```go
// Blocking Raw inspection (Chat Completions or OpenAI Responses) without openai-go
if raw, ok := result.Raw.(json.RawMessage); ok {
    var payload struct {
        SystemFingerprint string `json:"system_fingerprint"`
        ServiceTier       string `json:"service_tier"`
    }
    _ = json.Unmarshal(raw, &payload)
}

// Streaming Raw inspection (per-event and final Done / Result.Raw)
switch raw := ev.Raw.(type) {
case json.RawMessage:
    // Chat Completions delta chunk JSON, Responses SSE event JSON,
    // or terminal Responses "response" JSON on Done
case []json.RawMessage:
    // All Chat Completions SSE chunk JSON payloads in order on the final Done event
    _ = raw
}
```

- **`RawJSON()` and `json.Marshal` equivalence**: `string(raw)` / `[]byte(raw)` on `json.RawMessage` provides the exact raw JSON string/bytes previously returned by `sdkResp.RawJSON()` / `chunk.RawJSON()`, and `json.Marshal` serializes `json.RawMessage` and `[]json.RawMessage` directly as raw JSON.
- **Pricing, Responses, and adapters**: `pricing_ark.go` parses `service_tier` directly from `json.RawMessage` and `[]json.RawMessage` so non-standard Ark tiers stay unpriced in both blocking and streaming modes. The optional `chat/openai` adapter continues to accept `openai.ChatCompletionNewParams` and return `openai.ChatCompletion`.

## Evaluate

Use the `evaluate` package to describe named Boolean, Choice, and Score questions over shared state:

```go
client := uniai.New(uniai.Config{
    TypeSafeAPIKey: "...",
    EvaluateModel: "jev-1.13.0",
})
result, err := client.Evaluate(ctx, evaluate.Request{
    State: "Please refund my duplicate payment.",
    Questions: map[string]evaluate.Question{
        "refund": {Kind: evaluate.Boolean, Instructions: "Is a refund requested?"},
    },
})
```

To use OpenAI Decisions with the same request:

```go
client := uniai.New(uniai.Config{
    OpenAIAPIKey: "...",
    EvaluateProvider: "openai",
    EvaluateModel: "gpt-6-luna",
})
```

The native adapter sends text or JSON-encoded state to `/v1/decisions`. It supports all three question kinds; a refusal returns an error with usage and raw response preserved. Image inputs are not yet mapped.

To use Gemini Decisions, select provider `gemini` with a documented Decisions model (`gemini-decision-2` or `gemini-decision-1`):

```go
client := uniai.New(uniai.Config{
    GeminiAPIKey: "...",
    EvaluateProvider: "gemini",
    EvaluateModel: "gemini-decision-2",
})
```

This calls `POST /v1beta/decisions` on the Gemini Developer API with the existing `GeminiAPIKey` and `GeminiAPIBase`, sending the key in the `x-goog-api-key` header. Only the exact model IDs `gemini-decision-2` and `gemini-decision-1` select the native path; Google lists no alias. All three question kinds are supported, with probabilities and per-answer confidence in `ProviderMetadata["gemini"]` (`gemini-decision-2` extends `noul` probabilities across the full `[0, 1]` range and uses spread-aware `score` confidence, whereas `gemini-decision-1` bounds `noul` to `[0.01, 0.99]` and sets `score` confidence to the top level probability). A blocked input or an invalid answer returns an error with usage preserved when the response carries it; answers that repeat a key or disagree with their own probabilities are rejected. Redirects are never followed, so the key and state go only to the configured endpoint. State is sent as text; image, audio, video, and PDF input blocks are not mapped, and Vertex AI is not supported. Checked on 2026-12-21 against the [Decisions API guide](https://aistudio.google.com/docs/decisions-api) and [Gemini Decision 2](https://aistudio.google.com/docs/models/gemini-decision-2).

To run the same questions through a self-hosted OpenAI-compatible Chat service:

```go
client := uniai.New(uniai.Config{
    OpenAIAPIBase: qwenAPIBase,
    OpenAIAPIKey: qwenAPIKey,
    EvaluateProvider: "openai",
    EvaluateModel: qwenModel,
    EvaluateEmulationMode: evaluate.EmulationForce,
})
```

`off` requires native Evaluate (`typesafe`, `openai`, or `gemini` with `gemini-decision-2` / `gemini-decision-1`); `fallback` selects Chat only when the chosen provider has no native path; `force` selects Chat directly. OpenAI-compatible Chat services must use `force` now that `openai` has a native Decisions path. `gemini-decision-2` and `gemini-decision-1` are not chat models, so `force` with either returns `ErrUnsupported`; other Gemini models keep Chat emulation under `fallback` and `force`. Native errors never trigger Chat fallback. Jev and Decisions return `ProbabilityTrue`; emulation returns `BooleanValue` without invented probabilities. See [Evaluate usage and generation controls](docs/evaluate.md).

Use [`cmd/evalbench`](cmd/evalbench/README.md) to benchmark latency and judgments with credentials from environment variables. It includes 614 labeled cases across 18 scenarios, balanced Chinese and Japanese subsets, per-call answers, latency percentiles, and JSON reports:

```bash
go run ./cmd/evalbench --dry-run
go run ./cmd/evalbench --limit 18
```

## Cost estimation

`uniai` ships an embedded default pricing catalog for common chat, image generation, audio (transcription and Realtime speech), and native Evaluate models. Evaluate emulation uses the actual Chat model's pricing.

By default, `uniai` fills `Usage.Cost` (in `USD` or `CNY`, according to the matched catalog rule's `currency`) on blocking chat results, final chat streaming events, image generation results, transcription results, and speech usage when the current model matches the embedded catalog. No exchange-rate conversion is performed. Under tool emulation, `Usage` and `Usage.Cost` are aggregated across the internal chat requests used to satisfy the single `Client.Chat()` call (leaving `Usage.Cost` `nil` if internal requests report different currencies).

For models with long-context pricing tiers, `uniai` selects the tier from each upstream request's raw `input_tokens` count before any tool-emulation aggregation happens.

The embedded default catalog is sourced from `pricing.example.yaml`.

Set `Config.Pricing` to override the default catalog. Pass `&uniai.PricingCatalog{}` if you want to disable automatic cost estimation.

If the same model name appears under multiple `inference_provider` values in your catalog, pass `uniai.WithInferenceProvider(...)` on the request to select the intended rule. `Provider: "deepseek_cn"` automatically selects `deepseek_cn` (`CNY`, whereas `Provider: "deepseek"` defaults to `USD`), and on `openai`, `openai_resp`, and `anthropic`, MiniMax China hostnames (`minimaxi.com`, `minimax.cn`, `minimax.chat` and subdomains) automatically select `minimax_cn` (`CNY`) when `WithInferenceProvider(...)` is omitted; otherwise pricing falls back to model-only matching.

Detailed usage notes live in [`docs/pricing.md`](docs/pricing.md).

```go
client := uniai.New(uniai.Config{
    Provider: "openai",
})

resp, err := client.Chat(ctx,
    uniai.WithModel("gpt-5.4"),
    uniai.WithInferenceProvider("openai"),
    uniai.WithMessages(uniai.User("hello")),
)
if err != nil {
    log.Fatal(err)
}
if resp.Usage.Cost != nil {
    log.Printf("estimated cost: %s %.8f", resp.Usage.Cost.Currency, resp.Usage.Cost.Total)
}
```

To override the default catalog, parse YAML or build one directly in Go:

```go
pricing, err := uniai.ParsePricingYAML(yamlBytes)
if err != nil {
    log.Fatal(err)
}

client := uniai.New(uniai.Config{
	Provider: "openai",
	Pricing:  pricing,
})
```

To disable automatic cost estimation explicitly:

```go
client := uniai.New(uniai.Config{
	Provider: "openai",
	Pricing:  &uniai.PricingCatalog{},
})
```

`Usage.Cost` is a local estimate derived from token counts and the active price table. It is not a verbatim upstream billing record.

## Embeddings

```go
emb, err := client.Embedding(ctx,
    uniai.Embedding("text-embedding-3-small", "hello"),
)
```

## Images

```go
img, err := client.Image(ctx,
    uniai.Image("gpt-image-2", "a minimal line-art cat"),
    uniai.WithCount(1),
)
```

Image generation, editing, supported models, and provider-specific options are in [docs/images.md](docs/images.md).

## Audio (ASR)

The audio API supports OpenAI (and OpenAI-compatible), Cloudflare, and MiniMax
transcription with `client.Audio`, and Doubao Speech file recognition with
`client.Audio` (audio bytes) or `client.AudioTask` (a URL; see below). Models prefixed with `@cf/` route to Cloudflare; any other model
routes to OpenAI unless `WithAudioProvider` is set. GPT-Live and Gemini Live
realtime sessions are not implemented.

```go
// OpenAI: gpt-4o-transcribe, gpt-4o-mini-transcribe, whisper-1.
// Uses OpenAIAPIKey / OpenAIAPIBase, so OpenAI-compatible servers work too,
// e.g. Groq with OpenAIAPIBase "https://api.groq.com/openai/v1" and
// model "whisper-large-v3-turbo".
resp, err := client.Audio(ctx,
    uniai.WithAudioModel("gpt-4o-mini-transcribe"),
    uniai.WithAudioFile(voiceBytes, "voice.ogg", "audio/ogg"),
    uniai.WithAudioOptions(uniai.AudioOptions{
        OpenAI: map[string]any{"language": "en", "prompt": "uniai, Cloudflare"},
    }),
)
fmt.Println(resp.Text, resp.Usage)

// Cloudflare Workers AI
resp, err = client.Audio(ctx,
    uniai.Audio("@cf/openai/whisper-large-v3-turbo", base64Audio),
)
```

To transcribe without loading the file into memory, pass an `io.Reader`
(e.g. an HTTP response body or an open file). With OpenAI the upload is piped
straight to the request using chunked transfer encoding; only the first 512
bytes are buffered to detect the format. Cloudflare takes base64 JSON, so it
reads the stream fully first.

```go
resp, err := client.Audio(ctx,
    uniai.WithAudioModel("whisper-1"),
    uniai.WithAudioReader(httpResp.Body, "voice.ogg", httpResp.Header.Get("Content-Type")),
)
```

OpenAI needs to know the input format. Pass a filename with an extension
(`flac`, `mp3`, `mp4`, `mpeg`, `mpga`, `m4a`, `ogg`, `wav`, `webm`) or a MIME
type. Without either, uniai sniffs the content, and returns
`uniai.ErrUnsupportedAudioFormat` if it cannot detect the format. Base64 input
from `uniai.Audio(...)` also works with OpenAI: it is decoded before upload.
Uploads to `api.openai.com` are capped at 25 MB.

`OpenAI` options are sent as form fields: `language`, `prompt`, `temperature`,
`response_format` (`json`, `text`, `srt`, `vtt`, `verbose_json`), and arrays
such as `timestamp_granularities` (sent as `timestamp_granularities[]`).
`verbose_json` (whisper-1, Groq) fills `Language`, `Duration`, and `Segments`.
`Usage` reports tokens for gpt-4o-transcribe models and seconds for whisper-1.
`Usage.Cost` is set when the pricing catalog has a rule for the model.

### Doubao Speech (豆包语音) file recognition

Doubao Speech is Volcengine's speech service. It is not OpenAI-compatible: it
has its own host (`https://openspeech.bytedance.com` when `DoubaoSpeechAPIBase`
is empty; a base you set is also used for
[Doubao text-to-speech](#doubao-speech-doubao_speech)) and authenticates with `X-Api-Key`
(`DoubaoSpeechAPIKey`, from the console's API Key management page). On the
official host a missing key fails with `uniai.ErrDoubaoAPIKeyRequired` before
any request is sent.

`client.Audio` sends audio bytes or a reader to the synchronous turbo (极速版)
API, which takes the audio base64-encoded in `audio.data` and answers in one
request:

```go
client := uniai.New(uniai.Config{DoubaoSpeechAPIKey: os.Getenv("DOUBAO_SPEECH_API_KEY")})

resp, err := client.Audio(ctx,
    uniai.WithAudioProvider("doubao_speech"),
    uniai.WithAudioFile(data, "meeting.mp3", ""), // or uniai.WithAudioReader(f, "meeting.mp3", "")
    uniai.WithAudioOptions(uniai.AudioOptions{
        Doubao: map[string]any{"enable_itn": true, "enable_punc": true},
    }),
)
fmt.Println(resp.Text, resp.Duration, len(resp.Segments), resp.Usage.Seconds)
```

`client.AudioTask` transcribes audio by URL (`WithAudioURL`), which Volcengine
downloads itself. By default it uses the asynchronous standard API, which
also takes longer files:

```go
ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
defer cancel()
resp, err := client.AudioTask(ctx,
    uniai.WithAudioURL("https://example.com/meeting.mp3"),
    uniai.WithAudioOptions(uniai.AudioOptions{
        Doubao: map[string]any{"enable_itn": true, "language": "zh-CN"},
    }),
)
```

- **Turbo (极速版)**: `POST /api/v3/auc/bigmodel/recognize/flash` with
  resource `volc.bigasr.auc_turbo`. Used by `client.Audio` (always; it
  rejects `WithDoubaoMode(uniai.DoubaoModeStandard)` and `WithAudioURL`) and by
  `client.AudioTask` with `uniai.WithDoubaoMode(uniai.DoubaoModeTurbo)`.
  WAV, MP3, and Ogg Opus only; files up to 100 MB and 2 hours. On the official
  host `uniai` rejects audio over 100 MB (counted on the raw audio, before
  base64; the docs do not say which size the limit applies to) with
  `uniai.ErrDoubaoAudioTooLarge`, and reads a reader only up to that limit. It
  identifies the format from `Options.Doubao["format"]`, the content (RIFF/WAVE,
  ID3 or an MPEG frame, `OggS` with an `OpusHead`), the file name, or the MIME
  type, and returns an error matching `uniai.ErrUnsupportedAudioFormat` for
  anything else, including Ogg Vorbis. For URLs it checks a known extension
  only, since the turbo body has no `format` field. The 2-hour limit is not
  checked locally. The turbo API drops these standard fields, which `uniai`
  rejects on the official host: `callback`, `callback_data`, `enable_lid`,
  `enable_emotion_detection`, `enable_gender_detection`, `show_volume`, and
  `show_speech_rate`.
- **Standard (the `AudioTask` default)**: asynchronous. `AudioTask` submits
  `POST /api/v3/auc/bigmodel/submit` with a random UUID as `X-Api-Request-Id`,
  then polls `POST /api/v3/auc/bigmodel/query` with the same ID once a second
  until the task finishes or `ctx` ends. Volcengine says tasks usually finish
  within 3 hours, so bound `ctx`; if `ctx` ends after the task was submitted,
  including during a query, the error names the request ID and wraps the
  context error. Files up to 512 MB and 5 hours. It takes only a URL.
- `WithAudioModel` sets the `X-Api-Resource-Id`: `volc.seedasr.auc`
  (ASR 2.0, the standard default), `volc.bigasr.auc` (1.0), or
  `volc.bigasr.auc_turbo` (the turbo default; with `AudioTask` it also selects
  the turbo mode). On the official host a standard resource with the turbo
  mode, or the turbo resource with the standard mode, is an error; custom
  hosts get the resource as given.
- `AudioOptions.Doubao` is merged into the `request` object (`enable_itn`,
  `enable_punc`, `enable_speaker_info`, `corpus`, `vad_segment`, ...). The
  keys `format`, `codec`, `rate`, `bits`, `channel`, and `language` go to the
  `audio` object. `uniai` sets `model_name: "bigmodel"` and
  `show_utterances: true`; a different value for either, or an `audio`,
  `url`, or `data` key, is an error. The caller's map is not modified.
- The standard API requires `audio.format`. `uniai` takes it from the URL
  extension when you do not set it; on the official host it requires one and
  checks it against the submit API's list (`wav`, `mp3`, `ogg`, `spx`, `amr`,
  `aac`, `m4a`). Size and duration cannot be checked locally, since the audio
  is fetched by Volcengine.
- Result: `Text` from `result.text`, `Duration` (seconds) from
  `audio_info.duration`, `Segments` from `result.utterances` (ms converted to
  seconds), and `Raw` with the decoded response. A success status without a
  `result` object is an error. `Language` is set from `lid_lang` in
  `result.additions` (or the first utterance's `additions`) when the response
  has it; the current query docs show no language field and do not document
  `enable_lid`, so it is usually empty. `Usage` is
  `{Type: "duration", Seconds: ...}`.
- Doubao Speech file recognition is priced in `CNY` using pay-as-you-go
  `per_hour` rates (`volc.seedasr.auc` ¥0.80/hour, `volc.bigasr.auc`
  ¥2.30/hour, `volc.bigasr.auc_turbo` ¥4.50/hour; checked 2026-12-16). Supply a
  `Config.Pricing` override if you use prepaid resource packs.
- Failures are returned as `*uniai.DoubaoStatusError` with the
  `X-Api-Status-Code`, `X-Api-Message`, request ID, and `X-Tt-Logid`, e.g.
  `45000006` (audio download failed), `45000151` (bad audio format),
  `55000031` (server busy), or `20000003` (silent audio, no speech detected).
- Redirects are followed only on the API base's origin, so the API key and
  the request body (with the audio or its URL) never go to another host.

Not supported: streaming recognition over WebSocket
(`volc.seedasr.sauc.duration` / `volc.seedasr.sauc.concurrent`), the old
console's `X-Api-App-Key` / `X-Api-Access-Key` authentication, and BytePlus
hosts.

Sources (checked 2026-12-08):
[turbo](https://docs.volcengine.com/docs/doubao-voice/large-model-recording-file-lite-recognition-api)
(also [6561/2608628](https://docs.volcengine.com/docs/6561/2608628)),
[standard submit](https://docs.volcengine.com/docs/doubao-voice/task-submission-http-1),
[standard query](https://docs.volcengine.com/docs/doubao-voice/result-query-http-1),
[versions](https://docs.volcengine.com/docs/doubao-voice/access-must-read-1),
[error codes](https://docs.volcengine.com/docs/doubao-voice/error-code-query).

### MiniMax (`minimax`) transcription

Configure `MiniMaxAPIKey` and, optionally, `MiniMaxAPIBase`. One
`MiniMaxAPIBase` works for Chat, `ListModels`, TTS, and ASR across all three
official hosts (checked 2026-12-15): `https://api.minimax.io` (international,
default when empty), `https://api.minimax.cn`, and `https://api.minimaxi.com`
(China). On the official hosts, a trailing `/anthropic`, `/anthropic/v1`, or
`/v1` suffix (any case) is stripped before uploading; custom proxy paths are
kept as-is. `client.Audio` (and `client.AudioTask`, which runs the same
synchronous upload because MiniMax has no async ASR task API) uploads the audio
via `POST {base}/v1/speech_to_text` (`multipart/form-data`) with
`Authorization: Bearer` and `stream=false`:

```go
client := uniai.New(uniai.Config{MiniMaxAPIKey: os.Getenv("MINIMAX_API_KEY")})

resp, err := client.Audio(ctx,
    uniai.WithAudioProvider("minimax"),
    uniai.WithAudioModel("asr-1.0"), // default
    uniai.WithAudioFile(data, "meeting.mp3", ""), // or uniai.WithAudioReader(r, "meeting.mp3", "")
    uniai.WithAudioOptions(uniai.AudioOptions{
        MiniMax: map[string]any{"language": "zh", "timestamp_level": "sentence"},
    }),
)
```

- `WithAudioReader` streams the multipart upload without buffering the full
  file in memory. On all three official hosts (`api.minimax.io`,
  `api.minimax.cn`, `api.minimaxi.com`, checked 2026-12-15), uploads over 50 MB
  are rejected locally with `uniai.ErrMiniMaxAudioTooLarge` regardless of
  whether `MiniMaxAPIBase` is bare or carries `/anthropic`, `/anthropic/v1`, or
  `/v1`; custom proxies and non-root paths are not capped locally.
- Default fields: `model=asr-1.0`, `response_format=verbose_json`,
  `stream=false`. `AudioOptions.MiniMax` passes through extra form fields such
  as `language` and `timestamp_level`; `file`, `model`, `stream=true`, and
  non-JSON formats (`srt`/`vtt`) are rejected.
- Result maps `Text`, `Language`, `Duration`, `Segments` (`ID`, `Start`, `End`,
  `Speaker`, `Text`), `Usage{Type: "duration", Seconds: Duration}` (priced at
  $0.38 / audio hour in the default catalog), and `Raw`. An empty 2xx response
  returns an empty `Result`.
- 4xx/5xx responses return `*uniai.MiniMaxTranscriptionError` with status and
  message (non-JSON error bodies keep the HTTP status text). Redirects are
  pinned to the configured origin.

## Speech (TTS)

`client.Speech` reads text aloud with OpenAI (the default),
[Doubao Speech](#doubao-speech-doubao_speech), or
[MiniMax](#minimax-minimax-speech). OpenAI shuts down `tts-1`, `tts-1-hd`, and
`gpt-4o-mini-tts`, the models behind `/v1/audio/speech`, on 2027-01-06. Their
replacement, `gpt-realtime-2.1-mini`, is served only by the Realtime API. So
`uniai` synthesizes speech over a Realtime WebSocket session
(`wss://.../v1/realtime`), not `/v1/audio/speech`. It uses `OpenAIAPIKey` and
`OpenAIAPIBase`, so a compatible server must implement the Realtime API.

```go
resp, err := client.Speech(ctx,
    uniai.WithSpeechModel("gpt-realtime-2.1-mini"),
    uniai.WithSpeechInput("Hello from uniai."),
    uniai.WithSpeechVoice("marin"),
    uniai.WithSpeechInstructions("Speak calmly."), // delivery only
    uniai.WithSpeechFormat(uniai.SpeechFormatWAV),  // wav (default), pcm, pcmu, pcma
)
if err != nil {
    log.Fatal(err) // setup, auth, voice and model errors arrive here
}
defer resp.Audio.Close()
w.Header().Set("Content-Type", resp.MIMEType)
if _, err := io.Copy(w, resp.Audio); err != nil {
    log.Print(err) // a response that failed mid-stream ends the copy with its error
}
log.Println(resp.Usage(), resp.Transcript())
```

- `Speech` returns when the first audio arrives. The rest streams through
  `resp.Audio` without being held in memory. Keep `ctx` live until it has been
  read, and close `resp.Audio` to stop early. `resp.Bytes()` reads the whole
  clip instead.
- `resp.Usage()` is nil until `resp.Audio` has been read to the end (or after
  `resp.Wait()`). It then reports text and audio tokens, with `Cost` from the
  pricing catalog. `resp.InputCharacters` counts the input's code points.
- Formats: the Realtime API outputs 24 kHz 16-bit mono PCM or 8 kHz G.711. `wav`
  wraps the PCM in a WAV header. While the audio streams, the header's length
  fields are `0xFFFFFFFF`, the usual marker for an unknown length; `Bytes()`
  fills in the real lengths. `mp3`, `opus`, `aac`, and `flac` are not available
  and return `uniai.ErrUnsupportedSpeechFormat`, so transcode if you need them.
- The Realtime API has no verbatim text-to-speech mode. `uniai` instructs the
  model to read the input exactly as written and to treat it as text, not as a
  request. This makes it a read-aloud request, not a guarantee, and text that
  reads like instructions can still sway the model. `resp.Transcript()` returns
  what the model said; compare it with the input when the wording matters.
- Voices on OpenAI: `alloy`, `ash`, `ballad`, `coral`, `echo`, `sage`,
  `shimmer`, `verse`, `marin`, `cedar`. `fable`, `nova`, and `onyx` from
  `/audio/speech` are not available. Speed ranges from 0.25 to 1.5, not 4.0.
  Out-of-range speeds are rejected for `api.openai.com` only.
- `SpeechOptions.OpenAI` is merged into the Realtime `session` object, e.g.
  `{"max_output_tokens": 4096}` or a custom voice
  `{"audio": {"output": {"voice": {"id": "voice_..."}}}}`. Fields `uniai` sets
  are rejected: `type`, `model`, `output_modalities`, `instructions`,
  `audio.output.format`, and `audio.input.turn_detection`. So are the
  `/audio/speech` fields `voice`, `speed`, `response_format`, and
  `stream_format`. A voice or speed set both on the request and in the
  options is an error.
- Errors from the Realtime API are `*uniai.RealtimeError`. A response that ends
  incomplete, for example at `max_output_tokens`, ends `resp.Audio` with one.
  When the response ends before any audio, `Speech` returns the error and no
  result. Either way the error's `Usage` holds the usage the response
  reported, with `Cost` when the model is priced, so the tokens of a failed
  request can still be recorded:

  ```go
  var rtErr *uniai.RealtimeError
  if errors.As(err, &rtErr) && rtErr.Usage != nil {
      // rtErr.Usage.TotalTokens, rtErr.Usage.Cost
  }
  ```

  `Usage` is nil for an error event, such as a rejected session, which
  reports none.
- WebSocket handshake over HTTP/1.1: RFC 6455 `Upgrade: websocket` requires
  HTTP/1.1, so when the effective client uses an `*http.Transport`, `Speech`
  dials `wss://.../v1/realtime` with a cloned HTTP/1.1-only transport (`h2`
  filtered from ALPN) without mutating the caller's `*http.Client` or
  `*http.Transport`. Normal HTTPS requests keep HTTP/2, and custom
  non-`*http.Transport` `http.RoundTripper` implementations are preserved as-is.
- One session per call; a Realtime session lasts at most 60 minutes.

### Doubao Speech (`doubao_speech`)

`WithSpeechProvider("doubao_speech")` synthesizes with Volcengine Doubao Speech
(豆包语音) TTS 3.0. This is a separate service from Volcengine Ark: it has its
own host and API key and is not OpenAI-compatible. Configure
`DoubaoSpeechAPIKey` and, optionally, `DoubaoSpeechAPIBase` (when empty, speech
uses `https://voice.cn-beijing.volces.com`; a base you set is also used for
Doubao file recognition). OpenAI stays the default speech
provider.

```go
client := uniai.New(uniai.Config{DoubaoSpeechAPIKey: "..."})
resp, err := client.Speech(ctx,
    uniai.WithSpeechProvider("doubao_speech"),
    uniai.WithSpeechInput("你好，欢迎使用 uniai。"),
    uniai.WithSpeechVoice("multi_female_tuanzi_v3_uranus_bigtts"), // required
    uniai.WithSpeechInstructions("温柔自然"),
    uniai.WithSpeechFormat(uniai.SpeechFormatMP3), // mp3 (default), ogg_opus, pcm
    uniai.WithSpeechOptions(uniai.SpeechOptions{Doubao: map[string]any{
        "language_code":  "zh-CN",
        "voice_settings": map[string]any{"volume": 1.2},
    }}),
)
```

- Requests go to the TTS 3.0 HTTP streaming API:
  `POST {DoubaoSpeechAPIBase}/api/v3/text-to-speech/{voice_id}/streaming` with
  `X-Api-Key` and a random `X-Request-Id`. An empty or blank
  `DoubaoSpeechAPIKey` fails before any request. The base may have a path
  prefix but no query or fragment. Redirects are followed only when they keep
  the base's scheme and host (including port) and carry no URL credentials, so
  the key and text are never resent to another origin. The response is a stream of JSON
  lines (`ready`, `audio`, `alignment`, `final`); the base64 audio chunks are
  decoded and streamed through `resp.Audio` in order.
- Mapping: `Voice` is the voice ID in the path and is required (the API supports
  TTS 3.0 voices only, not 1.0 or 2.0 voices). `Input` is `text`,
  `Model` is `model_id` (default `doubao-seed-tts-3.0`), `Format` is
  `output_format.format`, `Speed` is `voice_settings.speed` (0.5 to 2.0), and
  `Instructions` is `voice_settings.instructions` as a one-element list.
- Formats: `mp3` (default here; `wav` stays the OpenAI default), `ogg_opus`
  (48 kHz), and `pcm` (the docs do not state its sample format). `resp.SampleRate` is `output_format.sample_rate` when you
  set it through the options, otherwise the documented default (24 kHz for mp3
  and pcm). `wav`, `pcmu`, and `pcma` return `uniai.ErrUnsupportedSpeechFormat`.
- `SpeechOptions.Doubao` is deep-merged into the request body for the other
  documented fields: `language_code`, `output_format.sample_rate` and
  `bit_rate`, `voice_settings.volume`, `pitch`, `similarity_boost`,
  `fidelity_boost`, `dialect_boost`, `pronunciation_dictionary`,
  `session_id`, `watermark`, `text_normalization`, `enable_markdown_filter`,
  `enable_inline_tag`, and `silence_duration`. The fields `uniai` sets are
  rejected even when the request leaves them empty: `text`, `ssml` (mutually
  exclusive with `text`), `model_id`, `output_format.format`,
  `voice_settings.speed`, and `voice_settings.instructions`. The caller's map is
  never modified.
- For the official host only (`https://voice.cn-beijing.volces.com`, also
  with an explicit `:443`, any letter case, or a trailing dot), `uniai` checks
  the documented limits on the merged body before sending: input up to 10,000
  characters (counted as code points), speed and volume 0.5 to 2.0, pitch an
  integer from -12 to 12, `silence_duration` 0 to 30000 ms,
  `output_format.sample_rate` one of 8000, 16000, 22050, 24000, 32000, 44100,
  48000 for mp3 and pcm and only 48000 for ogg_opus, and
  `output_format.bit_rate` 64000 or 160000 for mp3 and ogg_opus, absent for
  pcm, and only 64000 for mp3 at 8000 Hz. Other hosts get the values as is.
- Errors are `*uniai.DoubaoSpeechError` with the HTTP status, `type`, `code`,
  `message`, `param`, and `request_id`. HTTP errors and an `error` event before
  the first audio are returned from `Speech`; a later `error` event, or a
  stream that ends without `final`, ends `resp.Audio` with that error. The
  stream ends normally only on a `final` event with `is_final: true` and the
  reason `TTS_STREAM_FINAL_REASON_CLOSED` (a missing reason is accepted); any
  other `final` event is an error. A stream that ends normally before any audio
  is also an error from `Speech`, never an empty clip.
- The TTS 3.0 events report no usage and no transcript, so `resp.Usage()` stays
  nil and `resp.Transcript()` is empty. `resp.InputCharacters` is always set.
  Doubao Speech TTS remains unpriced in the catalog (file recognition is priced
  in `CNY`); see [docs/pricing.md](docs/pricing.md).
- Not supported: TTS 2.0 (`openspeech.bytedance.com/api/v3/tts/unidirectional`,
  2.0 voices, a different request body), the TTS 3.0 WebSocket variant
  (incremental text input), `alignment` subtitles (`enable_subtitle` can be
  sent as a raw option, but the timestamps are discarded), SSML input, and
  BytePlus hosts. `watermark` is reachable only through the raw options.
- Sources (checked 2026-12-08):
  [TTS 3.0 HTTP streaming](https://docs.volcengine.com/docs/doubao-voice/seed-tts-3-0-http-streaming),
  [TTS 3.0 errors](https://docs.volcengine.com/docs/doubao-voice/seed-tts-3-0-errors),
  [TTS 3.0 voices](https://docs.volcengine.com/docs/doubao-voice/voice-list-3-0-1),
  [billing](https://docs.volcengine.com/docs/doubao-voice/billing-instructions).

### MiniMax (`minimax`) speech

`WithSpeechProvider("minimax")` synthesizes text via MiniMax's HTTP streaming
endpoint `POST {base}/v1/t2a_v2` (`stream: true`, `Authorization: Bearer`).
Configure `MiniMaxAPIKey` and optionally `MiniMaxAPIBase`. One `MiniMaxAPIBase`
works for Chat, `ListModels`, TTS, and ASR across all three official hosts
(checked 2026-12-15): `https://api.minimax.io` (international, default when
empty), `https://api.minimax.cn`, and `https://api.minimaxi.com` (China). On the
official hosts, a trailing `/anthropic`, `/anthropic/v1`, or `/v1` suffix (any
case) is stripped before posting to `/v1/t2a_v2`; custom proxy paths are kept
as-is.

```go
client := uniai.New(uniai.Config{MiniMaxAPIKey: os.Getenv("MINIMAX_API_KEY")})
resp, err := client.Speech(ctx,
    uniai.WithSpeechProvider("minimax"),
    uniai.WithSpeechModel("speech-2.8-hd"), // default
    uniai.WithSpeechInput("Hello from uniai."),
    uniai.WithSpeechVoice("English_expressive_narrator"),
    uniai.WithSpeechFormat(uniai.SpeechFormatMP3), // mp3 (default), pcm, wav, flac
    uniai.WithSpeechSpeed(1.0),
)
```

- Preflight checks reject an empty `MiniMaxAPIKey`, empty input, or input over
  10,000 Unicode characters before sending any request.
- Formats: `mp3` (default), `pcm`, `wav` (raw WAV returned directly by MiniMax
  without header rewriting), and `flac`. Other formats return
  `uniai.ErrUnsupportedSpeechFormat`. `resp.SampleRate` is the requested
  `audio_setting.sample_rate` or the default `32000`.
- `Speech` returns once the first hex-encoded audio chunk is decoded; subsequent
  chunks stream through `resp.Audio`. `stream_options.exclude_aggregated_audio`
  defaults to `true` so the final `status == 2` chunk does not duplicate audio.
- Errors (non-200 HTTP or any chunk with `base_resp.status_code != 0`) are
  `*uniai.MiniMaxSpeechError` with `StatusCode`, `TraceID`, and `Message`.
  Pre-audio errors are returned from `Speech`; mid-stream errors end
  `resp.Audio` and `resp.Wait()`. Redirects are pinned to the configured origin.
- Once `resp.Audio` is read to EOF, `resp.Usage()` returns
  `{Type: "characters", Characters: <usage_characters>, Seconds: <audio seconds>}`
  with `Cost` derived from the pricing catalog (`speech-2.8-hd`/`2.6-hd` at
  $100/1M chars, `speech-2.8-turbo`/`2.6-turbo` at $60/1M chars). `Instructions`
  is not used by MiniMax.
- Not supported in v1: WebSocket/bidirectional TTS (`t2a_v2_bidi`), async
  long-text TTS (`t2a_async_v2`), and voice clone/design endpoints.
- Sources (checked 2026-12-15):
  [t2a_v2 HTTP](https://platform.minimax.io/docs/api-reference/speech-t2a-http),
  [ASR](https://platform.minimax.io/docs/api-reference/speech-to-text),
  [pricing](https://platform.minimax.io/docs/guides/pricing-paygo).

## Rerank

```go
resp, err := client.Rerank(ctx,
    uniai.Rerank("jina-reranker", "what is uniai?",
    uniai.RerankInput{Text: "..."},
    uniai.RerankInput{Text: "..."},
    ),
    uniai.WithTopN(5),
    uniai.WithReturnDocuments(true),
)
```

## Classify

```go
resp, err := client.Classify(ctx,
    uniai.Classify("jina-classifier", []string{"billing", "support"},
    uniai.ClassifyInput{Text: "I need a refund"},
    ),
)
```

## OpenAI-compatible adapter

If you already use the official OpenAI Go SDK (`github.com/openai/openai-go/v3`), `github.com/quailyquaily/uniai/chat/openai` lets you keep its Chat Completions request and response types (`New`, `CreateChatCompletion`, `ToChatOptions`, `ToOpenAIResponse`, and `AssistantMessageParam` for replaying `reasoning_content` and `encrypted_content` extra fields).

Require both `uniai` and `openai-go/v3` directly in your module's `go.mod`:

```bash
go get github.com/quailyquaily/uniai github.com/openai/openai-go/v3
```

```go
import (
    "context"

    "github.com/quailyquaily/uniai"
    openai "github.com/openai/openai-go/v3"
    uniaiopenai "github.com/quailyquaily/uniai/chat/openai"
)

func example(ctx context.Context) error {
    base := uniai.New(uniai.Config{OpenAIAPIKey: "...", OpenAIModel: "gpt-5.2"})
    client := uniaiopenai.New(base)

    _, err := client.CreateChatCompletion(ctx, openai.ChatCompletionNewParams{
        Model: openai.ChatModel("gpt-5.2"),
        Messages: []openai.ChatCompletionMessageParamUnion{
            openai.UserMessage("hello"),
        },
    })
    return err
}
```

### Upgrading to v0.1.96+ (`HTTPError` and `Raw` changes)

- **Provider HTTP errors**: Chat Completions (`openai`, OpenAI-compatible providers, `azure`) and OpenAI Responses (`openai_resp`, API-key `openai_codex`, `sakana`) routes return `*uniai.HTTPError` (`*chat.HTTPError`) instead of `*openai.Error` — including errors returned by `chat/openai.Client.CreateChatCompletion`. Update `errors.As(err, &sdkErr)` checks to `errors.As(err, &httpErr)`; see [Provider HTTP errors and migrating off `*openai.Error`](#provider-http-errors-and-migrating-off-openaierror).
- **`Result.Raw` and `StreamEvent.Raw`**: Direct `Client.Chat` callers receive `encoding/json.RawMessage` (and `[]json.RawMessage` on completed Chat Completions streams) instead of `openai-go` structs (`*openai.ChatCompletion`, `openai.ChatCompletionChunk`, `*responses.Response`, `responses.ResponseStreamEventUnion`); see [`Raw` response payloads and migrating off SDK response types](#raw-response-payloads-and-migrating-off-sdk-response-types). `chat/openai` continues to return `openai.ChatCompletion` from `CreateChatCompletion` and `ToOpenAIResponse`.

### Module dependencies and pending sub-module split policy

- **Core package cleanliness**: All core packages (`.`, `chat`, `providers/...`, `subscription/...`), CLI commands (`cmd/...`), and their tests compile without importing `github.com/openai/openai-go/v3`, `github.com/tidwall/*`, Azure SDK, AWS SDK v2, or Smithy packages. Core builds retain only `github.com/coder/websocket` (Realtime speech WebSocket transport), `golang.org/x/net/idna` + `golang.org/x/text` (Gemini Decisions host validation), and `go.yaml.in/yaml/v3` (pricing catalog and CLI configs).
- **Remaining root `go.mod` requirement**: `chat/openai` is currently kept inside the root `github.com/quailyquaily/uniai` module (no nested `chat/openai/go.mod` or local `replace`). As a consequence, `github.com/openai/openai-go/v3` (along with its `tidwall/*` packages and unimported Azure/AWS/Smithy module-graph entries declared in `openai-go`'s `go.mod`) still appears in a downstream consumer's `go list -m all` graph even when the consumer never imports `github.com/quailyquaily/uniai/chat/openai`, although Go does not compile or link any of those packages unless `chat/openai` is imported.
- **Pending owner decisions before a separate module split**: Moving `chat/openai` into a separately versioned optional module (`module github.com/quailyquaily/uniai/chat/openai`) is deferred pending owner decisions on (1) approving a separate optional module, (2) establishing a coordinated Git tag and release policy (`chat/openai/vX.Y.Z` alongside root `vX.Y.Z` tags without local `replace` directives), and (3) verifying an external consumer against published versions of both modules.
- **Adapter tests and dependency audit**: Run the adapter tests alone with `go test ./chat/openai/` (or `(cd chat/openai && go test ./...)` if split into a sub-module later), and run `bash scripts/audit_deps.sh` to verify package/module isolation. See [`docs/dependencies.md`](docs/dependencies.md) for the full module-by-module audit and split procedure.

## Configuration

All configuration is provided via `uniai.Config`. Only the fields required for the providers you use need to be set.

- Transport and retries: `HTTPClient`, `MaxRetries`
  - `HTTPClient`: optional per-client `*http.Client` used across `Chat`, `CountTokens`, `ListModels`, `Evaluate`, `Embedding`, `Image`, `EditImage`, `Audio`, `AudioTask`, `Speech`, `Rerank`, and `Classify`. Route-specific clients take precedence when non-nil: `ListModels` uses `ModelsHTTPClient > HTTPClient > default`, native `Evaluate` uses `EvaluateHTTPClient > HTTPClient > default`, and subscription chat (`openai_codex` subscription, `xai_oauth`, `claude_oauth`) uses `SubscriptionHTTPClient > HTTPClient > default`. Leaving `HTTPClient` `nil` preserves each route's default client. `uniai` never mutates a caller-supplied `*http.Client` or `*http.Transport` in place.
  - `MaxRetries`: optional `*int` controlling transport retries on retry-enabled routes (`openai` and OpenAI-compatible Chat Completions including `ark`, `openai_resp`, API-key `openai_codex`, `sakana`, `azure`, subscription `openai_codex` and `xai_oauth`, and `bedrock` `Chat`/`CountTokens`). `nil` preserves each route's default retry policy (3 total attempts on `bedrock`); `<= 0` disables retries (single attempt); `> 0` retries up to `*MaxRetries` times (`*MaxRetries + 1` total attempts). `openai_resp` `CountTokens` stays pinned to a single attempt, and OAuth `401` credential refresh still runs once even when `MaxRetries` is `0`.
- Chat defaults: `Provider`, `Debug`, `ChatHeaders`, `Pricing` (`ChatHeaders` apply to chat provider HTTP requests only; `Pricing` overrides the embedded default pricing catalog used for `Usage.Cost`)
- OpenAI/OpenAI-compatible: `OpenAIAPIKey`, `OpenAIAPIBase`, `OpenAIModel` (`providers/openai_resp` uses explicit `Config` fields only and never reads ambient `OPENAI_*` environment variables)
- Meta Model API: use `Provider: "meta"` with `OpenAIAPIKey`, `OpenAIModel`, and optional `OpenAIAPIBase` override. The built-in base is `https://api.meta.ai/v1`.
  Rules for `muse-spark-1.3`, `muse-spark-1.2`, `muse-spark-1.1` (and the
  `-contributor` IDs of 1.3 and 1.2), `muse-wonder-1.0`, `muse-ember-1.1`, and
  `muse-ember-1.0`, checked on 2026-12-09 against Meta's
  [reasoning](https://dev.meta.ai/docs/reasoning.md),
  [Chat Completions](https://dev.meta.ai/docs/protocols/chat-completions.md), and
  [tool calling](https://dev.meta.ai/docs/tool-calling.md) guides:
  - Reasoning cannot be turned off. Effort `none` returns a local error;
    `minimal` through `xhigh` are sent as given. `max` is accepted only on
    `muse-spark-1.3` (Standard), `muse-wonder-1.0`, and both Ember models.
    With no effort the model default applies: `high` on Spark, `max` on Wonder
    and Ember.
  - `WithMaxTokens` is sent as `max_completion_tokens`, which counts reasoning
    plus visible output.
  - Only tool choice `auto` is accepted. `none`, `required`, and a named
    function return a local error, on `meta` and on `openai_resp`.
  - Stop sequences, `n` above 1, `verbosity`, and `modalities` return a local
    error. Presence and frequency penalties, `logprobs`, `top_logprobs`, and
    `logit_bias` are dropped, whether set through public or raw options.
  - Chat Completions returns no readable reasoning and does not carry
    reasoning across turns. Summaries, encrypted reasoning replay, web search,
    and custom tools need Meta's Responses API; `uniai` applies only the effort
    and tool-choice checks on that route.
  - Prompt caching is automatic and reported as
    `prompt_tokens_details.cached_tokens`. Set a stable `prompt_cache_key`
    through `WithOpenAIOptions` for prefixes you reuse: Meta routes on it. In
    live checks on 2026-12-09 without a key, `muse-ember-1.0` reported no cache
    hits in seven identical requests and other models hit only on the second
    or third repeat; with a key, both Ember models hit on the first repeat.
  - Other Muse IDs get no local checks. `muse-image-1.0` and
    `muse-voice-transcribe-1.0` are not supported by `Image` or `Audio`.
- Volcengine Ark (Doubao): use `Provider: "ark"` (or the alias `"doubao"`) with `OpenAIAPIKey` and `OpenAIModel`. The built-in base is Ark Beijing, `https://ark.cn-beijing.volces.com/api/v3`; set `OpenAIAPIBase` to use another region, such as BytePlus ModelArk at `https://ark.ap-southeast.bytepluses.com/api/v3`. Requests use `Authorization: Bearer <OpenAIAPIKey>`. See [Ark (Doubao)](#ark-doubao) for scope and limits.
- Sakana AI: use `Provider: "sakana"` with `OpenAIAPIKey`, `OpenAIModel`, and optional `OpenAIAPIBase` override
- Azure OpenAI: `AzureOpenAIAPIKey`, `AzureOpenAIEndpoint`, `AzureOpenAIModel`
- Anthropic: `AnthropicAPIKey`, `AnthropicAPIBase`, `AnthropicModel`
- MiniMax: `MiniMaxAPIKey`, `MiniMaxAPIBase`, `MiniMaxModel`. One `MiniMaxAPIBase` serves Chat, `ListModels`, TTS (`client.Speech` with `WithSpeechProvider("minimax")`), and ASR (`client.Audio` / `client.AudioTask` with `WithAudioProvider("minimax")`) across all three official hosts (checked 2026-12-15): `https://api.minimax.io` (international default), `https://api.minimax.cn`, and `https://api.minimaxi.com` (China). On the official hosts, common spellings (bare host, `/anthropic`, `/anthropic/v1`, or `/v1`, any case) normalize to `/anthropic/v1/{messages,models}` for Chat/`ListModels` and `/v1/{t2a_v2,speech_to_text}` for TTS/ASR. On custom proxies, a bare host routes Chat/`ListModels` to `/anthropic/v1/{messages,models}` and TTS/ASR to `/v1/{t2a_v2,speech_to_text}`; custom proxy paths are never rewritten for TTS/ASR, and custom paths ending in `/v1` stay as-is for Chat/`ListModels` (other custom paths append `/v1`).
- AWS Bedrock: `AwsKey`, `AwsSecret`, `AwsRegion`, `AwsBedrockModelArn`
- Cloudflare Workers AI: `CloudflareAccountID`, `CloudflareAPIToken`, `CloudflareAPIBase`
- Doubao Speech (豆包语音): `DoubaoSpeechAPIKey`, `DoubaoSpeechAPIBase`. One key serves both services; each has its own default host, used when the base is empty: `https://voice.cn-beijing.volces.com` for text-to-speech (`Speech` with `WithSpeechProvider("doubao_speech")`) and `https://openspeech.bytedance.com` for file recognition (`client.Audio`, `client.AudioTask`). A base you set is used for both, so set it only for a proxy that serves both. Separate from Volcengine Ark.
- Embeddings/Rerank/Classify (Jina): `JinaAPIKey`, `JinaAPIBase`
- Gemini: `GeminiAPIKey`, `GeminiAPIBase`

Example:

```go
client := uniai.New(uniai.Config{
    Provider:     "openai",
    OpenAIAPIKey: "...",
    OpenAIModel:  "gpt-5.2",
    ChatHeaders: map[string]string{
        "X-Request-ID": "req-123",
    },
    Debug:        true,
})
```

## Debug logging

### Global debug

Set `Config.Debug` to `true` to enable request/response logging for all calls:

```go
client := uniai.New(uniai.Config{
    Provider:     "openai",
    OpenAIAPIKey: "...",
    OpenAIModel:  "gpt-5.2",
    Debug:        true,
})
```

If you want to capture request/response payloads without logging, use `WithDebugFn`:

`WithDebugFn` overrides `Config.Debug`: when set, logs are suppressed and all debug output is sent to the callback.
On request failures, providers also forward error payloads (raw API error body when available) through the same `*.response` label. When provider SDKs expose raw HTTP response text, an extra `*.response.raw_text` callback is emitted.


```go
resp, err := client.Chat(ctx,
    uniai.WithModel("gpt-5.2"),
    uniai.WithMessages(uniai.User("hello")),
    uniai.WithDebugFn(func(label, payload string) {
        // handle debug payloads (request/response)
        // - label: "{provider}.{function}.{request|response}"
        // 	 - e.g. "openai.chat.request", "anthropic.chat.response"
        // - payload: the content of the request/response
        // store them, send to external logger, etc.
    }),
)
```

## Testcase

Run tests from the module root that contains `go.mod`.

```bash
# all tests
GOCACHE=/tmp/go-build go test ./...

# only integration tests (chat + other features)
GOCACHE=/tmp/go-build go test ./... -run TestChatEchoJSON
GOCACHE=/tmp/go-build go test ./... -run TestOtherFeatures
```

Integration tests are enabled by env vars. Common ones:

- Chat: `TEST_OPENAI_API_KEY`, `TEST_OPENAI_MODEL`, `TEST_OPENAI_API_BASE`, `TEST_GROQ_API_KEY`, `TEST_GROQ_MODEL`, `TEST_META_API_KEY`, `TEST_META_MODEL`, `TEST_META_API_BASE`, `TEST_ARK_API_KEY`, `TEST_ARK_MODEL`, `TEST_ARK_API_BASE`, `TEST_SAKANA_API_KEY`, `TEST_SAKANA_MODEL`
- OpenAI audio: `TEST_OPENAI_API_KEY`, `TEST_OPENAI_API_BASE`, `TEST_OPENAI_AUDIO_MODEL`, `TEST_OPENAI_AUDIO_FILEPATH`, `TEST_OPENAI_SPEECH_MODEL`
- Cloudflare chat/audio: `TEST_CLOUDFLARE_ACCOUNT_ID`, `TEST_CLOUDFLARE_API_TOKEN`, `TEST_CLOUDFLARE_TEXT_MODEL`, `TEST_CLOUDFLARE_AUDIO_MODEL`, `TEST_CLOUDFLARE_AUDIO_FILEPATH`, `TEST_CLOUDFLARE_API_BASE`
- Doubao Speech: `TEST_DOUBAO_SPEECH_API_KEY`, `TEST_DOUBAO_SPEECH_VOICE` (text-to-speech), `TEST_DOUBAO_SPEECH_AUDIO_FILEPATH` (a wav/mp3/ogg file for `client.Audio`), `TEST_DOUBAO_SPEECH_AUDIO_URL` (a public audio URL for `client.AudioTask`), `TEST_DOUBAO_SPEECH_API_BASE`, `TEST_DOUBAO_SPEECH_MODE`
- Embedding/image/rerank/classify: see `env.example.sh`

To run the same live text, JSON, cache-hit, tool-calling, and pricing checks
across many models and gateways, use [`cmd/modelcheck`](cmd/modelcheck/README.md):

```bash
go run ./cmd/modelcheck --list   # show which models have credentials
go run ./cmd/modelcheck
```

## Development

Run from the module root that contains `go.mod`:

```bash
go test ./...
go test ./chat/openai/
go vet ./...
bash scripts/audit_deps.sh
```
