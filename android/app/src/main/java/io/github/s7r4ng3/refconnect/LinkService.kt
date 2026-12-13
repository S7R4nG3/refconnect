package io.github.s7r4ng3.refconnect

import android.annotation.SuppressLint
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.net.wifi.WifiManager
import android.os.Build
import android.os.IBinder
import android.os.PowerManager
import androidx.core.app.NotificationCompat
import androidx.core.app.ServiceCompat
import androidx.core.content.ContextCompat

/**
 * Keeps RefConnect running in the foreground for a session (Connect to
 * Disconnect), so the reflector keepalives and the radio's polls carry on
 * with the screen off. It holds a partial wake lock and a Wi-Fi lock; the
 * link itself lives in [Core].
 */
class LinkService : Service() {
    private var wake: PowerManager.WakeLock? = null
    private var wifi: WifiManager.WifiLock? = null

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (intent?.action == ACTION_DISCONNECT) {
            Core.disconnect() // stops this service
            return START_NOT_STICKY
        }
        ServiceCompat.startForeground(
            this, NOTIFICATION_ID, notification(this, Core.link.value.text),
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) ServiceInfo.FOREGROUND_SERVICE_TYPE_CONNECTED_DEVICE else 0,
        )
        running = true
        if (!Core.active.value) {
            // The session ended (e.g. the radio failed to open) before this
            // start was delivered. Android still requires startForeground
            // above; stopping now is what stop() deferred to us.
            stopSelf()
            return START_NOT_STICKY
        }
        acquireLocks()
        // A restarted process has no session to resume.
        return START_NOT_STICKY
    }

    @SuppressLint("WakelockTimeout") // held for the whole session, released in onDestroy
    private fun acquireLocks() {
        if (wake == null) {
            wake = getSystemService(PowerManager::class.java)
                .newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "RefConnect:link")
                .apply { acquire() }
        }
        if (wifi == null) {
            val mode = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                WifiManager.WIFI_MODE_FULL_LOW_LATENCY
            } else {
                @Suppress("DEPRECATION")
                WifiManager.WIFI_MODE_FULL_HIGH_PERF
            }
            wifi = applicationContext.getSystemService(WifiManager::class.java)
                .createWifiLock(mode, "RefConnect:link")
                .apply { acquire() }
        }
    }

    override fun onDestroy() {
        running = false
        wake?.takeIf { it.isHeld }?.release()
        wifi?.takeIf { it.isHeld }?.release()
        wake = null
        wifi = null
        super.onDestroy()
    }

    companion object {
        private const val CHANNEL_ID = "link"
        private const val NOTIFICATION_ID = 1
        private const val ACTION_DISCONNECT = "io.github.s7r4ng3.refconnect.DISCONNECT"

        /** The service is in the foreground; its notification may be updated. */
        @Volatile
        private var running = false

        fun createChannel(context: Context) {
            val ch = NotificationChannel(
                CHANNEL_ID, context.getString(R.string.notif_channel), NotificationManager.IMPORTANCE_LOW,
            )
            context.getSystemService(NotificationManager::class.java).createNotificationChannel(ch)
        }

        /** Call from a user action (Connect): Android limits background starts. */
        fun start(context: Context) {
            ContextCompat.startForegroundService(context, Intent(context, LinkService::class.java))
        }

        /**
         * Ends the session's service. Call after Core.active turns false.
         * Stopping a service that hasn't reached startForeground yet crashes
         * the app (ForegroundServiceDidNotStartInTimeException), so a start
         * still in flight is left to stop itself in onStartCommand.
         */
        fun stop(context: Context) {
            if (running) context.stopService(Intent(context, LinkService::class.java))
        }

        /** Shows [text] (the link state) in the session notification. */
        fun update(context: Context, text: String) {
            val nm = context.getSystemService(NotificationManager::class.java)
            // Once stopped, a notify would leave a stray ongoing notification.
            if (running && nm.areNotificationsEnabled()) nm.notify(NOTIFICATION_ID, notification(context, text))
        }

        private fun notification(context: Context, text: String): Notification {
            val open = PendingIntent.getActivity(
                context, 0, Intent(context, MainActivity::class.java),
                PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
            )
            val disconnect = PendingIntent.getService(
                context, 1, Intent(context, LinkService::class.java).setAction(ACTION_DISCONNECT),
                PendingIntent.FLAG_IMMUTABLE,
            )
            return NotificationCompat.Builder(context, CHANNEL_ID)
                .setSmallIcon(R.drawable.ic_notification)
                .setContentTitle(context.getString(R.string.app_name))
                .setContentText(text)
                .setContentIntent(open)
                .addAction(0, "Disconnect", disconnect)
                .setOngoing(true)
                .setOnlyAlertOnce(true)
                .setForegroundServiceBehavior(NotificationCompat.FOREGROUND_SERVICE_IMMEDIATE)
                .build()
        }
    }
}
