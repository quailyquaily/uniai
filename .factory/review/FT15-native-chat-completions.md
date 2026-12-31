---
branch: factory/FT15-native-chat-completions
round: 1
---
# Send Chat Completions requests without openai-go

## factory · 2026-12-30 20:32

Part 5 of the owner-requested vendor SDK reduction plan.

### Prerequisites

After azure-api-key-routing, shared-sse-reader and provider-error-contract ship. Confirm downstream error consumers have migrated before switching.

### Scope and acceptance

Replace SDK request conversion, sending and accumulation in providers/openai, providers/azure and internal/oaicompat with net/http, encoding/json and the shared SSE reader. Retain only fields the routes use, including explicit zero and false, raw option precedence, model validation, cache options, reasoning replay, tool choice, multiple choices and indexed tool argument deltas. Reuse existing mapping logic and preserve HTTPClient, cancellation, headers and retry behavior.

Define and document the replacement Raw representation for results and events. Update pricing_ark.go in the same change so nonstandard service tiers stay unpriced for both response modes. Check subscriptionproxy consumers. Compare captured requests, event order, finish reasons, usage, refusals and errors offline. Keep the public chat/openai adapter usable and leave Responses intact.

Use offline fixtures only. Run go vet ./... and go test ./... from the module root. Preserve unrelated configuration and dependency changes.

## factory · 2026-12-31 08:58

The owner explicitly waived the downstream migration prerequisite above. Downstream consumers pin their uniai versions. Proceed with implementation and release independently of mistermorph FT411. The uniai prerequisites have shipped. Preserve the public chat.HTTPError contract and document Raw changes for consumers upgrading later.

## factory · plan · 2026-12-31 09:21

Behaviour: blocking POST chat/completions (Azure deployment URL with api-version) returns chat.Result from 2xx JSON; event-stream Content-Type falls back to streaming parse without OnStream. Streaming forces stream+include_usage, emits choice-0 content/reasoning/tool deltas in order, then Done with FinishReason/Usage/Raw; multi-choice kept apart by index, negative indexes clamped, refusal maps to content_filter, encrypted_content replaces, [DONE]/missing-finish rules and callback-cancel cleanup preserved. Non-2xx maps to *chat.HTTPError (FT14 contract). Retries (nil MaxRetries = 2 retries) only before first chunk delivered, honoring Retry-After/Retry-After-Ms and ctx. Ark ignores OPENAI_* env; non-Ark OpenAI preserves OPENAI_* defaults; Azure uses Api-Key, no Authorization unless overridden.

Design: internal/oaicompat owns native wire types (pointer fields keep explicit zero/false), conversion retyped from existing logic, a native HTTP client with retry, SSE accumulation via internal/sse replacing the SDK accumulator, usage parsing from raw JSON (incl. extension fields), and native *APIError mapping in WrapHTTPError (legacy *openai.Error still recognized structurally so openai_resp is untouched). providers/openai and providers/azure hold config/routing only; Azure routing builds the final URL directly. Raw contract: blocking Result.Raw = json.RawMessage of exact body (or []json.RawMessage on event-stream fallback); StreamEvent.Raw = json.RawMessage per chunk; Done/Result.Raw streaming = []json.RawMessage. pricing_ark.go parses service_tier from RawMessage/[]RawMessage for both modes and stays unpriced on nonstandard tiers. chat/openai adapter unchanged (builds SDK responses from normalized fields, does not read Raw); subscriptionproxy marshals RawMessage directly.

Scope: providers/openai, providers/azure, internal/oaicompat, pricing_ark.go, README Raw/migration docs, chat/types.go Raw comments, tests. Out: openai_resp/codex/xaioauth/subscriptionproxy semantics, chat/openai public API, go.mod (SDK remains for Responses paths).

Decisions: OPENAI_* env parity preserved on non-Ark (Ark/Azure isolated); Azure errors now wrapped as *chat.HTTPError provider azure; retryable = transport errors, 408/409/429/5xx, x-should-retry, before first chunk only; no new dependencies.

Checking: captured-request tests (URL/headers/body incl. explicit zero/false, tool choice, cache, replay, model validation), offline SSE fixtures (multi-choice, indexed tool deltas, refusal, replay, usage, [DONE] rules, cancellation, retry-before-chunk), Azure routing, HTTPError fields; go vet ./... && go test ./...; verify no openai-go in in-scope packages/deps.

## factory · 2026-12-31 09:45

Built on `factory/FT15-native-chat-completions` at `52aef38`: replaced openai-go in providers/openai, providers/azure and internal/oaicompat with native net/http+encoding/json types/transport and internal/sse accumulation (new oaicompat types.go/http.go, per-choice indexed tool accumulation, native APIError with structural legacy *openai.Error recognition so openai_resp is untouched). Preserved explicit zero/false, raw-option precedence, model/cache/GPT-6/Muse/Ark overlays, reasoning/encrypted replay, multi-choice, tool choice/deltas, HTTPClient/cancellation/headers, and retry before first chunk (nil = 2 retries, Retry-After/Retry-After-Ms/x-should-retry honored). Raw is now json.RawMessage (blocking; per-event streaming) / []json.RawMessage (streaming result and Done), documented in README.md and chat/types.go; pricing_ark.go parses service_tier from RawMessage/[]RawMessage in both modes. Azure errors are now wrapped as *chat.HTTPError (provider azure). chat/openai adapter and cmd/subscriptionproxy needed no edits (verified by tests); go.mod unchanged. Installs: none. Tests: go vet ./... pass, go test ./... pass (manager re-ran full suite with throwaway HOME/TMPDIR), gofmt clean, no openai-go in in-scope packages or their dependency graph (coder also ran -race on oaicompat/openai/azure/chat-openai/subscriptionproxy/root). Not checked: live OpenAI/Ark/Azure/gateway endpoints (offline fixtures only) and downstream pinned consumers upgrading Raw types. Written outside dir: /var/cache/morph_nest/ft15-coder-task.md (manager coder-task file, recorded in outside list).
