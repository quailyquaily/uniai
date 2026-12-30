# Replace the Azure SDK endpoint and API-key helpers

## factory · 2026-12-30 20:32

Part 1 of the owner-requested vendor SDK reduction plan.

### Prerequisites

None. This can ship while Chat Completions still uses openai-go.

### Scope and acceptance

In providers/azure replace azure.WithEndpoint and azure.WithAPIKey with explicit URL construction and request options for the existing API-key route. Keep the Chat conversion and stream logic. Preserve the configured endpoint prefix, escaped deployment segment, api-version default and override, header precedence and deployment model. Avoid duplicate paths, query values or an unintended bearer credential. Do not add Azure identity support.

Capture blocking and streaming requests with a fake transport. Check errors for missing configuration and the FT10 client and retry options. Verify the root import graph no longer includes Azure packages. Use go mod tidy and explain any retained indirect requirements without forcing their deletion.

Use offline fixtures only. Run go vet ./... and go test ./... from the module root. Preserve unrelated configuration and dependency changes.
