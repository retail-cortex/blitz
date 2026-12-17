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

import com.sun.net.httpserver.HttpExchange
import com.sun.net.httpserver.HttpServer
import java.io.BufferedInputStream
import java.io.ByteArrayOutputStream
import java.io.Closeable
import java.io.IOException
import java.io.InputStream
import java.io.OutputStream
import java.net.InetAddress
import java.net.InetSocketAddress
import java.net.StandardProtocolFamily
import java.net.UnixDomainSocketAddress
import java.nio.channels.Channels
import java.nio.channels.SocketChannel
import java.nio.file.Path
import java.security.SecureRandom
import java.util.concurrent.Executors

/**
 * Local loopback HTTP server bridging the JetBrains JCEF panel to the `blitzd` Unix domain
 * socket over Connect RPC (`/blitz.v1.*`) and serving the shared `apps/desktop/web` bundle
 * (.agents/specs/014 JB-02). Mirrors apps/vscode/src/proxy.ts.
 */
class BlitzProxyServer(
    private val socketPath: Path,
    private val workspaceDir: String,
    private val bundle: WebBundleSource,
    private val initialDarkProvider: () -> Boolean = { true },
    private val bridgeScriptProvider: () -> String? = { null },
    val token: String = randomToken(),
) : Closeable {
    private val executor = Executors.newCachedThreadPool { r ->
        Thread(r, "blitz-proxy").apply { isDaemon = true }
    }
    private val server: HttpServer = HttpServer.create(InetSocketAddress(InetAddress.getByName("127.0.0.1"), 0), 0)

    /** Base URL (`http://127.0.0.1:<port>`) for Connect RPC and static assets. */
    val baseUrl: String
        get() = "http://127.0.0.1:${server.address.port}"

    /** Authenticated entry URL loaded by the JCEF browser. */
    val entryUrl: String
        get() = "$baseUrl/?panel=$token"

    init {
        server.createContext("/") { exchange -> handle(exchange) }
        server.executor = executor
        server.start()
    }

    override fun close() {
        server.stop(0)
        executor.shutdownNow()
    }

    private fun handle(exchange: HttpExchange) {
        try {
            val path = exchange.requestURI.rawPath ?: "/"
            val origin = exchange.requestHeaders.getFirst("Origin")
            if (isAllowedOrigin(origin)) {
                setCorsHeaders(exchange, origin!!)
            }

            if (exchange.requestMethod.equals("OPTIONS", ignoreCase = true)) {
                val status = if (isAllowedOrigin(origin)) 204 else 403
                exchange.sendResponseHeaders(status, -1)
                return
            }

            when {
                path == "/" && exchange.requestMethod.equals("GET", ignoreCase = true) -> handleIndex(exchange)
                path.startsWith("/assets/") && exchange.requestMethod.equals("GET", ignoreCase = true) -> handleAsset(exchange, path)
                path.startsWith(API_PREFIX) -> handleApiProxy(exchange)
                else -> exchange.sendResponseHeaders(404, -1)
            }
        } catch (_: IOException) {
            // Client closed connection mid-stream.
        } finally {
            exchange.close()
        }
    }

    private fun handleIndex(exchange: HttpExchange) {
        val query = exchange.requestURI.rawQuery.orEmpty()
        val panelToken = query.split('&')
            .mapNotNull { part ->
                val idx = part.indexOf('=')
                if (idx <= 0) null else part.substring(0, idx) to part.substring(idx + 1)
            }
            .firstOrNull { it.first == "panel" }
            ?.second
        if (panelToken != token) {
            exchange.sendResponseHeaders(403, -1)
            return
        }
        val dark = initialDarkProvider()
        val rawIndex = bundle.readIndexHtml()
        val html = if (rawIndex != null) {
            PageHtml.render(
                indexHtml = rawIndex,
                config = HostProtocol.PanelConfig(
                    dir = workspaceDir,
                    api = baseUrl,
                    token = token,
                    host = "jetbrains",
                    theme = if (dark) "dark" else "light",
                ),
                cspSource = "'self'",
                assetUrl = { "/$it" },
                bridgeScript = bridgeScriptProvider(),
            )
        } else {
            PageHtml.notice(
                "Blitz web bundle not found. Run `bazel build //apps/desktop/web:page` before building the plugin.",
                dark = dark,
            )
        }
        val bytes = html.toByteArray(Charsets.UTF_8)
        exchange.responseHeaders.set("Content-Type", "text/html; charset=utf-8")
        exchange.responseHeaders.set("Cache-Control", "no-store")
        exchange.sendResponseHeaders(200, bytes.size.toLong())
        exchange.responseBody.write(bytes)
    }

    private fun handleAsset(exchange: HttpExchange, rawPath: String) {
        val bytes = bundle.readAsset(rawPath.removePrefix("/"))
        if (bytes == null) {
            exchange.sendResponseHeaders(404, -1)
            return
        }
        exchange.responseHeaders.set("Content-Type", contentTypeFor(rawPath))
        exchange.responseHeaders.set("Cache-Control", "public, max-age=31536000, immutable")
        exchange.sendResponseHeaders(200, bytes.size.toLong())
        exchange.responseBody.write(bytes)
    }

    private fun handleApiProxy(exchange: HttpExchange) {
        if (exchange.requestHeaders.getFirst("x-blitz-token") != token) {
            exchange.sendResponseHeaders(403, -1)
            return
        }

        val requestBody = exchange.requestBody.readAllBytes()
        val rawTarget = buildString {
            append(exchange.requestURI.rawPath)
            val q = exchange.requestURI.rawQuery
            if (!q.isNullOrEmpty()) append('?').append(q)
        }

        val channel = try {
            SocketChannel.open(StandardProtocolFamily.UNIX).apply {
                connect(UnixDomainSocketAddress.of(socketPath))
            }
        } catch (_: IOException) {
            sendUnavailable(exchange)
            return
        }

        channel.use { ch ->
            val out = Channels.newOutputStream(ch)
            val input = BufferedInputStream(Channels.newInputStream(ch))

            val headerBlock = buildString {
                append("${exchange.requestMethod} $rawTarget HTTP/1.1\r\n")
                append("Host: blitz\r\n")
                // Identify the JetBrains plugin to blitzd (spec_054_active_installs AI-02).
                append("Blitz-Client: jetbrains\r\n")
                append("Connection: close\r\n")
                for ((name, values) in exchange.requestHeaders) {
                    val lower = name.lowercase()
                    if (lower in STRIPPED_REQUEST_HEADERS) continue
                    for (v in values) {
                        append("$name: $v\r\n")
                    }
                }
                if (requestBody.isNotEmpty() || exchange.requestMethod.equals("POST", ignoreCase = true)) {
                    append("Content-Length: ${requestBody.size}\r\n")
                }
                append("\r\n")
            }
            out.write(headerBlock.toByteArray(Charsets.ISO_8859_1))
            if (requestBody.isNotEmpty()) {
                out.write(requestBody)
            }
            out.flush()

            val statusLine = readAsciiLine(input)
            if (statusLine == null) {
                sendUnavailable(exchange)
                return
            }
            val statusCode = statusLine.split(' ').getOrNull(1)?.toIntOrNull() ?: 502
            var isChunked = false
            while (true) {
                val line = readAsciiLine(input) ?: break
                if (line.isEmpty()) break
                val colon = line.indexOf(':')
                if (colon <= 0) continue
                val name = line.substring(0, colon).trim()
                val value = line.substring(colon + 1).trim()
                val lower = name.lowercase()
                if (lower == "transfer-encoding" && value.contains("chunked", ignoreCase = true)) {
                    isChunked = true
                    continue
                }
                if (lower in STRIPPED_RESPONSE_HEADERS) continue
                exchange.responseHeaders.add(name, value)
            }

            exchange.sendResponseHeaders(statusCode, 0)
            val respBody = exchange.responseBody
            if (isChunked) {
                copyChunkedBody(input, respBody)
            } else {
                copyStreaming(input, respBody)
            }
        }
    }

    private fun sendUnavailable(exchange: HttpExchange) {
        val body = """{"code":"unavailable","message":"the Blitz service isn't answering"}""".toByteArray(Charsets.UTF_8)
        exchange.responseHeaders.set("Content-Type", "application/json")
        exchange.sendResponseHeaders(503, body.size.toLong())
        exchange.responseBody.write(body)
    }

    private fun isAllowedOrigin(origin: String?): Boolean {
        if (origin.isNullOrEmpty()) return false
        return origin == baseUrl || origin == "http://localhost:${server.address.port}"
    }

    private fun setCorsHeaders(exchange: HttpExchange, origin: String) {
        val h = exchange.responseHeaders
        h.set("Access-Control-Allow-Origin", origin)
        h.set("Vary", "Origin")
        h.set("Access-Control-Allow-Methods", "POST, GET, OPTIONS")
        h.set("Access-Control-Allow-Headers", exchange.requestHeaders.getFirst("Access-Control-Request-Headers") ?: "*")
        h.set("Access-Control-Expose-Headers", "*")
        h.set("Access-Control-Max-Age", "600")
    }

    companion object {
        private const val API_PREFIX = "/blitz.v1."
        private val random = SecureRandom()
        private val STRIPPED_REQUEST_HEADERS = setOf(
            "host",
            "origin",
            "x-blitz-token",
            "blitz-client",
            "connection",
            "transfer-encoding",
            "content-length",
        )
        private val STRIPPED_RESPONSE_HEADERS = setOf(
            "transfer-encoding",
            "connection",
            "content-length",
        )

        /** Generates a random 24-byte hex token for per-panel request authentication. */
        fun randomToken(): String {
            val bytes = ByteArray(24)
            random.nextBytes(bytes)
            return bytes.joinToString("") { "%02x".format(it) }
        }

        /** Maps static asset extensions to deterministic MIME types. */
        fun contentTypeFor(path: String): String = when (path.substringAfterLast('.', "").lowercase()) {
            "js", "mjs" -> "text/javascript; charset=utf-8"
            "css" -> "text/css; charset=utf-8"
            "html" -> "text/html; charset=utf-8"
            "json", "map" -> "application/json; charset=utf-8"
            "svg" -> "image/svg+xml"
            "png" -> "image/png"
            "woff2" -> "font/woff2"
            "woff" -> "font/woff"
            "ttf" -> "font/ttf"
            "wasm" -> "application/wasm"
            else -> "application/octet-stream"
        }

        private fun readAsciiLine(input: InputStream): String? {
            val buf = ByteArrayOutputStream()
            var sawAny = false
            while (true) {
                val b = input.read()
                if (b == -1) return if (sawAny) buf.toString(Charsets.ISO_8859_1) else null
                sawAny = true
                if (b == '\n'.code) {
                    val bytes = buf.toByteArray()
                    val len = if (bytes.isNotEmpty() && bytes.last() == '\r'.code.toByte()) bytes.size - 1 else bytes.size
                    return String(bytes, 0, len, Charsets.ISO_8859_1)
                }
                buf.write(b)
            }
        }

        private fun copyStreaming(input: InputStream, output: OutputStream) {
            val buffer = ByteArray(8192)
            while (true) {
                val n = input.read(buffer)
                if (n <= 0) break
                output.write(buffer, 0, n)
                output.flush()
            }
        }

        private fun copyChunkedBody(input: InputStream, output: OutputStream) {
            val buffer = ByteArray(8192)
            while (true) {
                val sizeLine = readAsciiLine(input) ?: break
                val size = sizeLine.substringBefore(';').trim().toIntOrNull(16) ?: break
                if (size == 0) {
                    // Drain optional trailer headers until empty line.
                    while (true) {
                        val trailer = readAsciiLine(input) ?: break
                        if (trailer.isEmpty()) break
                    }
                    break
                }
                var remaining = size
                while (remaining > 0) {
                    val toRead = minOf(remaining, buffer.size)
                    val n = input.read(buffer, 0, toRead)
                    if (n <= 0) return
                    output.write(buffer, 0, n)
                    remaining -= n
                }
                output.flush()
                readAsciiLine(input) // consume trailing CRLF after chunk payload
            }
        }
    }
}
