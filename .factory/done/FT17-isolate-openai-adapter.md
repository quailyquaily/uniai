---
branch: factory/FT17-isolate-openai-adapter
round: 1
---
# Isolate the public OpenAI adapter and verify module dependencies

## factory · 2026-12-30 20:32

Part 7 of the owner-requested vendor SDK reduction plan.

### Prerequisites

After all other migration items ship. Resolve the public adapter import and release policy before moving packages.

### Scope and acceptance

Audit production, tests and commands for residual vendor SDK imports. Keep chat/openai source compatibility via a separately versioned optional module if approved. Check an external consumer with published module versions, document require/import instructions, and run the adapter tests separately. Do not silently delete the adapter or rely on a local replace. If release coordination is pending, keep it in place and report the remaining module dependency.

Run go mod tidy and compare go list -deps . with go list -deps -test ./... and go list -m all. Distinguish imported packages from retained graph requirements. Verify core builds without Azure, AWS, Smithy, OpenAI or tidwall imports, including CLI and tests after the split. Keep WebSocket, IDNA and YAML functionality. Document public error and Raw changes and any remaining dependencies.

Use offline fixtures only. Run go vet ./... and go test ./... from the module root. Preserve unrelated configuration and dependency changes.

## factory · 2026-12-31 13:44

Moved to new at the owner’s request after FT15 and FT16 shipped in v0.1.96.

## factory · plan · 2026-12-31 14:01

