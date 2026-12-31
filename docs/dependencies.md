# Module and Package Dependency Audit

This document records the package-import versus module-graph audit for `github.com/quailyquaily/uniai`, how to reproduce it offline, why `github.com/openai/openai-go/v3` currently remains in the root `go.mod`, and the release-policy decisions required before moving `chat/openai` into a separately versioned optional Go module.

## Reproducing the Audit Offline

Run the committed audit script from the module root:

```bash
bash scripts/audit_deps.sh
```

`scripts/audit_deps.sh` runs offline in an isolated throwaway `HOME` and compares:

1. `go list -deps .` (core library entrypoint and all wired providers)
2. `go list -deps -test ./cmd/...` (all CLI binaries and their tests)
3. `go list -deps -test` across every package in `./...` except `./chat/openai`
4. `go list -deps -test ./...` (full repository including `./chat/openai`)
5. `go list -m all` paired with `go mod why -m <module>` for every external module

To run only the public OpenAI adapter tests:

```bash
go test ./chat/openai/
```

## Package Import Isolation (`go list -deps`)

Core packages, providers, CLI binaries, and all of their tests compile and link without any Azure SDK, AWS SDK v2, Smithy, OpenAI Go SDK, or `tidwall` packages:

| Scope | Command | Vendor SDK packages (`openai-go`, `tidwall`, `Azure`, `AzureAD`, `aws`, `smithy-go`) | Retained external packages |
| --- | --- | --- | --- |
| Root client and all providers | `go list -deps .` | None (`0`) | `github.com/coder/websocket`, `golang.org/x/net/idna`, `golang.org/x/text/*`, `go.yaml.in/yaml/v3` |
| CLI binaries and CLI tests | `go list -deps -test ./cmd/...` | None (`0`) | Same core set as above |
| All non-adapter packages + tests | `go list -deps -test` (all `./...` except `./chat/openai`) | None (`0`) | Same core set as above |
| Public OpenAI SDK adapter + tests | `go list -deps -test ./chat/openai` | `github.com/openai/openai-go/v3` + `github.com/tidwall/{gjson,match,pretty,sjson}` (`0` Azure/AWS/Smithy packages) | Plus core packages via `github.com/quailyquaily/uniai` |

### Retained Core External Dependencies

Three external capabilities remain intentional direct dependencies of the root module:

- **WebSocket (`github.com/coder/websocket v1.8.15`)**: used by `internal/providers/openai` for OpenAI Realtime speech synthesis and by offline WebSocket test servers in root and `audio` tests.
- **IDNA (`golang.org/x/net v0.57.0`, `golang.org/x/net/idna`, plus transitive `golang.org/x/text v0.40.0`)**: used by `providers/gemini_decisions` for endpoint host validation.
- **YAML (`go.yaml.in/yaml/v3 v3.0.6`)**: used by root `pricing.go` (embedded and custom YAML pricing catalogs) and CLI configuration loaders (`cmd/modelcheck`, `cmd/speedtest`, `cmd/stream`).

## Module Graph Classification (`go list -m all`)

Go's module graph (`go list -m all`) includes every module declared in any active dependency's `go.mod`, even when none of that module's packages are imported or compiled. Using `go mod why -m`, the 37 external modules in `go list -m all` fall into three distinct categories:

### 1. Core Imported Modules (4 modules)

Imported by core library packages and compiled into core/CLI builds:

| Module | `go.mod` Role | Shortest Import Chain (`go mod why -m`) |
| --- | --- | --- |
| `github.com/coder/websocket v1.8.15` | Direct `require` | `uniai/internal/providers/openai` -> `coder/websocket` |
| `go.yaml.in/yaml/v3 v3.0.6` | Direct `require` | `uniai` -> `go.yaml.in/yaml/v3` |
| `golang.org/x/net v0.57.0` | Direct `require` | `uniai/providers/gemini_decisions` -> `golang.org/x/net/idna` |
| `golang.org/x/text v0.40.0` | Indirect `require` | `uniai/providers/gemini_decisions` -> `golang.org/x/net/idna` -> `golang.org/x/text/secure/bidirule` |

### 2. Adapter-Only Imported Modules (5 modules)

Imported **exclusively** by `github.com/quailyquaily/uniai/chat/openai` (and its tests). Callers that do not import `github.com/quailyquaily/uniai/chat/openai` never compile or link any package from these modules, although they remain in the root `go.mod` while `chat/openai` stays in the main module:

| Module | `go.mod` Role | Shortest Import Chain (`go mod why -m`) |
| --- | --- | --- |
| `github.com/openai/openai-go/v3 v3.51.0` | Direct `require` | `uniai/chat/openai` -> `openai/openai-go/v3` |
| `github.com/tidwall/gjson v1.19.0` | Indirect `require` | `uniai/chat/openai` -> `openai-go/v3` -> `openai-go/v3/internal/apijson` -> `tidwall/gjson` |
| `github.com/tidwall/match v1.1.1` | Indirect `require` | `...` -> `tidwall/gjson` -> `tidwall/match` |
| `github.com/tidwall/pretty v1.2.1` | Indirect `require` | `...` -> `tidwall/gjson` -> `tidwall/pretty` |
| `github.com/tidwall/sjson v1.2.5` | Indirect `require` | `uniai/chat/openai` -> `openai-go/v3` -> `openai-go/v3/internal/apijson` -> `tidwall/sjson` |

### 3. Unimported Module-Graph-Only Requirements (28 modules)

