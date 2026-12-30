---
branch: factory/FT14-provider-error-contract
round: 1
---
# Expose provider HTTP errors without requiring SDK types

## factory · 2026-12-30 20:32

Part 4 of the owner-requested vendor SDK reduction plan.

### Prerequisites

None. Ship before switching either OpenAI route.

### Scope and acceptance

Define a small exported error contract readable with errors.As for HTTP status, provider error code, parameter, message and the response detail needed for parameter recovery. Map existing SDK errors at the OpenAI Chat and Responses boundaries including subscription routes. Preserve the original cause for existing errors.As callers and context errors during transition. Avoid logging raw credentials or unbounded bodies.

Use representative 400, 429 and non-JSON failures to demonstrate both old and new access. Document migration for callers such as mistermorph that match *openai.Error. Identify SDK-specific Raw assumptions in pricing_ark.go and subscriptionproxy. Do not change Raw yet or modify another repository.

Use offline fixtures only. Run go vet ./... and go test ./... from the module root. Preserve unrelated configuration and dependency changes.

## factory · plan · 2026-12-30 22:55

**Behaviour:** Callers of the OpenAI Chat (`providers/openai`) and Responses (`providers/openai_resp`) providers, including the subscription routes built on them (`providers/codex`, `providers/xaioauth`), can read an HTTP failure without importing `github.com/openai/openai-go/v3`: `errors.As(err, &httpErr)` with `*chat.HTTPError` yields status, provider error code, param, message, bounded response detail and provider for blocking and streaming calls. Representative cases: 400 JSON, 429 with `Retry-After` / `Retry-After-Ms` when the SDK error carries the response, and non-JSON bodies (status known, code/param empty, detail = bounded body). A non-SDK error (context cancel, transport, local validation) is returned unchanged and does not match `*chat.HTTPError`; 2xx `error`/`response.failed` payloads behave as today except Responses stream error events (below). `errors.As(err, &sdkErr)` with `*openai.Error` still succeeds; `errors.Is(err, context.Canceled)` still works. No new config or constructor change.

**Design:** New `chat.HTTPError` (package `chat` must not import the OpenAI SDK) with Provider, StatusCode, Code, Param, Type, Message, Body (bounded, 64 KiB stored copy cap), RetryAfter, Err (original cause) plus zero-value-safe `Error()` that never includes Body/credentials and `Unwrap()`. SDK-aware idempotent mapper `oaicompat.WrapHTTPError(provider, err)` wraps the incoming error only when it (or its chain) is a `*openai.Error`, preserving `errors.As(*openai.Error)` and `errors.Is`; Body prefers `RawJSON()` (with a bounded non-draining fallback for non-JSON), RetryAfter from `Retry-After` else `Retry-After-Ms`; nil Response/Request must not panic. Mapped once at the `Provider.Chat` returns in `providers/openai` (`"openai"`) and `providers/openai_resp` (`"openai_resp"`, blocking/streaming/raw-response) plus `CountTokens` (405/501 via the new contract, `ErrTokenCountUnsupported` preserved). Subscription routes `providers/codex` and `providers/xaioauth` consume `*chat.HTTPError` internally, preserving today's sanitized external behavior (codex 401 refresh / `codex subscription inference failed with HTTP %d`; xai 401/403/429/404 sentinels and default status-only error) with no Body/message leaked and retry-after format unchanged. Responses `ResponseErrorEvent` maps to `*chat.HTTPError{StatusCode: 0, Code, Param, Message}` wrapped with the legacy `openai responses stream error: %w` text. Re-export `uniai.HTTPError = chat.HTTPError` in `exports.go`. `evaluate.APIError` unchanged.

**Scope:** `chat/errors.go` (+tests), `internal/oaicompat` mapper (+tests), wiring in `providers/openai`, `providers/openai_resp` (incl. `count_tokens.go`), `providers/codex`, `providers/xaioauth`, `exports.go` alias, README migration section. Out: changing `Result.Raw`/`StreamEvent.Raw`, removing the SDK, anthropic/gemini/bedrock errors, `evaluate` APIError, any other repository.

**Decisions:** Provider names `"openai"` / `"openai_resp"` matching existing debug/validation labels; subscription providers only consume the contract internally and still surface sentinel errors. Body cap 64 KiB, truncated without an exposed flag (documented). Idempotent mapping. `Error()` format `<provider>: HTTP <status> [<code>: ]<message>`, never Body. `Retry-After-Ms` numeric values normalized to a millisecond duration string so callers can distinguish them from `Retry-After` seconds.

