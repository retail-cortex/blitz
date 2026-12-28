#!/usr/bin/env bash
# Copyright (c) 2026 Ryan McGuinness
# SPDX-License-Identifier: LicenseRef-MITNC-1.0

# Runs format, license headers, dependency isolation, specs, and build tidy checks.
# How to run: .agents/scripts/preflight.sh
# Needs: Bazel 9.2, bash
set -euo pipefail
cd "$(dirname "$0")/../.."

echo "=== Running check_format (gofmt, gazelle, license headers) ==="
tools/check_format.sh

echo "=== Running dependency boundaries check ==="
bazel run --noshow_progress --ui_event_filters=-info,-stderr //tools:check_deps

echo "=== Running specs verification ==="
bazel run --noshow_progress --ui_event_filters=-info,-stderr //tools/specs

echo "=== Building documentation site ==="
bazel build --noshow_progress --ui_event_filters=-info,-stderr //docs:site

echo "=== Running build & Go module tidy ==="
bazel run --noshow_progress --ui_event_filters=-info,-stderr //tools:tidy

echo "✓ All preflight checks passed successfully!"