For all 28 modules below, `go mod why -m` reports `(main module does not need module ...)`. **Zero packages** from these modules appear in `go list -deps .` or `go list -deps -test ./...`; they are not downloaded for package compilation or linked into any binary, and exist in `go list -m all` solely because upstream `go.mod` files list them:

- **Declared in `github.com/openai/openai-go/v3@v3.51.0`'s `go.mod` for its unimported `azure` and `bedrock` subpackages (22 modules)**:
  - Azure SDK & Entra auth (4): `github.com/Azure/azure-sdk-for-go/sdk/azcore v1.22.0`, `github.com/Azure/azure-sdk-for-go/sdk/azidentity v1.14.0`, `github.com/Azure/azure-sdk-for-go/sdk/internal v1.12.0`, `github.com/AzureAD/microsoft-authentication-library-for-go v1.7.2`
  - AWS SDK v2 & Smithy (14): `github.com/aws/aws-sdk-go-v2 v1.43.4`, `.../config v1.32.35`, `.../credentials v1.19.34`, `.../feature/ec2/imds v1.18.35`, `.../internal/configsources v1.4.35`, `.../internal/endpoints/v2 v2.7.35`, `.../internal/v4a v1.4.36`, `.../service/internal/accept-encoding v1.13.15`, `.../service/internal/presigned-url v1.13.35`, `.../service/signin v1.5.4`, `.../service/sso v1.33.4`, `.../service/ssooidc v1.38.4`, `.../service/sts v1.45.4`, `github.com/aws/smithy-go v1.27.6`
  - Transitive auth/utility requirements of `azidentity` in `openai-go/v3`'s `go.mod` (4): `github.com/golang-jwt/jwt/v5 v5.3.1`, `github.com/google/uuid v1.6.0`, `github.com/kylelemons/godebug v1.1.0`, `github.com/pkg/browser v0.0.0-20240102092130-5ac0b6a4141c`
- **Declared in `golang.org/x/net@v0.57.0` and `golang.org/x/text@v0.40.0`'s `go.mod` files (6 modules; `x/crypto` and `x/sys` are also listed by `openai-go/v3`)**:
  - `golang.org/x/crypto v0.54.0`, `golang.org/x/mod v0.37.0`, `golang.org/x/sync v0.22.0`, `golang.org/x/sys v0.47.0`, `golang.org/x/term v0.45.0`, `golang.org/x/tools v0.47.0`

## Consumer Impact While `chat/openai` Remains in the Root Module

- **Compiled binaries**: A consumer that imports `github.com/quailyquaily/uniai` (and not `github.com/quailyquaily/uniai/chat/openai`) compiles and links **none** of `openai-go`, `tidwall`, Azure SDK, AWS SDK v2, or Smithy.
- **Module graph**: Because `chat/openai` is still part of the root `github.com/quailyquaily/uniai` module, `github.com/openai/openai-go/v3` (and its `tidwall/*` and graph-only Azure/AWS/Smithy requirements) still enters the consumer's `go list -m all` build list via the root `go.mod`.
- **Adapter users**: Callers importing `github.com/quailyquaily/uniai/chat/openai` reference `openai.ChatCompletionNewParams` and `openai.ChatCompletion` directly in their own source code and should explicitly require both `github.com/quailyquaily/uniai` and `github.com/openai/openai-go/v3` in their `go.mod`.

## Pending Owner Decisions Before Splitting `chat/openai` Into a Sub-Module

`chat/openai` is intentionally retained in the root module (no nested `chat/openai/go.mod`, no local `replace` directive, and no API removal) until the repository owner approves a sub-module release policy:

1. **Sub-module approval**: Confirm that `github.com/quailyquaily/uniai/chat/openai` should be published as a separately versioned optional Go module rather than shipped inside the root module.
2. **Tagging and version-coordination policy**: Nested Go modules at `chat/openai/go.mod` require Git tags of the form `chat/openai/vX.Y.Z` in addition to root `vX.Y.Z` tags, plus a release workflow for bumping `chat/openai`'s `require github.com/quailyquaily/uniai vX.Y.Z` without relying on a local `replace` directive. Current releases only tag the root module (for example `v0.1.96`).
3. **External consumer check against published versions**: After publishing coordinated `vX.Y.Z` and `chat/openai/vX.Y.Z` tags, verify a standalone external module outside this repository with `go get github.com/quailyquaily/uniai@vX.Y.Z github.com/quailyquaily/uniai/chat/openai@vX.Y.Z`.

### Future Split Procedure (Once Approved)

When the three items above are approved:

1. Tag and publish the root module version `vX.Y.Z` containing any `chat` / `uniai` contract needed by `chat/openai`.
2. Add `chat/openai/go.mod` declaring `module github.com/quailyquaily/uniai/chat/openai` with published requirements on `github.com/quailyquaily/uniai vX.Y.Z` and `github.com/openai/openai-go/v3` (no `replace` directive, no committed `go.work`).
3. Run `go mod tidy` at the repository root so `github.com/openai/openai-go/v3` and `github.com/tidwall/*` (along with the 22 graph-only Azure/AWS/Smithy entries) drop out of the root `go.mod`, `go.sum`, and `go list -m all`.
4. Run root verification (`go vet ./... && go test ./...`) and separate sub-module verification (`cd chat/openai && go mod tidy && go vet ./... && go test ./...`), update `scripts/audit_deps.sh` to assert zero `openai-go`/`tidwall`/Azure/AWS/Smithy modules in root `go list -m all`, and tag `chat/openai/vX.Y.Z`.
