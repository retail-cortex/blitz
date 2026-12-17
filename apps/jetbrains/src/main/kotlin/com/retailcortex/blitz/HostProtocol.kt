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

/**
 * Typed bridge protocol shared with `apps/desktop/web/src/host.ts` (.agents/specs/014 JB-01, JB-02).
 * Keeps serialization and parsing self-contained without third-party JSON dependencies.
 */
object HostProtocol {
    /** Bootstrap configuration injected as `window.blitzEditor` before the web bundle runs. */
    data class PanelConfig(
        val dir: String,
        val api: String,
        val token: String,
        val host: String = "jetbrains",
        val theme: String = "dark",
    )

    /** Messages sent from the web bundle (`ToEditor` in host.ts) via `JBCefJSQuery`. */
    sealed interface FromPage {
        data object Ready : FromPage
        data class Open(val path: String, val line: Int?, val column: Int?) : FromPage
        data class Diff(val diff: String, val title: String) : FromPage
        data class Notify(val title: String, val body: String) : FromPage
    }

    /** Messages sent from the JetBrains plugin to the web bundle (`FromEditor` in host.ts). */
    sealed interface ToPage {
        data class Compose(val text: String) : ToPage
        data class AddToContext(val path: String) : ToPage
    }

    /** Encodes a string as a JSON literal, also escaping HTML-sensitive characters for `<script>`. */
    fun jsonString(value: String, escapeHtml: Boolean = false): String {
        val sb = StringBuilder(value.length + 2)
        sb.append('"')
        for (ch in value) {
            when (ch) {
                '"' -> sb.append("\\\"")
                '\\' -> sb.append("\\\\")
                '\b' -> sb.append("\\b")
                '\u000C' -> sb.append("\\f")
                '\n' -> sb.append("\\n")
                '\r' -> sb.append("\\r")
                '\t' -> sb.append("\\t")
                '<' -> if (escapeHtml) sb.append("\\u003c") else sb.append(ch)
                '>' -> if (escapeHtml) sb.append("\\u003e") else sb.append(ch)
                '&' -> if (escapeHtml) sb.append("\\u0026") else sb.append(ch)
                else -> if (ch.code < 0x20) {
                    sb.append(String.format("\\u%04x", ch.code))
                } else {
                    sb.append(ch)
                }
            }
        }
        sb.append('"')
        return sb.toString()
    }

    /** Serializes [PanelConfig] for inline `<script>` injection as `window.blitzEditor`. */
    fun encodeConfig(config: PanelConfig): String {
        return "{" +
            "\"dir\":${jsonString(config.dir, escapeHtml = true)}," +
            "\"api\":${jsonString(config.api, escapeHtml = true)}," +
            "\"token\":${jsonString(config.token, escapeHtml = true)}," +
            "\"host\":${jsonString(config.host, escapeHtml = true)}," +
            "\"theme\":${jsonString(config.theme, escapeHtml = true)}" +
            "}"
    }

    /** Serializes a [ToPage] message to JSON for `window.postMessage(..., "*")`. */
    fun encodeToPage(msg: ToPage): String = when (msg) {
        is ToPage.Compose -> "{\"type\":\"compose\",\"text\":${jsonString(msg.text)}}"
        is ToPage.AddToContext -> "{\"type\":\"addToContext\",\"path\":${jsonString(msg.path)}}"
    }

    /** Generates the JS snippet that updates the JCEF document theme and notifies `host.ts`. */
    fun themeUpdateScript(dark: Boolean): String {
        val addClass = if (dark) "jetbrains-dark" else "jetbrains-light"
        val removeClass = if (dark) "jetbrains-light" else "jetbrains-dark"
        val themeAttr = if (dark) "dark" else "light"
        return buildString {
            append("(function(){")
            append("if(document.body){")
            append("document.body.classList.remove('$removeClass');")
            append("document.body.classList.add('$addClass');")
            append("document.body.dataset.jetbrainsTheme='$themeAttr';")
            append("}")
            append("if(window.blitzJetBrains){window.blitzJetBrains.isDark=function(){return $dark;};}")
            append("window.postMessage({type:'theme',dark:$dark},'*');")
            append("})();")
        }
    }

