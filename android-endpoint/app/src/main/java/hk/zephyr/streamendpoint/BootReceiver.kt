package hk.zephyr.streamendpoint

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import androidx.core.content.ContextCompat

/**
 * Brings the stream endpoint back after a reboot without any user input, the
 * way a Roon Ready zone behaves when it loses power. On Android 12+ a
 * mediaPlayback foreground service may not start from the background, so the
 * first boot wake-up can be refused: the failure is swallowed here, and the
 * endpoint is still reachable the next time the app or the system touches it.
 * The setup screen's hint asks for battery-optimisation exemption, which is
 * what makes the unattended path reliable on aggressive OEMs.
 */
class BootReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        if (intent.action != Intent.ACTION_BOOT_COMPLETED) return
        runCatching {
            ContextCompat.startForegroundService(context, Intent(context, ZatService::class.java))
        }.onFailure {
            runCatching { context.startService(Intent(context, ZatService::class.java)) }
        }
    }
}
