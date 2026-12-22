#!/usr/bin/env bash
# Copyright (c) 2026 Ryan McGuinness
# SPDX-License-Identifier: LicenseRef-MITNC-1.0

# Runs local test suite with race detection and verifies coverage against floor.txt (≥94%).
# How to run: .agents/scripts/test-coverage.sh [bazel-flags...]
# Needs: Bazel 9.2, bash
set -euo pipefail
cd "$(dirname "$0")/../.."

echo "=== Running test suite with race detector and checking coverage floor ==="
tools/coverage.sh --config=race "$@"
echo "✓ Test coverage meets or exceeds CI threshold!"
