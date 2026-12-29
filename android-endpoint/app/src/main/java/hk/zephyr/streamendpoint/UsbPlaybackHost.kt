package hk.zephyr.streamendpoint

import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.hardware.usb.UsbDevice
import android.hardware.usb.UsbDeviceConnection
import android.hardware.usb.UsbInterface
import android.hardware.usb.UsbManager
import android.util.Log
import androidx.core.content.ContextCompat
import org.json.JSONArray
import org.json.JSONObject
import java.io.IOException
import java.security.MessageDigest
import java.util.concurrent.Callable
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.Executors

/** Owns USB permission, descriptor probing and the one claimed playback interface. */
class UsbPlaybackHost private constructor(context: Context) {
    companion object {
        private const val USB_PERMISSION_ACTION = "android.hardware.usb.action.USB_PERMISSION"
        private const val TAG = "UsbPlaybackHost"
        private const val PREFS = "usb_playback"
        @Volatile private var instance: UsbPlaybackHost? = null

        fun get(context: Context): UsbPlaybackHost = instance ?: synchronized(this) {
            instance ?: UsbPlaybackHost(context.applicationContext).also { instance = it }
        }

        fun event(request: String): String =
            instance?.handleEvent(request) ?: errorJSON(IOException("USB playback host is not attached"))

        private fun errorJSON(error: Throwable): String =
            JSONObject().put("error", error.message ?: error.javaClass.simpleName).toString()
    }

    private data class FormatOption(val alt: Int, val bits: Int, val subslot: Int, val channels: Int, val rates: List<Int>)
    private data class StreamOption(val interfaceNumber: Int, val endpoint: JSONObject, val formats: List<FormatOption>,
                                    val rates: List<Int>, val rangeHex: String = "",
                                    val volume: JSONObject? = null)
    private data class Target(val device: UsbDevice, val deviceHex: String, val configHex: String,
                              val probe: JSONObject, val streams: List<StreamOption>)
    private data class Active(val identity: String, val connection: UsbDeviceConnection, val iface: UsbInterface,
                              val endpoint: Int, val feedbackEndpoint: Int, val rate: Int, val channels: Int,
                              val subslot: Int, val framesPerSecond: Int, val bitPerfect: Boolean,
                              val ifaceNumber: Int = 0, val alt: Int = 0,
                              val borrowed: List<UsbInterface> = emptyList())

    private val app = context.applicationContext
    private val manager = app.getSystemService(UsbManager::class.java)
    private val executor = Executors.newSingleThreadExecutor()
    private val targets = ConcurrentHashMap<String, Target>()
    private val pendingPermissions = ConcurrentHashMap.newKeySet<String>()
    private var active: Active? = null
    @Volatile private var advertised: List<JSONObject> = emptyList()
    private var registered = false

    private val receiver = object : BroadcastReceiver() {
        override fun onReceive(context: Context, intent: Intent) {
            when (intent.action) {
                USB_PERMISSION_ACTION -> {
                    intent.getParcelableExtra<UsbDevice>(UsbManager.EXTRA_DEVICE)?.let {
                        pendingPermissions.remove(deviceIdentity(it))
                    }
                    refresh()
                }
                UsbManager.ACTION_USB_DEVICE_ATTACHED -> refresh()
                UsbManager.ACTION_USB_DEVICE_DETACHED -> {
                    val device = intent.getParcelableExtra<UsbDevice>(UsbManager.EXTRA_DEVICE) ?: return
                    val identity = deviceIdentity(device)
                    executor.execute {
                        val target = targets[device.deviceName]
                        if (target != null && deviceIdentity(target.device) == identity) {
                            targets.remove(device.deviceName)
                        }
                        if (active?.identity == identity) closeActive()
                        publish(targets.values.toList())
                    }
                }
            }
        }
    }