**Checking:** Offline httptest/unit tests for the chat contract (Error/Unwrap/As/Is, zero value), the mapper (400 JSON all fields + old SDK access, 429 Retry-After, non-JSON, oversized-body truncation, nil Response, non-SDK unchanged, double-map idempotent), both OpenAI providers (blocking + streaming 400/429/non-JSON, context cancel not HTTPError, Responses stream error event, CountTokens 405), codex/xaioauth existing behavior, and secret safety (API key/Authorization never in `Error()`). Run `go vet ./... && go test ./...` and `gofmt -w .`; verify `chat` has no transitive `openai-go` dependency.

## factory · 2026-12-30 23:05

Built on `factory/FT14-provider-error-contract` at `eea5fe0`: added `chat.HTTPError` (re-exported as `uniai.HTTPError`, plus `MaxHTTPErrorBodyBytes` = 64 KiB) with zero-value-safe `Error()`/`Unwrap()`, and the idempotent SDK-aware mapper `oaicompat.WrapHTTPError` (wraps the incoming error so `errors.As` for `*openai.Error` and `errors.Is` chains survive; Body from `RawJSON()` with a bounded non-draining fallback for non-JSON bodies; `Retry-After-Ms` normalized to a millisecond duration). Wired the mapper at `providers/openai` and `providers/openai_resp` (`Provider.Chat` blocking/streaming, mid-stream `ResponseErrorEvent` → `StatusCode: 0` HTTPError under the legacy message text, and `CountTokens` 405/501 via the new contract with `ErrTokenCountUnsupported` preserved), and switched `providers/codex`/`providers/xaioauth` internal checks to `*chat.HTTPError` (StatusCode > 0) preserving their sanitized external errors and retry-after formatting. Added offline tests in `chat`, `internal/oaicompat`, both OpenAI providers, `xaioauth`, and root `uniai_test`, and documented the `*openai.Error` → `*uniai.HTTPError` migration plus remaining SDK `Raw` assumptions (pricing_ark.go service_tier type-switch, subscriptionproxy's SDK decode/marshal use, azure/openai/openai_resp Raw shapes) in README.md without changing Raw. Installs: none. Tests: `gofmt -w .` clean, `go vet ./...` pass, `go test ./...` pass (manager re-ran full suite), `chat` has no transitive `openai-go` dependency. Not checked: downstream caller migration (e.g. mistermorph) and live upstream/gateway wire variations — verification was offline fixtures/httptest only.

## factory · review · 2026-12-30 23:10
head: eea5fe0f2bc1d94aa426ca63f5ec9b21d3cadc3f
verdict: fix
fix:
- [P1] chat/errors.go:38: `Error()` directly concatenates upstream `Code` and `Message`. When a compatible gateway echoes credentials in `error.message` (e.g. `Authorization: Bearer sk-…`) or returns an unbounded message, ordinary error logging then carries credentials or unbounded text; existing tests only place secrets in other fields. The error string must satisfy the README/chat credential-safety promise (no credentials echoed from structured fields, bounded length) while structured fields remain available for parameter recovery.
- [P1] providers/codex/codex.go:222, providers/xaioauth/xaioauth.go:150: On a Responses SSE `type:"error"` event the new `*chat.HTTPError` has StatusCode 0, so both subscription `sanitizeResultError` paths return the original error unchanged. External callers can then `errors.As` the upstream structured error and subscriptionproxy forwards an error string containing the upstream message. Baseline already passed the message text through; this branch newly exposes the structured error on that path. Subscription routes must consume the contract only internally per plan — external errors for status-0 HTTPError must be sanitized/status-only, with no upstream Body/message leaked.
notes:
- [P2] providers/openai/openai.go:146, providers/openai_resp/openai_resp.go:96: Both paths still pass the raw SDK error to `diag.LogError` before mapping, so with Debug/DebugFn enabled `RawJSON()`/`DumpResponse(true)` can print the full response including credentials. Pre-existing on base; the new 64 KiB cap covers only `HTTPError.Body`, not diagnostic logs.
- [P2] providers/xaioauth/xaioauth.go:159: When both `Retry-After: 2` and `Retry-After-Ms: 1500` are present, the old implementation returned `1.5s` and the new one returns `2s`. Consistent with the new mapper priority, but it changes subscription behaviour; dual-header compatibility needs an explicit decision.
- [P3] providers/openai/errors_test.go:125, providers/openai_resp/errors_test.go:114: Streaming HTTP-failure tests cover only JSON 400; the planned streaming 429 and non-JSON cases are missing (blocking paths cover them).
- Tests: `go vet ./... && go test ./...` pass (reviewer, throwaway HOME/TMPDIR); `gofmt -l .` and `git diff --check origin/master...HEAD` clean; `go list -deps ./chat` has no `openai-go`. No installs. Live upstream not checked (offline only, per item).
