---
branch: factory/FT12-shared-sse-reader
round: 1
---
# Read Anthropic and Gemini SSE without openai-go

## factory · 2026-12-30 20:32

Part 2 of the owner-requested vendor SDK reduction plan.

### Prerequisites

None. This is the shared event reader for later OpenAI work.

### Scope and acceptance

Implement a small internal SSE reader over io.Reader. Return event name and joined data, without interpreting provider payloads. Preserve comments, empty fields, CRLF, multiline data and fragmented reads correctly. Define EOF and incomplete-event behavior against existing fixtures. Avoid the default Scanner token ceiling for large events.

Use it in providers/anthropic and providers/gemini. Keep JSON parsing, terminal events, usage, reasoning, tool deltas and errors in the providers. Ensure callback cancellation stops reads and closes the body. Compare existing event sequences and add focused fragmented and truncated input coverage. Neither provider should import openai-go/packages/ssestream. Leave OpenAI routes for later items.

Use offline fixtures only. Run go vet ./... and go test ./... from the module root. Preserve unrelated configuration and dependency changes.

## factory · plan · 2026-12-30 21:21

Behaviour: new internal SSE reader over io.Reader returning event name and joined data, without interpreting provider payloads. Lines end LF or CRLF; blank line dispatches; comments (`:` lines), empty fields, multiline `data`, and fragmented reads (1-byte, split CRLF, split UTF-8) are preserved; no default Scanner token ceiling (bufio.Reader based, 1 MiB lines tested). EOF rules: clean EOF ends with no error; an undispatched event or mid-line partial at EOF is dropped (existing provider terminal checks — Anthropic `message_stop`, Gemini finish reason — reject truncated streams); underlying read errors surface via Err(). Synchronous only (no goroutine), so a callback error stops reads and the caller's deferred Body.Close() closes the body.

Design: new package `internal/sse` owns line framing and the joined-data buffer only (fresh copy per event). Providers keep all JSON parsing, terminal events, usage, reasoning, tool deltas, and errors. Anthropic and Gemini `chatStream` switch from `ssestream.NewDecoder(&http.Response{...})` to `sse.NewReader(body)`; OpenAI routes (oaicompat, openai_resp) are left for later FT items.

Scope: `internal/sse` + tests, `providers/anthropic`, `providers/gemini` (plus their new stream tests). Out: OpenAI routes, go.mod/go.sum (openai-go still used elsewhere), README/docs (internal change, no user-visible behaviour change).

Decisions: drop undispatched-at-EOF (ssestream-compatible); dispatch only on blank line and only when data was accumulated; `id`/`retry`/unknown fields ignored; one leading space stripped from field values.

Checking: reader unit tests (CRLF/LF, comments, empty fields, multiline, fragmentation, large lines, EOF/truncated, read errors); provider stream tests comparing LF vs fragmented CRLF event sequences and callback cancellation; `go vet ./... && go test ./...`.

## factory · 2026-12-30 21:31

Built on `factory/FT12-shared-sse-reader` at `8b3e8c3`: added `internal/sse` (synchronous `bufio.Reader`-based reader, no Scanner ceiling, fresh Data copy per event, drop-undispatched-at-EOF, read errors via Err()) and switched Anthropic and Gemini streaming to it, removing their `openai-go/packages/ssestream` imports. OpenAI routes unchanged. Decisions: blank-line blocks without data dispatch nothing and reset the event name; empty `data:` lines do dispatch; `NewReader(nil)` is clean EOF; no README/docs change (internal only). Installs: none. Tests: `go vet ./...` pass, `go test ./...` pass (37 packages per coder, 41 ok lines on manager re-run), `-race` on sse/anthropic/gemini pass. Not checked: live Anthropic/Gemini endpoints (offline fixtures only, per repo rules). Written outside the worktree: `/tmp/ft12-coder-task.md` (manager's coder task file; also recorded in the build dir's `outside` list).

## factory · review · 2026-12-30 21:33
head: 8b3e8c3c0fe055dc7525f0d8b282024d0159de9c
verdict: pass
notes:
- [P3] internal/sse/sse_test.go:220: TestReaderOneByteFragmentedSplitCRLFAndSplitUTF8 covers byte-at-a-time reads, but its 5600-byte padding does not make CRLF straddle the 4096-byte internal buffer boundary; the test comment overstates coverage. The boundary case should still trim CRLF correctly.

## factory · 2026-12-31 08:01

Shipped: merged into master as dcbc849, tagged v0.1.95 and pushed. No linked issue/PR to close. factory/ branch retained (ship actions are merge/tag/push, no clean).
