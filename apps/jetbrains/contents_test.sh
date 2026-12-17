#!/usr/bin/env bash
# Copyright 2026 Retail Cortex
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

# Verifies the hermetic JetBrains plugin archive (.agents/specs/014 JB-02, JB-03):
# standard Blitz/lib/blitz-jetbrains.jar layout, compiled classes, plugin.xml,
# icon, embedded apps/desktop/web assets, and no leaked IntelliJ SDK classes.
set -euo pipefail

archive="$1"
jar_bin="$2"
if [ ! -x "$jar_bin" ] && [ -x "../${jar_bin#external/}" ]; then
	jar_bin="../${jar_bin#external/}"
fi
jar_bin="$(cd "$(dirname "$jar_bin")" && pwd)/$(basename "$jar_bin")"
work="$TEST_TMPDIR/inspect"
mkdir -p "$work"

fail=0

zip_entries="$("$jar_bin" tf "$archive")"
for entry in \
	"Blitz/LICENSE" \
	"Blitz/NOTICE" \
	"Blitz/lib/blitz-jetbrains.jar"; do
	if ! grep -Fxq "$entry" <<<"$zip_entries"; then
		echo "✗ $(basename "$archive") is missing $entry" >&2
		fail=1
	fi
done

(cd "$work" && "$jar_bin" xf "$OLDPWD/$archive" Blitz/lib/blitz-jetbrains.jar)
plugin_jar="$work/Blitz/lib/blitz-jetbrains.jar"
jar_entries="$("$jar_bin" tf "$plugin_jar")"

for entry in \
	"META-INF/plugin.xml" \
	"icons/blitz.svg" \
	"web/index.html" \
	"com/retailcortex/blitz/AcpBridge.class" \
	"com/retailcortex/blitz/BlitzProxyServer.class" \
	"com/retailcortex/blitz/ComposeFormatter.class" \
	"com/retailcortex/blitz/HostProtocol.class" \
	"com/retailcortex/blitz/PageHtml.class" \
	"com/retailcortex/blitz/PatchApplier.class" \
	"com/retailcortex/blitz/SocketPath.class" \
	"com/retailcortex/blitz/WebBundleSource.class" \
	"com/retailcortex/blitz/BlitzProjectService.class" \
	"com/retailcortex/blitz/BlitzSettings.class" \
	"com/retailcortex/blitz/BlitzSettingsConfigurable.class" \
	"com/retailcortex/blitz/BlitzToolWindowFactory.class" \
	"com/retailcortex/blitz/BlitzToolWindowPanel.class" \
	"com/retailcortex/blitz/OpenChatAction.class" \
	"com/retailcortex/blitz/AddSelectionToChatAction.class" \
	"com/retailcortex/blitz/AddFileToChatAction.class"; do
	if ! grep -Fxq "$entry" <<<"$jar_entries"; then
		echo "✗ blitz-jetbrains.jar is missing $entry" >&2
		fail=1
	fi
done

if ! grep -q '^web/assets/' <<<"$jar_entries"; then
	echo "✗ blitz-jetbrains.jar is missing web/assets/ files" >&2
	fail=1
fi

if grep -q '^com/intellij/' <<<"$jar_entries"; then
	echo "✗ blitz-jetbrains.jar must not bundle IntelliJ Platform SDK classes" >&2
	fail=1
fi

(cd "$work" && "$jar_bin" xf "$plugin_jar" META-INF/plugin.xml)
for token in \
	'<id>com.retailcortex.blitz</id>' \
	'<version>' \
	'<idea-version since-build="243"' \
	'<depends>com.intellij.modules.platform</depends>'; do
	if ! grep -Fq "$token" "$work/META-INF/plugin.xml"; then
		echo "✗ META-INF/plugin.xml is missing $token" >&2
		fail=1
	fi
done

if [ "$fail" -eq 0 ]; then
	echo "✓ $(basename "$archive") carries valid IntelliJ plugin layout, classes, descriptor, and web bundle"
fi
exit "$fail"
