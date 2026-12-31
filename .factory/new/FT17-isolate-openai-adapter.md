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