    fun attach() {
        if (registered) return
        val filter = IntentFilter(USB_PERMISSION_ACTION).apply {
            addAction(UsbManager.ACTION_USB_DEVICE_ATTACHED)
            addAction(UsbManager.ACTION_USB_DEVICE_DETACHED)
        }
        ContextCompat.registerReceiver(app, receiver, filter, ContextCompat.RECEIVER_NOT_EXPORTED)
        registered = true
        refresh()
    }

    fun refresh() { executor.execute { scan() } }

    private fun scan() {
        val usb = manager
        if (usb == null) {
            targets.clear()
            closeActive()
            publish(emptyList())
            return
        }
        val devices = usb.deviceList.values.filter { device ->
            (0 until device.interfaceCount).any { device.getInterface(it)?.interfaceClass == 1 }
        }.sortedBy { it.deviceName }
        val attached = devices.associateBy { it.deviceName }
        targets.keys.removeAll { name -> attached[name]?.let { sameTarget(targets[name], it) } != true }
        if (active != null && attached.values.none { deviceIdentity(it) == active?.identity }) closeActive()
        for (device in devices) {
            if (!usb.hasPermission(device)) {
                targets.remove(device.deviceName)
                if (active?.identity == deviceIdentity(device)) closeActive()
                requestPermission(device)
                continue
            }
            if (!sameTarget(targets[device.deviceName], device)) {
                runCatching { probe(device) }
                    .onSuccess { targets[device.deviceName] = it }
                    .onFailure { Log.w(TAG, "probe ${device.deviceName} failed: ${it.message}", it) }
            }
        }
        publish(devices.mapNotNull { targets[it.deviceName] })
    }

    private fun sameTarget(target: Target?, device: UsbDevice): Boolean = target != null &&
        target.device.vendorId == device.vendorId && target.device.productId == device.productId &&
        target.device.serialNumber == device.serialNumber

    private fun requestPermission(device: UsbDevice) {
        val usb = manager ?: return
        if (!pendingPermissions.add(deviceIdentity(device))) return
        val intent = Intent(USB_PERMISSION_ACTION).setPackage(app.packageName)
        val pending = PendingIntent.getBroadcast(app, deviceIdentity(device).hashCode(), intent,
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE)
        usb.requestPermission(device, pending)
    }

    private fun probe(device: UsbDevice): Target {
        val usb = manager ?: throw IOException("USB Host unavailable")
        val conn = usb.openDevice(device) ?: throw IOException("Cannot open USB DAC")
        return try {
            val (deviceHex, configs) = readDescriptors(conn)
            var lastError = "No UAC1/UAC2 output configuration"
            for ((index, configHex) in configs.withIndex()) {
                val result = ZatCore.usbProbe(deviceHex, configHex, device.productName ?: "")
                    ?: throw IOException("Native USB parser unavailable")
                val error = result.optString("error")
                if (error.isNotEmpty()) {
                    lastError = error
                    continue
                }
                val rawStreams = jsonObjects(result.optJSONArray("streams"))
                // Interface-directed class requests like GET_RANGE come back -1
                // while the kernel audio driver still holds the control
                // interface; borrow it with a force claim for the probe only.
                val acNumber = rawStreams.firstOrNull()?.optInt("acInterface", -1) ?: -1
                val acIntf = (0 until device.interfaceCount)
                    .map { device.getInterface(it) }
                    .firstOrNull { it.id == acNumber }
                val claimed = acIntf != null &&
                    runCatching { conn.claimInterface(acIntf, true) }.getOrDefault(false)
                if (acIntf != null && !claimed) {
                    Log.w(TAG, "claim AC iface $acNumber cfg ${index + 1} refused")
                }
                val streams = try {
                    rawStreams.map { raw ->
                        val formats = jsonObjects(raw.optJSONArray("formats")).map {
                            FormatOption(it.optInt("alt"), it.optInt("bits"), it.optInt("subslot"),
                                it.optInt("channels"), jsonInts(it.optJSONArray("rates")))
                        }
                        var rates = formats.flatMap { it.rates }.distinct().sorted()
                        var rangeHex = ""
                        val request = raw.optJSONObject("rateRequest")
                        if (rates.isEmpty() && request != null) {
                            try {
                                rangeHex = readRateRange(conn, request)
                                val decoded = ZatCore.usbRates(rangeHex)
                                val decodeError = decoded?.optString("error").orEmpty()
                                if (decoded == null || decodeError.isNotEmpty()) throw IOException(decodeError)
                                rates = jsonInts(decoded.optJSONArray("rates")).distinct().sorted()
                                Log.i(TAG, "iface ${raw.optInt("interface")} rate range: ${rates.joinToString()}")
                            } catch (t: Throwable) {
                                Log.w(TAG, "iface ${raw.optInt("interface")} rate range failed: ${t.message}")
                            }
                        }
                        StreamOption(raw.optInt("interface"), raw.optJSONObject("endpoint") ?: JSONObject(),
                            formats, rates, rangeHex, raw.optJSONObject("volume"))
                    }.filter { it.formats.isNotEmpty() && it.rates.isNotEmpty() }
                } finally {
                    if (claimed && acIntf != null) runCatching { conn.releaseInterface(acIntf) }
                }
                if (streams.isEmpty()) {
                    lastError = "Configuration ${index + 1} has no usable PCM output"
                    continue
                }
                return Target(device, deviceHex, configHex, result, streams)
            }
            throw IOException(lastError)
        } finally {
            conn.close()
        }
    }

