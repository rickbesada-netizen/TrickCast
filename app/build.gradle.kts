plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
    id("org.jetbrains.kotlin.plugin.compose")
}

android {
    namespace = "app.trickcast"
    compileSdk = 35

    defaultConfig {
        applicationId = "app.trickcast"
        minSdk = 26
        targetSdk = 35
        val run = System.getenv("GITHUB_RUN_NUMBER")?.toIntOrNull() ?: 0
        versionCode = 1 + run
        versionName = "1.0.$run"
        // Where builds are published; see Updates.kt.
        buildConfigField("String", "UPDATES", "\"https://github.com/rickbesada-netizen/TrickCast/releases/download/latest/\"")
        // Where the owner can end TrickCast; see Notice.kt.
        buildConfigField("String", "STATUS", "\"https://trickcast.netlify.app/api/status\"")
        testInstrumentationRunner = "androidx.test.runner.AndroidJUnitRunner"
    }

    // One permanent key, so new builds install over old ones.
    val key = rootProject.file("keystore/trickcast.jks")
    val keyPassword = System.getenv("TRICKCAST_KEY_PASSWORD")
        ?: rootProject.file("keystore/password.txt").takeIf { it.exists() }?.readText()?.trim()
    val permanent = if (key.exists() && !keyPassword.isNullOrEmpty()) {
        signingConfigs.create("trickcast") {
            storeFile = key
            storePassword = keyPassword
            keyAlias = "trickcast"
            this.keyPassword = keyPassword
        }
    } else null

    buildTypes {
        debug { // the computer that runs the phone tests
            buildConfigField("String", "UPDATES", "\"http://10.0.2.2:8998/\"")
            buildConfigField("String", "STATUS", "\"http://10.0.2.2:8998/status.json\"")
        }
        release {
            isMinifyEnabled = true
            isShrinkResources = true
            proguardFiles(getDefaultProguardFile("proguard-android-optimize.txt"), "proguard-rules.pro")
            signingConfig = permanent ?: signingConfigs.getByName("debug")
        }
    }
    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
    kotlinOptions { jvmTarget = "17" }
    buildFeatures {
        compose = true
        buildConfig = true
    }
    // The Go engine for real phones; x86_64 is for the emulator tests.
    defaultConfig { ndk { abiFilters += listOf("arm64-v8a", "armeabi-v7a", "x86_64") } }
}

dependencies {
    implementation(files("libs/engine.aar")) // built from /engine by tools/build_engine.sh
    implementation("androidx.core:core-ktx:1.15.0")
    implementation("androidx.activity:activity-compose:1.9.3")
    implementation("androidx.lifecycle:lifecycle-runtime-compose:2.8.7")
    implementation(platform("androidx.compose:compose-bom:2024.12.01"))
    implementation("androidx.compose.ui:ui")
    implementation("androidx.compose.material3:material3")
    androidTestImplementation("androidx.test:runner:1.6.2")
    androidTestImplementation("androidx.test.ext:junit:1.2.1")
    androidTestImplementation("androidx.test.uiautomator:uiautomator:2.3.0")
}
