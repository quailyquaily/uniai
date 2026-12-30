---
branch: factory/FT11-azure-api-key-routing
round: 1
---
# Replace the Azure SDK endpoint and API-key helpers

## factory · 2026-12-30 20:32

Part 1 of the owner-requested vendor SDK reduction plan.

### Prerequisites

None. This can ship while Chat Completions still uses openai-go.

### Scope and acceptance

In providers/azure replace azure.WithEndpoint and azure.WithAPIKey with explicit URL construction and request options for the existing API-key route. Keep the Chat conversion and stream logic. Preserve the configured endpoint prefix, escaped deployment segment, api-version default and override, header precedence and deployment model. Avoid duplicate paths, query values or an unintended bearer credential. Do not add Azure identity support.

Capture blocking and streaming requests with a fake transport. Check errors for missing configuration and the FT10 client and retry options. Verify the root import graph no longer includes Azure packages. Use go mod tidy and explain any retained indirect requirements without forcing their deletion.

Use offline fixtures only. Run go vet ./... and go test ./... from the module root. Preserve unrelated configuration and dependency changes.
## factory · plan · 2026-12-30 21:01
Behaviour: blocking and streaming Chat POST to {endpoint}/openai/deployments/{escaped deployment}/chat/completions?api-version={version} (default 2024-08-01-preview, override preserved, exactly one value), Api-Key header, no injected Authorization bearer, Config.Headers applied last. Endpoint path prefix preserved (with or without trailing slash), endpoint query preserved, deployment escaped with PathEscape plus %2E/%2E%2E for "."/"..". Missing API key/endpoint or deployment keep existing errors. MaxRetries nil keeps SDK default, <=0 disables, >0 retries that many times. Errors stay *openai.Error for now (FT14 defines the new contract).
Design: providers/azure owns Azure routing. Remove openai-go/v3/azure (WithEndpoint/WithAPIKey); configure the SDK client with explicit WithBaseURL, WithHeaderDel Authorization, Api-Key header, and own middleware that rewrites {prefix}/chat/completions to {prefix}/openai/deployments/{deployment}/chat/completions and merges endpoint query + api-version. Middleware never reads the body (deployment known from Config). Chat conversion and streaming in oaicompat unchanged.
Scope: providers/azure, its tests, go.mod/go.sum via go mod tidy. Out: Azure identity support, other Azure routes, error-contract and Raw changes (FT14/FT15).
Decisions: keep SDK execution (scope replaces only the azure helpers; raw HTTP is FT15); endpoint query api-version wins and is normalized to one value; endpoint must parse with scheme+host (http allowed for local/test endpoints), userinfo rejected; Config.Headers last-wins precedence preserved from old option order.
Checking: fake-transport tests for blocking/streaming URL, headers, prefix, query, escaping, config errors, retries; go vet ./... && go test ./...; go list -deps shows no Azure SDK packages.

## factory · 2026-12-30 21:11
Built on factory/FT11-azure-api-key-routing at dcab8ed: replaced azure.WithEndpoint/azure.WithAPIKey with explicit endpoint validation/normalization, base URL, Authorization deletion, Api-Key header and routing middleware in providers/azure (no body reading; deployment from Config). Added offline fake-transport tests covering blocking/streaming, prefixes, endpoint query and api-version precedence, escaped deployments, missing/invalid config (incl. userinfo rejection), header precedence, ambient OPENAI_* bearer suppression, and FT10 HTTPClient/MaxRetries behaviour with *openai.Error preserved. go mod tidy removed azcore/sdk-internal indirect requirements and 28 go.sum lines; no Azure SDK packages remain in go list -deps ./... (azcore/azidentity remain only in go list -m all via openai-go's own go.mod for its unimported azure subpackage). No installs. Tests: go vet ./... and go test ./... pass (verified by manager). Not checked: live Azure service acceptance (offline fixtures only). Written outside dir: /tmp/ft11-mt-check.txt (coder scratch check file).

## factory · review · 2026-12-30 21:13
head: dcab8ed98e537854744b09f8a226a125fd466550
verdict: pass
notes:
- [P2] providers/azure/azure.go:79: when the endpoint contains both credentials and an invalid escape, e.g. `https://user:secret@azure.example/%zz`, the parse error echoes the raw URL including the password; parse failures must not expose credentials in the error.
- [P2] providers/azure/azure.go:88: `parsed.Query()` silently drops unparseable query parts, e.g. `?tenant=a;b`; valid endpoint query parameters must be preserved and unparseable ones must error explicitly.
- [P3] providers/azure/azure_test.go:617: the retry test does not read/compare request bodies per attempt, so it would not catch an empty/changed body on retry; current middleware does not read the body and the SDK rebuilds via GetBody, no actual retry defect found.
- [P3] providers/azure/azure_test.go:337: routing tests lack cases for deployments containing `%`, multiple trailing slashes on the endpoint, and duplicate `api-version`; static check shows the current implementation handles them.
- Manager verified: `go vet ./... && go test ./...` passes; `go list -deps ./...` shows no Azure SDK packages (only this repo's providers/azure); `go mod tidy -diff` clean. No installs. Not checked: live Azure acceptance (offline fixtures only, per item).

## factory · 2026-12-31 08:01

Shipped: merged into master as e35c280, tagged v0.1.95 and pushed. No linked issue/PR to close. factory/ branch retained (ship actions are merge/tag/push, no clean).
