package hk.zephyr.streamendpoint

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
        private const val KEY_PREFERRED = "preferred_out"
        @Volatile private var instance: AudioOutputHost? = null

        fun get(context: Context): AudioOutputHost = instance ?: synchronized(this) {
            instance ?: AudioOutputHost(context.applicationContext).also { instance = it }
        }

        /** Shared with [OutputProbe] so the tone list names sinks the same way
         *  the server-side device list does. */
        fun typeName(type: Int): String = when (type) {
            AudioDeviceInfo.TYPE_BUILTIN_SPEAKER -> "Built-in speaker"
            AudioDeviceInfo.TYPE_BUILTIN_EARPIECE -> "Earpiece"
            AudioDeviceInfo.TYPE_BUILTIN_SPEAKER_SAFE -> "Safe volume speaker"
            AudioDeviceInfo.TYPE_WIRED_HEADSET -> "Wired headset"
            AudioDeviceInfo.TYPE_WIRED_HEADPHONES -> "Headphones"
            AudioDeviceInfo.TYPE_BLUETOOTH_A2DP -> "Bluetooth"
            AudioDeviceInfo.TYPE_USB_HEADSET -> "USB headset"
            AudioDeviceInfo.TYPE_USB_DEVICE -> "USB DAC"
            AudioDeviceInfo.TYPE_LINE_ANALOG -> "Line out"
            AudioDeviceInfo.TYPE_LINE_DIGITAL -> "Digital out"
            AudioDeviceInfo.TYPE_HDMI -> "HDMI"
            else -> "Audio output $type"
        }
    }

    private val app = context.applicationContext
    private val manager = app.getSystemService(AudioManager::class.java)
    private var registered = false

    // Android's numeric device ids change across reboots and replugs, so the
    // listener's chosen output is remembered by its stable identity (type +
    // product name) and re-resolved to the current id on every refresh. The
    // preferred sink is reported first and flagged; the Go core pins the ZAT
    // session to it whenever the server sends an unlocked "default".
    private val prefs = app.getSharedPreferences("audio_out", Context.MODE_PRIVATE)

    fun preferredKey(device: AudioDeviceInfo): String =
        device.type.toString() + "|" + (device.productName?.toString() ?: "")

    private fun savedPreferred(): String? = prefs.getString(KEY_PREFERRED, null)

    fun isPreferred(device: AudioDeviceInfo): Boolean = savedPreferred() == preferredKey(device)

    /** Toggle from the probe dialog: long-press marks an output as the one that
     *  measurably reaches the DAC; pressing it again releases the claim. */
    fun togglePreferred(device: AudioDeviceInfo): Boolean {
        val key = preferredKey(device)
        return if (savedPreferred() == key) {
            prefs.edit().remove(KEY_PREFERRED).apply()
            refresh()
            false
        } else {
            prefs.edit().putString(KEY_PREFERRED, key).apply()
            refresh()
            true
        }
    }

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
        val wanted = savedPreferred()
        val report = JSONArray()
        // Preferred sink first: the Go core pins the session from the flagged
        // entry, and the server list shows the one that works on top.
        for (info in audio.getDevices(AudioManager.GET_DEVICES_OUTPUTS).distinctBy { it.id }
                .sortedByDescending { wanted != null && preferredKey(it) == wanted }) {
            if (!info.isSink) continue
            val name = info.productName?.takeIf { it.isNotEmpty() } ?: typeName(info.type)
            val entry = JSONObject().put("hw", "and:${info.id}").put("name", name)
            if (wanted != null && preferredKey(info) == wanted) entry.put("preferred", true)
            report.put(entry)
        }
        // Nothing enumerated means the platform reported no sinks rather than
        // that this phone is silent, so the last list stays in force.
        if (report.length() == 0) return
        ZatCore.audioDevices(report.toString())
    }
}
