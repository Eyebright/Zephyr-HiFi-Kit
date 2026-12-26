package hk.zephyr.streamendpoint

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.media.AudioAttributes
import android.media.AudioFocusRequest
import android.media.AudioManager
import android.media.MediaMetadata
import android.media.session.MediaSession
import android.media.session.PlaybackState
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.view.KeyEvent
import androidx.core.content.ContextCompat
import org.json.JSONObject
import java.util.concurrent.Executors

/**
 * The device's media identity: the session the system routes transport keys to
 * (IR remote on a streamer, bluetooth headset, lock-screen controls) and the
 * one the foreground notification mirrors.
 *
 * Owned by [ZatService] rather than the activity: a streamer plays with its
 * screen off and nobody ever opens the app, so the remote must work while only
 * the service runs. Media buttons arrive three ways, all handled here:
 * onMediaButtonEvent on the active session (the modern, priority path), the
 * legacy ACTION_MEDIA_BUTTON broadcast (some IR bridges use it), and
 * Activity.dispatchKeyEvent forwarded through [handleKeyEvent] when the UI is
 * up.
 */
class PlaybackMediaSession(
    private val context: Context,
    private val onError: (String) -> Unit
) {
    private val main = Handler(Looper.getMainLooper())
    private val executor = Executors.newFixedThreadPool(2)
    private val session = MediaSession(context, "ZephyrHiFiPlayback")
    @Volatile private var started = false
    private var connected = false
    private var stateName = ""
    @Volatile private var volume = 100
    private var receiver: BroadcastReceiver? = null

    // T17: the foreground service notification mirrors this session. The 1s
    // poll below is the single source of truth; ZatService reads these fields
    // when it rebuilds the notification.
    @Volatile var mediaTitle: String = ""
        private set
    @Volatile var mediaArtist: String = ""
        private set
    @Volatile var isPlaying: Boolean = false
        private set

    val token: MediaSession.Token get() = session.sessionToken

    companion object {
        /** The live session the service and notification drive, if any. */
        @Volatile var active: PlaybackMediaSession? = null
    }

    init {
        active = this
    }

    /** Notification-bar button press: replay it as a media key through the
     *  existing dispatch so buttons, IR remote and headsets behave identically. */
    fun notificationAction(action: String?) {
        val code = when (action) {
            ZatService.ACTION_PREV -> KeyEvent.KEYCODE_MEDIA_PREVIOUS
            ZatService.ACTION_NEXT -> KeyEvent.KEYCODE_MEDIA_NEXT
            ZatService.ACTION_PLAY_PAUSE -> KeyEvent.KEYCODE_MEDIA_PLAY_PAUSE
            else -> return
        }
        handleKeyEvent(KeyEvent(0L, 0L, code, KeyEvent.ACTION_DOWN, 0))
    }

    private val poll = object : Runnable {
        override fun run() {
            if (!started) return
            executor.execute {
                val state = runCatching { ZatCore.state() }.getOrNull()
                main.post {
                    if (started) update(state)
                    if (started) main.postDelayed(this, 1000)
                }
            }
        }
    }

    // Stock streamer firmware players keep audio focus for themselves, and
    // Android policy ducks or silences a media stream
    // that never asked. Taking the focus is what lets a third-party ZAT render
    // reach the DAC at all; the loss listener keeps the transport honest when
    // the stock app reasserts itself.
    private val focusListener = AudioManager.OnAudioFocusChangeListener { change ->
        when (change) {
            AudioManager.AUDIOFOCUS_LOSS,
            AudioManager.AUDIOFOCUS_LOSS_TRANSIENT -> if (isPlaying) togglePause()
        }
    }
    private var focusOwner = false

    private fun takeFocus() {
        if (focusOwner) return
        val audio = context.getSystemService(Context.AUDIO_SERVICE) as? AudioManager ?: return
        val request = AudioAttributes.Builder()
            .setUsage(AudioAttributes.USAGE_MEDIA)
            .setContentType(AudioAttributes.CONTENT_TYPE_MUSIC)
            .build()
        focusOwner = runCatching {
            audio.requestAudioFocus(
                AudioFocusRequest.Builder(AudioManager.AUDIOFOCUS_GAIN)
                    .setAudioAttributes(request)
                    .setWillPauseWhenDucked(false)
                    .setOnAudioFocusChangeListener(focusListener, main)
                    .build()) == AudioManager.AUDIOFOCUS_REQUEST_GRANTED
        }.getOrDefault(false)
    }

    private fun giveFocus() {
        if (!focusOwner) return
        focusOwner = false
        val audio = context.getSystemService(Context.AUDIO_SERVICE) as? AudioManager ?: return
        runCatching {
            audio.abandonAudioFocusRequest(
                AudioFocusRequest.Builder(AudioManager.AUDIOFOCUS_GAIN)
                    .setOnAudioFocusChangeListener(focusListener, main)
                    .build())
        }
    }

    private val callback = object : MediaSession.Callback() {
        override fun onMediaButtonEvent(mediaButtonIntent: Intent): Boolean =
            handleKeyEvent(keyEvent(mediaButtonIntent))
        override fun onPlay() = play()
        override fun onPause() = pause()
        override fun onSkipToNext() = next()
        override fun onSkipToPrevious() = previous()
        override fun onStop() = stopPlayback()
        // Volume lives on the on-screen slider and the server, not here: the
        // volume callbacks on MediaSession.Callback are not public API on
        // android.media.session (only MediaSessionCompat has them), and IR
        // VOLUME_UP/DOWN are handled by the system stream anyway.
    }

    init {
        session.setFlags(MediaSession.FLAG_HANDLES_MEDIA_BUTTONS or MediaSession.FLAG_HANDLES_TRANSPORT_CONTROLS)
        session.setCallback(callback, null)
        session.setPlaybackState(PlaybackState.Builder().setState(PlaybackState.STATE_NONE, 0, 0f).build())
    }

    fun start() {
        if (started) return
        started = true
        main.removeCallbacks(poll)
        main.post(poll)
        // Legacy media-button broadcast: some streamer IR bridges deliver keys
        // this way instead of through the active session.
        if (receiver == null) {
            val r = object : BroadcastReceiver() {
                override fun onReceive(c: Context?, intent: Intent?) {
                    if (intent?.action == Intent.ACTION_MEDIA_BUTTON &&
                        handleKeyEvent(keyEvent(intent))) {
                        abortBroadcast()
                    }
                }
            }
            receiver = r
            runCatching {
                ContextCompat.registerReceiver(context, r, IntentFilter(Intent.ACTION_MEDIA_BUTTON),
                    ContextCompat.RECEIVER_NOT_EXPORTED)
            }
        }
    }

    fun stop() {
        started = false
        main.removeCallbacks(poll)
        giveFocus()
        receiver?.let { runCatching { context.unregisterReceiver(it) } }
        receiver = null
        session.isActive = false
        session.setPlaybackState(PlaybackState.Builder().setState(PlaybackState.STATE_NONE, 0, 0f).build())
        session.setMetadata(null)
        mediaTitle = ""
        mediaArtist = ""
        isPlaying = false
        ZatService.instance?.notifyChanged()
    }

    fun release() {
        stop()
        if (active === this) active = null
        executor.shutdownNow()
        session.release()
    }

    /** On-screen remote: route a transport key through the same dispatch the
     *  IR remote and headset buttons use, so every path behaves identically. */
    fun pressKey(keyCode: Int) =
        handleKeyEvent(KeyEvent(0L, 0L, keyCode, KeyEvent.ACTION_DOWN, 0))

    /** On-screen volume slider; the same soft-volume the IR rocker drives. */
    fun volumeTo(v: Int) = setVolume(v)

    fun handleKeyEvent(event: KeyEvent?): Boolean {        if (!started || event == null || !isMediaKey(event.keyCode)) return false
        if (event.action == KeyEvent.ACTION_DOWN && event.repeatCount == 0) {
            when (event.keyCode) {
                KeyEvent.KEYCODE_MEDIA_PLAY_PAUSE, KeyEvent.KEYCODE_HEADSETHOOK -> togglePause()
                KeyEvent.KEYCODE_MEDIA_PLAY -> play()
                KeyEvent.KEYCODE_MEDIA_PAUSE -> pause()
                KeyEvent.KEYCODE_MEDIA_NEXT, KeyEvent.KEYCODE_MEDIA_FAST_FORWARD,
                KeyEvent.KEYCODE_MEDIA_SKIP_FORWARD -> next()
                KeyEvent.KEYCODE_MEDIA_PREVIOUS, KeyEvent.KEYCODE_MEDIA_REWIND,
                KeyEvent.KEYCODE_MEDIA_SKIP_BACKWARD -> previous()
                KeyEvent.KEYCODE_MEDIA_STOP -> stopPlayback()
            }
        }
        return true
    }

    private fun keyEvent(intent: Intent): KeyEvent? =
        if (Build.VERSION.SDK_INT >= 33) {
            intent.getParcelableExtra(Intent.EXTRA_KEY_EVENT, KeyEvent::class.java)
        } else {
            @Suppress("DEPRECATION")
            intent.getParcelableExtra(Intent.EXTRA_KEY_EVENT)
        }

    private fun isMediaKey(keyCode: Int): Boolean = when (keyCode) {
        KeyEvent.KEYCODE_MEDIA_PLAY_PAUSE,
        KeyEvent.KEYCODE_HEADSETHOOK,
        KeyEvent.KEYCODE_MEDIA_PLAY,
        KeyEvent.KEYCODE_MEDIA_PAUSE,
        KeyEvent.KEYCODE_MEDIA_NEXT,
        KeyEvent.KEYCODE_MEDIA_PREVIOUS,
        KeyEvent.KEYCODE_MEDIA_FAST_FORWARD,
        KeyEvent.KEYCODE_MEDIA_REWIND,
        KeyEvent.KEYCODE_MEDIA_SKIP_FORWARD,
        KeyEvent.KEYCODE_MEDIA_SKIP_BACKWARD,
        KeyEvent.KEYCODE_MEDIA_STOP -> true
        else -> false
    }

    private fun play() {
        if (started && stateName == "paused") togglePause()
    }

    private fun pause() {
        if (started && stateName == "playing") togglePause()
    }

    private fun togglePause() {
        if (!started) return
        submit(context.getString(R.string.playback_pause_failed)) { ZatCore.pauseResult() }
    }

    private fun next() {
        if (!started) return
        submit(context.getString(R.string.playback_next_failed)) { ZatCore.queueNext() }
    }

    private fun previous() {
        if (!started) return
        submit(context.getString(R.string.playback_prev_failed)) { ZatCore.queuePrev() }
    }

    private fun setVolume(target: Int) {
        if (!started) return
        val v = target.coerceIn(0, 100)
        volume = v
        executor.execute {
            runCatching { ZatCore.volume(v) }
                .onFailure { main.post { if (started) onError(context.getString(R.string.playback_volume_failed)) } }
            val state = runCatching { ZatCore.state() }.getOrNull()
            main.post { if (started) update(state) }
        }
    }

    private fun stopPlayback() {
        if (!started) return
        executor.execute {
            ZatCore.stopPlayback()
            val state = runCatching { ZatCore.state() }.getOrNull()
            main.post { if (started) update(state) }
        }
    }

    private fun submit(message: String, action: () -> JSONObject?) {
        executor.execute {
            try {
                val result = action()
                val error = result?.optString("error")
                if (!error.isNullOrEmpty()) throw IllegalStateException(error)
            } catch (error: Throwable) {
                main.post {
                    if (started) onError(context.getString(R.string.playback_error_format, message, error.message ?: context.getString(R.string.playback_unknown_error)))
                }
            } finally {
                val state = runCatching { ZatCore.state() }.getOrNull()
                main.post { if (started) update(state) }
            }
        }
    }

    private fun update(root: JSONObject?) {
        val playback = root?.optJSONObject("playback") ?: return
        connected = playback.optBoolean("connected")
        stateName = playback.optString("state")
        volume = playback.optInt("volume", volume)
        val title = playback.optString("title")
        val hasMedia = connected && (
            playback.optString("track_id").isNotEmpty() ||
                playback.optString("session_id").isNotEmpty() ||
                title.isNotEmpty() ||
                stateName in setOf("playing", "paused", "ready", "buffering")
            )
        val state = when {
            stateName == "playing" -> PlaybackState.STATE_PLAYING
            stateName == "paused" -> PlaybackState.STATE_PAUSED
            stateName in setOf("ready", "buffering") && hasMedia -> PlaybackState.STATE_BUFFERING
            stateName == "error" -> PlaybackState.STATE_ERROR
            hasMedia -> PlaybackState.STATE_PAUSED
            else -> PlaybackState.STATE_NONE
        }
        var actions = 0L
        if (connected) {
            actions = PlaybackState.ACTION_PLAY_PAUSE.toLong() or
                PlaybackState.ACTION_SKIP_TO_NEXT.toLong() or
                PlaybackState.ACTION_SKIP_TO_PREVIOUS.toLong() or
                PlaybackState.ACTION_STOP.toLong()
            if (hasMedia) actions = actions or PlaybackState.ACTION_SEEK_TO.toLong()
        }
        val rate = playback.optInt("rate")
        val pts = playback.optLong("pts")
        val position = if (rate > 0) pts * 1000L / rate else 0L
        val speed = if (state == PlaybackState.STATE_PLAYING) 1f else 0f
        session.isActive = started && connected
        if (connected && state != PlaybackState.STATE_NONE) takeFocus() else if (state == PlaybackState.STATE_NONE) giveFocus()
        session.setPlaybackState(
            PlaybackState.Builder()
                .setState(state, position, speed)
                .setActions(actions)
                .build()
        )
        if (title.isNotEmpty()) {
            val metadata = MediaMetadata.Builder()
                .putString(MediaMetadata.METADATA_KEY_TITLE, title)
                .putString(MediaMetadata.METADATA_KEY_ARTIST, playback.optString("artist"))
                .putString(MediaMetadata.METADATA_KEY_ALBUM, playback.optString("album"))
                .putLong(MediaMetadata.METADATA_KEY_DURATION, playback.optLong("duration_ms"))
                .build()
            session.setMetadata(metadata)
            mediaTitle = title
            mediaArtist = playback.optString("artist")
        } else {
            session.setMetadata(null)
            mediaTitle = ""
            mediaArtist = ""
        }
        isPlaying = state == PlaybackState.STATE_PLAYING
        // The 1s poll doubles as the notification refresh tick (T17).
        ZatService.instance?.notifyChanged()
    }
}
