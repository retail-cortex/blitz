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

/**
 * Parses unified diffs and applies hunks to file text so Blitz approvals can open
 * in IntelliJ's native side-by-side diff viewer (.agents/specs/014 JB-02).
 * Mirrors apps/vscode/src/patch.ts.
 */
object PatchApplier {
    private val hunkHeader = Regex("""^@@ -(\d+)(?:,\d+)? \+\d+(?:,\d+)? @@""")

    /** One file's portion of a unified diff. */
    data class FilePatch(
        val oldPath: String?,
        val newPath: String?,
        val hunks: List<Hunk>,
    )

    /** A single hunk with its 1-based starting line in the original file. */
    data class Hunk(
        val oldStart: Int,
        val lines: List<String>,
    )

    private fun parseHeaderPath(header: String): String? {
        val raw = header.substring(4).substringBefore('\t').trim()
        if (raw == "/dev/null") return null
        return raw.removePrefix("a/").removePrefix("b/")
    }

    /** Parses a unified diff string into per-file patches. */
    fun parsePatch(diff: String): List<FilePatch> {
        val out = mutableListOf<FilePatch>()
        var currentHunks: MutableList<Hunk>? = null
        var currentLines: MutableList<String>? = null
        val lines = diff.split("\n")
        var i = 0
        while (i < lines.size) {
            val line = lines[i]
            if (line.startsWith("--- ") && i + 1 < lines.size && lines[i + 1].startsWith("+++ ")) {
                val hunks = mutableListOf<Hunk>()
                out += FilePatch(
                    oldPath = parseHeaderPath(line),
                    newPath = parseHeaderPath(lines[i + 1]),
                    hunks = hunks,
                )
                currentHunks = hunks
                currentLines = null
                i += 2
                continue
            }
            val match = hunkHeader.find(line)
            if (match != null && currentHunks != null) {
                val hunkLines = mutableListOf<String>()
                currentHunks += Hunk(match.groupValues[1].toInt(), hunkLines)
                currentLines = hunkLines
                i++
                continue
            }
            if (currentLines != null) {
                when {
                    line.startsWith(" ") || line.startsWith("+") || line.startsWith("-") -> currentLines += line
                    line.isEmpty() && i < lines.lastIndex -> currentLines += " "
                }
            }
            i++
        }
        return out
    }

    /**
     * Applies [patch] to [text], searching nearby lines when context has shifted.
     * Throws [IllegalStateException] if a hunk no longer matches the file.
     */
    fun applyPatch(text: String, patch: FilePatch): String {
        val src = if (text.isEmpty()) mutableListOf() else text.split("\n").toMutableList()
        val trailing = src.isNotEmpty() && src.last().isEmpty()
        if (trailing) src.removeAt(src.lastIndex)

        val out = mutableListOf<String>()
        var cursor = 0
        for (hunk in patch.hunks) {
            val before = hunk.lines.filterNot { it.startsWith("+") }.map { it.substring(1) }
            val after = hunk.lines.filterNot { it.startsWith("-") }.map { it.substring(1) }
            val want = maxOf(hunk.oldStart - 1, 0)
            val start = findBlock(src, before, want, cursor)
            if (start < 0) {
                throw IllegalStateException("a change at line ${hunk.oldStart} doesn't fit the file as it is now")
            }
            out.addAll(src.subList(cursor, start))
            out.addAll(after)
            cursor = start + before.size
        }
        out.addAll(src.subList(cursor, src.size))
        val suffix = if (trailing || (src.isEmpty() && out.isNotEmpty())) "\n" else ""
        return out.joinToString("\n") + suffix
    }

    private fun findBlock(src: List<String>, block: List<String>, want: Int, from: Int): Int {
        if (block.isEmpty()) return maxOf(minOf(want, src.size), from)
        fun fits(index: Int): Boolean {
            if (index < from || index + block.size > src.size) return false
            for (k in block.indices) {
                if (src[index + k] != block[k]) return false
            }
            return true
        }
        for (d in 0..src.size) {
            if (fits(want - d)) return want - d
            if (fits(want + d)) return want + d
        }
        return -1
    }
}
