// Capacitor 6 生成的原生工程，脚本本体改写成 Kotlin DSL：android-endpoint 全用 .kts，
// 而 scripts/versioncode-audit.cjs 的 gradle-remote 锚定正则吃的就是 Kotlin DSL 形状
// （`val releaseVersionCode = versionParts[0] * 1_000_000 + ...`），Groovy 的 `versionCode 1`
// 无从锚定。CLI 自己生成的 capacitor.settings.gradle 仍是 Groovy（每次 cap sync 整份重写，
// 改后缀会被无视），所以这里照模板原样 apply 进来。
pluginManagement {
    repositories {
        // 本机只解析得开 dl.google.com 与 repo.maven.apache.org，故沿用模板的 google()/mavenCentral()。
        // 构建机若只能走国内镜像，把 android-endpoint/settings.gradle.kts 的三条 aliyun 挪到最前面。
        google()
        mavenCentral()
    }
}

include(":app")
include(":capacitor-cordova-android-plugins")
project(":capacitor-cordova-android-plugins").projectDir = File(rootDir, "capacitor-cordova-android-plugins")

// 由 `npx cap sync android` 维护：把 node_modules/@capacitor/android/capacitor 挂成 :capacitor-android。
apply(from = "capacitor.settings.gradle")
