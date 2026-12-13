import java.util.Properties

plugins {
    alias(libs.plugins.android.application)
    alias(libs.plugins.kotlin.android)
    alias(libs.plugins.kotlin.compose)
}

// versionName follows the desktop release in version.json ("v0.19.1").
val appVersion: String = Regex("\"version\"\\s*:\\s*\"v?([^\"]+)\"")
    .find(rootProject.file("../version.json").readText())?.groupValues?.get(1) ?: "0.0.0"

// Android-only rebuilds of the same desktop version (a Play upload needs a
// higher versionCode each time): -Prefconnect.build=N or REFCONNECT_BUILD=N.
val appBuild: Int = ((findProperty("refconnect.build") as String?) ?: System.getenv("REFCONNECT_BUILD"))
    ?.toIntOrNull()?.coerceIn(0, 9) ?: 0

// versionCode: 0.19.1 build 0 -> 19010 (major*100000 + minor*1000 + patch*10 + build).
val appVersionCode: Int = appVersion.split(".").mapNotNull { it.toIntOrNull() }
    .let { it.getOrElse(0) { 0 } * 100000 + it.getOrElse(1) { 0 } * 1000 + it.getOrElse(2) { 0 } * 10 } + appBuild

// Play upload key for release builds. Never commit it: set these in
// android/local.properties (gitignored) or as REFCONNECT_UPLOAD_* env vars (CI).
// See android/README.md, "Releasing to Google Play".
val localProps = Properties().apply {
    rootProject.file("local.properties").takeIf { it.exists() }?.inputStream()?.use { load(it) }
}
fun signingValue(name: String): String? =
    // storeFile -> REFCONNECT_UPLOAD_STORE_FILE
    System.getenv("REFCONNECT_UPLOAD_" + name.replace(Regex("([a-z])([A-Z])"), "$1_$2").uppercase())
        ?: localProps.getProperty("refconnect.upload.$name")
val uploadStoreFile = signingValue("storeFile")
val uploadSigning = uploadStoreFile != null &&
    listOf("storePassword", "keyAlias", "keyPassword").all { signingValue(it) != null }

android {
    namespace = "io.github.s7r4ng3.refconnect"
    compileSdk = 36

    defaultConfig {
        applicationId = "io.github.s7r4ng3.refconnect"
        minSdk = 26
        targetSdk = 36
        versionCode = appVersionCode
        versionName = appVersion
        // The ABIs the Go core is built for (Makefile: gomobile bind -target).
        // Without this, AndroidX's x86 libraries would offer the app to 32-bit
        // x86 devices, where the Go library is missing.
        ndk { abiFilters += listOf("arm64-v8a", "armeabi-v7a", "x86_64") }
        // Serial bridge (cmd/serialbridge) address; debug builds only.
        buildConfigField("String", "SERIAL_BRIDGE", "\"\"")
    }

    signingConfigs {
        if (uploadSigning) {
            create("upload") {
                storeFile = rootProject.file(uploadStoreFile!!)
                storePassword = signingValue("storePassword")
                keyAlias = signingValue("keyAlias")
                keyPassword = signingValue("keyPassword")
            }
        }
    }

    buildTypes {
        debug {
            // 10.0.2.2 is the emulator's alias for the host's loopback. For a
            // phone on the LAN: ./gradlew assembleDebug -Prefconnect.bridge=192.168.1.20:5705
            val bridge = (findProperty("refconnect.bridge") as String?) ?: "10.0.2.2:5705"
            buildConfigField("String", "SERIAL_BRIDGE", "\"$bridge\"")
        }
        release {
            if (uploadSigning) signingConfig = signingConfigs.getByName("upload")
            isMinifyEnabled = false
            proguardFiles(getDefaultProguardFile("proguard-android-optimize.txt"), "proguard-rules.pro")
        }
    }
    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
    kotlinOptions {
        jvmTarget = "17"
    }
    buildFeatures {
        compose = true
        buildConfig = true
    }
}

// Play rejects unsigned bundles; fail early rather than produce one.
tasks.matching { it.name == "bundleRelease" || it.name == "assembleRelease" }.configureEach {
    doFirst {
        if (!uploadSigning) {
            throw GradleException(
                "No upload key configured. Set refconnect.upload.storeFile, .storePassword, " +
                    ".keyAlias and .keyPassword in android/local.properties " +
                    "(see android/README.md, \"Releasing to Google Play\")."
            )
        }
    }
}

val coreAar = file("libs/refconnect.aar")
if (!coreAar.exists()) {
    logger.warn("RefConnect: app/libs/refconnect.aar is missing — run `make android-aar` from the repository root first.")
}

dependencies {
    // The Go core (../mobile), built by `make android-aar`.
    implementation(files(coreAar))

    implementation(libs.androidx.core.ktx)
    implementation(libs.androidx.activity.compose)
    implementation(libs.androidx.lifecycle.runtime.compose)
    implementation(platform(libs.androidx.compose.bom))
    implementation(libs.androidx.compose.ui)
    implementation(libs.androidx.compose.material3)
    implementation(libs.androidx.compose.material.icons)
    implementation(libs.androidx.compose.ui.tooling.preview)
    debugImplementation(libs.androidx.compose.ui.tooling)
    implementation(libs.usb.serial)
    implementation(libs.kotlinx.coroutines.android)
}
