/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

package com.retailcortex.blitz

import org.junit.jupiter.api.Assertions.assertEquals
import org.junit.jupiter.api.Assertions.assertNull
import org.junit.jupiter.api.Test
import java.nio.file.Path

/** Unit tests for [ComposeFormatter] (.agents/specs/014 JB-02). */
class ComposeFormatterTest {
    @Test
    fun `returns workspace-relative path and rejects files outside workspace`() {
        val root = Path.of("/w/app")
        assertEquals("src/Main.kt", ComposeFormatter.inWorkspace(root, Path.of("/w/app/src/Main.kt")))
        assertNull(ComposeFormatter.inWorkspace(root, Path.of("/w/app")))
        assertNull(ComposeFormatter.inWorkspace(root, Path.of("/w/other/Main.kt")))
        assertNull(ComposeFormatter.inWorkspace(root, Path.of("/w/app/../other/Main.kt")))
    }

    @Test
    fun `formats single-line and multi-line selections and escapes embedded fences`() {
        assertEquals(
            "`src/App.kt` line 4:\n```kt\nval x = 1\n```",
            ComposeFormatter.selectionText("src/App.kt", 4, 4, "kt", "val x = 1\n"),
        )
        assertEquals(
            "`README.md` lines 2\u20135:\n````md\n```sh\necho hi\n```\n````",
            ComposeFormatter.selectionText("README.md", 2, 5, "md", "```sh\necho hi\n```"),
        )
    }
}
