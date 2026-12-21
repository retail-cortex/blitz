#!/usr/bin/env bash
# Copyright (c) 2026 Ryan McGuinness
# SPDX-License-Identifier: LicenseRef-MITNC-1.0

# Fails when a Go file isn't gofmt'd, a BUILD file isn't what Gazelle
# would write, or a source file lacks the license header (.agents/specs/002
# TOOL-05). Uses Bazel's own Go.
#   tools/check_format.sh
set -euo pipefail
cd "$(dirname "$0")/.."
goroot="$(bazel run --noshow_progress --ui_event_filters=-info,-stderr @rules_go//go -- env GOROOT)"
bad="$("$goroot/bin/gofmt" -l apps pkg build tools 2>&1 || true)"
if [ -n "$bad" ]; then
	echo "✗ not gofmt'd (run gofmt -w):" >&2
	sed 's/^/    /' <<<"$bad" >&2
	exit 1
fi
echo "✓ Go files are formatted"
bazel run --noshow_progress --ui_event_filters=-info,-stderr //:gazelle -- -mode=diff >/dev/null ||
	{ echo "✗ BUILD files are out of date: run bazel run //:gazelle" >&2; exit 1; }
echo "✓ BUILD files are current"
bazel run --noshow_progress --ui_event_filters=-info,-stderr //tools:license_headers -- --check
