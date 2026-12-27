#!/usr/bin/env bash
# Copyright (c) 2026 Ryan McGuinness
# SPDX-License-Identifier: LicenseRef-MITNC-1.0

# The MITNC-1.0 header on every source file (addlicense, the version
# pinned in go.mod; .agents/specs/002 TOOL-04). Adds missing headers;
# --check only reports them:
#   bazel run //tools:license_headers
#   bazel run //tools:license_headers -- --check
set -euo pipefail
tool="$(cd "$(dirname "$0")" && pwd)/$(basename "$0").runfiles/gazelle++go_deps+com_github_google_addlicense/addlicense_/addlicense"
[ -x "$tool" ] || tool="${RUNFILES_DIR:-$0.runfiles}/gazelle++go_deps+com_github_google_addlicense/addlicense_/addlicense"
cd "${BUILD_WORKSPACE_DIRECTORY:?run with bazel run}"

mode=()
if [ "${1:-}" = "--check" ]; then
	mode=(-check)
fi
# Tracked and new files (not ignored ones: never Bazel's outputs,
# node_modules or local files), so a file is checked before its commit.
# Generated code ("Code generated … DO NOT EDIT") is skipped by addlicense.
git ls-files -z --cached --others --exclude-standard | xargs -0 "$tool" "${mode[@]}" -f tools/license_header.txt \
	-ignore '**/testdata/**' -ignore '**/*.lock' -ignore '**/pnpm-lock.yaml' \
	-ignore '**/vendor/**' \
	>"${TMPDIR:-/tmp}/license_headers.$$" 2>&1 || {
	status=$?
	if [ ${#mode[@]} -gt 0 ]; then
		echo "✗ missing the license header (run: bazel run //tools:license_headers):"
		sed 's/^/    /' "${TMPDIR:-/tmp}/license_headers.$$"
	else
		cat "${TMPDIR:-/tmp}/license_headers.$$" >&2
	fi
	rm -f "${TMPDIR:-/tmp}/license_headers.$$"
	exit $status
}
rm -f "${TMPDIR:-/tmp}/license_headers.$$"
echo "✓ every source file has the license header"
