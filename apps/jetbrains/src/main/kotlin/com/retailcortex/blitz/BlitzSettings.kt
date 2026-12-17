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
