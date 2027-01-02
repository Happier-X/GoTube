plugins {
    id("com.android.application") version "8.13.2"
    id("org.jetbrains.kotlin.android") version "2.2.21"
}

val abiSources = tasks.register<Sync>("copySpiderAbi") {
    from("../../client") { include("Spider.kt", "SpiderDebug.kt", "CatvodRootProxy.kt") }
    into(layout.buildDirectory.dir("generated/spider"))
}
android {
    namespace = "dev.gotube.guardhost"
    compileSdk = 36
    defaultConfig {
        applicationId = "dev.gotube.guardhost"
        minSdk = 29
        targetSdk = 36
        versionCode = 1
        versionName = "1.0"
    }
    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
    sourceSets["main"].java.srcDir("build/generated/spider")
    sourceSets["main"].assets.srcDir("private/assets")
}
kotlin { compilerOptions { jvmTarget.set(org.jetbrains.kotlin.gradle.dsl.JvmTarget.JVM_17) } }
dependencies {
    implementation("androidx.annotation:annotation:1.9.1")
    implementation("com.squareup.okhttp3:okhttp:4.12.0")
    implementation("org.jsoup:jsoup:1.21.2")
}
tasks.named("preBuild") {
    dependsOn(abiSources)
    doFirst {
        require(file("private/assets/sites.json").isFile && file("private/assets/provider.jar").isFile) {
            "Run prepare.mjs with a reviewed subscription and its pinned JAR first"
        }
    }
}
