import java.io.FileInputStream
import java.util.Properties

// 遥控 APK 的模块构建脚本（Kotlin DSL 改写自 Capacitor 6 模板的 app/build.gradle）。
// 版本段与签名段的写法逐字对齐 android-endpoint/app/build.gradle.kts：两处公式一旦漂移，
// scripts/versioncode-audit.cjs 的 gradle-remote 站就会点名阻断（见该文件 SITES 注释）。
plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
}

// 构建机写入 keystore.properties + release keystore 后再 assemble；没有就把 release
// 退回 debug 签名，本机自测仍可安装（同端点的约定）。
val keystorePropsFile = rootProject.file("keystore.properties")
val hasKeystore = keystorePropsFile.exists()
val keystoreProps = Properties().apply {
    if (hasKeystore) load(FileInputStream(keystorePropsFile))
}

val releaseVersion = providers.gradleProperty("zephyrVersion").orElse("1.0").get()
val versionParts = releaseVersion.split('.').map { it.toInt() }
require(versionParts.size in 2..3 && versionParts.all { it in 0..999 })
// 每段占 1000 宽槽位（段值 0..999）：跨大版本单调递增，且高于此前任何 100 宽槽位算出的码。
// 遥控包与端点包各自独立编号，但必须与 internal/api/android_update.go 的清单校验同式，
// 否则 OTA 清单的 versionCode 永远低于已装包，手机侧静默收不到升级。
val releaseVersionCode = versionParts[0] * 1_000_000 + versionParts[1] * 1_000 + versionParts.getOrElse(2) { 0 }

android {
    namespace = "hk.zephyr.streamremote"
    // compileSdk / targetSdk / minSdk 取自 variables.gradle（Capacitor 6：34/34/22）。
    compileSdk = rootProject.extra["compileSdkVersion"] as Int

    defaultConfig {
        applicationId = "hk.zephyr.streamremote"
        minSdk = rootProject.extra["minSdkVersion"] as Int
        targetSdk = rootProject.extra["targetSdkVersion"] as Int
        versionCode = releaseVersionCode
        versionName = releaseVersion
        testInstrumentationRunner = "androidx.test.runner.AndroidJUnitRunner"
        // 打包 assets 时跳过版本控制/编辑器垃圾目录（模板默认值，web 产物整份进包时生效）。
        androidResources {
            ignoreAssetsPattern = "!.svn:!.git:!.ds_store:!*.scc:.*:!CVS:!thumbs.db:!picasa.ini:!*~"
        }
    }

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
            proguardFiles(getDefaultProguardFile("proguard-android.txt"), "proguard-rules.pro")
        }
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }

    kotlinOptions { jvmTarget = "17" }
}

// 模板用 flatDir 兜住 cordova 插件的本地 aar；本工程没有 cordova 依赖，但
// capacitor-cordova-android-plugins 模块被 settings 里无条件 include，保留目录声明以免
// AGP 在配置期抱怨缺失的 flatDir 路径。
repositories {
    flatDir { dirs("../capacitor-cordova-android-plugins/src/main/libs", "libs") }
}

dependencies {
    implementation(fileTree(mapOf("dir" to "libs", "include" to listOf("*.jar"))))
    implementation("androidx.appcompat:appcompat:${rootProject.extra["androidxAppCompatVersion"]}")
    implementation("androidx.coordinatorlayout:coordinatorlayout:${rootProject.extra["androidxCoordinatorLayoutVersion"]}")
    implementation("androidx.core:core-splashscreen:${rootProject.extra["coreSplashScreenVersion"]}")
    implementation(project(":capacitor-android"))
    implementation(project(":capacitor-cordova-android-plugins"))
    testImplementation("junit:junit:${rootProject.extra["junitVersion"]}")
    androidTestImplementation("androidx.test.ext:junit:${rootProject.extra["androidxJunitVersion"]}")
    androidTestImplementation("androidx.test.espresso:espresso-core:${rootProject.extra["androidxEspressoCoreVersion"]}")
}

// CLI 生成的插件依赖清单（每次 `npx cap sync android` 重写，勿手改）。
apply(from = "capacitor.build.gradle")
