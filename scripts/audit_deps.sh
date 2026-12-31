#!/usr/bin/env bash
# audit_deps.sh — Reproducible offline package and module dependency audit.
#
# Verifies that:
#   1. The public adapter package github.com/quailyquaily/uniai/chat/openai is
#      present (not silently deleted) and does not rely on a local replace or
#      nested go.mod unless explicitly split.
#   2. Core packages (go list -deps .), CLI commands (go list -deps -test ./cmd/...),
#      and all non-adapter packages + tests import no OpenAI SDK, tidwall,
#      Azure, AWS, or Smithy packages.
#   3. First-class core dependencies remain intact:
#        - github.com/coder/websocket
#        - golang.org/x/net/idna
#        - go.yaml.in/yaml/v3
#   4. Across go list -deps -test ./..., openai-go and tidwall appear solely via
#      chat/openai, and zero Azure, AWS, or Smithy packages are compiled.
#   5. Every module in go list -m all is classified into imported core modules,
#      adapter-only imported modules (rooted at chat/openai), or unimported
#      module-graph-only requirements ((main module does not need module ...)).
#
# Usage (from any working directory):
#   bash scripts/audit_deps.sh
#   bash scripts/audit_deps.sh --help
set -euo pipefail

usage() {
	sed -n '2,23p' "$0" | sed 's/^# \{0,1\}//'
	exit 0
}
if [[ "${1:-}" == "-h" || "${1:-}" == "--help" ]]; then
	usage
