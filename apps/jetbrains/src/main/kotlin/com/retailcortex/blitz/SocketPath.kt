/*
 * Copyright 2026 Retail Cortex
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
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
