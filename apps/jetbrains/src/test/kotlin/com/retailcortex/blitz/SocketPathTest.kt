/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

package com.retailcortex.blitz

import org.junit.jupiter.api.Assertions.assertEquals
import org.junit.jupiter.api.Test
import java.nio.file.Path

/** Unit tests for [SocketPath] (.agents/specs/014 JB-02). */
class SocketPathTest {
    @Test
    fun `expands home directory prefixes`() {
        assertEquals("/home/alice", SocketPath.expandHome("~", "/home/alice"))
        assertEquals(Path.of("/home/alice/.blitz/run/blitz.sock").toString(), SocketPath.expandHome("~/.blitz/run/blitz.sock", "/home/alice"))
        assertEquals("/var/run/blitz.sock", SocketPath.expandHome("/var/run/blitz.sock", "/home/alice"))
    }

    @Test
    fun `resolves socket precedence setting over env over default`() {
        val home = "/home/alice"
        assertEquals(
            Path.of("/custom/blitz.sock"),
            SocketPath.resolveSocket("  /custom/blitz.sock  ", mapOf("BLITZ_SOCKET" to "/env/blitz.sock"), home),
        )
        assertEquals(
            Path.of("/env/blitz.sock"),
            SocketPath.resolveSocket("", mapOf("BLITZ_SOCKET" to "/env/blitz.sock"), home),
        )
        assertEquals(
            Path.of(home, ".blitz/run/blitz.sock"),
            SocketPath.resolveSocket("", emptyMap(), home),
        )
    }

    @Test
    fun `resolves blitz binary precedence setting over env over PATH default`() {
        val home = "/home/alice"
        assertEquals("/home/alice/bin/blitz", SocketPath.resolveBlitzBinary("~/bin/blitz", mapOf("BLITZ_BIN" to "/opt/blitz"), home))
        assertEquals("/opt/blitz", SocketPath.resolveBlitzBinary("", mapOf("BLITZ_BIN" to "/opt/blitz"), home))
        assertEquals("blitz", SocketPath.resolveBlitzBinary("", emptyMap(), home))
    }
}
