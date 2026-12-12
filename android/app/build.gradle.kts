import java.security.MessageDigest
import java.time.Duration
import java.util.Properties

plugins {
    alias(libs.plugins.android.application)
    alias(libs.plugins.kotlin.android)
    alias(libs.plugins.kotlin.compose)
    alias(libs.plugins.ksp)
}

// Firebase is configured from a file kept outside the repository. Without
// it the app builds and runs with push notifications turned off.
val product = Properties().apply { rootProject.file("../version.properties").inputStream().use { load(it) } }
val devBuild = providers.gradleProperty("devBuild").orNull == "true"
val officialRelease = providers.gradleProperty("officialRelease").orNull == "true"
val buildCommit = providers.gradleProperty("buildCommit").getOrElse("unknown")
val configDir = File(System.getProperty("user.home"), ".config/remote-agent")
val googleServices = File(configDir, "google-services.json")
// -PappIdSuffix=.v2dev builds a copy that installs next to the real app,
// e.g. to test against a local server without touching its account. The
// Firebase config names the real package only, so the copy has no push.
val appIdSuffix = providers.gradleProperty("appIdSuffix").getOrElse(if (devBuild) ".dev" else "")
val pushEnabled = googleServices.exists() && !devBuild && appIdSuffix.isEmpty()
if (pushEnabled) {
    googleServices.copyTo(file("google-services.json"), overwrite = true)
    apply(plugin = "com.google.gms.google-services")
} else {
    file("google-services.json").delete()
}

// Release signing, also kept outside the repository:
// signing.properties has storeFile, storePassword, keyAlias, keyPassword.
val signingFile = File(configDir, "signing.properties")
val signing = Properties().apply { if (signingFile.exists()) signingFile.inputStream().use { load(it) } }

if (officialRelease || providers.gradleProperty("requireSigning").orNull == "true") {
    require(signingFile.exists()) { "CI APK builds require fixed signing.properties" }
}
if (officialRelease) {
    require(pushEnabled) { "Official releases require Firebase client configuration" }
}

android {
    sourceSets.getByName("test").java.srcDir(rootProject.file("../testdata/projection/kotlin"))
    sourceSets.getByName("androidTest").assets.srcDir(rootProject.file("../testdata/schedules"))
    sourceSets.getByName("androidTest").assets.srcDir(rootProject.file("../testdata/pdf"))
    namespace = "io.github.lewin671.remoteagent"
    compileSdk = 36

    defaultConfig {
        applicationId = "io.github.lewin671.remoteagent"
        testInstrumentationRunner = "androidx.test.runner.AndroidJUnitRunner"
        minSdk = 26
        targetSdk = 35
        versionCode = product.getProperty("androidVersionCode").toInt()
        versionName = product.getProperty("version") + if (devBuild) "-dev.${buildCommit.take(7)}" else ""
        resValue("string", "build_commit", buildCommit)
        resValue("bool", "push_enabled", pushEnabled.toString())
        resValue("string", "app_name", if (appIdSuffix.isEmpty()) "remote-agent" else "remote-agent $appIdSuffix")
        if (appIdSuffix.isNotEmpty()) applicationIdSuffix = appIdSuffix
    }

    signingConfigs {
        if (signingFile.exists()) {
            create("release") {
                storeFile = File(configDir, signing.getProperty("storeFile"))
                storePassword = signing.getProperty("storePassword")
                keyAlias = signing.getProperty("keyAlias")
                keyPassword = signing.getProperty("keyPassword")
            }
        }
    }

    buildTypes {
        debug {
            // A fresh runner's debug key would prevent updating the previous
            // development APK. CI copies use the fixed key, with a separate ID.
            if (devBuild && signingFile.exists()) signingConfig = signingConfigs.getByName("release")
        }
        release {
            isMinifyEnabled = true
            isShrinkResources = true
            proguardFiles(getDefaultProguardFile("proguard-android-optimize.txt"), "proguard-rules.pro")
            ndk {
                // Release APK ships arm64-v8a only; debug / .dev retain x86_64 for emulators.
                abiFilters += "arm64-v8a"
            }
            // Without a release key the release build is signed with the
            // debug key, which is enough to test it with R8.
            signingConfig = if (signingFile.exists()) signingConfigs.getByName("release") else signingConfigs.getByName("debug")
        }
        // The release build (R8 and all) that may talk to a local server
        // over plain HTTP, for testing against a dev server.
        create("minified") {
            initWith(getByName("release"))
            matchingFallbacks += "release"
            signingConfig = signingConfigs.getByName("debug")
        }
    }

    testOptions.unitTests.isIncludeAndroidResources = true

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
    buildFeatures {
        compose = true
        // BuildConfig holds the version, so with it every release compiles
        // different classes. Without it a release that changes nothing
        // under android/ takes KSP's and the compiler's output from Gradle's
        // build cache. R8 still runs: its inputs include the manifest. The
        // commit and the push switch are resources instead.
        buildConfig = false
    }
    packaging {
        resources.excludes += setOf(
            "META-INF/versions/**",
            "META-INF/*.kotlin_module",
            "META-INF/com/android/build/gradle/**",
            "META-INF/DEPENDENCIES",
            "META-INF/LICENSE*",
            "META-INF/NOTICE*",
            "kotlin/**",
            "DebugProbesKt.bin",
        )
    }
    androidResources {
        localeFilters += listOf("en", "b+zh+Hans", "zh-rCN")
    }
}

