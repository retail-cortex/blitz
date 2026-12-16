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

import org.junit.jupiter.api.Assertions.assertEquals
import org.junit.jupiter.api.Assertions.assertFalse
import org.junit.jupiter.api.Test
import java.nio.file.Path

/** Unit tests for [AcpBridge] (.agents/specs/014 JB-02). */
class AcpBridgeTest {
    @Test
    fun `configures blitz acp subprocess command, working directory, and BLITZ_SOCKET`() {
        val workspace = Path.of("/w/project")
        val socket = Path.of("/home/alice/.blitz/run/blitz.sock")
        val bridge = AcpBridge(workspace, socket, blitzBinary = "/usr/local/bin/blitz")

        val pb = bridge.createProcessBuilder()
        assertEquals(listOf("/usr/local/bin/blitz", "acp"), pb.command())
        assertEquals(workspace.toFile(), pb.directory())
        assertEquals(socket.toString(), pb.environment()["BLITZ_SOCKET"])
        assertFalse(bridge.isRunning())
    }
}
