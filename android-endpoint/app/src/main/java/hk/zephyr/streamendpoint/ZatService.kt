package hk.zephyr.streamendpoint

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.media.session.MediaSession
import android.net.wifi.WifiManager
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
    private var multicastLock: WifiManager.MulticastLock? = null
    private var mediaSession: PlaybackMediaSession? = null
    private var lastSignature = ""
    private val ui = android.os.Handler(android.os.Looper.getMainLooper())

    // NsdManager demands a looper thread, and a boot-woken endpoint has no
    // activity; tick the system-responder mirror from the service instead so
    // discovery works headless. enrollmentInfo reports port 0 once claimed, and
    // sync() then unregisters itself, so this stays cheap.
    private val announcerTick = object : Runnable {
        override fun run() {
            runCatching { EnrollmentAnnouncer.sync(this@ZatService) }
            ui.postDelayed(this, 5000)
        }
    }

    override fun onCreate() {
        super.onCreate()
        instance = this
        UsbPlaybackHost.get(this).attach()
        AudioOutputHost.get(this).attach()
        // The phone's own Android-16-style LAN filters need RX multicast for the
        // Go responder; the NSD mirror below does not, but both serve the same
        // discovery attempt.
        runCatching {
            multicastLock = (getSystemService(WIFI_SERVICE) as WifiManager)
                .createMulticastLock("zephyr:zat-mdns").apply { setReferenceCounted(false); acquire() }
        }
        ensureCore()
        // The media session lives with the service, not the activity: a streamer
        // plays with the screen off and the UI never open, and its IR remote (or a
        // bluetooth headset) must still steer playback. PlaybackMediaSession owns
        // the ACTION_MEDIA_BUTTON dispatch and the notification token.
        mediaSession = PlaybackMediaSession(this) { message ->
            android.widget.Toast.makeText(this, message, android.widget.Toast.LENGTH_SHORT).show()
        }.also { it.start() }
        ui.post(announcerTick)
    }

    /** Boot path: a broadcast receiver or alarm wakes the process, so the sink
     *  starts here rather than only from the activity. Saved pairing config wins;
     *  a fresh install starts unpaired and just advertises for approval. */
    private fun ensureCore() {
        // nativeState answers {"error":"not started"} when the core is down, which
        // is still valid JSON: only a real identity block means "already running".
        if (ZatCore.state()?.optJSONObject("identity") != null) return
        val saved = getSharedPreferences(MainActivity.PREFS, MODE_PRIVATE).getString(MainActivity.KEY_CONFIG, null)
        val cfg = runCatching { org.json.JSONObject(saved ?: "{}") }.getOrElse { org.json.JSONObject() }
        if (cfg.optString("data_dir").isEmpty()) cfg.put("data_dir", filesDir.absolutePath)
        if (cfg.optString("android_id").isEmpty())
            cfg.put("android_id", android.provider.Settings.Secure.getString(contentResolver, android.provider.Settings.Secure.ANDROID_ID) ?: "")
        if (cfg.optString("os_version").isEmpty()) cfg.put("os_version", "Android " + android.os.Build.VERSION.RELEASE)
        if (cfg.optString("listen_addr").isEmpty()) cfg.put("listen_addr", "127.0.0.1:8090")
        runCatching { ZatCore.start(cfg) }
    }

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        ensureChannel()
        lastSignature = ""
        // Android 12+ may refuse a mediaPlayback foreground service started from
        // BOOT_COMPLETED. Degrade to a plain started service instead of crashing:
        // the core keeps streaming for this session, and the next time the user
        // opens the activity the FGS start is allowed again and upgrades in place.
        runCatching { startForeground(NOTIF_ID, buildNotification()) }
            .onFailure { android.util.Log.w("ZatService", "foreground upgrade refused", it) }
        val pm = getSystemService(POWER_SERVICE) as PowerManager
        wakeLock = pm.newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "zephyr:zat").apply {
            setReferenceCounted(false)
            acquire()
        }
        return START_STICKY
    }

    override fun onDestroy() {
        if (instance === this) instance = null
        ui.removeCallbacks(announcerTick)
        mediaSession?.release()
        mediaSession = null
        EnrollmentAnnouncer.unregister()
        runCatching { multicastLock?.release() }
        multicastLock = null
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
                    .setMediaSession(token)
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
        const val ACTION_PREV = "hk.zephyr.streamendpoint.action.PREV"
        const val ACTION_NEXT = "hk.zephyr.streamendpoint.action.NEXT"
        const val ACTION_PLAY_PAUSE = "hk.zephyr.streamendpoint.action.PLAY_PAUSE"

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
