# Go dependencies

As of v0.2.0, uniai communicates with provider APIs over HTTP without
the OpenAI, Azure or AWS SDKs. The root module includes all commands and
tests. See the [upgrade guide](../README.md#migrating-from-chatopenai)
for the removed OpenAI Go adapter.

| Module | Use |
| --- | --- |
| `github.com/coder/websocket` | Realtime speech |
| `go.yaml.in/yaml/v3` | Pricing catalogs and CLI configuration |
| `golang.org/x/net` | IDNA processing for Gemini Decisions host validation |
| `golang.org/x/text` | Indirect dependency of IDNA processing |

## Reproduce the audit

Run these commands from the repository root with the Go toolchain and
dependencies already cached.

```sh
bash scripts/audit_deps.sh
go list -deps -test -f '{{if and .Module (not .Module.Main)}}{{.Module.Path}}{{end}}' ./... | sort -u
```

The script runs offline with workspace mode disabled. It checks packages
including tests and the module graph for OpenAI, tidwall, Azure, AWS and
Smithy dependencies. A missing toolchain or cache entry fails the audit.

The second command lists modules supplying packages to this build.
The module graph can include additional requirements that supply no compiled
packages. A consumer may also bring in SDKs through its own dependencies.
Use `go mod why -m` with a module path in that project to trace its use.