    private fun publish(found: List<Target>) {
        val output = found.map { target ->
            val formats = linkedSetOf<String>()
            val rates = linkedSetOf<Int>()
            var maxChannels = 0
            var dop = false
            // The Go player probes and drives the UAC2 master volume itself over
            // the raw fd; Kotlin only forwards which feature unit to talk to.
            var volumeUnit = 0
            var volumeIface = 0
            val streams = target.streams.filter { supportedEndpoint(it.endpoint) }
            for (stream in streams) {
                val volume = stream.volume
                if (volumeUnit == 0 && volume != null && volume.optBoolean("masterVolume")) {
                    volumeUnit = volume.optInt("unitId", 0)
                    volumeIface = volume.optInt("interface", 0)
                }
            }
            if (streams.isEmpty() && target.streams.isNotEmpty()) {
                Log.w(TAG, "${target.device.deviceName}: ${target.streams.size} streams, none async-with-feedback")
            }
            for (stream in streams) {
                for (format in stream.formats) {
                    val codec = when (format.bits) {
                        16 -> "S16_LE"
                        24 -> "S24_LE"
                        32 -> "S32_LE"
                        else -> continue
                    }
                    val bytes = codecBytes(codec)
                    if (format.subslot != bytes) continue
                    val supportedRates = format.rates.ifEmpty { stream.rates }
                    if (supportedRates.isEmpty()) continue
                    formats += codec
                    rates += supportedRates
                    maxChannels = maxOf(maxChannels, format.channels)
                    if (codec == "S24_LE" && format.channels == 2 &&
                        supportedRates.any { dopConfirmed(target.device, it) }) {
                        dop = true
                    }
                }
            }
            val id = "usb:${target.device.deviceName}"
            JSONObject()
                .put("id", id)
                .put("name", target.device.productName ?: target.device.manufacturerName ?: "USB DAC")
                .put("formats", JSONArray(formats.toList()))
                .put("rates", JSONArray(rates.sorted()))
                .put("max_channels", maxChannels)
                .put("dop", dop)
                .put("mqa", mqaConfirmed(target.device))
                .also {
                    if (volumeUnit != 0) {
                        it.put("hw_volume", true)
                            .put("volume_unit", volumeUnit)
                            .put("volume_iface", volumeIface)
                    }
                }
        }.filter { (it.optJSONArray("formats")?.length() ?: 0) > 0 }
        advertised = output
        Log.i(TAG, "published ${output.size} usb outputs: " +
            output.joinToString { it.optString("id") + " formats=" + it.optJSONArray("formats") })
        ZatCore.usbDevices(JSONArray(output).toString())
    }