kotlin {
    jvmToolchain(17)
}

composeCompiler {
    stabilityConfigurationFiles.add(layout.projectDirectory.file("compose-stability.conf"))
}

// Resolve Robolectric's android-all-instrumented SDK jars through Gradle so unit
// tests never download from Maven Central at runtime and CI caches them in
// ~/.gradle/caches. Separate configurations prevent Gradle from conflict-resolving
// different versions of the same group:artifact.
val robolectricSdkConfigs = listOf(
    "30" to libs.robolectric.android.all.sdk30,
    "35" to libs.robolectric.android.all.sdk35,
).map { (api, dep) ->
    configurations.create("robolectricSdk$api") {
        isCanBeConsumed = false
        isCanBeResolved = true
        isTransitive = false
    }.also { cfg ->
        dependencies.add(cfg.name, dep)
    }
}

abstract class WriteRobolectricDepsTask : DefaultTask() {
    @get:InputFiles
    @get:PathSensitive(PathSensitivity.ABSOLUTE)
    abstract val sdkJars: ConfigurableFileCollection

    @get:OutputFile
    abstract val outputFile: RegularFileProperty

    @TaskAction
    fun generate() {
        val props = Properties()
        for (jar in sdkJars.files.sortedBy { it.name }) {
            val prefix = "android-all-instrumented-"
            val suffix = ".jar"
            require(jar.name.startsWith(prefix) && jar.name.endsWith(suffix)) {
                "Unexpected Robolectric SDK jar name: ${jar.name}"
            }
            val version = jar.name.removePrefix(prefix).removeSuffix(suffix)
            props.setProperty("org.robolectric:android-all-instrumented:$version", jar.absolutePath)
        }
        val target = outputFile.get().asFile
        target.parentFile.mkdirs()
        target.outputStream().use { props.store(it, "Gradle-resolved Robolectric SDK jars") }
    }
}

val robolectricDepsFile = layout.buildDirectory.file("robolectric/robolectric-deps.properties")
val writeRobolectricDeps by tasks.registering(WriteRobolectricDepsTask::class) {
    robolectricSdkConfigs.forEach { sdkJars.from(it) }
    outputFile.set(robolectricDepsFile)
}

