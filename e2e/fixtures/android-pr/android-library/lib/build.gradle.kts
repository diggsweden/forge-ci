// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: CC0-1.0
import com.android.build.api.variant.HostTestBuilder

plugins {
    // AGP 9 provides built-in Kotlin; do not apply the legacy Kotlin Android plugin.
    id("com.android.library")
    `maven-publish`
}

kotlin {
    compilerOptions {
        jvmTarget = org.jetbrains.kotlin.gradle.dsl.JvmTarget.JVM_17
    }
}

android {
    namespace = "org.example.trial.hello.library"
    compileSdk = 35
    defaultConfig {
        minSdk = 26
    }
    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
    // The release variant is the one software component the module publishes.
    publishing {
        singleVariant("release") {
            withSourcesJar()
        }
    }
}

// AGP 9 enables unit tests only for debug by default. Require both variants.
androidComponents {
    beforeVariants(selector().withBuildType("release")) { variant ->
        variant.hostTests.getValue(HostTestBuilder.UNIT_TEST_TYPE).enable = true
    }
}

dependencies {
    testImplementation("junit:junit:4.13.2")
}

// One Maven publication of the release AAR. It names no repository and signs
// nothing: Forge CI exports it to a directory and publishes the exported files.
// The group and the version are the project's, set in the root build file and
// gradle.properties.
publishing {
    publications {
        register<MavenPublication>("release") {
            artifactId = "hello-android-library"
            // The Android Gradle Plugin creates the component after evaluation.
            afterEvaluate { from(components["release"]) }
        }
    }
}