    // The pump paces an asynchronous endpoint from its feedback IN address, so
    // an async endpoint without one stays unsupported. A UAC1 full-speed async
    // device reports its clock on a 1 ms interrupt endpoint instead, which the
    // pump does not read; it keeps the interval == 1 microframe grid test below
    // and falls back to AAudio with an explicit reason.
    private fun supportedEndpoint(endpoint: JSONObject): Boolean {
        if (endpoint.optInt("interval") != 1) return false
        return endpoint.optString("sync") != "async" || endpoint.optInt("feedbackAddress") != 0
    }

    fun dopConfirmed(device: UsbDevice, rate: Int): Boolean {
        if (rate <= 0) return false
        return app.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
            .getStringSet(dopKey(device), emptySet())?.contains(rate.toString()) == true
    }

    fun setDoPConfirmed(device: UsbDevice, rate: Int, confirmed: Boolean) {
        val prefs = app.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
        val rates = prefs.getStringSet(dopKey(device), emptySet()).orEmpty().toMutableSet()
        if (confirmed) rates.add(rate.toString()) else rates.remove(rate.toString())
        prefs.edit().putStringSet(dopKey(device), rates).apply()
    }

    private fun dopKey(device: UsbDevice): String = serialKey(device, "dop")

    // MQA hardware unfolding is per device, not per carrier rate: the core
    // stream stays a plain 16-bit PCM shape, so one confirmation covers it.
    // Confirmed by default; an untick is remembered per device identity.
    fun mqaConfirmed(device: UsbDevice): Boolean =
        app.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
            .getBoolean(serialKey(device, "mqa"), true)

    fun setMqaConfirmed(device: UsbDevice, confirmed: Boolean) {
        app.getSharedPreferences(PREFS, Context.MODE_PRIVATE).edit()
            .putBoolean(serialKey(device, "mqa"), confirmed).apply()
    }

    private fun serialKey(device: UsbDevice, prefix: String): String {
        // Bind to the descriptor serial when the DAC publishes one; plenty of
        // class-compliant UAC2 units omit it, so fall back to the vid:pid pair.
        val identity = device.serialNumber?.takeIf { it.isNotBlank() }?.let { serial ->
            MessageDigest.getInstance("SHA-256").digest(serial.toByteArray(Charsets.UTF_8))
                .joinToString("") { "%02x".format(it.toInt() and 0xff) }
        } ?: "no-serial"
        return "$prefix:${device.vendorId}:${device.productId}:$identity"
    }

    private fun deviceIdentity(device: UsbDevice): String =
        "${device.deviceName}/${device.vendorId}:${device.productId}"

    private fun handleEvent(request: String): String = try {
        val req = JSONObject(request)
        serialized {
            when (req.optString("op", "open")) {
                "close" -> {
                    closeActive()
                    "{}"
                }
                "open" -> open(req).toString()
                "note" -> {
                    Log.w(TAG, "agent note: " + req.optString("msg"))
                    "{}"
                }
                else -> throw IOException("Unknown USB host operation")
            }
        }
    } catch (error: Throwable) {
        Log.w(TAG, "usb ${JSONObject(request).optString("op", "open")} failed: ${error.message}")
        errorJSON(error)
    }

    private fun <T> serialized(task: () -> T): T = executor.submit(Callable { task() }).get()

