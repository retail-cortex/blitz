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
import org.junit.jupiter.api.Assertions.assertTrue
import org.junit.jupiter.api.Test

/** Unit tests for [PageHtml] (.agents/specs/014 JB-01, JB-02). */
class PageHtmlTest {
    private val index = """
        <!doctype html>
        <html lang="en">
          <head>
            <meta charset="UTF-8" />
            <script type="module" crossorigin src="./assets/index-abc.js"></script>
            <link rel="stylesheet" crossorigin href="./assets/index-def.css">
          </head>
          <body><div id="root"></div></body>
        </html>
    """.trimIndent()

    @Test
    fun `rewrites assets, injects blitzEditor with jetbrains host and nonce CSP`() {
        val html = PageHtml.render(
            indexHtml = index,
            config = HostProtocol.PanelConfig(
                dir = "/w/app",
                api = "http://127.0.0.1:4321",
                token = "t</script>",
                host = "jetbrains",
                theme = "dark",
            ),
            cspSource = "'self'",
            assetUrl = { "/$it" },
            bridgeScript = "window.blitzJetBrains={postMessage:function(p){}};",
            nonce = "N0NCE",
        )

        assertTrue(html.contains("""src="/assets/index-abc.js""""))
        assertTrue(html.contains("""href="/assets/index-def.css""""))
        assertTrue(html.indexOf("window.blitzEditor") < html.indexOf("index-abc.js"))
        assertTrue(html.contains("window.blitzJetBrains="))
        assertTrue(html.contains(""""token":"t\u003c/script\u003e""""))
        assertFalse(html.contains("t</script>"))
        assertTrue(html.contains("script-src 'nonce-N0NCE' 'self'"))
        assertTrue(html.contains("connect-src http://127.0.0.1:4321"))
        assertTrue(html.contains("""<body class="jetbrains-dark" data-jetbrains-theme="dark">"""))
        assertEquals(2, Regex("""<script nonce="N0NCE"""").findAll(html).count())
    }
}
