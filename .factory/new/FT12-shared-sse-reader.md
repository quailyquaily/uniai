# Read Anthropic and Gemini SSE without openai-go

## factory · 2026-12-30 20:32

Part 2 of the owner-requested vendor SDK reduction plan.

### Prerequisites

None. This is the shared event reader for later OpenAI work.

### Scope and acceptance

Implement a small internal SSE reader over io.Reader. Return event name and joined data, without interpreting provider payloads. Preserve comments, empty fields, CRLF, multiline data and fragmented reads correctly. Define EOF and incomplete-event behavior against existing fixtures. Avoid the default Scanner token ceiling for large events.

Use it in providers/anthropic and providers/gemini. Keep JSON parsing, terminal events, usage, reasoning, tool deltas and errors in the providers. Ensure callback cancellation stops reads and closes the body. Compare existing event sequences and add focused fragmented and truncated input coverage. Neither provider should import openai-go/packages/ssestream. Leave OpenAI routes for later items.

Use offline fixtures only. Run go vet ./... and go test ./... from the module root. Preserve unrelated configuration and dependency changes.
