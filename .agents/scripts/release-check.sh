#!/usr/bin/env bash
# Copyright (c) 2026 Ryan McGuinness
# SPDX-License-Identifier: LicenseRef-MITNC-1.0

# Validates preflight checks, third-party notices, test coverage, and clean git state for release.
# How to run: .agents/scripts/release-check.sh
# Needs: Bazel 9.2, git, bash
set -euo pipefail
cd "$(dirname "$0")/../.."

echo "=== 1. Preflight checks ==="
.agents/scripts/preflight.sh

echo "=== 2. Third-party notices validation ==="
tools/third_party_notices.sh

echo "=== 3. Test coverage suite (race enabled) ==="
tools/coverage.sh --config=race

echo "=== 4. Go vulnerability check (govulncheck) ==="
vuln_targets=()
for p in linux_amd64 darwin_arm64 windows_amd64; do
  vuln_targets+=("//apps/cli:blitz_$p" "//apps/service:blitzd_$p")
done
bazel build --strip=never "${vuln_targets[@]}"
for t in "${vuln_targets[@]}"; do
  bazel run @org_golang_x_vuln//cmd/govulncheck -- -mode=binary "$PWD/$(bazel cquery --strip=never --output=files "$t")"
done

echo "=== 5. Git status inspection ==="
if [ -n "$(git status --porcelain)" ]; then
  echo "⚠️ Warning: Working directory contains uncommitted changes or generated updates:"
  git status --short
else
  echo "✓ Working directory is clean."
fi

echo "✓ Release checks finished."
