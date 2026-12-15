package com.vj1024.sshtunnel

import android.app.Application

class App : Application() {
    override fun onCreate() {
        super.onCreate()
        Core.init(this)
    }
}
