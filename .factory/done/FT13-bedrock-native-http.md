---
branch: factory/FT13-bedrock-native-http
round: 2
---
# Replace the Bedrock runtime SDK with Go HTTP and EventStream

## factory · 2026-12-30 20:32

Part 3 of the owner-requested vendor SDK reduction plan.

### Prerequisites

None. Bedrock uses AWS binary EventStream independently of SSE.

### Scope and acceptance

Replace the three SDK operations in providers/bedrock including CountTokens. Keep Claude payload mapping and response handling. Construct regional URLs with correctly escaped model IDs and ARNs. Sign the final request using SigV4 with standard library primitives, session token, final headers, payload hash and a fresh timestamp on retries. Preserve HTTPClient, retry limits, context and errors. Never log secrets or authorization.

Decode AWS EventStream incrementally. Validate lengths before allocation, both CRCs, headers, chunk payloads, exceptions and premature EOF. Do not retry after delivering data. Use deterministic signature fixtures and a fake transport for blocking, streaming and count requests, including cancellation and malformed frames. Replace SDK mocks and check that AWS and Smithy disappear from the root and test graphs after go mod tidy.

Use offline fixtures only. Run go vet ./... and go test ./... from the module root. Preserve unrelated configuration and dependency changes.

## factory · plan · 2026-12-30 22:35

**Behaviour:** Blocking `POST /model/{escaped}/invoke`, streaming `POST /model/{escaped}/invoke-with-response-stream`, and `POST /model/{escaped}/count-tokens` with body `{"input":{"invokeModel":{"body":"<base64>"}}}`. Same public Config, payload mapping, finish reasons, usage, reasoning capture, debug logs and warnings as the SDK path. Empty model ARN still rejected before HTTP; region defaults to us-east-1; no new credential validation at construction. Non-2xx errors parse `X-Amzn-ErrorType` plus a bounded JSON message; CountTokens wraps a ValidationException whose message says counting is not supported/unsupported in `ErrTokenCountUnsupported` while preserving the underlying error. Cancellation propagates through the HTTP request context and mid-stream reads.

**Design:** `Provider` holds static config only. New `sigv4.go` signs the final request (service `bedrock`, host, content-type when set, `x-amz-date`, `x-amz-security-token` when present, and custom headers; payload hash over the actual body; fresh timestamp and re-sign/rewind body per attempt). New `eventstream.go` decodes incrementally with `io.ReadFull`: length validation before allocation (16 MiB cap), prelude CRC, all header value types, chunk payloads `{"bytes": base64}`, exception frames, clean EOF only at a message boundary, premature EOF as an error, and message CRC. `http.go` owns the retry loop: total attempts 1 when `MaxRetries<=0`, `*MaxRetries+1` when positive, 3 when nil; retry only on transport errors and 429/5xx before any chunk is delivered. Caller's `HTTPClient` is cloned, never mutated, and cross-origin redirects are rejected.

**Scope:** Transport for the three operations, SigV4, EventStream, typed error mapping, rewritten/added offline tests, `go mod tidy`, and minimal README/config/docs wording updates. Out: payload mapping changes, Converse API, guardrails/trace, FIPS/dualstack/custom endpoints, credential-provider chains, bearer auth.

**Decisions:** Signing name `bedrock` (SDK service auth scheme). Streaming sends `X-Amzn-Bedrock-Accept: application/json` (not `Accept`, which would collide with the event-stream response MIME type) while blocking keeps `Accept: application/json`. CanonicalURI double-encodes percent-escapes per standard AWS SigV4. EventStream accepts `:message-type=exception/error` and `:event-type=exception` frames as errors. No retry after the first chunk payload is delivered.

**Checking:** Deterministic SigV4 fixtures (plain model and ARN, session token, body-change sensitivity, retry re-signing), fake-transport blocking/streaming/count tests, 1-byte-reader EventStream tests, bad prelude/message CRC, oversized lengths, premature EOF, exception and unknown events, retry-before-first-chunk vs no-retry-after-chunk, mid-stream cancellation, redirect blocking, and secret-leak checks. Verify `go vet ./... && go test ./...` and that no `github.com/aws/*` or Smithy packages remain in root or test dependency graphs.

## factory · 2026-12-30 22:35

Built on `factory/FT13-bedrock-native-http` at `df70e55`: replaced the Bedrock Runtime SDK with native Go HTTP, SigV4 signing (`providers/bedrock/sigv4.go`), an incremental AWS EventStream decoder (`eventstream.go`), and a retrying HTTP transport (`http.go`) preserving HTTPClient, MaxRetries attempt counts (nil=3, <=0=1, >0=n+1), context/cancellation, Claude payload mapping, response handling, streaming reasoning/usage, and CountTokens validation classification. Rewrote the SDK-mock tests to fake RoundTrippers and added deterministic signature, ARN-escaping, EventStream CRC/length/exception/EOF, retry-before/after-chunk, cancellation, redirect and secret-leak tests. `go mod tidy` removed all `github.com/aws/*` and Smithy modules from `go.mod`/`go.sum` and from both root and test dependency graphs. Decisions: streaming uses `X-Amzn-Bedrock-Accept: application/json`; canonical URI double-encodes escapes per AWS SigV4; no retry after first chunk delivered. Installs: none. Tests: `go vet ./...` pass, `go test ./...` pass (manager re-ran full suite), `gofmt` clean. Not checked: live AWS Bedrock acceptance — all verification was offline fixtures/fake transports, so UI/live behaviour was not exercised against the real service.