fi
if [[ $# -gt 0 ]]; then
	echo "unknown argument: $1 (try --help)" >&2
	exit 2
fi

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
cd "$ROOT"

# Resolve the active Go toolchain binary and module cache before isolating HOME
# so the throwaway environment works offline without re-downloading a toolchain.
ORIG_GOROOT="$(go env GOROOT)"
GO_BIN="$ORIG_GOROOT/bin/go"
if [[ ! -x "$GO_BIN" ]]; then
	GO_BIN="$(command -v go)"
else
	export GOTOOLCHAIN=local
fi
ORIG_GOMODCACHE="$("$GO_BIN" env GOMODCACHE)"
ORIG_GOPROXY="$("$GO_BIN" env GOPROXY)"

THROWAWAY_HOME="$(mktemp -d)"
cleanup() {
	chmod -R u+w "$THROWAWAY_HOME" 2>/dev/null || true
	rm -rf "$THROWAWAY_HOME"
}
trap cleanup EXIT

export HOME="$THROWAWAY_HOME"
export XDG_CACHE_HOME="$THROWAWAY_HOME/.cache"
export XDG_CONFIG_HOME="$THROWAWAY_HOME/.config"
export XDG_DATA_HOME="$THROWAWAY_HOME/.local/share"
export XDG_STATE_HOME="$THROWAWAY_HOME/.local/state"

# Redirect any already-set tool cache variables into the throwaway HOME.
[[ -n "${GOCACHE:-}" ]] && export GOCACHE="$XDG_CACHE_HOME/go-build"
[[ -n "${GOMODCACHE:-}" ]] && export GOMODCACHE="$THROWAWAY_HOME/go/pkg/mod"
[[ -n "${GOPATH:-}" ]] && export GOPATH="$THROWAWAY_HOME/go"
[[ -n "${GOTMPDIR:-}" ]] && export GOTMPDIR="$THROWAWAY_HOME/gotmp"
[[ -n "${npm_config_cache:-}" ]] && export npm_config_cache="$XDG_CACHE_HOME/npm"
[[ -n "${PIP_CACHE_DIR:-}" ]] && export PIP_CACHE_DIR="$XDG_CACHE_HOME/pip"
[[ -n "${CARGO_HOME:-}" ]] && export CARGO_HOME="$THROWAWAY_HOME/.cargo"
mkdir -p "$XDG_CACHE_HOME" "$XDG_CONFIG_HOME" "$XDG_DATA_HOME" "$XDG_STATE_HOME"
[[ -n "${GOTMPDIR:-}" ]] && mkdir -p "$GOTMPDIR"

if [[ -d "$ORIG_GOMODCACHE/cache/download" ]]; then
	export GOPROXY="file://${ORIG_GOMODCACHE}/cache/download"
	export GOSUMDB=off
elif [[ "$ORIG_GOPROXY" == file://* ]]; then
	export GOPROXY="$ORIG_GOPROXY"
	export GOSUMDB=off
fi

WORK="$THROWAWAY_HOME/audit"
mkdir -p "$WORK"

MAIN_MOD="github.com/quailyquaily/uniai"
ADAPTER_PKG="github.com/quailyquaily/uniai/chat/openai"
VENDOR_SDK_RE='^github\.com/(openai/openai-go(/|$)|tidwall/|Azure/|AzureAD/|aws/)'
AZURE_AWS_RE='^github\.com/(Azure/|AzureAD/|aws/)'

failures=0
fail() {
	echo "FAIL: $*" >&2
	failures=$((failures + 1))
}

echo "=== Dependency Audit ($("$GO_BIN" version)) ==="

# 0. Guardrails: adapter exists, no nested chat/openai/go.mod, no local replace.
if [[ ! -f "$ROOT/chat/openai/adapter.go" ]]; then
	fail "chat/openai/adapter.go is missing (adapter must not be silently deleted)"
fi
if [[ -f "$ROOT/chat/openai/go.mod" ]]; then
	fail "unexpected nested chat/openai/go.mod found without approved split policy"
fi
if grep -Eq '^[[:space:]]*replace([[:space:]]|\()' "$ROOT/go.mod"; then
	fail "root go.mod contains a replace directive"
fi

# 1. Raw source check across all .go files (independent of build tags).
raw_hits="$(grep -rn --include='*.go' -E 'github\.com/(openai/openai-go|tidwall/|Azure/|AzureAD/|aws/)' . \
	| grep -v '^\./chat/openai/' || true)"
if [[ -n "$raw_hits" ]]; then
	fail "vendor SDK imports found in .go files outside chat/openai:"
	echo "$raw_hits" >&2
fi

# 2. Collect package dependency lists.
"$GO_BIN" list -deps . >"$WORK/deps_root.txt"
"$GO_BIN" list -deps -test ./cmd/... | sort -u >"$WORK/deps_cmd_test.txt"
"$GO_BIN" list ./... >"$WORK/all_pkgs.txt"

if ! grep -Fxq "$ADAPTER_PKG" "$WORK/all_pkgs.txt"; then
	fail "adapter package $ADAPTER_PKG is not present in go list ./..."
fi

grep -Fxv "$ADAPTER_PKG" "$WORK/all_pkgs.txt" >"$WORK/core_pkgs.txt"
mapfile -t CORE_PKGS <"$WORK/core_pkgs.txt"
"$GO_BIN" list -deps -test "${CORE_PKGS[@]}" | sort -u >"$WORK/deps_core_test.txt"
"$GO_BIN" list -deps -test ./... | sort -u >"$WORK/deps_all_test.txt"

# 3. Verify root package (go list -deps .).
root_vendor="$(grep -E "$VENDOR_SDK_RE|^${ADAPTER_PKG}(/|$)" "$WORK/deps_root.txt" || true)"
if [[ -n "$root_vendor" ]]; then
	fail "go list -deps . contains forbidden vendor SDK or adapter packages:"
	echo "$root_vendor" >&2
fi

for required_pkg in \
	"github.com/coder/websocket" \
	"golang.org/x/net/idna" \
	"go.yaml.in/yaml/v3"; do
	if ! grep -Fxq "$required_pkg" "$WORK/deps_root.txt"; then
		fail "go list -deps . is missing retained core dependency $required_pkg"
	fi
done

# 4. Verify CLI packages + tests (go list -deps -test ./cmd/...).
cmd_vendor="$(grep -E "$VENDOR_SDK_RE|^${ADAPTER_PKG}(/|$)" "$WORK/deps_cmd_test.txt" || true)"
if [[ -n "$cmd_vendor" ]]; then
	fail "go list -deps -test ./cmd/... contains forbidden vendor SDK or adapter packages:"
	echo "$cmd_vendor" >&2
fi

# 5. Verify all core (non-adapter) packages + tests.
core_vendor="$(grep -E "$VENDOR_SDK_RE|^${ADAPTER_PKG}(\b|/|\.)" "$WORK/deps_core_test.txt" || true)"
if [[ -n "$core_vendor" ]]; then
	fail "non-adapter go list -deps -test contains forbidden vendor SDK or adapter packages:"
	echo "$core_vendor" >&2
fi

# 6. Verify full workspace test graph (go list -deps -test ./...).
all_azure_aws="$(grep -E "$AZURE_AWS_RE" "$WORK/deps_all_test.txt" || true)"
if [[ -n "$all_azure_aws" ]]; then
	fail "go list -deps -test ./... compiles Azure/AWS/Smithy packages:"
	echo "$all_azure_aws" >&2
fi
if ! grep -Eq '^github\.com/openai/openai-go/v3$' "$WORK/deps_all_test.txt"; then
	fail "go list -deps -test ./... is missing github.com/openai/openai-go/v3 for chat/openai"
fi

# 7. Audit go list -m all and classify every external module via go mod why -m.
"$GO_BIN" list -m all >"$WORK/mod_all.txt"

core_imported_mods=()
adapter_only_mods=()
graph_only_mods=()

while read -r mod ver rest; do
	[[ -z "$mod" || "$mod" == "$MAIN_MOD" ]] && continue
	why_out="$("$GO_BIN" mod why -m "$mod")"
	second_line="$(printf '%s\n' "$why_out" | sed -n '2p')"

	if [[ "$second_line" == "(main module does not need module "* ]]; then
		graph_only_mods+=("$mod ${ver:-}")
		continue
	fi

	if [[ "$second_line" == "$ADAPTER_PKG" ]]; then
		adapter_only_mods+=("$mod ${ver:-}")
		if [[ "$mod" =~ $AZURE_AWS_RE ]]; then
			fail "Azure/AWS/Smithy module $mod is imported by $ADAPTER_PKG"
		fi
		continue
	fi

	core_imported_mods+=("$mod ${ver:-} (via $second_line)")
	if [[ "$mod" =~ $VENDOR_SDK_RE ]]; then
		fail "vendor SDK module $mod is imported by core package $second_line"
	fi
done <"$WORK/mod_all.txt"

echo
echo "--- Package Graph Comparison ---"
printf '  go list -deps .                      : %3d total packages, 0 vendor SDK packages\n' "$(wc -l <"$WORK/deps_root.txt")"
printf '  go list -deps -test ./cmd/...        : %3d total packages, 0 vendor SDK packages\n' "$(wc -l <"$WORK/deps_cmd_test.txt")"
printf '  go list -deps -test (core, no adapter): %3d total packages, 0 vendor SDK packages\n' "$(wc -l <"$WORK/deps_core_test.txt")"
printf '  go list -deps -test ./...            : %3d total packages (openai-go + tidwall via chat/openai only; 0 Azure/AWS/Smithy)\n' "$(wc -l <"$WORK/deps_all_test.txt")"

echo
echo "--- Retained Core Imported Modules (${#core_imported_mods[@]}) ---"
for entry in "${core_imported_mods[@]}"; do
	echo "  - $entry"
done

echo
echo "--- Adapter-Only Imported Modules (${#adapter_only_mods[@]}, rooted at $ADAPTER_PKG) ---"
for entry in "${adapter_only_mods[@]}"; do
	echo "  - $entry"
done

echo
echo "--- Unimported Module-Graph-Only Requirements (${#graph_only_mods[@]}, go mod why -m: not needed) ---"
for entry in "${graph_only_mods[@]}"; do
	echo "  - $entry"
done

echo
if [[ $failures -gt 0 ]]; then
	echo "VERDICT: FAIL ($failures check(s) failed)" >&2
	exit 1
fi
echo "VERDICT: PASS — core, CLI, and non-adapter tests import zero OpenAI/tidwall/Azure/AWS/Smithy packages; chat/openai is cleanly isolated."
