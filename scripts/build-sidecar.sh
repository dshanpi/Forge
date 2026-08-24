#!/usr/bin/env bash
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
target_triple="${1:-$(rustc -vV | sed -n 's/^host: //p')}"
output_dir="$repo_root/desktop/binaries"
mkdir -p "$output_dir"

binary_name="supervisor-orchestrator-$target_triple"
if [[ "$target_triple" == *windows* ]]; then
  binary_name+=".exe"
fi

GOOS_VALUE="$(go env GOOS)"
GOARCH_VALUE="$(go env GOARCH)"
CGO_ENABLED=0 GOOS="$GOOS_VALUE" GOARCH="$GOARCH_VALUE" go build -trimpath -o "$output_dir/$binary_name" "$repo_root/cmd/lynx-orchestrator"
echo "$output_dir/$binary_name"