    private fun open(req: JSONObject): JSONObject {
        val usb = manager ?: throw IOException("USB Host unavailable")
        val id = req.optString("device")
        require(id.startsWith("usb:")) { "Invalid USB device" }
        val deviceName = id.removePrefix("usb:")
        val device = usb.deviceList[deviceName] ?: throw IOException("USB DAC is disconnected")
        if (!usb.hasPermission(device)) {
            requestPermission(device)
            throw IOException("USB permission has not been granted")
        }
        val format = req.optString("format")
        val rate = req.optInt("rate")
        val channels = req.optInt("channels")
        val subslot = codecBytes(format)
        val dop = req.optBoolean("dop")
        val dsdRate = req.optInt("dsd_rate")
        if (dop && (format != "S24_LE" || channels != 2 || rate * 16 != dsdRate || !dopConfirmed(device, rate))) {
            throw IOException("DoP is not confirmed for this DAC identity and carrier rate")
        }
        val identity = deviceIdentity(device)
        active?.let { current ->
            if (current.identity == identity && current.rate == rate && current.channels == channels &&
                current.subslot == subslot && current.bitPerfect == dop) {
                return response(current)
            }
            closeActive()
        }
        val target = targets[deviceName]?.takeIf { sameTarget(it, device) } ?: probe(device).also { targets[deviceName] = it }
        val stream = target.streams.firstOrNull { candidate ->
            supportedEndpoint(candidate.endpoint) && candidate.formats.any { fmt ->
                fmt.subslot == subslot && fmt.channels == channels &&
                    (if (fmt.rates.isEmpty()) candidate.rates else fmt.rates).contains(rate)
            }
        } ?: throw IOException("DAC does not support stable USB $format/$rate Hz/$channels ch output")
        val observation = JSONObject().put("interface", stream.interfaceNumber)
            .put("rate", rate).put("bits", bitsForCodec(format)).put("channels", channels)
        val matching = stream.formats.firstOrNull { it.subslot == subslot && it.channels == channels &&
            (if (it.rates.isEmpty()) stream.rates else it.rates).contains(rate) }
        if (matching != null) observation.put("alt", matching.alt)
        if (stream.rangeHex.isNotEmpty()) observation.put("rangeHex", stream.rangeHex)
        val plan = requireUsb(ZatCore.usbPlan(target.deviceHex, target.configHex, observation), "USB plan")
        val ifaceNumber = plan.optInt("interface")
        val alt = plan.optInt("alt")
        val endpoint = plan.optJSONObject("endpoint") ?: throw IOException("USB plan has no endpoint")
        val endpointAddress = endpoint.optInt("address")
        if (endpointAddress and 0x80 != 0 || endpoint.optInt("attributes") and 0x03 != 1) {
            throw IOException("USB output endpoint is invalid")
        }
        if (!supportedEndpoint(endpoint)) {
            throw IOException("USB endpoint needs feedback pacing the DAC does not provide; use AAudio fallback")
        }
        if (target.probe.optString("spec") == "uac2") {
            runCatching {
                val request = requireUsb(ZatCore.usbValidate(ifaceNumber, alt), "USB validation")
                val probeConnection = usb.openDevice(device) ?: throw IOException("Cannot open USB DAC")
                val reply = try { executeRequest(probeConnection, request) } finally { probeConnection.close() }
                val supported = requireUsb(ZatCore.usbValidate(ifaceNumber, alt, hex(reply)), "USB validation")
                if (!supported.optBoolean("supported")) throw IOException("DAC rejected alternate setting $alt")
            }.onFailure {
                if (it.message == "DAC rejected alternate setting $alt") throw it
            }
        }
        var conn: UsbDeviceConnection? = null
        var claimed: UsbInterface? = null
        var borrowed: List<UsbInterface> = emptyList()
        try {
            val connection = usb.openDevice(device) ?: throw IOException("Cannot open USB DAC")
            conn = connection
            val iface = device.getInterface(ifaceNumber) ?: throw IOException("USB interface $ifaceNumber not found")
            if (!connection.claimInterface(iface, true)) throw IOException(
                "接口 $ifaceNumber 被占用（EBUSY）：该 DAC 正被系统或自带播放器持有，第三方应用无法独占。" +
                    "数播内置 DAC 需厂商固件释放；请改用 USB 外接 DAC，或让服务端走系统线路输出播放。")
            claimed = iface
            // Interface-directed control requests aimed at the AudioControl
            // interface (clock SET_CUR, the probe's GET_RANGE) hit the same
            // kernel-held refusal, so borrow every other audio-class interface
            // for the life of the session too.
            borrowed = (0 until device.interfaceCount)
                .map { device.getInterface(it) }
                .filter { other -> other != null && other !== iface && other.getInterfaceClass().toInt() == 1 }
                .filter { other -> runCatching { connection.claimInterface(other, true) }.getOrDefault(false) }
            val requests = plan.optJSONArray("requests") ?: JSONArray()
            for (i in 0 until requests.length()) {
                requests.optJSONObject(i)?.let { executeRequest(connection, it) }
            }
            // The kernel's alternate-setting record moves through the Go
            // transport's USBDEVFS_SETINTERFACE ioctl: a raw control
            // SET_INTERFACE here would switch the device but not the kernel,
            // and the isochronous submits would then fail as ENOENT.
            val fps = plan.optInt("framesPerSecond").takeIf { it > 0 }
                ?: if (target.probe.optBoolean("microframe")) 8000 else 1000
            val opened = Active(identity, conn, iface, endpointAddress,
                endpoint.optInt("feedbackAddress"), plan.optInt("rate"),
                plan.optInt("channels"), plan.optInt("subslot"), fps, dop,
                ifaceNumber, alt, borrowed)
            conn = null
            claimed = null
            borrowed = emptyList()
            active = opened
            Log.i(TAG, "usb open ok: iface=%d alt=%d ep=%d attributes=%d interval=%d maxpacket=%d fb=%d rate=%d ch=%d subslot=%d fps=%d".format(
                ifaceNumber, alt, endpointAddress, endpoint.optInt("attributes"),
                endpoint.optInt("interval"), endpoint.optInt("maxPacket"),
                endpoint.optInt("feedbackAddress"), plan.optInt("rate"),
                plan.optInt("channels"), plan.optInt("subslot"), fps))
            return response(opened)
        } finally {
            claimed?.let { runCatching { conn?.releaseInterface(it) } }
            borrowed.forEach { iface -> runCatching { conn?.releaseInterface(iface) } }
            runCatching { conn?.close() }
        }
    }

