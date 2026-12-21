/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

package com.retailcortex.blitz

import com.intellij.openapi.options.SearchableConfigurable
import com.intellij.ui.components.JBLabel
import com.intellij.ui.components.JBTextField
import com.intellij.util.ui.FormBuilder
import javax.swing.JComponent
import javax.swing.JPanel

/**
 * Settings page under Tools -> Blitz (.agents/specs/014 JB-02).
 */
class BlitzSettingsConfigurable : SearchableConfigurable {
    private var socketField: JBTextField? = null
    private var binaryField: JBTextField? = null
    private var panel: JPanel? = null

    override fun getId(): String = "com.retailcortex.blitz.settings"

    override fun getDisplayName(): String = "Blitz"

    override fun createComponent(): JComponent {
        val socket = JBTextField().apply {
            emptyText.text = "Auto (~/.blitz/run/blitz.sock or \$BLITZ_SOCKET)"
        }
        val binary = JBTextField().apply {
            emptyText.text = "Auto (blitz on PATH or \$BLITZ_BIN)"
        }
        socketField = socket
        binaryField = binary
        reset()
        panel = FormBuilder.createFormBuilder()
            .addLabeledComponent(JBLabel("blitzd socket path:"), socket, 1, false)
            .addLabeledComponent(JBLabel("blitz CLI binary (ACP):"), binary, 1, false)
            .addComponentFillVertically(JPanel(), 0)
            .panel
        return panel!!
    }

    override fun isModified(): Boolean {
        val s = BlitzSettings.getInstance().state
        return socketField?.text.orEmpty().trim() != s.socketPath ||
            binaryField?.text.orEmpty().trim() != s.blitzBinary
    }

    override fun apply() {
        val s = BlitzSettings.getInstance().state
        s.socketPath = socketField?.text.orEmpty().trim()
        s.blitzBinary = binaryField?.text.orEmpty().trim()
    }

    override fun reset() {
        val s = BlitzSettings.getInstance().state
        socketField?.text = s.socketPath
        binaryField?.text = s.blitzBinary
    }

    override fun disposeUIResources() {
        socketField = null
        binaryField = null
        panel = null
    }
}
