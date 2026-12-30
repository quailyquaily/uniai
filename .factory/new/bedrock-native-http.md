# Replace the Bedrock runtime SDK with Go HTTP and EventStream

## factory · 2026-12-30 20:32

Part 3 of the owner-requested vendor SDK reduction plan.

### Prerequisites

None. Bedrock uses AWS binary EventStream independently of SSE.

### Scope and acceptance

Replace the three SDK operations in providers/bedrock including CountTokens. Keep Claude payload mapping and response handling. Construct regional URLs with correctly escaped model IDs and ARNs. Sign the final request using SigV4 with standard library primitives, session token, final headers, payload hash and a fresh timestamp on retries. Preserve HTTPClient, retry limits, context and errors. Never log secrets or authorization.

Decode AWS EventStream incrementally. Validate lengths before allocation, both CRCs, headers, chunk payloads, exceptions and premature EOF. Do not retry after delivering data. Use deterministic signature fixtures and a fake transport for blocking, streaming and count requests, including cancellation and malformed frames. Replace SDK mocks and check that AWS and Smithy disappear from the root and test graphs after go mod tidy.

Use offline fixtures only. Run go vet ./... and go test ./... from the module root. Preserve unrelated configuration and dependency changes.
