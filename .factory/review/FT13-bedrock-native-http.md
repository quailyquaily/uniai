---
branch: factory/FT13-bedrock-native-http
round: 1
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
