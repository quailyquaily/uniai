---
branch: factory/FT16-native-responses
round: 2
---
# Migrate Responses, token counting and subscriptions off openai-go

## factory · 2026-12-30 20:32

Part 6 of the owner-requested vendor SDK reduction plan.

### Prerequisites

After shared-sse-reader and provider-error-contract ship. Coordinate with native-chat-completions on Raw and proxy consumers. Confirm downstream error migration before switching.

### Scope and acceptance

Use net/http and encoding/json for providers/openai_resp including input token counting. Migrate providers/codex, providers/xaioauth and cmd/subscriptionproxy off SDK event and error types. Preserve endpoint and header overrides, API-key and subscription routes, OAuth refresh once on 401, and single-attempt Responses CountTokens. Keep request validation, tool selection, reasoning and signed replay, usage and cache accounting.

Exercise blocking responses and SSE fixtures for keepalives, partial argument deltas, completed, incomplete, failed, error and interrupted streams. Preserve terminal behavior, cancellation, proxy output and the documented Raw contract. Verify no SDK imports in these paths including tests. Do not change subscription storage or unrelated auth flows.

Use offline fixtures only. Run go vet ./... and go test ./... from the module root. Preserve unrelated configuration and dependency changes.

## factory · 2026-12-31 08:58

The owner explicitly waived the downstream migration prerequisite above. Downstream consumers pin their uniai versions. Proceed with implementation and release independently of mistermorph FT411. The uniai prerequisites have shipped. Preserve the public chat.HTTPError contract and document Raw changes for consumers upgrading later.

## factory · plan · 2026-12-31 10:52

Behaviour: blocking POST responses (openai_resp, API-key openai_codex, sakana) returns chat.Result from 2xx JSON; a 2xx event-stream content type is parsed as a stream without callbacks, and an empty missing-completed stream falls back to a forced streaming request (existing behaviour). Streaming emits Raw per event, text/reasoning (summary+thinking with ReasoningDetails)/function-argument deltas, completed/incomplete/failed terminal states (failed/incomplete remain plain errors), response.error maps to *chat.HTTPError (openai_resp, status 0), interrupted streams keep the missing-completed error, keepalives and data-less events are skipped. Non-2xx maps to *chat.HTTPError with Body capped at chat.MaxHTTPErrorBodyBytes and RetryAfter preserved. Retries follow SDK defaults (nil MaxRetries = 2 retries) only before a stream starts, honouring Retry-After/Retry-After-Ms/x-should-retry and ctx. CountTokens projects only counting-endpoint fields and stays single-attempt; 405/501 wrap ErrTokenCountUnsupported with the HTTPError kept in chain. Codex/xAI OAuth refresh exactly once on 401 with a changed token; sanitized sentinel errors unchanged.

Design: providers/openai_resp owns native wire types (pointer fields keep explicit zero/false), a native retrying HTTP transport with replayable bodies and cross-origin redirect rejection, and SSE accumulation via internal/sse. Errors are native *chat.HTTPError; the *openai.Error wrap ends on this route. Raw contract: Result.Raw = json.RawMessage of the exact blocking body; StreamEvent.Raw = json.RawMessage per SSE event; Done/streaming Result.Raw = json.RawMessage of the terminal response object. Explicit Config only (no OPENAI_* env reads). cmd/subscriptionproxy is fully native (JSON decode/encode, no chat/openai adapter, no RawJSON special-casing) with validation strings and proxy output preserved; its binary still depends on openai-go through the root client Chat Completions routes (FT15 scope).

Scope: providers/openai_resp, providers/codex tests, providers/xaioauth tests, cmd/subscriptionproxy, README/docs Raw and error migration notes, chat/types.go Raw comments. Out: providers/openai, providers/azure, internal/oaicompat Chat paths, chat/openai public adapter, pricing_ark.go, go.mod (SDK remains until FT15/FT17), subscription storage/auth flows.

Decisions: RawMessage contract above (aligned with FT15 direction); no env reading; retry policy above; cache-validation helpers inlined in openai_resp instead of importing oaicompat so the package dependency graph stays SDK-free while FT15 is unmerged; no new dependencies.

Checking: captured-request tests (explicit zero/false, headers, Codex field dropping, cache keys/breakpoints, model overlays), blocking and SSE offline fixtures (keepalives, partial argument deltas, reasoning, error/interrupted/cancelled, failed/incomplete terminals), HTTPError contract incl Body cap and 405/501 CountTokens, retry boundaries, OAuth refresh-once, proxy responses blocking/streaming/images; go vet ./... && go test ./...; verify no openai-go imports in in-scope paths including tests.

## factory · 2026-12-31 10:52

