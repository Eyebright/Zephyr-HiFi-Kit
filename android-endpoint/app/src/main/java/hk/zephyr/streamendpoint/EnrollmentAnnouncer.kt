package hk.zephyr.streamendpoint

import android.content.Context
import android.net.nsd.NsdManager
import android.net.nsd.NsdServiceInfo

/**
 * Mirrors the Go core's enrollment advertisement onto the system mDNS responder
 * (NsdManager). Several OEM stacks drop an app's own multicast, and the system
 * responder is the channel those stacks honour; the Go responder keeps working
 * where NSD is flaky, so both run at once and the server dedupes by machine id.
 *
 * Same service type and TXT fields the server already parses for the Linux
 * agent (_zephyr-agent._tcp with protocol/machine_id/arch/version/fingerprint/port).
 */
object EnrollmentAnnouncer {
    private const val SERVICE_TYPE = "_zephyr-agent._tcp."
    private val TXT_KEYS = listOf("protocol", "machine_id", "arch", "version", "fingerprint", "port")

    private var nsd: NsdManager? = null
    private var listener: NsdManager.RegistrationListener? = null
    private var lastKey = ""

    /** NsdServiceInfo.setAttribute only became public in API 33; on older
     *  releases (several streamer boxes ship 30/31) it is absent. One failed
     *  probe stops
     *  this mirror for the session and the Go responder carries discovery. */
    private var txtSupported = true

    /** Called periodically (main thread) while unpaired: registers, re-registers
     *  on port or identity change, and tears down once the claim lands (port 0). */
    fun sync(context: Context) {
        if (!txtSupported) return
        val info = runCatching { ZatCore.enrollmentInfo() }.getOrNull()
        val port = info?.optInt("port") ?: 0
        if (info == null || port <= 0 || info.optString("machine_id").isEmpty()) {
            unregister()
            return
        }
        val key = TXT_KEYS.joinToString("|") { info.opt(it).toString() }
        if (key == lastKey && listener != null) return
        unregister()
        lastKey = key
        val manager = nsd
            ?: (context.applicationContext.getSystemService(Context.NSD_SERVICE) as? NsdManager)
                ?.also { nsd = it }
            ?: run { lastKey = ""; return }
        val service = NsdServiceInfo().apply {
            serviceName = "zephyr-agent-" + info.optString("machine_id")
            serviceType = SERVICE_TYPE
            setPort(port)
            try {
                // Each attribute lands in the TXT record as key=value, the exact
                // shape zat/enrollment.ParseTXT reads on the server.
                for (field in TXT_KEYS) setAttribute(field, info.opt(field).toString())
            } catch (t: Throwable) {
                txtSupported = false
            }
        }
        if (!txtSupported) return
        val reg = object : NsdManager.RegistrationListener {
            override fun onRegistrationFailed(s: NsdServiceInfo?, errorCode: Int) { lastKey = "" }
            override fun onUnregistrationFailed(s: NsdServiceInfo?, errorCode: Int) {}
            override fun onServiceRegistered(s: NsdServiceInfo?) {}
            override fun onServiceUnregistered(s: NsdServiceInfo?) {}
        }
        listener = reg
        runCatching { manager.registerService(service, NsdManager.PROTOCOL_DNS_SD, reg) }
            .onFailure { lastKey = "" }
    }

    fun unregister() {
        val reg = listener ?: return
        listener = null
        lastKey = ""
        runCatching { nsd?.unregisterService(reg) }
    }
}
