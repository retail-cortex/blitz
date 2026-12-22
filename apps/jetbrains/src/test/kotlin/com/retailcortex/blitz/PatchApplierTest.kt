/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

package com.retailcortex.blitz

import org.junit.jupiter.api.Assertions.assertEquals
import org.junit.jupiter.api.Assertions.assertNull
import org.junit.jupiter.api.Assertions.assertThrows
import org.junit.jupiter.api.Test

/** Unit tests for [PatchApplier] (.agents/specs/014 JB-02). */
class PatchApplierTest {
    @Test
    fun `parses and applies unified diff hunks including shifted line numbers`() {
        val diff = """
            --- a/src/Hello.kt
            +++ b/src/Hello.kt
            @@ -1,3 +1,3 @@
             fun hello() {
            -    println("old")
            +    println("new")
             }
        """.trimIndent()

        val patches = PatchApplier.parsePatch(diff)
        assertEquals(1, patches.size)
        assertEquals("src/Hello.kt", patches[0].oldPath)
        assertEquals("src/Hello.kt", patches[0].newPath)

        val shiftedOriginal = "// header\n// comment\nfun hello() {\n    println(\"old\")\n}\n"
        val applied = PatchApplier.applyPatch(shiftedOriginal, patches[0])
        assertEquals("// header\n// comment\nfun hello() {\n    println(\"new\")\n}\n", applied)
    }

    @Test
    fun `handles new file creation and file deletion headers`() {
        val diff = """
            --- /dev/null
            +++ b/new.txt
            @@ -0,0 +1,2 @@
            +first
            +second
            --- a/old.txt
            +++ /dev/null
            @@ -1,1 +0,0 @@
            -gone
        """.trimIndent()

        val patches = PatchApplier.parsePatch(diff)
        assertEquals(2, patches.size)
        assertNull(patches[0].oldPath)
        assertEquals("new.txt", patches[0].newPath)
        assertEquals("first\nsecond\n", PatchApplier.applyPatch("", patches[0]))
        assertEquals("old.txt", patches[1].oldPath)
        assertNull(patches[1].newPath)
    }

    @Test
    fun `throws when hunk context no longer matches`() {
        val diff = """
            --- a/x.txt
            +++ b/x.txt
            @@ -1,2 +1,2 @@
            -missing
            +replacement
        """.trimIndent()
        val patch = PatchApplier.parsePatch(diff).single()
        assertThrows(IllegalStateException::class.java) {
            PatchApplier.applyPatch("completely different\n", patch)
        }
    }
}
