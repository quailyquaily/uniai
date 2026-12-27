---
branch: factory/FT9-go-toolchain-upgrade
round: 1
---
# Raise the Go floor to the eMudhra-fixed release (remove the unpatched crypto/x509)

## lyricat · 2026-12-27 08:35
给 uniai 加个 ft task 到 new/ —— 即本条目。处理上面 [pwn-watch] 扫描告警的 P1：`quailyquaily/uniai @ 8e22ce7ba204`，`toolchain:go@1.25.0`（go.mod，direct）低于 eMudhra CA 事故的 Go 修复版 1.26.10 / 1.27.3，live / supply-chain / critical，CVE-2026-111943，Incident: https://pwn.watch/i/emudhra-intermediate-ca-compromise

## factory · 2026-12-27 08:38
Added from the pwn-watch alert quoted in the owner's request (2026-12-27). Verified against `origin/master` `8e22ce7` (checked 2026-12-27):

- `go.mod:3` is the repo's only Go version declaration: `go 1.25.0` (there is no nested `go.mod`, and no other `Go 1.x` / `go 1.x` mention in Markdown or YAML besides `golang.org/x/*` module paths).
- `.github/workflows/ci.yml` installs Go with `go-version-file: go.mod`, so CI currently builds and tests with Go 1.25.0 — an unpatched `crypto/x509` trust store.
- Exposure is real in-repo: the library itself and `cmd/subscriptionproxy`, `cmd/modelcheck`, `cmd/evalbench`, `cmd/imagetest`, `cmd/speedtest`, `cmd/stream` all use the standard `net/http` TLS stack, so anything built locally with Go <= 1.25.0 ships the unpatched trust store. Downstream consumers who already build with a newer Go (e.g. Go 1.27.5) are not exposed by the `go 1.25.0` floor alone — the floor is a lower bound, not the build toolchain.

Requested scope:
- Raise the Go floor in `go.mod` (`go` directive, plus a `toolchain` line only if the target release needs one) to the first release carrying the eMudhra fix. Two candidate lines were named in the alert — 1.26.10 and 1.27.3+; pick one deliberately in the plan (see below), do not assume.
- Keep `go.sum` consistent (run `go mod tidy` only if the bump actually changes requirements; the Go release bump alone should not churn dependencies).
- `go vet ./... && go test ./...` must pass on the new toolchain, and `gofmt -l .` must stay clean (the factory `test` / `after_change` hooks).

Decisions for the plan to make explicit:
- Target line: 1.26.x vs 1.27.x. Weigh: 1.26 is the smaller jump for downstream consumers still on 1.25; 1.27.x may already be the line the owner builds with locally. Either satisfies the fix; state the chosen floor, the exact version CI will install, and the downstream upgrade cost in the plan section.
- Whether the jump forces any source fix (new vet checks, deprecated APIs, stdlib behaviour changes between 1.25 and the target). Fix only what the new toolchain actually flags; no opportunistic refactors.
- `ca-certificates` on the host is out of scope for this repo (no in-repo CA bundle exists — Go reads the system store at runtime); note it in the report, do not bundle it.

Hard constraint the builder must respect:
- `factory.toml` lists `.github/workflows/` under `never` — the factory must not edit `.github/workflows/ci.yml`. Raising the `go` directive in `go.mod` is sufficient for CI, because CI reads it via `go-version-file: go.mod`; it will pick up the new floor automatically. If the plan instead wants an explicit CI pin independent of `go.mod`, that change is for the owner to make by hand — name it in the report, do not make it.

