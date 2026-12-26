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
