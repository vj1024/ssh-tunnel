package com.vj1024.sshtunnel

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.util.Log

/** Starts the tunnels after a reboot when the user asked for it. */
class BootReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        if (intent.action != Intent.ACTION_BOOT_COMPLETED) return
        try {
            Core.init(context)
            if (Core.platformSetting("autostart")) Core.syncService()
        } catch (e: Exception) {
            // For example the Keystore is not available yet; the user can open the app instead.
            Log.w("ssh-tunnel", "cannot start tunnels after boot", e)
        }
    }
}
