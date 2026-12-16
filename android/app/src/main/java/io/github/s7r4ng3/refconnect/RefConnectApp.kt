package io.github.s7r4ng3.refconnect

import android.app.Application

class RefConnectApp : Application() {
    override fun onCreate() {
        super.onCreate()
        LinkService.createChannel(this)
        Core.init(this)
    }
}
