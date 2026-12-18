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

import com.intellij.openapi.Disposable
import com.intellij.openapi.project.Project
import com.intellij.openapi.wm.ToolWindowManager
import java.nio.file.Path

/**
 * Project-scoped coordinator holding the active [BlitzToolWindowPanel] and optional
 * [AcpBridge] (.agents/specs/014 JB-02).
 */
class BlitzProjectService(private val project: Project) : Disposable {
    @Volatile
    private var panel: BlitzToolWindowPanel? = null

    @Volatile
    private var acpBridge: AcpBridge? = null

    /** Registers the active tool window panel when created. */
    fun attachPanel(toolWindowPanel: BlitzToolWindowPanel) {
        panel = toolWindowPanel
    }

    /** Detaches the tool window panel on disposal. */
    fun detachPanel(toolWindowPanel: BlitzToolWindowPanel) {
        if (panel === toolWindowPanel) {
            panel = null
        }
    }

    /** Focuses the Blitz tool window and delivers [message] to the embedded web UI. */
    fun postToChat(message: HostProtocol.ToPage) {
        val toolWindow = ToolWindowManager.getInstance(project).getToolWindow(TOOL_WINDOW_ID)
        toolWindow?.activate {
            panel?.postToPage(message)
        } ?: panel?.postToPage(message)
    }

    /** Returns or creates a project-scoped `blitz acp` process bridge. */
    @Synchronized
    fun getAcpBridge(): AcpBridge? {
        val basePath = project.basePath ?: return null
        val existing = acpBridge
        if (existing != null) return existing
        val settings = BlitzSettings.getInstance().state
        val created = AcpBridge(
            workspaceDir = Path.of(basePath),
            socketPath = SocketPath.resolveSocket(settings.socketPath),
            blitzBinary = SocketPath.resolveBlitzBinary(settings.blitzBinary),
        )
        acpBridge = created
        return created
    }

    override fun dispose() {
        panel = null
        acpBridge?.close()
        acpBridge = null
    }

    companion object {
        const val TOOL_WINDOW_ID = "Blitz"

        fun getInstance(project: Project): BlitzProjectService =
            project.getService(BlitzProjectService::class.java)
    }
}
