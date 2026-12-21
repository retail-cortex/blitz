#!/usr/bin/env bash
# Copyright (c) 2026 Ryan McGuinness
# SPDX-License-Identifier: LicenseRef-MITNC-1.0

# Dependency upkeep, all through Bazel: tidies go.mod/go.sum with Bazel's
# own Go, then MODULE.bazel's repositories to match.
#   bazel run //tools:tidy
# -e: proto/blitz/v1 has no Go files outside the build (Bazel generates
# them), which tidy would otherwise try to download.
set -euo pipefail
cd "${BUILD_WORKSPACE_DIRECTORY:?run with bazel run}"
goroot="$(bazel run --noshow_progress --ui_event_filters=-info,-stderr @rules_go//go -- env GOROOT)"
"$goroot/bin/gofmt" -w apps pkg build tools
bazel run --noshow_progress --ui_event_filters=-info,-stderr @rules_go//go -- mod tidy -e 2>&1 |
	grep -v 'retail-cortex/blitz/proto/blitz/v1' || true
bazel mod tidy
bazel run --noshow_progress --ui_event_filters=-info,-stderr //:gazelle
echo "✓ Go files, go.mod, go.sum, MODULE.bazel and the BUILD files are tidy"
