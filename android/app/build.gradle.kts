import java.util.Properties

plugins {
    id("com.android.application")
}

android {
    namespace = "com.vj1024.sshtunnel"
    compileSdk = 37

    defaultConfig {
        applicationId = "com.vj1024.sshtunnel"
        minSdk = 26
        targetSdk = 34
        versionCode = 1
        versionName = "0.1.0"
    }

    signingConfigs {
        // Releases are signed with the keystore described in android/keystore.properties.
        // Without one, the debug keystore is used: fine for sideloading, not for publishing.
        val propsFile = rootProject.file("keystore.properties")
        if (propsFile.exists()) {
            create("release") {
                val props = Properties().apply { propsFile.inputStream().use { load(it) } }
                storeFile = rootProject.file(props.getProperty("storeFile"))
                storePassword = props.getProperty("storePassword")
                keyAlias = props.getProperty("keyAlias")
                keyPassword = props.getProperty("keyPassword")
            }
        }
    }

    buildTypes {
        release {
            isMinifyEnabled = false
            signingConfig = signingConfigs.findByName("release") ?: signingConfigs.getByName("debug")
        }
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }

    packaging {
        jniLibs {
            // The Go engine is built stripped already; the NDK's strip cannot handle it.
            keepDebugSymbols += "**/libgojni.so"
        }
    }
}

dependencies {
    // The Go engine, built by scripts/build-android-engine.sh.
    implementation(files("libs/engine.aar"))
    // WebViewAssetLoader serves the bundled UI from a secure https:// origin.
    implementation("androidx.webkit:webkit:1.18.0")
}
