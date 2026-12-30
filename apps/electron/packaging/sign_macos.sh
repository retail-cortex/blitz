#!/usr/bin/env bash
# Copyright (c) 2026 Ryan McGuinness
# SPDX-License-Identifier: LicenseRef-MITNC-1.0

# Signs a Blitz.app Bazel built (//apps/electron/packaging:Blitz_<arch>.app)
# and puts it in a disk image, notarised and stapled when the signing
# variables below are set; otherwise signed ad hoc (and said so).
#
# Usage: apps/electron/packaging/sign_macos.sh <Blitz.app> <version> <out.dmg>
#
# Signing (all or none):
#   DESKTOP_SIGN_IDENTITY  "Developer ID Application: Name (TEAMID)", in the keychain
#   NOTARY_KEY_PATH        an App Store Connect API key (.p8)
#   NOTARY_KEY_ID          its key ID
#   NOTARY_ISSUER          its issuer ID
set -euo pipefail

src="${1:?usage: $0 <Blitz.app> <version> <out.dmg>}"
version="${2:?usage: $0 <Blitz.app> <version> <out.dmg>}"
dmg="${3:?usage: $0 <Blitz.app> <version> <out.dmg>}"
entitlements="$(cd "$(dirname "$0")" && pwd)/entitlements.plist"
go_entitlements="$(cd "$(dirname "$0")" && pwd)/entitlements_go.plist"

# Bazel's outputs are read-only: sign a copy.
stage="$(mktemp -d)"
trap 'rm -rf "$stage"' EXIT
app="$stage/Blitz.app"
ditto "$src" "$app"
chmod -R u+w "$app"

identity="${DESKTOP_SIGN_IDENTITY:--}"
[ "$identity" = - ] && echo "warning: DESKTOP_SIGN_IDENTITY isn't set: signing ad hoc, not notarising" >&2
sign() { # [codesign options] <path>: hardened runtime, and a timestamp with a real identity
	if [ "$identity" = - ]; then
		codesign --force --sign - "$@"
	else
		codesign --force --options runtime --timestamp --sign "$identity" "$@"
	fi
}

# Inside out: Electron's libraries and helpers, its frameworks, its helper
# apps, the Go programs (with their own identifiers: Bazel's links are all
# "a.out"), then the bundle; the entitlements on what runs Electron, and
# on the programs that open SQLite (entitlements_go.plist).
fw="$app/Contents/Frameworks"
# Sign every Mach-O binary inside Frameworks (dylibs, Helpers/ such as
# chrome_crashpad_handler and app_shim_loader, Squirrel's Resources/ShipIt,
# and any future Electron helpers) before sealing the outer .framework and
# *Helper*.app bundles. Signing only a framework seals nested helpers as plain
# files rather than code, which Apple notarisation refuses.
while IFS= read -r -d '' f; do
	if file -b "$f" | grep -q 'Mach-O'; then
		sign "$f"
	fi
done < <(find "$fw" -type f -print0)
for f in "$fw"/*.framework; do sign "$f"; done
for f in "$fw"/*Helper*.app; do sign --entitlements "$entitlements" "$f"; done
bin="$app/Contents/Resources/app/bin"
sign --identifier dev.blitz.cli --entitlements "$go_entitlements" "$bin/blitz"
sign --identifier dev.blitz.service --entitlements "$go_entitlements" "$bin/blitzd"
sign --identifier dev.blitz.tray "$bin/blitz-tray"
sign --entitlements "$entitlements" "$app"
codesign --verify --strict --deep --verbose=2 "$app"
# Verify every Mach-O binary inside the bundle is signed (and carries the
# hardened runtime + secure timestamp with a real Developer ID) before
# submitting to Apple notarisation.
while IFS= read -r -d '' f; do
	if file -b "$f" | grep -q 'Mach-O'; then
		info="$(codesign -dvv "$f" 2>&1)"
		if [ "$identity" != - ]; then
			grep -q 'flags=.*runtime' <<<"$info" || { echo "missing hardened runtime on $f" >&2; exit 1; }
			grep -q '^Timestamp=' <<<"$info" || { echo "missing secure timestamp on $f" >&2; exit 1; }
		fi
	fi
done < <(find "$app" -type f -print0)

# The disk image: the app and a link to /Applications.
ln -s /Applications "$stage/Applications"
rm -f "$dmg"
hdiutil create -volname "Blitz $version" -srcfolder "$stage" -fs HFS+ -format UDZO -ov "$dmg"

if [ "$identity" != - ]; then
	codesign --force --timestamp --sign "$identity" "$dmg"
	# Notarising the image covers the app inside it; the ticket is stapled
	# to the image, so it opens offline too. Apple can take over an hour
	# (the team's first submission took 70 minutes).
	xcrun notarytool submit "$dmg" --key "$NOTARY_KEY_PATH" --key-id "$NOTARY_KEY_ID" --issuer "$NOTARY_ISSUER" --wait --timeout 90m
	xcrun stapler staple "$dmg"
	xcrun stapler validate "$dmg"
	spctl --assess --type open --context context:primary-signature --verbose=2 "$dmg"
fi
echo "✅ $dmg"
