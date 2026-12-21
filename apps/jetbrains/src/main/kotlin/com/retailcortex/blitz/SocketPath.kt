/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

package com.retailcortex.blitz

import java.nio.file.Path

/**
 * Resolves the Blitz daemon Unix socket and CLI binary paths (.agents/specs/014 JB-02).
 * Mirrors apps/vscode/src/socket.ts: explicit setting -> environment variable -> default.
 */
object SocketPath {
    private const val DEFAULT_SOCKET = "~/.blitz/run/blitz.sock"

    /** Expands a leading `~` or `~/` to [home]. */
    fun expandHome(raw: String, home: String = System.getProperty("user.home")): String {
        return when {
            raw == "~" -> home
            raw.startsWith("~/") -> Path.of(home, raw.removePrefix("~/")).toString()
            else -> raw
        }
    }

    /** Returns the resolved `blitzd` Unix domain socket path. */
    fun resolveSocket(
        setting: String = "",
        env: Map<String, String> = System.getenv(),
        home: String = System.getProperty("user.home"),
    ): Path {
        val candidate = setting.trim().ifEmpty { env["BLITZ_SOCKET"].orEmpty().trim() }.ifEmpty { DEFAULT_SOCKET }
        return Path.of(expandHome(candidate, home))
    }

    /** Returns the resolved `blitz` CLI binary for `blitz acp` bridging. */
    fun resolveBlitzBinary(
        setting: String = "",
        env: Map<String, String> = System.getenv(),
        home: String = System.getProperty("user.home"),
    ): String {
        val candidate = setting.trim().ifEmpty { env["BLITZ_BIN"].orEmpty().trim() }.ifEmpty { "blitz" }
        return expandHome(candidate, home)
    }
}