## factory · review · 2026-12-30 22:38
head: df70e550e6b23cd4c288018a328ec14c57f6264d
verdict: fix
fix:
- [P1] providers/bedrock/http.go:84: the default client adds a 120s total timeout (via httputil.ResolveClient when HTTPClient is unset and ctx is context.Background()); http.Client.Timeout covers the whole body read, so a streaming request delivering normally for over 120s is cut off, a regression from the SDK default with no such total timeout on master. The branch must preserve the original default timeout semantics while respecting a caller-set client timeout and ctx deadline; no test covers this default path.
notes:
- [P2] providers/bedrock/http.go:158: a 200 response exits the retry loop at once; if the connection resets before the first EventStream frame is read, bedrock.go returns the error without using remaining retry budget. Retryable transport errors before the first chunk delivered should follow the retry budget.
- [P2] providers/bedrock/http.go:135: missing AwsKey/AwsSecret still signs and sends; on master the static credential provider returned StaticCredentialsEmptyError at request stage. Keep construction lenient but do not send HTTP when request-stage credentials are missing.
- [P2] providers/bedrock/http.go:87: same-origin redirects reuse the original signature; a same-origin 307/308 to a changed path sends a URL whose CanonicalURI differs from the signed one. Every sent request must be signed for its final URL, or redirects that cannot be signed correctly must be rejected.
- [P2] providers/bedrock/http.go:162: cancellation while reading a non-2xx body is dropped by readAndCloseBoundedBody (http.go:251); on a non-retryable status or the last attempt the caller may get only the API error and cannot detect cancellation via errors.Is. Preserve context-cancellation semantics.
- [P2] providers/bedrock/http.go:133: custom headers are applied after operation headers; ChatHeaders["Accept"]="application/json" makes a streaming request send both Accept and X-Amzn-Bedrock-Accept, violating the plan constraint that streaming must not set Accept. Operation headers must win (or the conflict must be handled) for streaming.

## factory · 2026-12-30 23:35

Fix round 2 built on `factory/FT13-bedrock-native-http` at `5aee3b8`: fixed the review P1 by making Bedrock's default client a fresh `http.Client{Timeout: 0}` when `Config.HTTPClient` is nil (caller-set clients are cloned and their Timeout/Transport/CheckRedirect respected, never mutated; `httputil.ResolveClient` left unchanged for other providers), so streams longer than 120s are governed by ctx, not a total timeout. Also addressed the review P2 notes in the same provider: pre-first-chunk streaming transport errors now retry within the shared attempt budget (no retry after any event is delivered to `onStream`, fresh per-attempt accumulators); missing/blank AwsKey/AwsSecret is rejected at request stage before any HTTP is sent (construction stays lenient); same-origin redirects are re-signed for their final URL/method/headers/body hash and redirect rejections are non-retryable; ctx cancellation during non-2xx/2xx body reads is preserved (`errors.Is`); operation headers win over `ChatHeaders` and streaming explicitly clears `Accept` so `X-Amzn-Bedrock-Accept` is the only accept signal. Added offline tests for all six findings and static test credentials in existing mock tests. Decisions: Bedrock-local default-client resolution rather than changing `httputil` globally; delivery boundary is the first `onStream` call. Installs: none. Tests: `gofmt -w .` clean, `go vet ./...` pass, `go test ./...` pass (manager re-ran full suite with throwaway HOME/TMPDIR), `go test -race ./providers/bedrock` pass (coder). Not checked: live AWS Bedrock acceptance — all verification was offline fixtures/fake transports, so live behaviour was not exercised against the real service. Written outside dir: see `outside` list (concurrent /tmp entries during the run, none named after FT13 by the coder).

## factory · review · 2026-12-30 23:38
head: 5aee3b8d0898b4e004af2ada1773089037b7c384
verdict: pass
notes:
- [P2] providers/bedrock/http.go:112-138: the same-origin check runs before the caller's CheckRedirect; if that policy rewrites the target host, the request that is finally sent may leave the origin yet still be signed and sent with credentials, and if it replaces the body with an equal-length one the old payload hash is reused. The final sent request must satisfy the same-origin constraint and its signature must match the actual body.
- [P3] providers/bedrock/sigv4.go:125-134: custom Authorization, date and session token are correctly overwritten, but a caller-supplied X-Amz-Content-Sha256 can remain and disagree with the payload hash actually signed.

## factory · 2026-12-31 08:01

Shipped: merged into master as eb63d3e, tagged v0.1.95 and pushed. No linked issue/PR to close. factory/ branch retained (ship actions are merge/tag/push, no clean).