## factory · plan · 2026-12-27 08:51
Behaviour: the Go floor moves off unpatched 1.25.0; CI installs the new floor automatically via `go-version-file: go.mod`; no API or runtime behaviour change. Builds on older local toolchains fail explicitly (`GOTOOLCHAIN=local`) or auto-switch/download (`GOTOOLCHAIN=auto`, the default).
Design: `go.mod` solely owns the Go version. The fix needs an exact patched release, not a minor floor: `go 1.26.0` would install unpatched 1.26.0 in CI, so the plan uses the patch-level directive `go 1.26.10` (allowed since Go 1.21), which sets both the module minimum toolchain and the downstream minimum, with no separate `toolchain` line needed. No `.github/workflows/` edits (factory `never`); raising the directive is sufficient for CI.
Scope: `go.mod` only, plus `go.sum` only if `go mod tidy` actually changes it. Docs only if they state a Go version (none found). Out of scope: CI workflow edits, host `ca-certificates`, dependency upgrades, opportunistic refactors.
Decisions: target the 1.26 line at exact 1.26.10 (first eMudhra/`crypto/x509` fix in that line, CVE-2026-111943) rather than 1.27.3 — smallest downstream jump; CI will install exactly 1.26.10 (`actions/setup-go` extracts the 3-part version from the `go` directive when no `toolchain` line is present); downstream cost is requiring Go >= 1.26.10.
Checking: `go vet ./... && go test ./...` on the new toolchain, `gofmt -l .` clean, `go mod tidy` produces no extra churn, floor enforcement checked under `GOTOOLCHAIN=local` vs `auto`.

## factory · 2026-12-27 08:51
Built on `factory/FT9-go-toolchain-upgrade` at `9d8dbfd` (`chore: raise Go floor to 1.26.10`), from `origin/master` `8e22ce7`. One-line change: `go.mod` `go 1.25.0` -> `go 1.26.10`. `go mod tidy` changed nothing (`go.sum` untouched); re-verified `go.mod` is the repo's only Go version declaration and no docs state a Go requirement, so README/pricing docs are unchanged. `.github/workflows/` untouched; CI picks up 1.26.10 via `go-version-file: go.mod`.
Decisions: 1.26.10 over 1.27.3 (smallest downstream jump, matches available toolchain); patch-level directive over `go 1.26.0` + `toolchain` line because setup-go would otherwise install unpatched 1.26.0 and downstream modules ignore `toolchain` lines.
Installs: none.
Tests: coder ran `gofmt -l .` (clean), `go mod tidy`, `go vet ./...`, `go build ./...`, `go test ./...`, `go test -race -count=1 ./...` — all pass; floor enforcement verified (`GOTOOLCHAIN=local` on older hosts rejects as expected, `auto` resolves go1.26.10). Manager re-ran `go vet ./... && go test ./...` on the pushed branch — pass, `gofmt -l .` clean.
Not checked: live GitHub Actions run (needs the push/CI), host `ca-certificates` stores (out of scope; Go 1.26.10 carries the x509 fix), live provider integration tests (offline by design).


## factory · review · 2026-12-27 08:53
head: 9d8dbfd4aa73ce6153010d708a69e361c28345df
verdict: pass
notes:
- [P2] go.mod:3: Go 1.27.0-1.27.2 also satisfy the new minimum but lack the CVE-2026-111943 fix; downstream builds using Go 1.27 require at least 1.27.3 for this fix. The selected floor and CI version (go 1.26.10) meet the approved plan.
Reviewer (Codex) verified: one-line diff go 1.25.0 -> go 1.26.10, go.sum and workflows unchanged; ci.yml uses go-version-file: go.mod and setup-go preserves all three version components; no nested modules, conflicting toolchain directives, or stale Go version declarations. Ran on Go 1.26.10: go vet ./... && go test ./... pass, gofmt -l . clean, go mod tidy -diff empty, go mod verify pass, go build ./... && go test -race -count=1 ./... pass, GOTOOLCHAIN=auto selects 1.26.10 and local rejects older toolchain as expected. Manager re-ran go vet ./... && go test ./... — pass, gofmt -l . clean. Installs: none. Not checked: live GitHub Actions execution, host CA configuration, live provider integrations.

## factory · 2026-12-27 09:05
Shipped: merged `factory/FT9-go-toolchain-upgrade` (head `9d8dbfd4aa73ce6153010d708a69e361c28345df`, matching review head) into `master` as merge commit `e7837a8b62147cdc02050febd1f82e17d1ceea7a`, tagged `v0.1.93` and pushed atomically (`master` + `v0.1.93`). Full test on merged base passed: `go vet ./... && go test ./...` (all packages ok). No source-linked issue/PR to close (no `source:` header and no `Closes`/`Fixes`/`Resolves` link in an owner section). Branch `factory/FT9-go-toolchain-upgrade` kept (ship config is merge/tag/push, no clean).
