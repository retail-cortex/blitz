#!/usr/bin/env bash
# Copyright (c) 2026 Ryan McGuinness
# SPDX-License-Identifier: LicenseRef-MITNC-1.0

# Launches the Windows Electron app (Blitz.exe) from WSL without running the
# installer: unpacks Blitz_windows_x64.zip into %LOCALAPPDATA%\blitz-dev and
# runs Blitz.exe via WSL interop.
set -euo pipefail

zip_path="$1"
shift || true

if ! command -v wslpath >/dev/null 2>&1; then
  echo "dev_windows.sh requires WSL (wslpath not found)" >&2
  exit 1
fi

local_appdata="$(cmd.exe /c "echo %LOCALAPPDATA%" 2>/dev/null | tr -d '\r\n')"
if [ -z "$local_appdata" ]; then
  echo "could not resolve %LOCALAPPDATA% via cmd.exe" >&2
  exit 1
fi

stage_dir="$(wslpath -u "$local_appdata")/blitz-dev"
tray_was_running=0
if tasklist.exe /FI "IMAGENAME eq blitz-tray.exe" 2>/dev/null | grep -qi "blitz-tray.exe"; then
  tray_was_running=1
fi
# Stop any running staged processes so Windows releases file locks on the .exe files.
taskkill.exe /F /IM Blitz.exe >/dev/null 2>&1 || true
taskkill.exe /F /IM blitz-tray.exe >/dev/null 2>&1 || true
taskkill.exe /F /IM blitzd.exe >/dev/null 2>&1 || true
rm -rf "$stage_dir"
mkdir -p "$stage_dir"

if command -v unzip >/dev/null 2>&1; then
  unzip -q -o "$zip_path" -d "$stage_dir"
else
  win_zip="$(wslpath -w "$zip_path")"
  win_stage="$(wslpath -w "$stage_dir")"
  powershell.exe -NoProfile -Command "Expand-Archive -LiteralPath '$win_zip' -DestinationPath '$win_stage' -Force"
fi

if [ "$tray_was_running" -eq 1 ] && [ -x "$stage_dir/Blitz/resources/app/bin/blitz-tray.exe" ]; then
  "$stage_dir/Blitz/resources/app/bin/blitz-tray.exe" >/dev/null 2>&1 &
fi

exec "$stage_dir/Blitz/Blitz.exe" "$@"