    /** Parses a JSON payload sent by the web bundle (`ToEditor`), returning `null` if invalid. */
    fun parseFromPage(json: String): FromPage? {
        val fields = parseFlatObject(json) ?: return null
        return when (fields["type"] as? String) {
            "ready" -> FromPage.Ready
            "open" -> {
                val path = fields["path"] as? String ?: return null
                val line = (fields["line"] as? Number)?.toInt()
                val col = (fields["column"] as? Number)?.toInt()
                FromPage.Open(path, line, col)
            }
            "diff" -> {
                val diff = fields["diff"] as? String ?: return null
                val title = fields["title"] as? String ?: ""
                FromPage.Diff(diff, title)
            }
            "notify" -> {
                val title = fields["title"] as? String ?: return null
                val body = fields["body"] as? String ?: ""
                FromPage.Notify(title, body)
            }
            else -> null
        }
    }

    private fun parseFlatObject(src: String): Map<String, Any?>? {
        val parser = JsonScanner(src)
        return parser.parseObject()
    }

    private class JsonScanner(private val s: String) {
        private var pos = 0

        fun parseObject(): Map<String, Any?>? {
            skipWs()
            if (!consume('{')) return null
            val out = LinkedHashMap<String, Any?>()
            skipWs()
            if (consume('}')) return out
            while (pos < s.length) {
                skipWs()
                val key = readString() ?: return null
                skipWs()
                if (!consume(':')) return null
                skipWs()
                val value = readValue() ?: return null
                out[key] = if (value === NULL_SENTINEL) null else value
                skipWs()
                when {
                    consume(',') -> continue
                    consume('}') -> return out
                    else -> return null
                }
            }
            return null
        }

        private fun readValue(): Any? {
            if (pos >= s.length) return null
            return when (s[pos]) {
                '"' -> readString()
                't' -> if (s.startsWith("true", pos)) { pos += 4; true } else null
                'f' -> if (s.startsWith("false", pos)) { pos += 5; false } else null
                'n' -> if (s.startsWith("null", pos)) { pos += 4; NULL_SENTINEL } else null
                '-', in '0'..'9' -> readNumber()
                else -> null
            }
        }

        private fun readString(): String? {
            if (!consume('"')) return null
            val sb = StringBuilder()
            while (pos < s.length) {
                val c = s[pos++]
                if (c == '"') return sb.toString()
                if (c != '\\') {
                    sb.append(c)
                    continue
                }
                if (pos >= s.length) return null
                when (val esc = s[pos++]) {
                    '"', '\\', '/' -> sb.append(esc)
                    'b' -> sb.append('\b')
                    'f' -> sb.append('\u000C')
                    'n' -> sb.append('\n')
                    'r' -> sb.append('\r')
                    't' -> sb.append('\t')
                    'u' -> {
                        if (pos + 4 > s.length) return null
                        val code = s.substring(pos, pos + 4).toIntOrNull(16) ?: return null
                        sb.append(code.toChar())
                        pos += 4
                    }
                    else -> return null
                }
            }
            return null
        }

        private fun readNumber(): Number? {
            val start = pos
            if (pos < s.length && s[pos] == '-') pos++
            while (pos < s.length && s[pos] in '0'..'9') pos++
            var isFloat = false
            if (pos < s.length && s[pos] == '.') {
                isFloat = true
                pos++
                while (pos < s.length && s[pos] in '0'..'9') pos++
            }
            if (pos < s.length && (s[pos] == 'e' || s[pos] == 'E')) {
                isFloat = true
                pos++
                if (pos < s.length && (s[pos] == '+' || s[pos] == '-')) pos++
                while (pos < s.length && s[pos] in '0'..'9') pos++
            }
            val token = s.substring(start, pos)
            return if (isFloat) token.toDoubleOrNull() else token.toLongOrNull()
        }

        private fun skipWs() {
            while (pos < s.length && s[pos].isWhitespace()) pos++
        }

        private fun consume(expected: Char): Boolean {
            if (pos < s.length && s[pos] == expected) {
                pos++
                return true
            }
            return false
        }

        companion object {
            private val NULL_SENTINEL = Any()
        }
    }
}
