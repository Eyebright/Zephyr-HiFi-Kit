// 顶层构建脚本（Kotlin DSL 改写自 Capacitor 6 模板的 build.gradle）。
// AGP / Kotlin 版本与 android-endpoint 对齐（8.5.2 / 1.9.24）：两者共用同一台构建机、
// 同一份 Gradle 8.7 与同一份依赖缓存，版本一致才能复用已下载的工件。
buildscript {
    repositories {
        google()
        mavenCentral()
    }
    dependencies {
        classpath("com.android.tools.build:gradle:8.5.2")
        classpath("org.jetbrains.kotlin:kotlin-gradle-plugin:1.9.24")
    }
}

// 模板用 Groovy 的 ext {} 集中声明 androidx 版本，:capacitor-android 与 cordova 插件模块
// 都以 rootProject.ext.xxx 读取，故这份文件保持 Groovy 且保持原名（由 cap 工具链约定）。
apply(from = "variables.gradle")

allprojects {
    repositories {
        google()
        mavenCentral()
    }
}

tasks.register<Delete>("clean") {
    delete(rootProject.layout.buildDirectory)
}
