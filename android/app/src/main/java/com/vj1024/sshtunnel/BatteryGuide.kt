package com.vj1024.sshtunnel

import android.content.Context
import android.content.Intent
import android.net.Uri
import android.provider.Settings

/**
 * Helps the user keep the app alive. Battery optimisation would otherwise
 * suspend the network for a background app sooner or later, and vendors
 * add their own "auto-start" managers on top.
 */
object BatteryGuide {
    fun open(context: Context) {
        val packageUri = Uri.parse("package:${context.packageName}")
        val attempts = listOf(
            Intent(Settings.ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS, packageUri),
            Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, packageUri),
        )
        for (intent in attempts) {
            try {
                context.startActivity(intent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
                return
            } catch (_: Exception) {
                // Not available on this device; try the next one.
            }
        }
    }
}
