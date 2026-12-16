import java.util.Properties

plugins {
    alias(libs.plugins.android.application)
    alias(libs.plugins.kotlin.android)
    alias(libs.plugins.kotlin.compose)
}

// The version follows the desktop release in version.json ("v0.19.1").
val appVersion: String = Regex("\"version\"\\s*:\\s*\"v?([^\"]+)\"")
    .find(rootProject.file("../version.json").readText())?.groupValues?.get(1) ?: "0.0.0"

// The commit being built, from `git describe` against the latest release
// tag: "v0.20.0-9-g498477" is 9 commits after v0.20.0, at commit 498477.
// Null without git or tags (a shallow CI checkout).
data class GitCommit(val sinceTag: Int, val hash: String, val dirty: Boolean)
val gitCommit: GitCommit? = runCatching {
    val out = providers.exec {
        commandLine("git", "describe", "--tags", "--long", "--match", "v[0-9]*", "--abbrev=6", "--dirty")
        isIgnoreExitValue = true
    }
    if (out.result.get().exitValue != 0) return@runCatching null
    Regex("""-(\d+)-g([0-9a-f]+)(-dirty)?$""").find(out.standardOutput.asText.get().trim())
        ?.let { GitCommit(it.groupValues[1].toInt(), it.groupValues[2], it.groupValues[3].isNotEmpty()) }
}.getOrNull()

// versionName: the version and commit, "0.20.0-498477" ("-dirty" with
// uncommitted changes).
val appVersionName: String = appVersion +
    (gitCommit?.let { "-" + it.hash + if (it.dirty) "-dirty" else "" } ?: "")

// The build number within a version: commits since its tag, so each commit
// gets a higher versionCode for Play, plus -Prefconnect.build=N or
// REFCONNECT_BUILD=N to upload the same commit again.
val appBuild: Int = ((gitCommit?.sinceTag ?: 0) +
    (((findProperty("refconnect.build") as String?) ?: System.getenv("REFCONNECT_BUILD"))?.toIntOrNull() ?: 0))
    .coerceIn(0, 999)

// versionCode: 0.20.0, 9 commits on -> 2000009
// (major*10000000 + minor*100000 + patch*1000 + build).
val appVersionCode: Int = appVersion.split(".").mapNotNull { it.toIntOrNull() }
    .let { it.getOrElse(0) { 0 } * 10000000 + it.getOrElse(1) { 0 } * 100000 + it.getOrElse(2) { 0 } * 1000 } + appBuild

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
        versionName = appVersionName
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
