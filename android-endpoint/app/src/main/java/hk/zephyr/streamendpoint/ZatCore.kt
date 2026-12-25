package hk.zephyr.streamendpoint

import org.json.JSONArray
import org.json.JSONObject

/**
 * JNI bridge to the Go c-shared terminal core (libzatagent.so + libzatjni.so).
 * The Go side owns the ZAT sink, AAudio output, registration and the loopback
 * console; Kotlin only starts/stops it and reads state for the native UI.
 */
object ZatCore {
    init {
        System.loadLibrary("zatagent")
        System.loadLibrary("zatjni")
    }

    private external fun nativeStart(cfg: String): String
    private external fun nativeStop()
    private external fun nativeDiscoverServer(): String
    private external fun nativeState(): String
    private external fun nativePause(): String
    private external fun nativeQueueNext(): String
    private external fun nativeQueuePrev(): String
    private external fun nativeQueueState(): String
    private external fun nativeQueueJump(index: Int): String
    private external fun nativeStopPlayback(): String
    private external fun nativeSeek(pts: Long): String
    private external fun nativeVolume(v: Int): String
    private external fun nativeTransport(): String
    private external fun nativeEnrollmentInfo(): String
    private external fun nativeUsbProbe(devHex: String, cfgHex: String, product: String): String
    private external fun nativeUsbRates(rangeHex: String): String
    private external fun nativeUsbPlan(devHex: String, cfgHex: String, obsJSON: String): String
    private external fun nativeUsbValidate(iface: Int, alt: Int, replyHex: String): String
    private external fun nativeUsbSetDevices(devicesJSON: String): String
    private external fun nativeAudioSetDevices(devicesJSON: String): String
    private external fun nativeUsbToneStart(reqJSON: String): String
    private external fun nativeUsbToneStat(): String
    private external fun nativeUsbToneStop(): String

    /** Starts the core; returns the console URL, or null on error. The config may
     *  carry "zat_tls" and "zat_spki" — the transport the server advertises for its
     *  ZAT source. They are optional: without them the core falls back to the policy
     *  saved on the device, and to opportunistic TLS if there is none. */
    fun start(cfg: JSONObject): String? {
        val res = runCatching { JSONObject(nativeStart(cfg.toString())) }.getOrNull() ?: return null
        return res.optString("console_url").takeIf { it.isNotEmpty() }
    }

    fun stop() = runCatching { nativeStop() }

    /** Scans the LAN for the management server; null when none answers. */
    fun discoverServer(): String? = runCatching {
        JSONObject(nativeDiscoverServer()).optString("server_url").takeIf { it.isNotEmpty() }
    }.getOrNull()

    fun state(): JSONObject? = runCatching { JSONObject(nativeState()) }.getOrNull()

    fun pauseResult(): JSONObject? = runCatching { JSONObject(nativePause()) }.getOrNull()

    fun pause(): Boolean = pauseResult()?.optBoolean("paused") ?: false

    fun queueNext(): JSONObject? = runCatching { JSONObject(nativeQueueNext()) }.getOrNull()

    fun queuePrev(): JSONObject? = runCatching { JSONObject(nativeQueuePrev()) }.getOrNull()

    /** The server-side playlist for this node: {"tracks":[…],"position":n} or
     *  {"error":"…"} when the link or the queue is unavailable. */
    fun queueState(): JSONObject? = runCatching { JSONObject(nativeQueueState()) }.getOrNull()

    /** Starts the queue entry at index; the source re-commands the terminal, so
     *  playback state follows on the next tick. */
    fun queueJump(index: Int): JSONObject? = runCatching { JSONObject(nativeQueueJump(index)) }.getOrNull()

    fun stopPlayback() { runCatching { nativeStopPlayback() } }

    fun seek(pts: Long) { runCatching { nativeSeek(pts) } }

    fun volume(v: Int) { runCatching { nativeVolume(v) } }

    /**
     * The audio link the core settled on: policy ("off"/"auto"/"require"), the SPKI
     * key it verifies the source against, and whether the session on the wire is
     * encrypted. Null while the core is stopped. "auto" with encrypted=false is the
     * designed fallback — a source that does not speak TLS — not a failure.
     */
    fun transport(): JSONObject? = runCatching {
        JSONObject(nativeTransport()).takeIf { it.optString("policy").isNotEmpty() }
    }.getOrNull()