    private fun response(active: Active): JSONObject = JSONObject()
        .put("fd", active.connection.fileDescriptor)
        .put("endpoint", active.endpoint)
        .put("feedback_endpoint", active.feedbackEndpoint)
        .put("rate", active.rate)
        .put("channels", active.channels)
        .put("subslot", active.subslot)
        .put("frames_per_second", active.framesPerSecond)
        // An exclusive usbfs claim feeds the DAC's isochronous endpoint directly:
        // no system mixer, no resampler, whatever its format. The raw path is
        // bit-perfect for plain PCM as much as for DoP; bitPerfect above still
        // marks the DoP bitstream for the reuse check.
        .put("bit_perfect", true)
        .put("interface", active.ifaceNumber)
        .put("alt", active.alt)
        .put("detail", if (active.bitPerfect) "USB DoP exclusive" else "USB PCM exclusive")

    private fun closeActive() {
        val current = active ?: return
        active = null
        current.borrowed.forEach { runCatching { current.connection.releaseInterface(it) } }
        runCatching { current.connection.releaseInterface(current.iface) }
        runCatching { current.connection.close() }
    }

    private fun readRateRange(conn: UsbDeviceConnection, request: JSONObject): String {
        // Read the whole table in one transfer: the UAC2 wording that allows a
        // 2-byte count header first is honored by few firmwares, which STALL
        // short interface class reads (real-device GET_RANGE returned -1 that
        // way on both DACs here). A full-size read ends by short packet.
        val limit = request.optInt("expectLen", 512).coerceIn(2, 4096)
        val payload = controlTransfer(conn, request, limit)
        if (payload.size < 2) throw IOException("Short GET_RANGE reply (${payload.size} bytes)")
        val count = le16(payload, 0)
        if (count <= 0) throw IOException("Empty GET_RANGE count")
        val need = 2 + count * 12
        if (need > payload.size) throw IOException("GET_RANGE count $count needs $need bytes, got ${payload.size}")
        return hex(payload.copyOf(need))
    }

    private fun executeRequest(conn: UsbDeviceConnection, request: JSONObject): ByteArray {
        val input = request.optInt("bmRequestType") and 0x80 != 0
        val length = if (input) request.optInt("expectLen") else decodeHex(request.optString("data")).size
        val reply = controlTransfer(conn, request, length)
        if (input && length > 0 && reply.size != length) throw IOException("Short USB control transfer")
        return reply
    }

