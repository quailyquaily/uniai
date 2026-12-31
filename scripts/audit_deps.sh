#!/usr/bin/env bash
set -euo pipefail

case "${1:-}" in
    -h|--help) echo "Usage: bash scripts/audit_deps.sh (offline, requires a populated Go cache)"; exit 0 ;;
esac
if (( $# )); then
    echo "Unexpected arguments. See --help." >&2
    exit 2
fi

cd "$(dirname "$0")/.."
export GOWORK=off GOPROXY=off GONOPROXY=none
packages=$(go list -mod=readonly -deps -test ./...)
modules=$(go list -mod=readonly -m -f '{{.Path}}' all)

forbidden='^github\.com/(openai/openai-go|tidwall|Azure|AzureAD|aws)(/|$)'
if grep -E "$forbidden" <<< "$packages" >&2 || grep -E "$forbidden" <<< "$modules" >&2; then
    echo "Unexpected SDK or JSON dependency in packages or modules." >&2
    exit 1
fi

echo "Module graph for uniai (including requirements with no compiled packages)"
echo "$modules"
