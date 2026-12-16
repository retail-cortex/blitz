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

import java.nio.file.Files
import java.nio.file.Path

/**
 * Loads static assets from the shared `apps/desktop/web` bundle (.agents/specs/014 JB-02).
 * Supports both classpath resources (`web/...` packaged into the plugin JAR) and an explicit
 * filesystem directory (e.g. `BLITZ_WEB_DIR` during local development).
 */
interface WebBundleSource {
    /** Reads the bundle's `index.html` as UTF-8, or returns `null` if missing. */
    fun readIndexHtml(): String?

    /** Reads a relative asset path (e.g. `assets/index-abc.js`), rejecting path traversal. */
    fun readAsset(relativePath: String): ByteArray?

    companion object {
        /** Resolves the default bundle source: `BLITZ_WEB_DIR` override if set, else plugin JAR classpath. */
        fun default(
            env: Map<String, String> = System.getenv(),
            classLoader: ClassLoader = WebBundleSource::class.java.classLoader,
        ): WebBundleSource {
            val overrideDir = env["BLITZ_WEB_DIR"].orEmpty().trim()
            if (overrideDir.isNotEmpty()) {
                val path = Path.of(SocketPath.expandHome(overrideDir))
                if (Files.isDirectory(path)) return Directory(path)
            }
            return Classpath(classLoader)
        }

        /** Sanitizes a relative asset path, returning `null` if it escapes the bundle root. */
        fun sanitizeAssetPath(raw: String): String? {
            val trimmed = raw.removePrefix("/")
            if (trimmed.isEmpty() || trimmed.contains('\\') || trimmed.contains('\u0000')) return null
            val segments = trimmed.split('/')
            if (segments.any { it.isEmpty() || it == "." || it == ".." }) return null
            return segments.joinToString("/")
        }
    }

    /** Loads assets from a local directory (such as `bazel-bin/apps/desktop/web/dist`). */
    class Directory(private val root: Path) : WebBundleSource {
        private val normalizedRoot = root.toAbsolutePath().normalize()

        override fun readIndexHtml(): String? {
            val file = normalizedRoot.resolve("index.html")
            return if (Files.isRegularFile(file)) Files.readString(file) else null
        }

        override fun readAsset(relativePath: String): ByteArray? {
            val safe = sanitizeAssetPath(relativePath) ?: return null
            val target = normalizedRoot.resolve(safe).normalize()
            if (!target.startsWith(normalizedRoot) || !Files.isRegularFile(target)) return null
            return Files.readAllBytes(target)
        }
    }

    /** Loads assets from plugin JAR classpath resources under [prefix]. */
    class Classpath(
        private val classLoader: ClassLoader,
        private val prefix: String = "web",
    ) : WebBundleSource {
        override fun readIndexHtml(): String? {
            return classLoader.getResourceAsStream("$prefix/index.html")?.use {
                it.readBytes().toString(Charsets.UTF_8)
            }
        }

        override fun readAsset(relativePath: String): ByteArray? {
            val safe = sanitizeAssetPath(relativePath) ?: return null
            return classLoader.getResourceAsStream("$prefix/$safe")?.use { it.readBytes() }
        }
    }
}