Built on `factory/FT16-native-responses` at `f11ec48`: replaced openai-go in providers/openai_resp (new native types.go/http.go, internal/sse accumulation, native retry transport and *chat.HTTPError decoding) and in providers/codex/providers/xaioauth tests, and migrated cmd/subscriptionproxy fully to native JSON (no openai-go, no chat/openai adapter, no RawJSON handling). Preserved request validation and error strings, tool selection, reasoning/encrypted replay, usage/cache accounting incl. Sakana orchestration fields, Codex session headers and field dropping, blocking event-stream fallback with empty-stream retry, keepalive skipping, single-attempt CountTokens (405/501 wrapping ErrTokenCountUnsupported), and OAuth refresh exactly once on 401. Raw on Responses routes is now json.RawMessage (blocking body; per-event streaming; terminal response object for Done/streaming result), documented in README.md, docs/token-counting.md and chat/types.go; *openai.Error wrapping ends on providers/openai_resp. Explicit Config only (no OPENAI_* env reads) and cross-origin redirects are rejected without mutating caller clients. Installs: none. Tests: go vet ./... pass, go test ./... pass (manager re-ran full suite with throwaway HOME/TMPDIR), gofmt clean, grep shows no openai-go in providers/openai_resp, providers/codex, providers/xaioauth or cmd/subscriptionproxy including tests, and go list -deps for openai_resp/codex/xaioauth is SDK-free (the subscriptionproxy binary still pulls openai-go via the root client's Chat Completions routes, FT15 scope). Coder also ran -race on the four packages. Not checked: live OpenAI/Codex/xAI/Sakana endpoints (offline fixtures only) and downstream pinned consumers upgrading Raw types. Written outside dir: /var/cache/morph_nest/ft16-coder-task.md (manager coder-task file), /tmp/go-build4210171546, /tmp/tmp.I2FAiufGux, /tmp/tmp.JlNd3AyHba (manager verify throwaway HOME, partially undeletable module cache files).

## factory · review · 2026-12-31 10:56
head: f11ec48b3891d5dd1309c8213f56c8ac8f5f942b
verdict: fix
fix:
- [P1] providers/openai_resp/http.go:83: with no configured HTTPClient and no context deadline, blocking requests now get httputil.DefaultClient's 120s total Timeout, and streaming requests get Timeout=0 with no response-header timeout; the base SDK default was a 10-minute response-header timeout with no total limit (body reads unbounded), so a deep-reasoning request over 2 minutes can be cut and retried/re-submitted, and a streaming connection can wait indefinitely for headers. Default timeout semantics must match the base guarantee while respecting a caller-supplied client and context deadline; add coverage for the no-deadline default on both routes.
notes:
- [P2] providers/openai_resp/types.go:548: only type "error" is treated as a stream error; an event like data: {"error":{"message":"overloaded"}} (which cmd/subscriptionproxy/server.go produces) is passed through as a normal event, so the stream can end as missing-completed or even succeed if a completed follows. An explicit upstream error must terminate the stream with its message and no successful Done.
- [P2] providers/openai_resp/openai_resp.go:158, providers/openai_resp/types.go:537: blocking and SSE Raw pass through bytes.TrimSpace, dropping surrounding whitespace (e.g. a trailing newline) despite README/chat/types.go promising the exact raw bytes. Parsing may ignore surrounding whitespace, but published Raw must match the documented contract; add a surrounding-whitespace case.
- [P2] cmd/subscriptionproxy/server.go:1213: the native blocking chat-completion response omits logprobs, which the SDK ChatCompletionChoice serialized; strict-decoding clients expecting the field can fail. Preserve the prior public response shape; existing tests check only a subset of fields.
- Tests: coder (Codex) ran go vet ./... && go test ./... pass, git diff --check pass; no openai-go imports in scoped paths incl. tests and never paths untouched (manager verified). No installs. Not checked: live upstream, real OAuth, long-running timeout behaviour (P1 verified against base code).

## factory · 2026-12-31 11:37

Fix round 2 built on `factory/FT16-native-responses` at `abdc6f7`: fixed the review P1 by unifying default HTTP client construction in providers/openai_resp. When `Config.HTTPClient` is nil, `defaultHTTPClient()` now returns `http.Client{Timeout: 0}` on a cloned `*http.Transport` with `ResponseHeaderTimeout = 10 * time.Minute` (the base openai-go guarantee), cached lazily keyed on the current `http.DefaultTransport` pointer so connection pools are shared and `http.DefaultTransport` is never mutated; a wrapped non-`*http.Transport` default is preserved as-is. Blocking Chat, streaming Chat and CountTokens all use it, so deep-reasoning requests are no longer cut at httputil.DefaultClient's 120s total timeout and streaming header waits are bounded. Caller-supplied clients are respected as-is (shallow-copied only for same-origin redirect enforcement); explicit ctx deadlines still govern. Local design rework: removed the branching between `httputil.ClientForContext` and a `Timeout=0` clone, replaced with one lazy cloned-transport default. Decisions: unified Timeout=0 + 10m response-header timeout across all three routes when no client is configured; lazy resolution at request time rather than init() so runtime/test transport replacement stays respected. Installs: none. Tests: new providers/openai_resp/http_test.go covers the no-deadline default on blocking, streaming and CountTokens (Timeout==0, ResponseHeaderTimeout==10m, shared pool, no DefaultTransport mutation), stalled-header timeout vs slow body reads exceeding it, caller-client respect with/without ctx deadline, wrapped RoundTripper default, and ctx-deadline cancellation; `go vet ./...` and `go test ./...` pass (manager re-ran full suite with throwaway HOME/TMPDIR), gofmt clean. Scope kept to the P1; the three review P2 notes were not expanded. Not checked: live OpenAI/Codex/Sakana/xAI endpoints over real multi-minute connections (offline fixtures only). Written outside dir: none named by the coder beyond shared Go cache; manager verify used $dir/tmp/FT16-native-responses/verify-home.