// Shared test vectors and screen goldens read by unit tests live outside this build.
val corebindHostDir = rootProject.file("../build/core/android-host")
val corebindHostLib = corebindHostDir.resolve(if (System.getProperty("os.name").lowercase().contains("mac")) "libgojni.dylib" else "libgojni.so")
tasks.withType<Test>().configureEach {
    timeout.set(Duration.ofMinutes(5))
    // Robolectric classes remain ordered within each JVM. Independent forks
    // isolate Android statics while overlapping class startup and UI fixtures.
    maxParallelForks = minOf(2, Runtime.getRuntime().availableProcessors())
    dependsOn(":core:buildCorebindHost", writeRobolectricDeps)
    inputs.file(corebindHostLib).withPathSensitivity(PathSensitivity.RELATIVE)
    robolectricSdkConfigs.forEach { inputs.files(it).withPathSensitivity(PathSensitivity.NONE) }
    systemProperty("java.library.path", corebindHostDir.absolutePath)
    systemProperty("org.robolectric.packagesToNotAcquire", "go.,io.github.lewin671.remoteagent.corebind.")
    systemProperty("robolectric.offline", "true")
    systemProperty("robolectric-deps.properties", robolectricDepsFile.get().asFile.absolutePath)
    inputs.file(rootProject.file("../i18n/locale-vectors.json")).withPathSensitivity(PathSensitivity.NONE)
    inputs.dir(file("schemas")).withPathSensitivity(PathSensitivity.RELATIVE)
    systemProperty("cacheSchemas", file("schemas").absolutePath)
    inputs.file(rootProject.file("../testdata/projection/vectors.json")).withPathSensitivity(PathSensitivity.NONE)
    systemProperty("projectionVectors", rootProject.file("../testdata/projection/vectors.json").absolutePath)
    inputs.file(rootProject.file("../testdata/schedules/clients.json")).withPathSensitivity(PathSensitivity.NONE)
    systemProperty("scheduleClients", rootProject.file("../testdata/schedules/clients.json").absolutePath)
    inputs.file(rootProject.file("../testdata/terminal/history-sgr.json")).withPathSensitivity(PathSensitivity.NONE)
    inputs.dir(rootProject.file("../testdata/screens")).withPathSensitivity(PathSensitivity.RELATIVE)
    systemProperty("screenGoldens", rootProject.file("../testdata/screens").absolutePath)
}

ksp {
    arg("room.schemaLocation", "$projectDir/schemas")
}

dependencies {
    implementation(project(":core"))
    implementation(project(":terminal"))
    implementation(files(rootProject.file("../build/core/android/corebind.aar")) {
        builtBy(":core:buildCorebindAar")
    })

    implementation(platform(libs.compose.bom))
    implementation(libs.compose.ui)
    implementation(libs.compose.ui.tooling.preview)
    implementation(libs.compose.material3)
    debugImplementation(libs.compose.ui.tooling)
    implementation(libs.core.ktx)
    implementation(libs.activity.compose)
    constraints {
        implementation(libs.fragment)
    }
    implementation(libs.lifecycle.runtime.compose)
    implementation(libs.lifecycle.process)
    implementation(libs.navigation.compose)
    implementation(libs.coroutines.android)

    implementation(libs.room.runtime)
    implementation(libs.room.ktx)
    ksp(libs.room.compiler)
    implementation(libs.datastore.preferences)
    implementation(libs.work.runtime)

    implementation(libs.camera.camera2)
    implementation(libs.camera.lifecycle)
    implementation(libs.camera.view) {
        exclude(group = "androidx.camera", module = "camera-video")
    }
    implementation(libs.zxing)

    implementation(platform(libs.firebase.bom))
    implementation(libs.firebase.messaging)
    implementation(libs.webrtc)

    testImplementation(testFixtures(project(":core")))
    testImplementation(libs.junit)
    testImplementation(libs.robolectric)
    testImplementation(platform(libs.compose.bom))
    testImplementation(libs.compose.ui.test)
    testImplementation(libs.coroutines.test)
    testImplementation(libs.serialization.json)
    androidTestImplementation(testFixtures(project(":core")))
    androidTestImplementation(platform(libs.compose.bom))
    androidTestImplementation(libs.compose.ui.test)
    androidTestImplementation(libs.android.test.runner)
    androidTestImplementation(libs.serialization.json)
    debugImplementation(libs.compose.ui.test.manifest)
}

val verifyWebrtcChecksum by tasks.registering {
    val artifacts = configurations.named("releaseRuntimeClasspath").map {
        it.incoming.artifactView {
            componentFilter { id ->
                id is org.gradle.api.artifacts.component.ModuleComponentIdentifier &&
                    id.group == "io.github.webrtc-sdk" &&
                    id.module == "android"
            }
        }.files
    }
    inputs.files(artifacts)
    doLast {
        val files = artifacts.get().files
        check(files.size == 1) { "Expected single io.github.webrtc-sdk:android AAR, got: $files" }
        val aar = files.single()
        val digest = MessageDigest.getInstance("SHA-256")
            .digest(aar.readBytes())
            .joinToString("") { b: Byte -> "%02x".format(b) }
        val expected = "1872dda4e3bf7d6ea6f7c6e11861332081c57081a1e62fc82fab72415c69c84c"
        check(digest == expected) { "WebRTC AAR SHA-256 mismatch: $digest != $expected" }
    }
}
tasks.matching { it.name == "preBuild" }.configureEach {
    dependsOn(verifyWebrtcChecksum, ":core:buildCorebindAar")
}
