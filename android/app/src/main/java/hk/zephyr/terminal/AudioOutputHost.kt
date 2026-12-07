package hk.zephyr.terminal

import android.content.Context
import android.media.AudioDeviceCallback
import android.media.AudioDeviceInfo
import android.media.AudioManager
import org.json.JSONArray
import org.json.JSONObject

/**
 * Lists this phone's own audio outputs so the server can cast to the one the
 * listener chose, the way an agent's ALSA rescan lists a terminal's DACs. The
 * report is re-sent whenever the routing changes, so plugging in a USB or
 * Bluetooth output reaches the server without restarting the terminal. An output
 * is named by Android's numeric device id, which is what AAudio routes to.
 */
class AudioOutputHost private constructor(context: Context) {
    companion object {
        @Volatile private var instance: AudioOutputHost? = null

        fun get(context: Context): AudioOutputHost = instance ?: synchronized(this) {
            instance ?: AudioOutputHost(context.applicationContext).also { instance = it }
        }
    }

    private val app = context.applicationContext
    private val manager = app.getSystemService(AudioManager::class.java)
    private var registered = false

    private val callback = object : AudioDeviceCallback() {
        override fun onAudioDevicesAdded(addedDevices: Array<AudioDeviceInfo>) = refresh()
        override fun onAudioDevicesRemoved(removedDevices: Array<AudioDeviceInfo>) = refresh()
    }

    fun attach() {
        val audio = manager ?: return
        if (registered) return
        audio.registerAudioDeviceCallback(callback, null)
        registered = true
        refresh()
    }

    fun refresh() {
        val audio = manager ?: return
        val report = JSONArray()
        for (info in audio.getDevices(AudioManager.GET_DEVICES_OUTPUTS).distinctBy { it.id }) {
            if (!info.isSink) continue
            val name = info.productName?.takeIf { it.isNotEmpty() } ?: typeName(info.type)
            report.put(JSONObject().put("hw", "and:${info.id}").put("name", name))
        }
        // Nothing enumerated means the platform reported no sinks rather than
        // that this phone is silent, so the last list stays in force.
        if (report.length() == 0) return
        ZatCore.audioDevices(report.toString())
    }

    private fun typeName(type: Int): String = when (type) {
        AudioDeviceInfo.TYPE_BUILTIN_SPEAKER -> "Built-in speaker"
        AudioDeviceInfo.TYPE_BUILTIN_EARPIECE -> "Earpiece"
        AudioDeviceInfo.TYPE_BUILTIN_SPEAKER_SAFE -> "Safe volume speaker"
        AudioDeviceInfo.TYPE_WIRED_HEADSET -> "Wired headset"
        AudioDeviceInfo.TYPE_WIRED_HEADPHONES -> "Headphones"
        AudioDeviceInfo.TYPE_BLUETOOTH_A2DP -> "Bluetooth"
        AudioDeviceInfo.TYPE_BLUETOOTH_LE -> "Bluetooth LE"
        AudioDeviceInfo.TYPE_USB_HEADSET -> "USB headset"
        AudioDeviceInfo.TYPE_LINE_ANALOG -> "Line out"
        AudioDeviceInfo.TYPE_LINE_DIGITAL -> "Digital out"
        AudioDeviceInfo.TYPE_HDMI -> "HDMI"
        AudioDeviceInfo.TYPE_AUDIO_BUS -> "Audio bus"
        else -> "Audio output $type"
    }
}
