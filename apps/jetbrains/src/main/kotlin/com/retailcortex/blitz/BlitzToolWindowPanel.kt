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

import com.intellij.diff.DiffContentFactory
import com.intellij.diff.DiffManager
import com.intellij.diff.requests.SimpleDiffRequest
import com.intellij.ide.ui.LafManagerListener
import com.intellij.notification.NotificationGroupManager
import com.intellij.notification.NotificationType
import com.intellij.openapi.Disposable
import com.intellij.openapi.application.ApplicationManager
import com.intellij.openapi.fileEditor.OpenFileDescriptor
import com.intellij.openapi.project.Project
import com.intellij.openapi.util.Disposer
import com.intellij.openapi.vfs.LocalFileSystem
import com.intellij.ui.JBColor
import com.intellij.ui.components.JBLabel
import com.intellij.ui.jcef.JBCefApp
import com.intellij.ui.jcef.JBCefBrowser
import com.intellij.ui.jcef.JBCefBrowserBase
import com.intellij.ui.jcef.JBCefJSQuery
import java.awt.BorderLayout
import java.nio.file.Files
import java.nio.file.Path
import javax.swing.JPanel
import javax.swing.SwingConstants

/**
 * JCEF tool window panel hosting the shared `apps/desktop/web` bundle (.agents/specs/014 JB-01, JB-02).
 * Connects the web UI to `blitzd` via [BlitzProxyServer] and bridges IDE actions, navigation,
 * native diff views, and Look & Feel theme updates without duplicating engine logic.
 */
