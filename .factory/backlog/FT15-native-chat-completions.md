# Send Chat Completions requests without openai-go

## factory · 2026-12-30 20:32

Part 5 of the owner-requested vendor SDK reduction plan.

### Prerequisites

After azure-api-key-routing, shared-sse-reader and provider-error-contract ship. Confirm downstream error consumers have migrated before switching.

### Scope and acceptance

Replace SDK request conversion, sending and accumulation in providers/openai, providers/azure and internal/oaicompat with net/http, encoding/json and the shared SSE reader. Retain only fields the routes use, including explicit zero and false, raw option precedence, model validation, cache options, reasoning replay, tool choice, multiple choices and indexed tool argument deltas. Reuse existing mapping logic and preserve HTTPClient, cancellation, headers and retry behavior.

Define and document the replacement Raw representation for results and events. Update pricing_ark.go in the same change so nonstandard service tiers stay unpriced for both response modes. Check subscriptionproxy consumers. Compare captured requests, event order, finish reasons, usage, refusals and errors offline. Keep the public chat/openai adapter usable and leave Responses intact.

Use offline fixtures only. Run go vet ./... and go test ./... from the module root. Preserve unrelated configuration and dependency changes.
