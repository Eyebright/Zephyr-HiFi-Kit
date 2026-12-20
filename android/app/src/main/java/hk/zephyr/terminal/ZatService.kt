package hk.zephyr.terminal

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.media.session.MediaSession
import android.os.Bundle
import android.os.IBinder
import android.os.PowerManager

/**
 * Foreground service that keeps the terminal process alive while the Go ZAT sink
 * streams audio. The playback itself runs in the Go core; this service holds the
 * foreground notification and a partial wake lock so Android does not suspend the
 * socket or the AAudio render loop.
 *
 * T17: while [PlaybackMediaSession.active] exists the notification is a
 * MediaStyle one bound to that session token, so the lock screen and Android Auto
 * show artwork plus prev / play-pause / next. The session's existing 1s state
 * poll drives refreshes via [notifyChanged].
 */
class ZatService : Service() {

    private var wakeLock: PowerManager.WakeLock? = null
    private var lastSignature = ""

    override fun onCreate() {
        super.onCreate()
        instance = this
        UsbPlaybackHost.get(this).attach()
        AudioOutputHost.get(this).attach()
    }

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        ensureChannel()
        lastSignature = ""
        startForeground(NOTIF_ID, buildNotification())
        val pm = getSystemService(POWER_SERVICE) as PowerManager
        wakeLock = pm.newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "zephyr:zat").apply {
            setReferenceCounted(false)
            acquire()
        }
        return START_STICKY
    }

    override fun onDestroy() {
        if (instance === this) instance = null
        wakeLock?.let { if (it.isHeld) it.release() }
        wakeLock = null
        super.onDestroy()
    }

    private fun ensureChannel() {
        val nm = getSystemService(NotificationManager::class.java)
        if (nm.getNotificationChannel(CHANNEL_ID) == null) {
            nm.createNotificationChannel(
                NotificationChannel(CHANNEL_ID, getString(R.string.channel_name), NotificationManager.IMPORTANCE_LOW)
            )
        }
    }

    /** Re-post the notification when the media session state changed. Called
     *  from the session poll; re-posts only when the visible content differs. */
    fun notifyChanged() {
        val sig = notificationSignature()
        if (sig == lastSignature) return
        lastSignature = sig
        getSystemService(NotificationManager::class.java).notify(NOTIF_ID, buildNotification())
    }

    private fun notificationSignature(): String {
        val s = PlaybackMediaSession.active ?: return "plain"
        if (!s.mediaTitle.isEmpty()) return "t:" + s.mediaTitle + "|" + s.mediaArtist + "|" + s.isPlaying
        return "idle:" + s.isPlaying
    }

    private fun buildNotification(): Notification =
        PlaybackMediaSession.active?.let { mediaNotification(it.token) } ?: plainNotification()

    /** Fallback shown when the console (and its session) is not alive. */
    private fun plainNotification(): Notification =
        Notification.Builder(this, CHANNEL_ID)
            .setContentTitle(getString(R.string.app_name))
            .setContentText(getString(R.string.notif_text))
            .setSmallIcon(android.R.drawable.ic_media_play)
            .setOngoing(true)
            .build()

    private fun mediaNotification(token: MediaSession.Token): Notification {
        val session = PlaybackMediaSession.active ?: return plainNotification()
        val playing = session.isPlaying
        val playPause = Notification.Action.Builder(
            if (playing) android.R.drawable.ic_media_pause else android.R.drawable.ic_media_play,
            getString(if (playing) R.string.notif_pause else R.string.notif_play),
            buttonIntent(ACTION_PLAY_PAUSE, 2),
        ).build()
        val bundle = Bundle().apply { putParcelable(Notification.EXTRA_MEDIA_SESSION, token) }
        return Notification.Builder(this, CHANNEL_ID)
            .setContentTitle(if (session.mediaTitle.isNotEmpty()) session.mediaTitle else getString(R.string.app_name))
            .setContentText(
                if (session.mediaTitle.isNotEmpty()) {
                    session.mediaArtist.ifEmpty { getString(R.string.notif_text) }
                } else getString(R.string.notif_text),
            )
            .setSmallIcon(android.R.drawable.ic_media_play)
            .setOngoing(true)
            .setVisibility(Notification.VISIBILITY_PUBLIC)
            .setShowWhen(false)
            .addAction(
                Notification.Action.Builder(
                    android.R.drawable.ic_media_previous, getString(R.string.notif_prev),
                    buttonIntent(ACTION_PREV, 1),
                ).build(),
            )
            .addAction(playPause)
            .addAction(
                Notification.Action.Builder(
                    android.R.drawable.ic_media_next, getString(R.string.notif_next),
                    buttonIntent(ACTION_NEXT, 3),
                ).build(),
            )
            .setStyle(
                Notification.MediaStyle()
                    .setMediaSession(bundle)
                    .setShowActionsInCompactView(0, 1, 2),
            )
            .build()
    }

    private fun buttonIntent(action: String, requestCode: Int): PendingIntent =
        PendingIntent.getBroadcast(
            this, requestCode,
            Intent(this, PlaybackButtonReceiver::class.java).setAction(action),
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )

    companion object {
        const val CHANNEL_ID = "zat_playback"
        const val NOTIF_ID = 1
        const val ACTION_PREV = "hk.zephyr.terminal.action.PREV"
        const val ACTION_NEXT = "hk.zephyr.terminal.action.NEXT"
        const val ACTION_PLAY_PAUSE = "hk.zephyr.terminal.action.PLAY_PAUSE"

        /** Set while the foreground service lives; the media poll posts updates here. */
        @Volatile var instance: ZatService? = null
    }
}

/** Internal receiver for the three MediaStyle buttons; forwards them to the
 *  live media session exactly like a headset key would. */
class PlaybackButtonReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context?, intent: Intent?) {
        PlaybackMediaSession.active?.notificationAction(intent?.action)
    }
}
