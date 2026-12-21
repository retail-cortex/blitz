/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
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
