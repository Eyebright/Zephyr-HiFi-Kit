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
import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.widget.BaseAdapter
import android.widget.Button
import android.widget.ImageView
import android.widget.ListView
import android.widget.SeekBar
import android.widget.TextView
import android.widget.Toast
import androidx.activity.result.contract.ActivityResultContracts
import androidx.appcompat.app.AppCompatActivity
import androidx.core.content.ContextCompat
import org.json.JSONArray
import org.json.JSONObject
import java.util.concurrent.Executors
import kotlin.math.exp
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
    private lateinit var playBtn: ImageView
    private lateinit var queuePanel: View
    private lateinit var btnQueue: ImageView
    private lateinit var queueList: ListView
    private lateinit var queueCount: TextView
    private lateinit var queueError: TextView
    private lateinit var queueAdapter: QueueAdapter
    private lateinit var updater: AppUpdater
    private var serverURL = ""
    private var updateCheckedServer = ""
    private val queueRows = mutableListOf<JSONObject>()
    private var queuePosition = -1
    private var queueSignature = ""
    private var queueServerUrl = ""
    private var queueScrolled = false
    @Volatile private var seeking = false
    @Volatile private var settingVolume = false
    /**
     * Three threads, not one. Queue reads and jumps round-trip to the server with a 10s
     * deadline inside the core, and an APK download holds its thread for minutes; sharing a
     * single executor with the transport meant a slow server parked every press behind that
     * backlog, so the console looked inert while nothing was actually wrong with the buttons.
     */
    private val io = Executors.newSingleThreadExecutor()
    private val cmd = Executors.newSingleThreadExecutor()
    private val ota = Executors.newSingleThreadExecutor()
    @Volatile private var stateBusy = false
    @Volatile private var queueBusy = false
    private val main = Handler(Looper.getMainLooper())
    private var lastRoot: JSONObject? = null
    private var lastCoverUrl: String? = null
    private val notifPermission = registerForActivityResult(ActivityResultContracts.RequestPermission()) { }

    private val tick = object : Runnable {
        override fun run() {
            // Skip a cycle instead of queueing one: reads that pile up behind a slow core
            // only render stale state later, and the interval keeps its meaning.
            if (!stateBusy) {
                stateBusy = true
                io.execute {
                    val root = runCatching { ZatCore.state() }.getOrNull()
                    stateBusy = false
                    main.post { if (!isFinishing && !isDestroyed) render(root) }
                }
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
        queuePanel = findViewById(R.id.queue_panel)
        btnQueue = findViewById(R.id.btn_queue)
        queueList = findViewById(R.id.queue_list)
        queueCount = findViewById(R.id.queue_count)
        queueError = findViewById(R.id.queue_error)
        updater = AppUpdater(this, ota)
        queueAdapter = QueueAdapter()
        queueList.adapter = queueAdapter
        queueList.setOnItemClickListener { _, _, index, _ -> queueJump(index) }
        findViewById<ImageView>(R.id.queue_close).setOnClickListener { closeQueue() }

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
        findViewById<ImageView>(R.id.btn_prev).setOnClickListener { press(KeyEvent.KEYCODE_MEDIA_PREVIOUS) }
        findViewById<ImageView>(R.id.btn_next).setOnClickListener { press(KeyEvent.KEYCODE_MEDIA_NEXT) }
        findViewById<ImageView>(R.id.btn_stop).setOnClickListener { press(KeyEvent.KEYCODE_MEDIA_STOP) }
        btnQueue.setOnClickListener {
            if (queuePanel.visibility == View.VISIBLE) closeQueue() else openQueue()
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
                    cmd.execute { ZatCore.seek(bar.progress.toLong() * rate / 1000L) }
                }
                seeking = false
            }
        })
        svcVolume.setOnSeekBarChangeListener(object : SeekBar.OnSeekBarChangeListener {
            override fun onProgressChanged(bar: SeekBar?, value: Int, fromUser: Boolean) {
                if (fromUser) {
                    settingVolume = true
                    // Same reasoning as press(): the service session owns the volume command,
                    // and while it is absent the slider has to reach the core itself.
                    val svc = PlaybackMediaSession.active
                    if (svc != null) svc.volumeTo(value) else cmd.execute { ZatCore.volume(value) }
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
        if (queuePanel.visibility == View.VISIBLE) main.post(queueTick)
        checkForUpdate(false)
    }

    override fun onPause() {
        super.onPause()
        main.removeCallbacks(tick)
        main.removeCallbacks(queueTick)
    }

    override fun onDestroy() {
        updater.shutdown()
        io.shutdownNow()
        cmd.shutdownNow()
        ota.shutdownNow()
        super.onDestroy()
    }

    /**
     * The update check follows the paired host rather than a schedule: the endpoint
     * usually runs headless, so learning it is registered is the moment a stale build
     * becomes worth mentioning. The state tick repeats every 1.2s, hence the host-keyed
     * guard for silent checks; the menu entry always asks again.
     */
    private fun checkForUpdate(manual: Boolean) {
        val server = serverURL
        if (server.isEmpty()) {
            if (manual) Toast.makeText(this, R.string.update_pair_first, Toast.LENGTH_SHORT).show()
            return
        }
        if (!manual && updateCheckedServer == server) return
        updateCheckedServer = server
        updater.check(server, manual)
    }

    /**
     * The queue opens as a panel inside the console, not as a second window, and it
     * takes the cover's whole share of the stage while it is up: a list crammed under
     * a large cover showed three rows, and the cover itself is duplicated as a
     * thumbnail on the current row. GONE matters here — a hidden-but-measured cover
     * would keep its layout weight and squeeze the list back down. Polling runs only
     * while the panel is open, and the transport row stays outside the stage so it is
     * always tappable.
     */
    private fun openQueue() {
        queueScrolled = false
        svcCover.visibility = View.GONE
        queuePanel.visibility = View.VISIBLE
        btnQueue.isSelected = true
        main.post(queueTick)
    }

    private fun closeQueue() {
        main.removeCallbacks(queueTick)
        queuePanel.visibility = View.GONE
        svcCover.visibility = View.VISIBLE
        btnQueue.isSelected = false
    }

    private val queueTick = object : Runnable {
        override fun run() {
            if (!queueBusy) {
                queueBusy = true
                io.execute {
                    val q = runCatching { ZatCore.queueState() }.getOrNull()
                    val id = runCatching { ZatCore.state()?.optJSONObject("identity") }.getOrNull()
                    queueBusy = false
                    main.post {
                        if (!isFinishing && !isDestroyed && queuePanel.visibility == View.VISIBLE) bindQueue(q, id)
                    }
                }
            }
            main.postDelayed(this, 1500)
        }
    }

    private fun bindQueue(q: JSONObject?, identity: JSONObject?) {
        if (identity != null) {
            queueServerUrl = identity.optString("server_url").trimEnd('/')
        }
        val err = q?.optString("error").orEmpty()
        if (q == null || err.isNotEmpty()) {
            queueError.visibility = View.VISIBLE
            queueError.text = if (err.isNotEmpty()) err else getString(R.string.queue_unavailable)
            return
        }
        queueError.visibility = View.GONE
        queuePosition = q.optInt("position", -1)
        val tracks = q.optJSONArray("tracks") ?: JSONArray()
        // Rebuild only on content change: a stable list keeps thumbnail bitmaps
        // and any half-performed user scroll untouched between refreshes.
        val sig = queuePosition.toString() + "|" + tracks.length() + "|" + (0 until tracks.length())
            .joinToString(",") { tracks.optJSONObject(it)?.optString("track_id") ?: "" }
        if (sig == queueSignature) return
        queueSignature = sig
        queueRows.clear()
        for (i in 0 until tracks.length()) tracks.optJSONObject(i)?.let { queueRows += it }
        queueAdapter.notifyDataSetChanged()
        queueCount.text = getString(R.string.queue_count, queueRows.size)
        if (queueRows.isEmpty()) {
            queueError.visibility = View.VISIBLE
            queueError.text = getString(R.string.queue_empty)
        }
        if (!queueScrolled && queuePosition >= 0 && queueRows.isNotEmpty()) {
            queueScrolled = true
            queueList.setSelection(queuePosition.coerceAtMost(queueRows.size - 1))
        }
    }

    private fun queueJump(index: Int) {
        if (index == queuePosition) return
        cmd.execute {
            val res = runCatching { ZatCore.queueJump(index) }.getOrNull()
            val err = res?.optString("error").orEmpty()
            main.post {
                if (isFinishing || isDestroyed) return@post
                if (err.isNotEmpty()) Toast.makeText(this, err, Toast.LENGTH_SHORT).show()
                else queueSignature = ""
            }
        }
    }

    private fun queueCoverUrl(t: JSONObject): String? {
        val hash = t.optString("cover_hash")
        return if (hash.isEmpty() || queueServerUrl.isEmpty()) null else "$queueServerUrl/api/v1/covers/$hash"
    }

    private inner class QueueAdapter : BaseAdapter() {
        override fun getCount(): Int = queueRows.size
        override fun getItem(i: Int): JSONObject = queueRows[i]
        override fun getItemId(i: Int): Long = i.toLong()

        override fun getView(i: Int, convertView: View?, parent: ViewGroup?): View {
            val v = convertView ?: LayoutInflater.from(this@MainActivity)
                .inflate(R.layout.row_queue, parent, false)
            val t = queueRows[i]
            val current = i == queuePosition
            val title = v.findViewById<TextView>(R.id.queue_item_title)
            val sub = v.findViewById<TextView>(R.id.queue_item_sub)
            val dur = v.findViewById<TextView>(R.id.queue_item_dur)
            val cover = v.findViewById<ImageView>(R.id.queue_cover)
            title.text = if (current) "▶ " + t.optString("title") else t.optString("title")
            title.setTextColor(if (current) 0xFFF2B84B.toInt() else 0xFFE8ECFF.toInt())
            title.setTypeface(null, if (current) android.graphics.Typeface.BOLD else android.graphics.Typeface.NORMAL)
            val meta = listOf(t.optString("artist"), t.optString("album")).filter { it.isNotEmpty() }.joinToString(" · ")
            val missing = when {
                t.optBoolean("missing") -> getString(R.string.queue_missing)
                !t.optBoolean("decodable", true) -> getString(R.string.queue_undecodable)
                else -> ""
            }
            sub.text = if (missing.isNotEmpty()) "$meta · $missing" else meta
            sub.setTextColor(if (missing.isNotEmpty()) 0xFFFFCF6E.toInt() else 0xFF9AA6D6.toInt())
            val ms = t.optInt("duration_ms")
            dur.text = if (ms <= 0) "" else fmtTime(ms.toLong())
            CoverLoader.into(cover, this@MainActivity, queueCoverUrl(t))
            return v
        }
    }

    /**
     * On-screen transport drives the core directly, exactly like a queue row jump.
     * Routing it through the media session was tidier on paper — one path for the
     * screen, the notification and the IR remote — but that session belongs to the
     * service: until it is created (and while it is restarting) `active` is null and
     * every press was dropped without a word, which is what made the buttons look
     * dead. The session keeps its own path for external controllers.
     */
    private fun press(keyCode: Int) {
        cmd.execute {
            val result = when (keyCode) {
                KeyEvent.KEYCODE_MEDIA_PLAY_PAUSE, KeyEvent.KEYCODE_HEADSETHOOK ->
                    runCatching { ZatCore.pauseResult() }.getOrNull()
                KeyEvent.KEYCODE_MEDIA_NEXT, KeyEvent.KEYCODE_MEDIA_FAST_FORWARD,
                KeyEvent.KEYCODE_MEDIA_SKIP_FORWARD -> runCatching { ZatCore.queueNext() }.getOrNull()
                KeyEvent.KEYCODE_MEDIA_PREVIOUS, KeyEvent.KEYCODE_MEDIA_REWIND,
                KeyEvent.KEYCODE_MEDIA_SKIP_BACKWARD -> runCatching { ZatCore.queuePrev() }.getOrNull()
                KeyEvent.KEYCODE_MEDIA_STOP -> { runCatching { ZatCore.stopPlayback() }; null }
                else -> null
            }
            val error = result?.optString("error").orEmpty()
            val root = runCatching { ZatCore.state() }.getOrNull()
            main.post {
                if (isFinishing || isDestroyed) return@post
                // A refused command used to be invisible; the reason is what the
                // listener needs to know (no queue, source owns the transport…).
                if (error.isNotEmpty()) Toast.makeText(this, error, Toast.LENGTH_SHORT).show()
                render(root)
            }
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
            getString(R.string.check_update),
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
                    3 -> checkForUpdate(true)
                    4 -> unpair()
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
        closeQueue()
        serverURL = ""
        updateCheckedServer = ""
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
            closeQueue()
            guideStatus.text = getString(R.string.guide_starting)
            return
        }
        if (!identity.optBoolean("registered")) {
            guide.visibility = View.VISIBLE
            service.visibility = View.GONE
            closeQueue()
            val port = runCatching { ZatCore.enrollmentInfo()?.optInt("port") ?: 0 }.getOrDefault(0)
            guideStatus.text = when {
                port > 0 -> getString(R.string.guide_advertising)
                else -> getString(R.string.guide_starting)
            }
            return
        }
        guide.visibility = View.GONE
        service.visibility = View.VISIBLE
        serverURL = identity.optString("server_url").trimEnd('/')
        checkForUpdate(false)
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
        val playing = state == "playing"
        playBtn.setImageResource(if (playing) R.drawable.ic_pause else R.drawable.ic_play)
        playBtn.contentDescription = getString(if (playing) R.string.svc_pause else R.string.svc_play)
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
            dev == "default" -> getString(R.string.output_default)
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
        val converted = p.optBoolean("converted")
        when {
            p.optBoolean("bit_perfect") && !converted -> {
                svcQuality.visibility = View.VISIBLE
                // Same honesty as the web console's signal-path badge: when the
                // DAC's master volume carries the gain, the chip says so.
                if (p.optBoolean("hw_volume")) {
                    svcQuality.setText(R.string.svc_bit_perfect_hw)
                } else {
                    svcQuality.setText(R.string.svc_bit_perfect)
                }
                svcQuality.setTextColor(0xFF7EE7A8.toInt())
                svcQuality.setBackgroundResource(R.drawable.chip_good)
            }
            converted -> {
                // The server rewrote the stream before it reached this app, so a clean USB
                // hand-off here is not a bit-perfect play. Read before the DoP branch: a
                // converted DSD stream carries dsd_rate without DoP.
                svcQuality.visibility = View.VISIBLE
                svcQuality.setText(R.string.q_converted)
                svcQuality.setTextColor(0xFFFFCF6E.toInt())
                svcQuality.setBackgroundResource(R.drawable.chip_warn)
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

    // Mirrors zatclient's percentToGain (MPD exponential, PROTOCOL.md §8): the
    // dB figure quotes the gain the render chain actually applies to a 0..100
    // position, so the two shells never disagree about one slider stop.
    private fun percentToGain(pct: Int): Double {
        if (pct >= 100) return 1.0
        if (pct <= 0) return 0.0
        return (exp(pct / 25.0) - 1.0) / (exp(4.0) - 1.0)
    }

    private fun dbLabel(volume: Int): String = when {
        volume >= 100 -> "0 dB"
        volume <= 0 -> "−∞ dB"
        else -> "%.1f dB".format(20.0 * ln(percentToGain(volume)) / ln(10.0))
    }

    private fun fmtTime(ms: Long): String {
        val total = (ms / 1000).coerceAtLeast(0)
        return "%d:%02d".format(total / 60, total % 60)
    }

    override fun dispatchKeyEvent(event: KeyEvent): Boolean {
        if (event.keyCode == KeyEvent.KEYCODE_BACK && event.action == KeyEvent.ACTION_UP &&
            queuePanel.visibility == View.VISIBLE
        ) {
            closeQueue()
            return true
        }
        if (PlaybackMediaSession.active?.handleKeyEvent(event) == true) return true
        // Same fallback as the on-screen row: with no live session the console is the
        // only control on the box, so a remote key must still reach the core.
        if (event.action == KeyEvent.ACTION_DOWN && event.repeatCount == 0 && isMediaKey(event.keyCode)) {
            press(event.keyCode)
            return true
        }
        return super.dispatchKeyEvent(event)
    }

    private fun isMediaKey(code: Int): Boolean = when (code) {
        KeyEvent.KEYCODE_MEDIA_PLAY_PAUSE, KeyEvent.KEYCODE_MEDIA_PLAY, KeyEvent.KEYCODE_MEDIA_PAUSE,
        KeyEvent.KEYCODE_MEDIA_NEXT, KeyEvent.KEYCODE_MEDIA_PREVIOUS, KeyEvent.KEYCODE_MEDIA_STOP,
        KeyEvent.KEYCODE_MEDIA_REWIND, KeyEvent.KEYCODE_MEDIA_FAST_FORWARD,
        KeyEvent.KEYCODE_HEADSETHOOK -> true
        else -> false
    }

    companion object {
        const val PREFS = "zat"
        const val KEY_CONFIG = "config"
    }
}