    /** The enrollment advertisement currently on the LAN (machine id, claim port,
     *  fingerprint), or {"port":0} when nothing is being advertised. Mirrored onto
     *  NsdManager by [EnrollmentAnnouncer] so OEM multicast filters cannot hide
     *  the endpoint. */
    fun enrollmentInfo(): JSONObject? = runCatching { JSONObject(nativeEnrollmentInfo()) }.getOrNull()

    /**
     * USB exclusive output: the descriptor blobs are read by the Java USB host
     * API and decoded by the Go core, which knows the audio class layouts. Every
     * result is either the payload or an "error" key.
     */

    /** Capability model of a DAC: spec, speed, streams, clocks and rate probes. */
    fun usbProbe(devHex: String, cfgHex: String, product: String): JSONObject? =
        runCatching { JSONObject(nativeUsbProbe(devHex, cfgHex, product)) }.getOrNull()

    /** Sample rates a UAC2 clock reported for its GET_RANGE reply. */
    fun usbRates(rangeHex: String): JSONObject? =
        runCatching { JSONObject(nativeUsbRates(rangeHex)) }.getOrNull()

    /** Transfers and packet sizing for one exclusive session at the given format. */
    fun usbPlan(devHex: String, cfgHex: String, observation: JSONObject): JSONObject? =
        runCatching { JSONObject(nativeUsbPlan(devHex, cfgHex, observation.toString())) }.getOrNull()

    /** Request that asks whether an alternate setting is usable; with replyHex it
     *  also answers "supported". */
    fun usbValidate(iface: Int, alt: Int, replyHex: String = ""): JSONObject? =
        runCatching { JSONObject(nativeUsbValidate(iface, alt, replyHex)) }.getOrNull()

    fun usbDevices(devicesJSON: String) { runCatching { nativeUsbSetDevices(devicesJSON) } }

    /** The phone's own outputs, as [{"hw":"and:<id>","name":...}]. Reported at
     *  startup and whenever the audio routing changes. */
    fun audioDevices(devicesJSON: String) { runCatching { nativeAudioSetDevices(devicesJSON) } }

    /** Called by Go on its render thread; the host only performs USB operations. */
    @JvmStatic
    fun usbPlaybackEvent(request: String): String = UsbPlaybackHost.event(request)

    /** Exclusive-output prototype: after claimInterface and setInterface, hand
     *  over the file descriptor and the negotiated format and let the Go core
     *  pump isochronous URBs straight to the DAC.
     *
     *  fd is UsbDeviceConnection.getFileDescriptor(); endpoint is the
     *  bEndpointAddress of the isochronous OUT; subslot is the sample width in
     *  bytes the alternate setting carries. durationMs 0 runs until usbToneStop. */
    fun usbToneStart(fd: Int, endpoint: Int, rate: Int, channels: Int, subslot: Int,
                     durationMs: Int = 0, tones: List<Double> = emptyList(),
                     amplitude: Double = 0.0, feedbackEndpoint: Int = 0): JSONObject? {
        val req = JSONObject()
            .put("fd", fd).put("endpoint", endpoint).put("rate", rate)
            .put("channels", channels).put("subslot", subslot)
            .put("feedback_endpoint", feedbackEndpoint)
            .put("duration_ms", durationMs).put("amplitude", amplitude)
            .put("tones", JSONArray(tones))
        return runCatching { JSONObject(nativeUsbToneStart(req.toString())) }.getOrNull()
    }

    /** Live counters of the prototype run: packets, bytes, failures and drift. */
    fun usbToneStat(): JSONObject? =
        runCatching { JSONObject(nativeUsbToneStat()) }.getOrNull()

    /** Ends the run and returns the verdict. Release the interface afterwards:
     *  that rebinds the kernel driver and puts audio back on AAudio. */
    fun usbToneStop(): JSONObject? =
        runCatching { JSONObject(nativeUsbToneStop()) }.getOrNull()
}