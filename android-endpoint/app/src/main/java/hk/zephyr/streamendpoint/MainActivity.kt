package hk.zephyr.streamendpoint

import android.Manifest
import android.content.Intent
import android.content.pm.PackageManager
import android.media.AudioManager
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.provider.Settings
import android.view.KeyEvent
import android.view.View
import android.widget.Button
import android.widget.ImageView
import android.widget.SeekBar
import android.widget.TextView
import android.widget.Toast
import androidx.activity.result.contract.ActivityResultContracts
import androidx.appcompat.app.AppCompatActivity
import androidx.core.content.ContextCompat
import org.json.JSONObject
import java.util.concurrent.Executors
import kotlin.math.ln

/**
 * Roon-Ready style shell: no pairing code, no address field. An unpaired
 * device only shows the three-step guide plus a live "advertising" status; the
 * moment the server approves it, the same screen becomes the now-playing
 * console — artwork, track and format line, output and bit-perfect chips,
 * seek, and a transport row. The IR remote, bluetooth headsets and this UI
 * all funnel through PlaybackMediaSession, which is owned by [ZatService] so
 * keys keep working with the screen off. Portrait and landscape share one
 * id set (layout-land/service_section splits art and info side by side).
 */
class MainActivity : AppCompatActivity() {

    private lateinit var guide: View
    private lateinit var service: View
    private lateinit var guideStatus: TextView
    private lateinit var status: TextView
    private lateinit var svcStatus: TextView
    private lateinit var svcCover: ImageView
    private lateinit var svcTitle: TextView
    private lateinit var svcArtist: TextView
    private lateinit var svcFormat: TextView
    private lateinit var svcOutput: TextView
    private lateinit var svcQuality: TextView
    private lateinit var svcTime: TextView
    private lateinit var svcLen: TextView
    private lateinit var svcDetail: TextView
    private lateinit var svcDb: TextView
    private lateinit var svcMenu: TextView
    private lateinit var svcSeek: SeekBar
    private lateinit var svcVolume: SeekBar
    private lateinit var svcVolumeRow: View
    private lateinit var playBtn: Button
    @Volatile private var seeking = false
    @Volatile private var settingVolume = false
    private val io = Executors.newSingleThreadExecutor()
    private val main = Handler(Looper.getMainLooper())
    private var lastRoot: JSONObject? = null
    private var lastCoverUrl: String? = null
    private val notifPermission = registerForActivityResult(ActivityResultContracts.RequestPermission()) { }

