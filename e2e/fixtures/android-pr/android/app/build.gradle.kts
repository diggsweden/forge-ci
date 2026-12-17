// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: CC0-1.0
import com.android.build.api.variant.HostTestBuilder

plugins {
    // AGP 9 provides built-in Kotlin; do not apply the legacy Kotlin Android plugin.
    id("com.android.application")
}

kotlin {
    compilerOptions {
        jvmTarget = org.jetbrains.kotlin.gradle.dsl.JvmTarget.JVM_17
    }
}

android {
    namespace = "org.example.trial.hello"
    compileSdk = 35
    defaultConfig {
        applicationId = "org.example.trial.hello"
        minSdk = 26
        targetSdk = 35
        versionCode = providers.gradleProperty("versionCode").get().toInt()
        versionName = providers.gradleProperty("versionName").get()
    }
    flavorDimensions += "trial"
    productFlavors {
        create("demo") {
            dimension = "trial"
            applicationIdSuffix = ".demo"
        }
    }
    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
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
