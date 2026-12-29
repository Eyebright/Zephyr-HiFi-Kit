import java.io.FileInputStream
import java.util.Properties

plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
}

// CI writes keystore.properties + a release keystore before assembling; without
// it the release build falls back to debug signing so local builds still install.
val keystorePropsFile = rootProject.file("keystore.properties")
val hasKeystore = keystorePropsFile.exists()
val keystoreProps = Properties().apply {
    if (hasKeystore) load(FileInputStream(keystorePropsFile))
}

val releaseVersion = providers.gradleProperty("zephyrVersion").orElse("1.21.22").get()
val versionParts = releaseVersion.split('.').map { it.toInt() }
require(versionParts.size in 2..3 && versionParts.all { it in 0..999 })
// Each part gets a 1000-wide slot (parts 0..999): monotonic across majors
// (the old 100-wide formula would rank 2.0=2000 below 1.99=10900) and still
// above every code built before it (0.99 -> 9900; 1.0 -> 1000000; 1.01 -> 1001000; 1.02 -> 1002000; 1.03 -> 1003000; 1.04 -> 1004000; 1.05 -> 1005000; 1.06 -> 1006000; 1.07 -> 1007000; 1.08 -> 1008000; 1.09 -> 1009000; 1.10 -> 1010000; 1.15 -> 1011000)
val releaseVersionCode = versionParts[0] * 1_000_000 + versionParts[1] * 1_000 + versionParts.getOrElse(2) { 0 }

android {
    namespace = "hk.zephyr.streamendpoint"
    compileSdk = 34
    ndkVersion = "26.3.11579264"

    defaultConfig {
        applicationId = "hk.zephyr.connect"
        minSdk = 30
        targetSdk = 34
        versionCode = releaseVersionCode
        versionName = releaseVersion
        ndk { abiFilters += listOf("arm64-v8a", "armeabi-v7a") }
    }

    // The JNI shim is compiled by scripts/build-android-endpoint.ps1 with the NDK
    // clang wrappers (the SDK cmake binaries need UCRT stubs this machine lacks).
    // Both .so files ship from jniLibs; no externalNativeBuild step here.

    signingConfigs {
        if (hasKeystore) {
            create("release") {
                storeFile = file(keystoreProps.getProperty("storeFile"))
                storePassword = keystoreProps.getProperty("storePassword")
                keyAlias = keystoreProps.getProperty("keyAlias")
                keyPassword = keystoreProps.getProperty("keyPassword")
            }
        }
    }

    buildTypes {
        release {
            isMinifyEnabled = false
            signingConfig = if (hasKeystore) signingConfigs.getByName("release")
                            else signingConfigs.getByName("debug")
            proguardFiles(getDefaultProguardFile("proguard-android-optimize.txt"), "proguard-rules.pro")
        }
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
    kotlinOptions { jvmTarget = "17" }
    packaging { jniLibs.useLegacyPackaging = false }
}

dependencies {
    implementation("androidx.core:core-ktx:1.13.1")
    implementation("androidx.appcompat:appcompat:1.7.0")
    implementation("com.google.android.material:material:1.12.0")
}