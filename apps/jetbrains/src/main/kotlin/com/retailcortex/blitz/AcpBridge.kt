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

import java.io.Closeable
import java.nio.file.Path

/**
 * Thin process bridge for `blitz acp` (.agents/specs/014 JB-02).
 * Allows JetBrains IDEs to invoke Blitz's Agent Client Protocol (ACP) stdio server
 * anchored to the project directory and `BLITZ_SOCKET` without duplicating engine logic.
 */
class AcpBridge(
    private val workspaceDir: Path,
    private val socketPath: Path,
    private val blitzBinary: String = "blitz",
) : Closeable {
    private var process: Process? = null

    /** Builds the command line and environment used to launch `blitz acp`. */
    fun createProcessBuilder(): ProcessBuilder {
        return ProcessBuilder(listOf(blitzBinary, "acp")).apply {
            directory(workspaceDir.toFile())
            environment()["BLITZ_SOCKET"] = socketPath.toString()
            redirectErrorStream(false)
        }
    }

    /** Starts the `blitz acp` subprocess if not already running and returns its handle. */
    @Synchronized
    fun start(): Process {
        val current = process
        if (current != null && current.isAlive) return current
        val started = createProcessBuilder().start()
        process = started
        return started
    }

    /** Reports whether the underlying `blitz acp` subprocess is alive. */
    @Synchronized
    fun isRunning(): Boolean = process?.isAlive == true

    @Synchronized
    override fun close() {
        process?.destroy()
        process = null
    }
}
