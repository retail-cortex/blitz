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

import com.intellij.notification.NotificationGroupManager
import com.intellij.notification.NotificationType
import com.intellij.openapi.actionSystem.ActionUpdateThread
import com.intellij.openapi.actionSystem.AnAction
import com.intellij.openapi.actionSystem.AnActionEvent
import com.intellij.openapi.actionSystem.CommonDataKeys
import com.intellij.openapi.project.DumbAware
import com.intellij.openapi.wm.ToolWindowManager
import java.nio.file.Path

/** Focuses the Blitz tool window (.agents/specs/014 JB-02). */
class OpenChatAction : AnAction(), DumbAware {
    override fun getActionUpdateThread(): ActionUpdateThread = ActionUpdateThread.BGT

    override fun actionPerformed(e: AnActionEvent) {
        val project = e.project ?: return
        ToolWindowManager.getInstance(project).getToolWindow(BlitzProjectService.TOOL_WINDOW_ID)?.activate(null)
    }
}

/** Sends the active editor selection (or current file if empty) to Blitz's composer (.agents/specs/014 JB-02). */
class AddSelectionToChatAction : AnAction(), DumbAware {
    override fun getActionUpdateThread(): ActionUpdateThread = ActionUpdateThread.BGT

    override fun update(e: AnActionEvent) {
        e.presentation.isEnabledAndVisible = e.project != null && e.getData(CommonDataKeys.EDITOR) != null
    }

    override fun actionPerformed(e: AnActionEvent) {
        val project = e.project ?: return
        val editor = e.getData(CommonDataKeys.EDITOR) ?: return
        val vFile = e.getData(CommonDataKeys.VIRTUAL_FILE) ?: return
        val basePath = project.basePath ?: return

        val rel = ComposeFormatter.inWorkspace(Path.of(basePath), Path.of(vFile.path))
        if (rel == null) {
            notifyOutsideWorkspace(project, vFile.path, basePath)
            return
        }
        val selection = editor.selectionModel
        val selected = selection.selectedText
        if (selected.isNullOrEmpty()) {
            BlitzProjectService.getInstance(project).postToChat(HostProtocol.ToPage.AddToContext(rel))
            return
        }
        val doc = editor.document
        val startLine = doc.getLineNumber(selection.selectionStart) + 1
        val endOffset = selection.selectionEnd
        val rawEndLine = doc.getLineNumber(endOffset)
        val endCol = endOffset - doc.getLineStartOffset(rawEndLine)
        val endLine = rawEndLine + if (endCol == 0 && rawEndLine > startLine - 1) 0 else 1
        val language = vFile.extension?.lowercase().orEmpty()
        val text = ComposeFormatter.selectionText(rel, startLine, endLine, language, selected)
        BlitzProjectService.getInstance(project).postToChat(HostProtocol.ToPage.Compose(text))
    }
}

/** Mentions the active editor or Project View file in Blitz's composer (.agents/specs/014 JB-02). */
class AddFileToChatAction : AnAction(), DumbAware {
    override fun getActionUpdateThread(): ActionUpdateThread = ActionUpdateThread.BGT

    override fun update(e: AnActionEvent) {
        val vFile = e.getData(CommonDataKeys.VIRTUAL_FILE)
        e.presentation.isEnabledAndVisible = e.project != null && vFile != null && !vFile.isDirectory
    }

    override fun actionPerformed(e: AnActionEvent) {
        val project = e.project ?: return
        val vFile = e.getData(CommonDataKeys.VIRTUAL_FILE) ?: return
        if (vFile.isDirectory) return
        val basePath = project.basePath ?: return

        val rel = ComposeFormatter.inWorkspace(Path.of(basePath), Path.of(vFile.path))
        if (rel == null) {
            notifyOutsideWorkspace(project, vFile.path, basePath)
            return
        }
        BlitzProjectService.getInstance(project).postToChat(HostProtocol.ToPage.AddToContext(rel))
    }
}

private fun notifyOutsideWorkspace(project: com.intellij.openapi.project.Project, filePath: String, basePath: String) {
    NotificationGroupManager.getInstance()
        .getNotificationGroup("Blitz Notifications")
        .createNotification(
            "Blitz",
            "$filePath isn't in the workspace Blitz works in ($basePath).",
            NotificationType.WARNING,
        )
        .notify(project)
}