class BlitzToolWindowPanel(
    private val project: Project,
    private val bundle: WebBundleSource = WebBundleSource.default(),
) : JPanel(BorderLayout()), Disposable {
    private val workspaceDir: String? = project.basePath
    private var browser: JBCefBrowser? = null
    private var jsQuery: JBCefJSQuery? = null
    private var proxy: BlitzProxyServer? = null

    private val queueLock = Any()
    private var ready = false
    private val pendingMessages = ArrayDeque<HostProtocol.ToPage>()

    init {
        when {
            workspaceDir.isNullOrBlank() -> addNotice("Open a project folder: Blitz works in a workspace.")
            !JBCefApp.isSupported() -> addNotice("JCEF is unavailable in this IDE runtime. Use a JetBrains Runtime with JCEF enabled.")
            else -> initBrowser(workspaceDir)
        }
        BlitzProjectService.getInstance(project).attachPanel(this)
    }

    private fun initBrowser(dir: String) {
        val cefBrowser = JBCefBrowser()
        val query = JBCefJSQuery.create(cefBrowser as JBCefBrowserBase)
        query.addHandler { payload ->
            handleFromPage(payload)
            null
        }

        val settings = BlitzSettings.getInstance().state
        val socket = SocketPath.resolveSocket(settings.socketPath)
        val isDark = { !JBColor.isBright() }
        val bridgeScript = {
            val inject = query.inject("payload")
            "window.blitzJetBrains={postMessage:function(payload){$inject},isDark:function(){return ${isDark()};}};"
        }

        val localProxy = BlitzProxyServer(
            socketPath = socket,
            workspaceDir = dir,
            bundle = bundle,
            initialDarkProvider = isDark,
            bridgeScriptProvider = bridgeScript,
        )

        browser = cefBrowser
        jsQuery = query
        proxy = localProxy
        Disposer.register(this, query)
        Disposer.register(this, cefBrowser)

        // Keep the web bundle synchronized when the user switches IntelliJ Look & Feel (JB-01).
        ApplicationManager.getApplication().messageBus.connect(this)
            .subscribe(LafManagerListener.TOPIC, LafManagerListener { syncTheme() })

        add(cefBrowser.component, BorderLayout.CENTER)
        cefBrowser.loadURL(localProxy.entryUrl)
    }

    private fun addNotice(message: String) {
        add(JBLabel(message, SwingConstants.CENTER), BorderLayout.CENTER)
    }

    /** Queues or immediately dispatches a [HostProtocol.ToPage] message to `host.ts`. */
    fun postToPage(message: HostProtocol.ToPage) {
        val sendNow: Boolean
        synchronized(queueLock) {
            if (ready && browser != null) {
                sendNow = true
            } else {
                pendingMessages.addLast(message)
                sendNow = false
            }
        }
        if (sendNow) {
            dispatchToPage(message)
        }
    }

    private fun dispatchToPage(message: HostProtocol.ToPage) {
        val cef = browser?.cefBrowser ?: return
        val json = HostProtocol.encodeToPage(message)
        cef.executeJavaScript("window.postMessage($json, '*');", cef.url, 0)
    }

    private fun syncTheme() {
        val cef = browser?.cefBrowser ?: return
        val dark = !JBColor.isBright()
        cef.executeJavaScript(HostProtocol.themeUpdateScript(dark), cef.url, 0)
    }

    private fun handleFromPage(payload: String) {
        val message = HostProtocol.parseFromPage(payload) ?: return
        when (message) {
            HostProtocol.FromPage.Ready -> flushPending()
            is HostProtocol.FromPage.Open -> openFile(message)
            is HostProtocol.FromPage.Diff -> showDiff(message)
            is HostProtocol.FromPage.Notify -> showNotification(message.title, message.body, NotificationType.INFORMATION)
        }
    }

    private fun flushPending() {
        val toSend: List<HostProtocol.ToPage>
        synchronized(queueLock) {
            ready = true
            toSend = pendingMessages.toList()
            pendingMessages.clear()
        }
        toSend.forEach(::dispatchToPage)
    }

    private fun openFile(msg: HostProtocol.FromPage.Open) {
        val dir = workspaceDir ?: return
        val targetPath = Path.of(msg.path).let { if (it.isAbsolute) it else Path.of(dir).resolve(it) }.normalize()
        ApplicationManager.getApplication().invokeLater {
            val vFile = LocalFileSystem.getInstance().refreshAndFindFileByNioFile(targetPath) ?: return@invokeLater
            val line = ((msg.line ?: 1) - 1).coerceAtLeast(0)
            val column = ((msg.column ?: 1) - 1).coerceAtLeast(0)
            OpenFileDescriptor(project, vFile, line, column).navigate(true)
        }
    }

    private fun showDiff(msg: HostProtocol.FromPage.Diff) {
        val dir = workspaceDir ?: return
        val patches = PatchApplier.parsePatch(msg.diff)
        if (patches.isEmpty()) return
        ApplicationManager.getApplication().invokeLater {
            val contentFactory = DiffContentFactory.getInstance()
            for (patch in patches) {
                val relPath = patch.newPath ?: patch.oldPath ?: continue
                val filePath = Path.of(dir).resolve(relPath).normalize()
                val existingText = if (patch.oldPath != null && Files.isRegularFile(filePath)) {
                    Files.readString(filePath)
                } else {
                    ""
                }
                val proposedText = try {
                    if (patch.newPath != null) PatchApplier.applyPatch(existingText, patch) else ""
                } catch (e: IllegalStateException) {
                    showNotification("Blitz Diff", "$relPath: ${e.message}", NotificationType.WARNING)
                    continue
                }
                val existingVFile = LocalFileSystem.getInstance().refreshAndFindFileByNioFile(filePath)
                val left = if (patch.oldPath != null && existingVFile != null) {
                    contentFactory.create(project, existingVFile)
                } else {
                    contentFactory.create(project, existingText)
                }
                val right = contentFactory.create(project, proposedText, existingVFile?.fileType)
                val title = "$relPath \u2194 proposed by Blitz"
                val request = SimpleDiffRequest(title, left, right, "Current", "Proposed by Blitz")
                DiffManager.getInstance().showDiff(project, request)
            }
        }
    }

    private fun showNotification(title: String, body: String, type: NotificationType) {
        ApplicationManager.getApplication().invokeLater {
            NotificationGroupManager.getInstance()
                .getNotificationGroup("Blitz Notifications")
                .createNotification(title, body, type)
                .notify(project)
        }
    }

    override fun dispose() {
        BlitzProjectService.getInstance(project).detachPanel(this)
        proxy?.close()
        proxy = null
        jsQuery = null
        browser = null
    }
}
