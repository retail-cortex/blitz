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

// Thin Kotlin/JVM IntelliJ Platform (2024.3+) plugin build (.agents/specs/014 JB-02, JB-03).
// Reuses the Bazel-built apps/desktop/web bundle without duplicating engine logic in JVM code.

import org.jetbrains.kotlin.gradle.dsl.JvmTarget

plugins {
    id("java")
    id("org.jetbrains.kotlin.jvm") version "2.0.21"
    id("org.jetbrains.intellij.platform") version "2.2.1"
}

group = providers.gradleProperty("pluginGroup").get()
version = providers.gradleProperty("pluginVersion").get()

repositories {
    mavenCentral()
    intellijPlatform {
        defaultRepositories()
    }
}

dependencies {
    intellijPlatform {
        intellijIdeaCommunity(providers.gradleProperty("platformVersion"))
        pluginVerifier()
        zipSigner()
    }
    testImplementation("org.junit.jupiter:junit-jupiter:5.11.4")
    testRuntimeOnly("org.junit.platform:junit-platform-launcher")
}

// IntelliJ Platform 2024.3+ ships JetBrains Runtime 21; keep bytecode compatible with JDK 21.
kotlin {
    jvmToolchain(21)
    compilerOptions {
        jvmTarget.set(JvmTarget.JVM_21)
    }
}

java {
    sourceCompatibility = JavaVersion.VERSION_21
    targetCompatibility = JavaVersion.VERSION_21
}

intellijPlatform {
    pluginConfiguration {
        id = providers.gradleProperty("pluginGroup")
        name = providers.gradleProperty("pluginName")
        version = providers.gradleProperty("pluginVersion")
        description = """
            Blitz coding agent inside JetBrains IDEs. Embeds the shared Blitz web UI in a JCEF
            tool window and connects to the local blitzd daemon over Connect RPC or blitz acp.
        """.trimIndent()
        vendor {
            name = "Retail Cortex"
            url = "https://github.com/retail-cortex/blitz"
        }
        ideaVersion {
            sinceBuild = providers.gradleProperty("pluginSinceBuild")
        }
    }
    pluginVerification {
        ides {
            recommended()
        }
    }
}

// Bundles the Bazel-built apps/desktop/web:page output into resources/web/ when available.
// Build the web bundle first with: bazel build //apps/desktop/web:page
// Or override via: ./gradlew buildPlugin -PblitzWebBundleDir=/path/to/dist
val webBundleDir = providers.gradleProperty("blitzWebBundleDir")
    .map { layout.projectDirectory.dir(it) }
    .orElse(layout.projectDirectory.dir("../../bazel-bin/apps/desktop/web/dist"))

tasks.processResources {
    val bundle = webBundleDir.get().asFile
    if (bundle.isDirectory) {
        from(bundle) {
            into("web")
        }
    }
}

tasks.test {
    useJUnitPlatform()
}
