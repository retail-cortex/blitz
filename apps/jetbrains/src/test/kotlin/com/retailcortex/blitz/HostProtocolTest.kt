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

import org.junit.jupiter.api.Assertions.assertEquals
import org.junit.jupiter.api.Assertions.assertFalse
import org.junit.jupiter.api.Assertions.assertNull
import org.junit.jupiter.api.Assertions.assertTrue
import org.junit.jupiter.api.Test

/** Unit tests for [HostProtocol] shared with `apps/desktop/web/src/host.ts` (.agents/specs/014 JB-01, JB-02). */
class HostProtocolTest {
    @Test
    fun `parses valid FromPage messages and rejects invalid payloads`() {
        assertEquals(HostProtocol.FromPage.Ready, HostProtocol.parseFromPage("""{"type":"ready"}"""))
        assertEquals(
            HostProtocol.FromPage.Open("pkg/api/client.go", 42, 7),
            HostProtocol.parseFromPage("""{"type":"open","path":"pkg/api/client.go","line":42,"column":7}"""),
        )
        assertEquals(
            HostProtocol.FromPage.Diff("--- a/x\n+++ b/x\n", "Edit \"x\""),
            HostProtocol.parseFromPage("""{"type":"diff","diff":"--- a/x\n+++ b/x\n","title":"Edit \"x\""}"""),
        )
        assertEquals(
            HostProtocol.FromPage.Notify("Done", "Line 1\u0020ok"),
            HostProtocol.parseFromPage("""{"type":"notify","title":"Done","body":"Line 1\u0020ok"}"""),
        )
        assertNull(HostProtocol.parseFromPage("""{"type":"unknown"}"""))
        assertNull(HostProtocol.parseFromPage("""{"type":"open"}"""))
        assertNull(HostProtocol.parseFromPage("""not json"""))
    }

    @Test
    fun `encodes PanelConfig safely for script injection and ToPage messages`() {
        val cfg = HostProtocol.encodeConfig(
            HostProtocol.PanelConfig(
                dir = "/w/app",
                api = "http://127.0.0.1:4321",
                token = "t</script>&>",
                host = "jetbrains",
                theme = "dark",
            ),
        )
        assertTrue(cfg.contains("\"host\":\"jetbrains\""))
        assertTrue(cfg.contains("\"theme\":\"dark\""))
        assertTrue(cfg.contains("\"token\":\"t\\u003c/script\\u003e\\u0026\\u003e\""))
        assertFalse(cfg.contains("</script>"))

        assertEquals(
            """{"type":"compose","text":"hello\nworld"}""",
            HostProtocol.encodeToPage(HostProtocol.ToPage.Compose("hello\nworld")),
        )
        assertEquals(
            """{"type":"addToContext","path":"src/Main.kt"}""",
            HostProtocol.encodeToPage(HostProtocol.ToPage.AddToContext("src/Main.kt")),
        )
    }

    @Test
    fun `generates theme update script toggling jetbrains classes and posting theme message`() {
        val darkScript = HostProtocol.themeUpdateScript(dark = true)
        assertTrue(darkScript.contains("jetbrains-dark"))
        assertTrue(darkScript.contains("dark:true"))

        val lightScript = HostProtocol.themeUpdateScript(dark = false)
        assertTrue(lightScript.contains("jetbrains-light"))
        assertTrue(lightScript.contains("dark:false"))
    }
}