Behaviour: the public `chat/openai` adapter keeps its exact source API (`New`, `CreateChatCompletion`, `ToChatOptions`, `ToOpenAIResponse`, `AssistantMessageParam`), accepting `openai.ChatCompletionNewParams` and returning `openai.ChatCompletion`, including replay fields as SDK extra fields. Core packages (root, CLI commands, all provider packages and their tests) import no Azure, AWS, Smithy, OpenAI or tidwall packages. `go list -deps .` shows none of those; `go list -m all` output is audited and explained per module: imported vs retained graph-only requirements (Azure/AWS/Smithy present only via openai-go's own go.mod requirements). WebSocket (coder/websocket, realtime speech), IDNA (golang.org/x/net/idna, gemini_decisions) and YAML (go.yaml.in/yaml/v3, pricing + cmd configs) remain first-class direct dependencies and keep building/testing. First-run/error cases: a consumer who never imports `chat/openai` still gets openai-go (and tidwall) in their module graph because it is a direct require of the root module — this must be documented honestly, not hidden.

Design: the item's own conditional governs. A separately versioned optional module is only "if approved"; no approval, sub-module version/tag/release policy, or published-version external-consumer check exists in the item, the repository, or prior factory sections (FT15/FT16 documented the adapter staying in the main module). Ship releases tag only the root module (v0.1.96). Therefore the default taken: keep the adapter in place in the main module (no nested go.mod, no local replace, no silent deletion — all explicitly forbidden), and complete every other acceptance item: a reproducible audit, documentation of the remaining dependency and the exact steps/policy needed to split later, and a verification that core is clean. State ownership: root `go.mod` owns openai-go/tidwall while the adapter lives in the main module; the audit doc owns the imported-vs-graph distinction so future tidy runs are judged against it. Invariants across errors/retries: this is a dependency-structure change, not a transport change — no runtime behaviour of any package may change; adapter mapping logic untouched except where a test/script needs a path adjustment.

Scope: (a) `go mod tidy` at the root; keep its result only if it is a no-op or removes genuinely unused requirements without dropping needed ones — report the diff either way. (b) A committed, reproducible audit artifact (script and/or doc) that runs the comparisons (`go list -deps .`, `go list -deps -test ./...`, `go list -m all`, `go mod why` for openai-go/Azure/AWS/tidwall) and asserts core cleanliness. Prefer a small shell script under a sensible path plus documentation; do not add a Go test that shells out to `go list` on itself unless that is clearly the simplest reliable form — judge and note the decision. (c) README (and docs/ if needed) updates: adapter section documents that importing `chat/openai` requires openai-go, how to require both modules, the FT15/FT16 public Raw/error changes for consumers upgrading to current versions (already partly documented — make it complete and consistent: chat.Result/StreamEvent Raw is now json.RawMessage/[]json.RawMessage, responses/chat errors are *chat.HTTPError instead of *openai.Error), and the remaining module dependency with the pending release-policy decision (separately versioned module approval, sub-module tag scheme, external published-version check) stated as outstanding owner decisions. Keep README.md, docs/pricing.md and pricing.example.yaml consistent with implemented behaviour (factory rules). (d) Adapter tests still run and pass; if a nested module were created (it must not be, per above) they'd run separately — instead document the exact command a future split test would use. Out of scope: moving the adapter, deleting it, changing its API, changing any provider behaviour, go.work, release/tag automation, .github/workflows/ (never).

Decisions: (1) No split this round — conditional approval/policy missing; documented as pending owner decision, adapter retained per the item's fallback sentence. (2) No new dependencies. (3) Audit as a committed script+doc, not a self-shelling Go test, unless you find a clearly better reliable form (note it).

Checking: offline only. Root: `go mod tidy` (report diff), `go vet ./... && go test ./...` with a throwaway HOME (factory rule: scripted tests get a throwaway HOME; set XDG_* and tool cache vars inside it). Verify: `go list -deps .` contains no openai-go/tidwall/Azure/AWS/Smithy package; `go list -deps -test ./...` contains them only under chat/openai (and its test binary); CLI builds (`go build ./cmd/...`) succeed without vendor SDKs in their deps except via root-module graph requirements; websocket/idna/yaml packages still compile and their tests pass; adapter tests pass (`go test ./chat/openai/`). Run the audit script you add and quote its verdict. gofmt clean.

## factory · 2026-12-31 14:13

Built on `factory/FT17-isolate-openai-adapter` at `f49da44`: kept `chat/openai` in the root module under the item's "if approved" / release-pending fallback (no nested go.mod, no local replace, no deletion, no API or runtime change); added `scripts/audit_deps.sh` (offline, throwaway HOME; compares `go list -deps .`, CLI, non-adapter tests and `-test ./...`, classifies every `go list -m all` module via `go mod why -m`) and `docs/dependencies.md` (imported vs graph-only requirements, consumer graph impact, pending owner decisions, split steps); README now documents requiring both modules for `chat/openai`, completes the FT15/FT16 Raw (`json.RawMessage`/`[]json.RawMessage`) and error (`*chat.HTTPError`/`*uniai.HTTPError`, incl. via `CreateChatCompletion`) migration notes, names the remaining root `go.mod` openai-go requirement and the three pending owner decisions (separately versioned module approval, sub-module tag/release policy, published-version external-consumer check), and documents adapter test commands today and after a future split. `go mod tidy` was a clean no-op (go.mod/go.sum unchanged, manager re-verified). Installs: none. Tests: `go vet ./...` pass, `go test ./...` pass (manager re-ran full suite with throwaway HOME/TMPDIR, go1.26.10: 41 ok packages, no failures), audit script re-run by manager: VERDICT PASS (core/CLI/non-adapter tests import zero OpenAI/tidwall/Azure/AWS/Smithy packages; openai-go+tidwall appear only via chat/openai, 0 Azure/AWS/Smithy packages compiled). Not checked: external consumer against published sub-module versions (no split this round, pending owner approval/policy) and live provider endpoints (offline only). Written outside dir: /var/cache/morph_nest/ft17-coder-task.md (manager coder-task file), /tmp/ft17-gomod.bak and /tmp/ft17-gosum.bak (manager tidy check, removed); coder reported its throwaway test HOME under its own scratch dir was removed, and one initial /tmp mktemp attempt failed full-disk before cleanup.


## factory · review · 2026-12-31 14:16
head: f49da4464ba4ab664bca7cfe66da4b9919c8dfd0
verdict: pass
notes:
- [P2] scripts/audit_deps.sh:78: when no module cache is present and no local proxy is configured, the script may still download dependencies via the default GOPROXY; the toolchain resolution at line 44 may also trigger downloads. An offline audit should fail explicitly when the cache is missing.
- [P2] docs/dependencies.md:87, README.md:1697: downstream module-graph wording is too absolute. Verified with the same go.mod cache versions, a consumer requiring only the root module gets openai-go and tidwall in `go list -m all` but not Azure/AWS/Smithy; distinguish this repo's module graph from a downstream pruned graph.
- [P2] docs/dependencies.md:102: the future split steps publish a root module still containing the adapter before the same-path sub-module, which may cause an ambiguous import. Split first, then publish a root version that no longer contains the adapter.
- [P2] README.md:1030: for blocking Responses calls over SSE, `Raw` holds the terminal response object, not the full HTTP response body (see providers/openai_resp/openai_resp.go:144 and providers/codex/codex.go:179).
- [P3] scripts/audit_deps.sh:131: `mapfile` requires Bash 4+; stock macOS Bash 3.2 cannot run it. Document the requirement or use a compatible form.

## factory · 2026-12-31 16:39
Shipped on the owner's word. Merged into `master` at `6ba0167` (merge commit `6ba0167288aef8b8ca2e427af94aef69ade600f0`, `Merge FT17: Isolate the public OpenAI adapter and verify module dependencies`, branch head `f49da44`, on top of `cdd028d`); released in `v0.1.97`. Clean merge, no conflict. Manager ran `gofmt -w .` (no-op) and full `go vet ./... && go test ./... \on the merged base under a throwaway HOME/TMPDIR: pass (41 ok packages). No linked issue or PR to close (no `source` in header, no owner Closes/Fixes/Resolves link). Branch `factory/FT17-isolate-openai-adapter` kept (`ship` has no `clean`).
