/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

package com.retailcortex.blitz

import com.intellij.openapi.application.ApplicationManager
import com.intellij.openapi.components.PersistentStateComponent
import com.intellij.openapi.components.State
import com.intellij.openapi.components.Storage

/**
 * Application-level persisted settings for the Blitz JetBrains plugin (.agents/specs/014 JB-02).
 */
@State(name = "BlitzSettings", storages = [Storage("blitz.xml")])
class BlitzSettings : PersistentStateComponent<BlitzSettings.State> {
    /** Persisted configuration fields (blank means auto-detect). */
    data class State(
        var socketPath: String = "",
        var blitzBinary: String = "",
    )

    private var state = State()

    override fun getState(): State = state

    override fun loadState(state: State) {
        this.state = state
    }

    companion object {
        fun getInstance(): BlitzSettings =
            ApplicationManager.getApplication().getService(BlitzSettings::class.java)
    }
}
