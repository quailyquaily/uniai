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
