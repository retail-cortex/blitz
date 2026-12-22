#!/usr/bin/env bash
# Copyright (c) 2026 Ryan McGuinness
# SPDX-License-Identifier: LicenseRef-MITNC-1.0

# Every release archive carries the license, the notice and the
# third-party notices beside the programs, and blz, a link to blitz (but
# Windows's zip: no links there).
set -euo pipefail
fail=0
for archive in "$@"; do
	case "$archive" in *.zip) # GNU tar can't list zips
		list="$(unzip -Z1 "$archive")"
		for f in LICENSE NOTICE THIRD_PARTY_NOTICES README.md blitz.exe blitzd.exe; do
			grep -q "/$f$" <<<"$list" || { echo "✗ $(basename "$archive") has no $f"; fail=1; }
		done
		continue
		;;
	esac
	list="$(tar -tzf "$archive")"
	for f in LICENSE NOTICE THIRD_PARTY_NOTICES README.md blitz blitzd blz; do
		grep -q "/$f$" <<<"$list" || { echo "✗ $(basename "$archive") has no $f"; fail=1; }
	done
	link="$(tar -tvzf "$archive" | grep '/blz ' || true)"
	[[ "$link" == l* && "$link" == *"-> blitz" ]] || { echo "✗ $(basename "$archive"): blz isn't a link to blitz: $link"; fail=1; }
done
[ $fail -eq 0 ] && echo "✓ every archive has the programs, blz and the license files"
exit $fail