    private fun controlTransfer(conn: UsbDeviceConnection, request: JSONObject, length: Int): ByteArray {
        val input = request.optInt("bmRequestType") and 0x80 != 0
        val data = if (input) null else decodeHex(request.optString("data"))
        val buffer = if (input) ByteArray(length) else data
        val transferred = conn.controlTransfer(request.optInt("bmRequestType"), request.optInt("bRequest"),
            request.optInt("wValue"), request.optInt("wIndex"), buffer, buffer?.size ?: 0, 1000)
        if (transferred < 0) throw IOException("USB control transfer failed: $transferred")
        return if (input) buffer?.copyOf(transferred) ?: ByteArray(0) else ByteArray(0)
    }

    private fun readDescriptors(conn: UsbDeviceConnection): Pair<String, List<String>> {
        val rawDevice = controlTransfer(conn, JSONObject().put("bmRequestType", 0x80).put("bRequest", 0x06)
            .put("wValue", 0x0100).put("wIndex", 0).put("expectLen", 18).put("label", "GET_DESCRIPTOR device"), 18)
        if (rawDevice.size < 18 || rawDevice[1].toInt() != 1) throw IOException("Invalid device descriptor")
        val length = rawDevice[0].toInt() and 0xff
        if (length < 18 || length > rawDevice.size) throw IOException("Invalid device descriptor length")
        val device = rawDevice.copyOf(length)
        val count = device[17].toInt() and 0xff
        if (count == 0) throw IOException("No USB configurations")
        val configs = ArrayList<String>(count)
        repeat(count) { index ->
            val header = controlTransfer(conn, JSONObject().put("bmRequestType", 0x80).put("bRequest", 0x06)
                .put("wValue", 0x0200).put("wIndex", index).put("expectLen", 9).put("label", "GET_DESCRIPTOR header"), 9)
            if (header.size < 9 || header[1].toInt() != 2) throw IOException("Invalid configuration descriptor")
            val size = le16(header, 2)
            if (size < 9) throw IOException("Invalid configuration length")
            val config = controlTransfer(conn, JSONObject().put("bmRequestType", 0x80).put("bRequest", 0x06)
                .put("wValue", 0x0200).put("wIndex", index).put("expectLen", size).put("label", "GET_DESCRIPTOR"), size)
            if (config.size != size) throw IOException("Short configuration descriptor")
            configs += hex(config)
        }
        return hex(device) to configs
    }

    private fun requireUsb(value: JSONObject?, operation: String): JSONObject {
        if (value == null) throw IOException("$operation: native parser unavailable")
        val error = value.optString("error")
        if (error.isNotEmpty()) throw IOException("$operation: $error")
        return value
    }

    private fun jsonObjects(array: JSONArray?): List<JSONObject> =
        (0 until (array?.length() ?: 0)).mapNotNull { array?.optJSONObject(it) }

    private fun jsonInts(array: JSONArray?): List<Int> =
        (0 until (array?.length() ?: 0)).map { array?.optInt(it) ?: 0 }

    private fun codecBytes(format: String): Int = when (format) {
        "S16_LE" -> 2
        "S24_LE" -> 3
        "S32_LE" -> 4
        else -> 0
    }

    private fun bitsForCodec(format: String): Int = codecBytes(format) * 8

    private fun hex(bytes: ByteArray): String = bytes.joinToString("") { "%02x".format(it.toInt() and 0xff) }

    private fun decodeHex(value: String): ByteArray {
        require(value.length % 2 == 0) { "Invalid USB hex data" }
        return value.chunked(2).map { it.toInt(16).toByte() }.toByteArray()
    }

    private fun le16(bytes: ByteArray, offset: Int): Int =
        (bytes[offset].toInt() and 0xff) or ((bytes[offset + 1].toInt() and 0xff) shl 8)
}
