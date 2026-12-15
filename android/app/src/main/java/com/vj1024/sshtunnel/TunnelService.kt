package com.vj1024.sshtunnel

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.annotation.SuppressLint
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.content.pm.ServiceInfo
import android.graphics.drawable.Icon
import android.net.ConnectivityManager
import android.net.wifi.WifiManager
import android.os.Build
import android.os.Handler
import android.os.IBinder
import android.os.Looper
import android.os.PowerManager
import org.json.JSONObject

/**
 * Keeps the process alive while any tunnel is enabled, shows their state in
 * a persistent notification and reacts to network changes.
 */
class TunnelService : Service() {
    private var wakeLock: PowerManager.WakeLock? = null
    private var wifiLock: WifiManager.WifiLock? = null
    private var networkCallback: ConnectivityManager.NetworkCallback? = null
    private var stopAllRegistered = false
    private val handler = Handler(Looper.getMainLooper())

    private val onEvent = { json: String ->
        when (JSONObject(json).optString("type")) {
            "state" -> updateNotification()
            "config" -> {
                updateNotification()
                applyStableMode()
            }
        }
    }

    private val stopAll = object : BroadcastReceiver() {
        override fun onReceive(context: Context, intent: Intent) = Core.stopAllTunnels()
    }

    private var lastText: String? = null

    // State events arrive up to once a second while traffic flows; the
    // notification only changes when its text does.
    private val refresh = Runnable {
        val text = notificationText()
        if (text != lastText) {
            lastText = text
            getSystemService(NotificationManager::class.java).notify(NOTIFICATION_ID, buildNotification(text))
        }
    }

    // Before Android 13 the receiver flags do not exist; lint does not see the
    // version check. The broadcast is an explicit intent to this package only.
    @SuppressLint("UnspecifiedRegisterReceiverFlag")
    override fun onCreate() {
        super.onCreate()
        Core.init(this)
        showInForeground()
        Core.addListener(onEvent)

        val filter = IntentFilter(ACTION_STOP_ALL)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            registerReceiver(stopAll, filter, Context.RECEIVER_NOT_EXPORTED)
        } else {
            registerReceiver(stopAll, filter)
        }
        stopAllRegistered = true
        watchNetwork()
        applyStableMode()
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        // Every startForegroundService call must be followed by startForeground promptly.
        showInForeground()
        return START_STICKY
    }

    override fun onTaskRemoved(rootIntent: Intent?) {
        // Swiping the app away does not stop the tunnels the user enabled.
    }

    override fun onDestroy() {
        handler.removeCallbacks(refresh)
        Core.removeListener(onEvent)
        if (stopAllRegistered) unregisterReceiver(stopAll)
        networkCallback?.let { getSystemService(ConnectivityManager::class.java)?.unregisterNetworkCallback(it) }
        networkCallback = null
        releaseLocks()
        super.onDestroy()
    }

    override fun onBind(intent: Intent?): IBinder? = null

    private fun showInForeground() {
        val text = notificationText()
        lastText = text
        val notification = buildNotification(text)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
            // Android 14 requires the type to be passed here as well as declared in the manifest.
            startForeground(NOTIFICATION_ID, notification, ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE)
        } else {
            startForeground(NOTIFICATION_ID, notification)
        }
    }

    private fun updateNotification() {
        handler.removeCallbacks(refresh)
        handler.postDelayed(refresh, 500)
    }

    private fun notificationText(): String {
        val summary = Core.summary()
        return when {
            summary.needsAttention > 0 -> getString(R.string.notification_needs_attention, summary.needsAttention)
            summary.online > 0 -> getString(R.string.notification_online, summary.online, summary.total)
            else -> getString(R.string.notification_offline)
        }
    }

    private fun buildNotification(text: String): Notification {
        val manager = getSystemService(NotificationManager::class.java)
        manager.createNotificationChannel(
            NotificationChannel(CHANNEL_ID, getString(R.string.notification_channel), NotificationManager.IMPORTANCE_LOW).apply {
                setShowBadge(false)
            },
        )
        val flags = PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
        val open = PendingIntent.getActivity(this, 0, Intent(this, MainActivity::class.java), flags)
        val stop = PendingIntent.getBroadcast(
            this,
            1,
            Intent(ACTION_STOP_ALL).setPackage(packageName),
            flags,
        )
        return Notification.Builder(this, CHANNEL_ID)
            .setSmallIcon(R.drawable.ic_stat_tunnel)
            .setContentTitle(getString(R.string.app_name))
            .setContentText(text)
            .setContentIntent(open)
            .setOngoing(true)
            // The channel is IMPORTANCE_LOW, so updates stay quiet.
            .setOnlyAlertOnce(true)
            .setCategory(Notification.CATEGORY_SERVICE)
            .addAction(
                Notification.Action.Builder(
                    Icon.createWithResource(this, R.drawable.ic_stat_tunnel),
                    getString(R.string.notification_stop_all),
                    stop,
                ).build(),
            )
            .build()
    }

    /** Tells the engine whenever the default network changes so it can
     *  reconnect right away instead of waiting for the keepalive to expire. */
    private fun watchNetwork() {
        val connectivity = getSystemService(ConnectivityManager::class.java) ?: return
        val callback = object : ConnectivityManager.NetworkCallback() {
            override fun onAvailable(network: android.net.Network) = Core.networkChanged()

            override fun onLost(network: android.net.Network) {
                // Nothing to do while offline; onAvailable follows when a network is back.
            }
        }
        connectivity.registerDefaultNetworkCallback(callback)
        networkCallback = callback
    }

    /** Stable mode holds the CPU and the Wi-Fi radio awake. It reduces drops
     *  while the screen is off, at the cost of battery, so it is opt-in. */
    // The lock is meant to be held for as long as the service runs, not for a
    // fixed stretch, so it has no timeout; onDestroy releases it.
    @SuppressLint("WakelockTimeout")
    private fun applyStableMode() {
        if (Core.platformSetting("stableMode")) {
            if (wakeLock == null) {
                wakeLock = getSystemService(PowerManager::class.java)
                    .newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "ssh-tunnel:tunnels")
                    .apply {
                        setReferenceCounted(false)
                        acquire()
                    }
            }
            if (wifiLock == null) {
                val mode = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                    WifiManager.WIFI_MODE_FULL_LOW_LATENCY
                } else {
                    @Suppress("DEPRECATION")
                    WifiManager.WIFI_MODE_FULL_HIGH_PERF
                }
                wifiLock = applicationContext.getSystemService(WifiManager::class.java)
                    ?.createWifiLock(mode, "ssh-tunnel:tunnels")
                    ?.apply {
                        setReferenceCounted(false)
                        acquire()
                    }
            }
        } else {
            releaseLocks()
        }
    }

    private fun releaseLocks() {
        wakeLock?.let { if (it.isHeld) it.release() }
        wakeLock = null
        wifiLock?.let { if (it.isHeld) it.release() }
        wifiLock = null
    }

    private companion object {
        const val CHANNEL_ID = "tunnels"
        const val NOTIFICATION_ID = 1
        const val ACTION_STOP_ALL = "com.vj1024.sshtunnel.STOP_ALL"
    }
}
