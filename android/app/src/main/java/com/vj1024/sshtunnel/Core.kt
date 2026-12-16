package com.vj1024.sshtunnel

import android.annotation.SuppressLint
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.util.Log
import mobile.Engine
import mobile.Mobile
import org.json.JSONArray
import org.json.JSONObject
import java.util.concurrent.CopyOnWriteArrayList

/**
 * Owns the Go engine for the whole process. The activity and the service
 * both reach it through here, so tunnels outlive the UI.
 */
// The context kept here is the application context, which lives as long as
// the process does.
@SuppressLint("StaticFieldLeak")
object Core {
    private const val TAG = "ssh-tunnel"

    private lateinit var app: Context

    // Set once the engine is up. Until then calls fail with initError, which
    // the UI shows, instead of the app crashing at every launch.
    @Volatile
    private var engine: Engine? = null

    @Volatile
    private var initError: Exception? = null
    private val listeners = CopyOnWriteArrayList<(String) -> Unit>()

    /**
     * Loads the configuration and starts the engine. Calling it again is
     * harmless; after a failure the next call tries once more.
     */
    fun init(context: Context) {
        if (engine != null) return
        synchronized(this) {
            if (engine != null) return
            app = context.applicationContext
            try {
                val store = SecureStore(app)
                val created = Mobile.newEngine(store) // gomobile puts constructors in the Mobile class
                created.setEventListener { json ->
                    for (listener in listeners) listener(json)
                    if (isConfigEvent(json)) syncService()
                }
                created.start()
                engine = created
                initError = null
                if (store.discarded) created.log("warn", app.getString(R.string.log_config_discarded))
                // Saved tunnels that are enabled need the service from the start.
                syncService()
            } catch (e: Exception) {
                initError = e
                Log.e(TAG, "cannot start the engine", e)
            }
        }
    }

    /**
     * Runs an API method and returns its JSON result. platform.* methods
     * that need the Android framework are answered here, the rest goes to Go.
     * Throws on failure with a message meant for the user.
     */
    fun call(method: String, paramsJson: String): String {
        when (method) {
            "platform.get" -> return JSONObject()
                .put("id", "android")
                .put("name", app.getString(R.string.app_name))
                .put("version", versionName())
                .put("features", JSONArray(listOf("autostart", "wakeLock", "battery", "openUrl", "importKey")))
                .put("settings", platformSettings())
                .toString()

            "platform.openUrl" -> {
                val url = params(paramsJson).optString("url")
                if (!url.startsWith("http://") && !url.startsWith("https://")) {
                    throw IllegalArgumentException("只允许打开 http/https 链接")
                }
                app.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(url)).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
                return "null"
            }

            "platform.batteryGuide" -> {
                BatteryGuide.open(app)
                return "null"
            }
        }
        val e = engine ?: throw IllegalStateException(initError?.message ?: app.getString(R.string.engine_not_ready))
        return e.call(method, paramsJson)
    }

    /** Sends the current state and a config signal to the UI, for a page that
     *  was not listening for a while and missed the events. */
    fun resync() {
        val e = engine ?: return
        try {
            val state = e.call("state.get", "null")
            for (listener in listeners) listener("""{"type":"state","data":$state}""")
            for (listener in listeners) listener("""{"type":"config"}""")
        } catch (ex: Exception) {
            Log.w(TAG, "cannot resync the UI", ex)
        }
    }

    /** Runs the foreground service while any tunnel is enabled and stops it otherwise. */
    fun syncService() {
        try {
            val intent = Intent(app, TunnelService::class.java)
            if (anyTunnelEnabled()) app.startForegroundService(intent) else app.stopService(intent)
        } catch (e: Exception) {
            // Android 12+ refuses to start a foreground service from the background.
            Log.w(TAG, "cannot update the tunnel service", e)
        }
    }

    fun networkChanged() {
        engine?.networkChanged()
    }

    fun platformSetting(name: String): Boolean = platformSettings().optBoolean(name)

    fun addListener(listener: (String) -> Unit) {
        listeners.add(listener)
    }

    fun removeListener(listener: (String) -> Unit) {
        listeners.remove(listener)
    }

    /** Disables every tunnel; the service then stops itself. */
    fun stopAllTunnels() {
        try {
            eachTunnel { tunnel ->
                if (tunnel.optBoolean("enabled")) {
                    engine?.call(
                        "tunnel.setEnabled",
                        JSONObject().put("id", tunnel.optString("id")).put("enabled", false).toString(),
                    )
                }
            }
        } catch (e: Exception) {
            Log.w(TAG, "cannot stop the tunnels", e)
        }
    }

    class Summary(val online: Int, val total: Int, val needsAttention: Int)

    /** Counts for the notification. */
    fun summary(): Summary = try {
        val total = config().optJSONArray("servers")?.length() ?: 0
        val servers = JSONObject(call("state.get", "null")).optJSONArray("servers") ?: JSONArray()
        var online = 0
        var attention = 0
        for (i in 0 until servers.length()) {
            when (servers.optJSONObject(i)?.optString("state")) {
                "connected" -> online++
                "error" -> attention++
            }
        }
        Summary(online, total, attention)
    } catch (e: Exception) {
        Log.w(TAG, "cannot read the state", e)
        Summary(0, 0, 0)
    }

    private fun config(): JSONObject = JSONObject(call("config.get", "null"))

    private fun eachTunnel(action: (JSONObject) -> Unit) {
        val servers = config().optJSONArray("servers") ?: return
        for (i in 0 until servers.length()) {
            val tunnels = servers.optJSONObject(i)?.optJSONArray("tunnels") ?: continue
            for (j in 0 until tunnels.length()) tunnels.optJSONObject(j)?.let(action)
        }
    }

    private fun anyTunnelEnabled(): Boolean {
        var found = false
        eachTunnel { if (it.optBoolean("enabled")) found = true }
        return found
    }

    private fun platformSettings(): JSONObject = runCatching {
        config().optJSONObject("settings")?.optJSONObject("platform") ?: JSONObject()
    }.getOrDefault(JSONObject())

    private fun params(json: String): JSONObject =
        if (json.isBlank() || json == "null") JSONObject() else JSONObject(json)

    private fun isConfigEvent(json: String): Boolean =
        runCatching { JSONObject(json).optString("type") == "config" }.getOrDefault(false)

    @Suppress("DEPRECATION")
    private fun versionName(): String = app.packageManager.getPackageInfo(app.packageName, 0).versionName ?: ""
}
