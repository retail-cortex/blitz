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

import java.security.SecureRandom
import java.util.Base64

/**
 * Rewrites the built `apps/desktop/web/dist/index.html` for JCEF hosting with a strict
 * Content-Security-Policy and `window.blitzEditor` bootstrap config (.agents/specs/014 JB-01, JB-02).
 * Mirrors apps/vscode/src/page.ts.
 */
object PageHtml {
    private val random = SecureRandom()
    private val assetPattern = Regex("""(src|href)="\.?/?(assets/[^"]+)"""")

    /** Generates a 128-bit base64 CSP nonce. */
    fun newNonce(): String {
        val bytes = ByteArray(16)
        random.nextBytes(bytes)
        return Base64.getEncoder().encodeToString(bytes)
    }

    /**
     * Injects CSP headers, `window.blitzEditor`, and initial JetBrains theme classes into
     * [indexHtml], rewriting relative `assets/...` references through [assetUrl].
     */
    fun render(
        indexHtml: String,
        config: HostProtocol.PanelConfig,
        cspSource: String = "'self'",
        assetUrl: (String) -> String = { "/$it" },
        bridgeScript: String? = null,
        nonce: String = newNonce(),
    ): String {
        val csp = listOf(
            "default-src 'none'",
            "script-src 'nonce-$nonce' $cspSource",
            "style-src $cspSource 'unsafe-inline'",
            "img-src $cspSource data: blob:",
            "font-src $cspSource data:",
            "worker-src $cspSource blob:",
            "connect-src ${config.api}",
        ).joinToString("; ")

        var html = assetPattern.replace(indexHtml) { match ->
            val attr = match.groupValues[1]
            val path = match.groupValues[2]
            """$attr="${assetUrl(path)}""""
        }
        html = html.replace("<script ", """<script nonce="$nonce" """)

        val headBlock = buildString {
            append("""<meta http-equiv="Content-Security-Policy" content="$csp">""")
            append('\n')
            append("""<script nonce="$nonce">window.blitzEditor = ${HostProtocol.encodeConfig(config)};""")
            if (!bridgeScript.isNullOrBlank()) {
                append('\n')
                append(bridgeScript)
            }
            append("</script>")
        }
        html = html.replaceFirst("<head>", "<head>\n$headBlock")

        val themeClass = if (config.theme == "dark") "jetbrains-dark" else "jetbrains-light"
        return html.replaceFirst(
            "<body>",
            """<body class="$themeClass" data-jetbrains-theme="${config.theme}">""",
        )
    }

    /** Renders a minimal sandboxed notice page when the web bundle or workspace is unavailable. */
    fun notice(message: String, dark: Boolean): String {
        val escaped = message
            .replace("&", "&amp;")
            .replace("<", "&lt;")
            .replace(">", "&gt;")
        val bg = if (dark) "#1e1f22" else "#ffffff"
        val fg = if (dark) "#dfe1e5" else "#1f2328"
        return """<!doctype html><html><head><meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'"></head><body style="margin:0;padding:16px;font-family:system-ui,sans-serif;background:$bg;color:$fg"><p>$escaped</p></body></html>"""
    }
}
