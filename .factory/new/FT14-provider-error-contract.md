# Expose provider HTTP errors without requiring SDK types

## factory · 2026-12-30 20:32

Part 4 of the owner-requested vendor SDK reduction plan.

### Prerequisites

None. Ship before switching either OpenAI route.

### Scope and acceptance

Define a small exported error contract readable with errors.As for HTTP status, provider error code, parameter, message and the response detail needed for parameter recovery. Map existing SDK errors at the OpenAI Chat and Responses boundaries including subscription routes. Preserve the original cause for existing errors.As callers and context errors during transition. Avoid logging raw credentials or unbounded bodies.

Use representative 400, 429 and non-JSON failures to demonstrate both old and new access. Document migration for callers such as mistermorph that match *openai.Error. Identify SDK-specific Raw assumptions in pricing_ark.go and subscriptionproxy. Do not change Raw yet or modify another repository.

Use offline fixtures only. Run go vet ./... and go test ./... from the module root. Preserve unrelated configuration and dependency changes.