    private val tick = object : Runnable {
        override fun run() {
            io.execute {
                val root = runCatching { ZatCore.state() }.getOrNull()
                main.post { if (!isFinishing && !isDestroyed) render(root) }
            }
            main.postDelayed(this, 1200)
        }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContentView(R.layout.activity_main)
        UsbPlaybackHost.get(this).attach()
        AudioOutputHost.get(this).attach()
        guide = findViewById(R.id.setup)
        service = findViewById(R.id.service)
        guideStatus = findViewById(R.id.guide_status)
        status = findViewById(R.id.status)
        svcStatus = findViewById(R.id.svc_status)
        svcCover = findViewById(R.id.svc_cover)
        svcTitle = findViewById(R.id.svc_title)
        svcArtist = findViewById(R.id.svc_artist)
        svcFormat = findViewById(R.id.svc_format)
        svcOutput = findViewById(R.id.svc_output)
        svcQuality = findViewById(R.id.svc_quality)
        svcTime = findViewById(R.id.svc_time)
        svcLen = findViewById(R.id.svc_len)
        svcDetail = findViewById(R.id.svc_detail)
        svcDb = findViewById(R.id.svc_db)
        svcMenu = findViewById(R.id.svc_menu)
        svcSeek = findViewById(R.id.svc_seek)
        svcVolume = findViewById(R.id.svc_volume)
        svcVolumeRow = findViewById(R.id.svc_volume_row)
        playBtn = findViewById(R.id.btn_play)

        // The service owns the core and the media session; the activity only
        // starts it early so first launch pairs without any user step.
        if (Build.VERSION.SDK_INT >= 33 &&
            ContextCompat.checkSelfPermission(this, Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED
        ) {
            notifPermission.launch(Manifest.permission.POST_NOTIFICATIONS)
        }
        ContextCompat.startForegroundService(this, Intent(this, ZatService::class.java))

        findViewById<Button>(R.id.usb_test_setup).setOnClickListener { openUsbTest() }
        findViewById<ImageView>(R.id.guide_img1).setOnClickListener { showGuideImage(R.drawable.guide_add_step1) }
        findViewById<ImageView>(R.id.guide_img2).setOnClickListener { showGuideImage(R.drawable.guide_add_step2) }
        findViewById<Button>(R.id.btn_prev).setOnClickListener { press(KeyEvent.KEYCODE_MEDIA_PREVIOUS) }
        findViewById<Button>(R.id.btn_next).setOnClickListener { press(KeyEvent.KEYCODE_MEDIA_NEXT) }
        findViewById<Button>(R.id.btn_stop).setOnClickListener { press(KeyEvent.KEYCODE_MEDIA_STOP) }
        findViewById<Button>(R.id.btn_queue).setOnClickListener {
            startActivity(Intent(this, QueueActivity::class.java))
        }
        playBtn.setOnClickListener { press(KeyEvent.KEYCODE_MEDIA_PLAY_PAUSE) }
        svcMenu.setOnClickListener { showMenu() }
        svcDb.setOnClickListener {
            svcVolumeRow.visibility = if (svcVolumeRow.visibility == View.VISIBLE) View.GONE else View.VISIBLE
        }
        svcOutput.setOnClickListener { openProbe() }

        svcSeek.setOnSeekBarChangeListener(object : SeekBar.OnSeekBarChangeListener {
            override fun onProgressChanged(bar: SeekBar?, value: Int, fromUser: Boolean) {
                if (fromUser) seeking = true
            }
            override fun onStartTrackingTouch(bar: SeekBar?) { seeking = true }
            override fun onStopTrackingTouch(bar: SeekBar?) {
                val root = lastRoot
                val rate = root?.optJSONObject("playback")?.optInt("rate") ?: 0
                if (seeking && rate > 0 && bar != null) {
                    io.execute { ZatCore.seek(bar.progress.toLong() * rate / 1000L) }
                }
                seeking = false
            }
        })
        svcVolume.setOnSeekBarChangeListener(object : SeekBar.OnSeekBarChangeListener {
            override fun onProgressChanged(bar: SeekBar?, value: Int, fromUser: Boolean) {
                if (fromUser) {
                    settingVolume = true
                    PlaybackMediaSession.active?.volumeTo(value)
                    svcDb.text = dbLabel(value)
                }
            }
            override fun onStartTrackingTouch(bar: SeekBar?) { settingVolume = true }
            override fun onStopTrackingTouch(bar: SeekBar?) { settingVolume = false }
        })
    }

    override fun onResume() {
        super.onResume()
        main.post(tick)
    }

    override fun onPause() {
        super.onPause()
        main.removeCallbacks(tick)
    }

    override fun onDestroy() {
        io.shutdownNow()
        super.onDestroy()
    }

    private fun press(keyCode: Int) {
        PlaybackMediaSession.active?.pressKey(keyCode)
        io.execute {
            val root = runCatching { ZatCore.state() }.getOrNull()
            main.post { if (!isFinishing && !isDestroyed) render(root) }
        }
    }

    private fun openUsbTest() {
        startActivity(Intent(this, UsbTestActivity::class.java))
    }

    /** Gear menu: the console keeps one row of music controls on screen and
     *  parks diagnostics behind this list (queue and logs arrive as pages). */
    private fun showMenu() {
        val items = arrayOf(
            getString(R.string.conn_details),
            getString(R.string.usb_test),
            getString(R.string.svc_probe),
            getString(R.string.svc_unpair),
        )
        android.app.AlertDialog.Builder(this)
            .setTitle(R.string.app_name)
            .setItems(items) { dialog, which ->
                dialog.dismiss()
                when (which) {
                    0 -> showConnDetails()
                    1 -> openUsbTest()
                    2 -> openProbe()
                    3 -> unpair()
                }
            }
            .show()
    }

    /** Everything the old console showed about the link, from the same state
     *  document the tick renders: identity block plus the transport verdict. */
    private fun showConnDetails() {
        val root = lastRoot ?: return
        val id = root.optJSONObject("identity") ?: return
        val tr = runCatching { ZatCore.transport() }.getOrNull() ?: JSONObject()
        val link = if (id.optBoolean("server_reachable")) getString(R.string.conn_online) else getString(R.string.conn_offline)
        val tls = when {
            tr.optBoolean("encrypted") -> getString(R.string.conn_tls_on)
            tr.optString("policy") == "tls" -> getString(R.string.conn_tls_wait)
            else -> getString(R.string.conn_tls_off)
        }
        val text = getString(
            R.string.conn_info,
            id.optString("alias"),
            id.optString("node_id"),
            id.optString("server_url"),
            link,
            tls,
            tr.optString("zat_addr"),
            id.optString("agent_version"),
            id.optString("os_version"),
        )
        android.app.AlertDialog.Builder(this)
            .setTitle(R.string.conn_details)
            .setMessage(text)
            .setPositiveButton(android.R.string.ok, null)
            .show()
    }

    /** Per-sink tone probe: on boxes whose "default" route is a silent dummy
     *  (streamer firmware whose own player holds the DAC), this is how the one
     *  output that actually reaches the DAC gets found. The #id shown is what
     *  the server lists as and:<id>; pick that device for playback. Long-press
     *  pins an output as preferred so the terminal adopts it across reboots. */
    private fun openProbe() {
        val sinks = OutputProbe.sinks(this)
        if (sinks.isEmpty()) {
            Toast.makeText(this, R.string.probe_none, Toast.LENGTH_SHORT).show()
            return
        }
        val host = AudioOutputHost.get(this)
        val labels = sinks.map {
            (if (host.isPreferred(it)) "★ " else "") + OutputProbe.label(this, it)
        }.toTypedArray()
        val dialog = android.app.AlertDialog.Builder(this)
            .setTitle(R.string.svc_probe)
            .setItems(labels) { _, which -> OutputProbe.play(this, sinks[which]) }
            .setNegativeButton(R.string.svc_stop) { _, _ -> OutputProbe.stopAndReleaseFocus(this) }
            .setOnDismissListener { OutputProbe.stopAndReleaseFocus(this) }
            .show()
        dialog.listView.setOnItemLongClickListener { _, _, which, _ ->
            val pinned = host.togglePreferred(sinks[which])
            Toast.makeText(this,
                if (pinned) R.string.probe_pinned else R.string.probe_unpinned,
                Toast.LENGTH_SHORT).show()
            true
        }
    }

    /** Tap a guide screenshot to read it full-width; the inline copy is a
     *  thumbnail on phone-sized screens. */
    private fun showGuideImage(res: Int) {
        val iv = ImageView(this).apply {
            setImageResource(res)
            adjustViewBounds = true
            scaleType = ImageView.ScaleType.FIT_CENTER
        }
        val dialog = android.app.AlertDialog.Builder(this).setView(iv)
            .setPositiveButton(android.R.string.ok, null).show()
        dialog.window?.setLayout(
            android.view.ViewGroup.LayoutParams.MATCH_PARENT,
            android.view.ViewGroup.LayoutParams.WRAP_CONTENT)
    }

    /** Forgets the node identity and endpoint but keeps the enrollment key, so
     *  the server recognises this device again and re-issues the same node. */
    private fun unpair() {
        PlaybackMediaSession.active?.stop()
        runCatching { ZatCore.stop() }
        runCatching { java.io.File(filesDir, "state.json").delete() }
        runCatching { java.io.File(filesDir, "server-url.json").delete() }
        getSharedPreferences(PREFS, MODE_PRIVATE).edit().remove(KEY_CONFIG).apply()
        runCatching { ZatCore.start(baseConfig()) }
        Toast.makeText(this, R.string.svc_unpaired, Toast.LENGTH_SHORT).show()
        guide.visibility = View.VISIBLE
        service.visibility = View.GONE
    }

    private fun baseConfig(): JSONObject = JSONObject().apply {
        put("data_dir", filesDir.absolutePath)
        put("android_id", Settings.Secure.getString(contentResolver, Settings.Secure.ANDROID_ID) ?: "")
        put("os_version", "Android " + Build.VERSION.RELEASE)
        put("listen_addr", "127.0.0.1:8090")
    }

    private fun render(root: JSONObject?) {
        lastRoot = root
        val identity = root?.optJSONObject("identity")
        if (root == null || identity == null) {
            guide.visibility = View.VISIBLE
            service.visibility = View.GONE
            guideStatus.text = getString(R.string.guide_starting)
            return
        }
        if (!identity.optBoolean("registered")) {
            guide.visibility = View.VISIBLE
            service.visibility = View.GONE
            val port = runCatching { ZatCore.enrollmentInfo()?.optInt("port") ?: 0 }.getOrDefault(0)
            guideStatus.text = when {
                port > 0 -> getString(R.string.guide_advertising)
                else -> getString(R.string.guide_starting)
            }
            return
        }
        guide.visibility = View.GONE
        service.visibility = View.VISIBLE
        val encrypted = runCatching { ZatCore.transport()?.optBoolean("encrypted") == true }.getOrDefault(false)
        if (!identity.optBoolean("server_reachable", true)) {
            svcStatus.text = getString(R.string.svc_unreachable)
            svcStatus.setTextColor(0xFFFFCF6E.toInt())
        } else {
            svcStatus.text = getString(R.string.svc_connected, identity.optString("server_url"))
            svcStatus.setTextColor(if (encrypted) 0xFF7EE7A8.toInt() else 0xFF9AA6D6.toInt())
        }
        val p = root.optJSONObject("playback") ?: JSONObject()
        renderNowPlaying(identity, p)
        val state = p.optString("state")
        playBtn.setText(if (state == "playing") R.string.svc_pause else R.string.svc_play)
        // A rejected or dropped link leaves a human reason on the snapshot; the
        // guide screen never sees it, so the console bottom line is its home.
        svcDetail.text = when {
            p.optString("detail").isNotEmpty() -> p.optString("detail")
            state == "idle" -> getString(R.string.svc_idle)
            else -> ""
        }
    }

    /** Artwork + text half of the console: everything that describes the track
     *  the source last commanded, in the order a listener scans it. */
    private fun renderNowPlaying(identity: JSONObject, p: JSONObject) {
        val server = identity.optString("server_url").trimEnd('/')
        val cover = p.optString("cover")
        val coverUrl = when {
            cover.isEmpty() -> null
            cover.startsWith("http") -> cover
            server.isNotEmpty() -> server + cover
            else -> null
        }
        if (coverUrl != lastCoverUrl) {
            lastCoverUrl = coverUrl
            CoverLoader.into(svcCover, this, coverUrl)
        }

        val title = p.optString("title")
        svcTitle.text = if (title.isEmpty()) getString(R.string.svc_idle) else title
        svcArtist.text = listOf(p.optString("artist"), p.optString("album")).filter { it.isNotEmpty() }.joinToString(" · ")

        val rate = p.optInt("rate")
        val srcRate = if (p.optInt("source_rate") > 0) p.optInt("source_rate") else rate
        val bits = p.optInt("source_bits")
        val channels = p.optInt("channels")
        val bitRate = p.optInt("bit_rate")
        val fmt = mutableListOf<String>()
        val codec = p.optString("codec")
        if (codec.isNotEmpty()) fmt += codecLabel(codec)
        if (srcRate > 0) fmt += kHz(srcRate)
        if (channels > 0) fmt += getString(R.string.fmt_channels, channels)
        if (bitRate > 0) fmt += getString(R.string.fmt_bitrate, "%.2f".format(bitRate / 1_000_000.0))
        if (bits > 0) fmt += getString(R.string.fmt_bits, bits)
        svcFormat.text = fmt.joinToString(" · ")

        svcOutput.text = outputLabel(p)
        renderQuality(p, srcRate)

        val duration = p.optInt("duration_ms")
        val pts = p.optLong("pts")
        val position = if (rate > 0) pts * 1000L / rate else 0L
        if (!seeking && duration > 0) {
            svcSeek.max = duration
            svcSeek.progress = position.toInt().coerceIn(0, duration)
        }
        svcTime.text = fmtTime(position)
        svcLen.text = fmtTime(duration.toLong())
        val vol = p.optInt("volume", svcVolume.progress)
        if (!settingVolume) {
            svcVolume.progress = vol
            svcDb.text = dbLabel(vol)
        }
    }

    /** Output chip: what the server routed this session to, named the way the
     *  picker names it. Tap reopens the probe list (long-press there pins a
     *  preferred output). */
    private fun outputLabel(p: JSONObject): String {
        val dev = p.optString("alsa_device")
        return when {
            dev.startsWith("usb:") -> getString(R.string.svc_exclusive)
            dev.startsWith("and:") -> sinkName(dev.removePrefix("and:").toIntOrNull() ?: -1)
                ?: getString(R.string.output_android)
            dev.isNotEmpty() -> dev
            else -> getString(R.string.output_default)
        }
    }

    private fun sinkName(id: Int): String? {
        if (id < 0) return null
        val audio = getSystemService(AudioManager::class.java) ?: return null
        val info = runCatching { audio.getDevices(AudioManager.GET_DEVICES_OUTPUTS).firstOrNull { it.id == id } }.getOrNull()
            ?: return null
        val name = info.productName?.toString().orEmpty()
        return name.ifEmpty { AudioOutputHost.typeName(info.type) }
    }

    /** Bit-perfect verdict chip, phrased for the listener rather than the
     *  pipeline: green only when the stream reaches the device untouched;
     *  otherwise say what changed (resample target, DoP carrier, or simply
     *  that the route mixes). */
    private fun renderQuality(p: JSONObject, srcRate: Int) {
        val out = p.optInt("output_rate")
        val playing = p.optBoolean("playing")
        when {
            p.optBoolean("bit_perfect") -> {
                svcQuality.visibility = View.VISIBLE
                svcQuality.setText(R.string.svc_bit_perfect)
                svcQuality.setTextColor(0xFF7EE7A8.toInt())
                svcQuality.setBackgroundResource(R.drawable.chip_good)
            }
            p.optBoolean("dop") && p.optInt("dsd_rate") > 0 -> {
                svcQuality.visibility = View.VISIBLE
                svcQuality.text = getString(R.string.q_dop, p.optInt("dsd_rate") / 44100)
                svcQuality.setTextColor(0xFF7EE7A8.toInt())
                svcQuality.setBackgroundResource(R.drawable.chip_good)
            }
            playing && out > 0 && srcRate > 0 && out != srcRate -> {
                svcQuality.visibility = View.VISIBLE
                svcQuality.text = getString(R.string.q_resampled, kHz(out))
                svcQuality.setTextColor(0xFFFFCF6E.toInt())
                svcQuality.setBackgroundResource(R.drawable.chip_warn)
            }
            playing -> {
                svcQuality.visibility = View.VISIBLE
                svcQuality.setText(R.string.q_not_bitperfect)
                svcQuality.setTextColor(0xFFFFCF6E.toInt())
                svcQuality.setBackgroundResource(R.drawable.chip_warn)
            }
            else -> svcQuality.visibility = View.GONE
        }
    }

    private fun codecLabel(codec: String): String = when {
        codec.startsWith("pcm") || codec.startsWith("s16") || codec.startsWith("s24") || codec.startsWith("s32") -> "PCM"
        else -> codec.uppercase()
    }

    private fun kHz(rate: Int): String {
        val k = rate / 1000.0
        return if (rate % 1000 == 0) "%d kHz".format(rate / 1000) else "%.1f kHz".format(k)
    }

    private fun dbLabel(volume: Int): String = when {
        volume >= 100 -> "0 dB"
        volume <= 0 -> "−∞ dB"
        else -> "%.1f dB".format(20.0 * ln(volume / 100.0) / ln(10.0))
    }

    private fun fmtTime(ms: Long): String {
        val total = (ms / 1000).coerceAtLeast(0)
        return "%d:%02d".format(total / 60, total % 60)
    }

    override fun dispatchKeyEvent(event: KeyEvent): Boolean =
        PlaybackMediaSession.active?.handleKeyEvent(event) ?: false || super.dispatchKeyEvent(event)

    companion object {
        const val PREFS = "zat"
        const val KEY_CONFIG = "config"
    }
}
