package hk.zephyr.streamendpoint

import android.content.Context
import android.media.AudioAttributes
import android.media.AudioDeviceInfo
import android.media.AudioFocusRequest
import android.media.AudioFormat
import android.media.AudioManager
import android.media.AudioTrack
import kotlin.math.PI
import kotlin.math.sin

/**
 * Sound probe for streamer boxes. A box with no built-in speaker may have its
 * firmware engine holding the DAC, so "default" can open as a silent dummy
 * sink: SETUP reports ok, the stream flows, and nothing is heard. This plays a
 * short tone through AudioTrack pinned to one concrete output at a time, so
 * the listener can hear with their own ears which sink actually reaches the
 * DAC — the answer is the device to pick on the server (and:… id).
 */
object OutputProbe {
    @Volatile private var track: AudioTrack? = null
    @Volatile private var focusOwner = false
    private val noopListener = AudioManager.OnAudioFocusChangeListener { }

    // The probe must own audio focus or a streamer firmware player that keeps
    // it will duck the tone to silence, turning "no sound from this sink" into
    // a false verdict.
    private fun takeFocus(context: Context) {
        if (focusOwner) return
        val audio = context.getSystemService(Context.AUDIO_SERVICE) as? AudioManager ?: return
        val attrs = AudioAttributes.Builder()
            .setUsage(AudioAttributes.USAGE_MEDIA)
            .setContentType(AudioAttributes.CONTENT_TYPE_MUSIC)
            .build()
        focusOwner = runCatching {
            audio.requestAudioFocus(
                AudioFocusRequest.Builder(AudioManager.AUDIOFOCUS_GAIN)
                    .setAudioAttributes(attrs)
                    .setOnAudioFocusChangeListener(noopListener)
                    .build()) == AudioManager.AUDIOFOCUS_REQUEST_GRANTED
        }.getOrDefault(false)
    }

    private fun giveFocus(context: Context) {
        if (!focusOwner) return
        focusOwner = false
        val audio = context.getSystemService(Context.AUDIO_SERVICE) as? AudioManager ?: return
        runCatching {
            audio.abandonAudioFocusRequest(
                AudioFocusRequest.Builder(AudioManager.AUDIOFOCUS_GAIN)
                    .setOnAudioFocusChangeListener(noopListener)
                    .build())
        }
    }

    fun sinks(context: Context): List<AudioDeviceInfo> {
        val audio = context.getSystemService(Context.AUDIO_SERVICE) as? AudioManager ?: return emptyList()
        return audio.getDevices(AudioManager.GET_DEVICES_OUTPUTS).filter { it.isSink }.distinctBy { it.id }
    }

    fun label(context: Context, device: AudioDeviceInfo): String {
        val product = device.productName?.toString()?.takeIf { it.isNotEmpty() }
            ?: AudioOutputHost.typeName(device.type)
        return "$product · #${device.id}"
    }

    /** 2 s of 440 Hz stereo at half scale, pinned to one sink. */
    fun play(context: Context, device: AudioDeviceInfo) {
        stop()
        takeFocus(context)
        val rate = 44100
        val frames = rate * 2
        val data = ShortArray(frames * 2)
        for (i in 0 until frames) {
            val v = (sin(2.0 * PI * 440.0 * i / rate) * 12000.0).toInt().toShort()
            data[i * 2] = v
            data[i * 2 + 1] = v
        }
        val format = AudioFormat.Builder()
            .setEncoding(AudioFormat.ENCODING_PCM_16BIT)
            .setSampleRate(rate)
            .setChannelMask(AudioFormat.CHANNEL_OUT_STEREO)
            .build()
        val attrs = AudioAttributes.Builder()
            .setUsage(AudioAttributes.USAGE_MEDIA)
            .setContentType(AudioAttributes.CONTENT_TYPE_MUSIC)
            .build()
        val t = runCatching {
            AudioTrack.Builder()
                .setAudioAttributes(attrs)
                .setAudioFormat(format)
                .setBufferSizeInBytes(data.size * 2)
                .setTransferMode(AudioTrack.MODE_STATIC)
                .build()
        }.getOrNull() ?: return
        runCatching { t.setPreferredDevice(device) }
        runCatching { t.write(data, 0, data.size) }
        runCatching { t.play() }.onFailure { t.release(); return }
        track = t
    }

    fun stop() {
        val t = track ?: return
        track = null
        runCatching { t.stop() }
        runCatching { t.release() }
    }

    fun stopAndReleaseFocus(context: Context) {
        stop()
        giveFocus(context)
    }
}
