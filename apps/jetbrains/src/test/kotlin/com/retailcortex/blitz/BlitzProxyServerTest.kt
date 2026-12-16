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
import org.junit.jupiter.api.io.TempDir
import java.io.BufferedReader
import java.io.InputStreamReader
import java.net.StandardProtocolFamily
import java.net.URI
import java.net.UnixDomainSocketAddress
import java.net.http.HttpClient
import java.net.http.HttpRequest
import java.net.http.HttpResponse
import java.nio.channels.Channels
import java.nio.channels.ServerSocketChannel
import java.nio.file.Files
import java.nio.file.Path
import java.util.concurrent.Executors

/** Unit tests for [BlitzProxyServer] Connect RPC UDS proxying and static serving (.agents/specs/014 JB-02, JB-03). */
class BlitzProxyServerTest {
    private val client = HttpClient.newHttpClient()

    private fun testBundle(dir: Path): WebBundleSource {
        Files.writeString(
            dir.resolve("index.html"),
            """<!doctype html><html><head><script type="module" src="./assets/app.js"></script></head><body><div id="root"></div></body></html>""",
        )
        Files.createDirectories(dir.resolve("assets"))
        Files.writeString(dir.resolve("assets/app.js"), "console.log('blitz');")
        return WebBundleSource.Directory(dir)
    }

    @Test
    fun `enforces panel token on index, serves assets, and rejects unauthenticated API calls`(@TempDir tmp: Path) {
        val bundleDir = Files.createDirectory(tmp.resolve("web"))
        val missingSocket = tmp.resolve("missing.sock")

        BlitzProxyServer(missingSocket, "/w/app", testBundle(bundleDir), token = "secret-tok").use { proxy ->
            // Index requires panel token
            val unauthIndex = client.send(
                HttpRequest.newBuilder(URI.create("${proxy.baseUrl}/")).GET().build(),
                HttpResponse.BodyHandlers.ofString(),
            )
            assertEquals(403, unauthIndex.statusCode())

            val okIndex = client.send(
                HttpRequest.newBuilder(URI.create(proxy.entryUrl)).GET().build(),
                HttpResponse.BodyHandlers.ofString(),
            )
            assertEquals(200, okIndex.statusCode())
            assertTrue(okIndex.body().contains("window.blitzEditor"))
            assertTrue(okIndex.body().contains(""""host":"jetbrains""""))

            // Static assets served; traversal blocked
            val asset = client.send(
                HttpRequest.newBuilder(URI.create("${proxy.baseUrl}/assets/app.js")).GET().build(),
                HttpResponse.BodyHandlers.ofString(),
            )
            assertEquals(200, asset.statusCode())
            assertEquals("console.log('blitz');", asset.body())

            val traversal = client.send(
                HttpRequest.newBuilder(URI.create("${proxy.baseUrl}/assets/../index.html")).GET().build(),
                HttpResponse.BodyHandlers.ofString(),
            )
            assertEquals(404, traversal.statusCode())

            // API requires x-blitz-token
            val noToken = client.send(
                HttpRequest.newBuilder(URI.create("${proxy.baseUrl}/blitz.v1.SessionService/List"))
                    .POST(HttpRequest.BodyPublishers.ofString("{}"))
                    .build(),
                HttpResponse.BodyHandlers.ofString(),
            )
            assertEquals(403, noToken.statusCode())

            // Unavailable blitzd returns Connect 503 JSON error
            val down = client.send(
                HttpRequest.newBuilder(URI.create("${proxy.baseUrl}/blitz.v1.SessionService/List"))
                    .header("x-blitz-token", "secret-tok")
                    .POST(HttpRequest.BodyPublishers.ofString("{}"))
                    .build(),
                HttpResponse.BodyHandlers.ofString(),
            )
            assertEquals(503, down.statusCode())
            assertTrue(down.body().contains(""""code":"unavailable""""))
        }
    }

    @Test
    fun `forwards Connect RPC requests to Unix socket with blitz-client jetbrains and dechunks streaming responses`(@TempDir tmp: Path) {
        val bundleDir = Files.createDirectory(tmp.resolve("web"))
        // macOS limits Unix domain socket paths (sun_path) to 104 bytes; Bazel's
        // sandbox TEST_TMPDIR can exceed that, so fall back to a short /tmp path.
        val candidateSock = tmp.resolve("blitz.sock")
        val shortSockDir = if (candidateSock.toString().toByteArray().size >= 96) {
            Files.createTempDirectory(Path.of("/tmp"), "bz-")
        } else {
            null
        }
        val sock = (shortSockDir ?: tmp).resolve("blitz.sock")
        val pool = Executors.newSingleThreadExecutor()
        val seenHeaders = mutableListOf<String>()

        val serverSocket = ServerSocketChannel.open(StandardProtocolFamily.UNIX).apply {
            bind(UnixDomainSocketAddress.of(sock))
        }
        val future = pool.submit {
            serverSocket.accept().use { ch ->
                val reader = BufferedReader(InputStreamReader(Channels.newInputStream(ch), Charsets.ISO_8859_1))
                val reqLine = reader.readLine()
                seenHeaders += reqLine
                var contentLength = 0
                while (true) {
                    val line = reader.readLine() ?: break
                    if (line.isEmpty()) break
                    seenHeaders += line
                    if (line.startsWith("Content-Length:", ignoreCase = true)) {
                        contentLength = line.substringAfter(':').trim().toInt()
                    }
                }
                val bodyChars = CharArray(contentLength)
                var read = 0
                while (read < contentLength) {
                    val n = reader.read(bodyChars, read, contentLength - read)
                    if (n <= 0) break
                    read += n
                }
                val out = Channels.newOutputStream(ch)
                val chunk1 = "{\"part\":1}\n"
                val chunk2 = "{\"part\":2}\n"
                val response = buildString {
                    append("HTTP/1.1 200 OK\r\n")
                    append("Content-Type: application/connect+json\r\n")
                    append("Transfer-Encoding: chunked\r\n\r\n")
                    append(Integer.toHexString(chunk1.length)).append("\r\n").append(chunk1).append("\r\n")
                    append(Integer.toHexString(chunk2.length)).append("\r\n").append(chunk2).append("\r\n")
                    append("0\r\n\r\n")
                }
                out.write(response.toByteArray(Charsets.ISO_8859_1))
                out.flush()
            }
        }

        try {
            BlitzProxyServer(sock, "/w/app", testBundle(bundleDir), token = "tok-123").use { proxy ->
                val resp = client.send(
                    HttpRequest.newBuilder(URI.create("${proxy.baseUrl}/blitz.v1.SessionService/StreamTurn"))
                        .header("x-blitz-token", "tok-123")
                        .header("Content-Type", "application/json")
                        .POST(HttpRequest.BodyPublishers.ofString("""{"prompt":"hi"}"""))
                        .build(),
                    HttpResponse.BodyHandlers.ofString(),
                )
                future.get()
                assertEquals(200, resp.statusCode())
                assertEquals("{\"part\":1}\n{\"part\":2}\n", resp.body())
                assertTrue(seenHeaders.any { it.equals("Blitz-Client: jetbrains", ignoreCase = true) })
                assertFalse(seenHeaders.any { it.startsWith("x-blitz-token", ignoreCase = true) })
            }
        } finally {
            serverSocket.close()
            pool.shutdownNow()
            Files.deleteIfExists(sock)
            if (shortSockDir != null) Files.deleteIfExists(shortSockDir)
        }
    }
}
