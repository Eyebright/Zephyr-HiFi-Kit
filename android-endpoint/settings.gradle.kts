pluginManagement {
    // Mirrors first: this build runs on a network where services.gradle.org and
    // repo.maven.apache.org are not reachable, while maven.aliyun.com and
    // dl.google.com are. The canonical repos stay as fallbacks.
    repositories {
        maven("https://maven.aliyun.com/repository/gradle-plugin")
        maven("https://maven.aliyun.com/repository/google")
        maven("https://maven.aliyun.com/repository/public")
        google()
        mavenCentral()
        gradlePluginPortal()
    }
}
dependencyResolutionManagement {
    repositoriesMode.set(RepositoriesMode.FAIL_ON_PROJECT_REPOS)
    repositories {
        maven("https://maven.aliyun.com/repository/google")
        maven("https://maven.aliyun.com/repository/public")
        google()
        mavenCentral()
    }
}
rootProject.name = "Zephyr-Connect"
include(":app")
