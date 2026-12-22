/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

package com.retailcortex.blitz

import java.nio.file.Path

/**
 * Formats editor context (workspace-relative paths and code selections) for the
 * Blitz web composer (.agents/specs/014 JB-02). Mirrors apps/vscode/src/compose.ts.
 */
object ComposeFormatter {
    /**
     * Returns [file]'s POSIX-style path relative to [workspaceDir], or `null` when
     * [file] is outside [workspaceDir] or equal to [workspaceDir].
     */
    fun inWorkspace(workspaceDir: Path, file: Path): String? {
        val root = workspaceDir.toAbsolutePath().normalize()
        val target = file.toAbsolutePath().normalize()
        if (target == root || !target.startsWith(root)) return null
        val rel = root.relativize(target).toString().replace('\\', '/')
        return rel.ifEmpty { null }
    }

    /** Formats a selected code range with line attribution and a safe Markdown fence. */
    fun selectionText(
        relativePath: String,
        fromLine: Int,
        toLine: Int,
        language: String,
        text: String,
    ): String {
        val where = if (fromLine == toLine) "line $fromLine" else "lines $fromLine\u2013$toLine"
        val fence = if (text.contains("```")) "````" else "```"
        val body = text.removeSuffix("\n")
        return "`$relativePath` $where:\n$fence$language\n$body\n$fence"
    }
}
