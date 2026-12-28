package hk.zephyr.streamremote

import android.content.ComponentName
import android.os.Handler
import android.os.Looper
import android.util.Log
import android.view.KeyEvent
import com.getcapacitor.JSObject
import com.getcapacitor.Plugin
import com.getcapacitor.PluginCall
import com.getcapacitor.PluginMethod
import com.getcapacitor.annotation.CapacitorPlugin
import org.json.JSONObject

/**
 * MediaSessionMirror —— 遥控 APK 的 Capacitor 插件（原生侧唯一入口）。
 *
 * 角色定位（方案 §4.5 定稿）：本 App 是 **controller**，不是 player。
 *   - 镜像：读同机会话（端点 APK 的 MediaSession）的 metadata / playbackState，
 *     经 `session` 事件推给 WebView，让遥控 UI 与系统"正在播放"显示一致。
 *   - 转发：耳机/车机按键（[onMediaKey]）先交给同机会话主人，本机没有会话时改道成
 *     服务器播放动作 API 的 POST（[RemoteActionClient.transport]）。
 *   - 不做：不 setActive 任何 MediaSession、不建 Queue.Item、不声明
 *     ACTION_MEDIA_BUTTON receiver —— 那些都会把端点的媒体身份抢走。
 *
 * 无端点会话 / 未授予通知使用权时静默降级：插件仍可 configure + transport，
 * 页面本身也就能控制播放，镜像只是附加信息（getSnapshot 里 available=false 带 reason）。
 *
 * JS 侧契约（占位页 www/index.html 即按此调用）：
 *   MediaSessionMirror.configure({ base, node, deviceKey, preferredPackage, pollMs })
 *   MediaSessionMirror.getSnapshot()      → { server, session, authorized, hasTarget }
 *   MediaSessionMirror.transport({ action })
 *   MediaSessionMirror.forwardKey({ keycode })
 *   MediaSessionMirror.pair() / pairStatus()
 *   addListener('session', fn) / addListener('action', fn)
 */
@CapacitorPlugin(name = "MediaSessionMirror")
class MediaSessionMirrorPlugin : Plugin() {

    private val main = Handler(Looper.getMainLooper())
    private val client = RemoteActionClient()
    private var mirror: MediaControllerMirror? = null

    private var pollMs = 2000
    private var mirrorMetadata = true
    private var forwardMediaKeys = true
    private var polling = false
    private var lastSession = JSONObject()

    /** MainActivity 用它把硬件按键递进来；进程内单实例，随插件生命周期挂/摘。 */
    companion object {
        private const val TAG = "ZephyrMediaMirrorPlugin"

        @Volatile
        var instance: MediaSessionMirrorPlugin? = null

        /** 硬件媒体键 → 播放动作语义。KEYCODE_MEDIA_* 与服务器动作并非一一对应，
         *  快进/快退按"换曲"处理：服务器 seek 需要绝对位置，按键给不了。 */
        fun actionFor(keyCode: Int): String? = when (keyCode) {
            KeyEvent.KEYCODE_MEDIA_PLAY_PAUSE -> "toggle"
            KeyEvent.KEYCODE_MEDIA_PLAY -> "resume"
            KeyEvent.KEYCODE_MEDIA_PAUSE -> "pause"
            KeyEvent.KEYCODE_MEDIA_STOP -> "stop"
            KeyEvent.KEYCODE_MEDIA_NEXT, KeyEvent.KEYCODE_MEDIA_FAST_FORWARD -> "next"
            KeyEvent.KEYCODE_MEDIA_PREVIOUS, KeyEvent.KEYCODE_MEDIA_REWIND -> "prev"
            KeyEvent.KEYCODE_VOLUME_UP -> "volumeUp"
            KeyEvent.KEYCODE_VOLUME_DOWN -> "volumeDown"
            else -> null
        }
    }

    override fun load() {
        instance = this
        val cfg = config
        pollMs = cfg.getInt("pollMs", pollMs).coerceAtLeast(500)
        mirrorMetadata = cfg.getBoolean("mirrorMetadata", true)
        forwardMediaKeys = cfg.getBoolean("forwardMediaKeys", true)
        mirror = MediaControllerMirror(
            context = bridge.activity.applicationContext,
            listenerComponent = ComponentName(bridge.activity.packageName, MirrorListenerService::class.java.name)
        ) { json -> main.post { publishSession(json) } }
    }

    override fun handleOnResume() {
        // 只在看得见的时候轮询：后台既没有 UI 需要刷新，也不该继续占用会话枚举。
        startPolling()
    }

    override fun handleOnStop() = stopPolling()

    override fun handleOnDestroy() {
        stopPolling()
        mirror?.release()
        mirror = null
        client.shutdown()
        if (instance === this) instance = null
    }

    // ---- 插件方法 ----------------------------------------------------------

    /** 设置服务器与目标终端；参数都可省略，省略即不改。 */
    @PluginMethod
    fun configure(call: PluginCall) {
        runCatching {
            client.configure(
                base = call.getString("base"),
                node = call.getString("node"),
                key = call.getString("deviceKey"),
                adoptWebViewCookies = call.getBoolean("adoptCookies", true) ?: true
            )
            call.getString("preferredPackage")?.let { mirror?.preferredPackage = it }
            call.getInt("pollMs")?.let {
                pollMs = it.coerceAtLeast(500)
                if (polling) {
                    stopPolling()
                    startPolling()
                }
            }
            call.resolve(result(client.baseUrl.isNotEmpty() && client.nodeId.isNotEmpty()))
        }.onFailure { reject(call, it) }
    }

    /** 一次拿到两路状态：服务器播放态（权威）+ 系统会话镜像（同机可见时）。 */
    @PluginMethod
    fun getSnapshot(call: PluginCall) {
        val out = JSObject()
        out.put("authorized", client.hasPlayGrant())
        out.put("hasTarget", client.nodeId.isNotEmpty())
        out.put("baseUrl", client.baseUrl)
        out.put("nodeId", client.nodeId)
        out.put("session", js(mirror?.refresh() ?: JSONObject()))
        if (client.nodeId.isEmpty()) {
            // 没选终端时不碰网络：镜像字段照样回，页面据此显示"仅本机镜像"。
            out.put("server", JSObject())
            call.resolve(out)
            return
        }
        client.statusAsync { json, error ->
            main.post {
                out.put("server", js(json ?: JSONObject().put("error", error ?: "")))
                call.resolve(out)
            }
        }
    }

    /** 读取一次系统会话（不动服务器）。 */
    @PluginMethod
    fun readSession(call: PluginCall) {
        val json = mirror?.refresh() ?: JSONObject().put("available", false).put("reason", "mirror-unavailable")
        publishSession(json)
        call.resolve(js(json))
    }

    /**
     * 播放动作。`action` ∈ toggle/play/pause/stop/next/prev/volumeUp/volumeDown。
     * 先试同机会话（controller 通道，零网络），本机没有会话再走服务器 POST；
     * 两路都失败才 reject（错误串来自服务器那一路，会话一路本来就静默可选）。
     */
    @PluginMethod
    fun transport(call: PluginCall) {
        val action = call.getString("action") ?: return reject(call, IllegalArgumentException("缺少 action"))
        val keyCode = keyCodeFor(action)
        if (keyCode != null && mirror?.dispatchKey(keyCode) == true) {
            val echo = JSObject()
                .put("action", action)
                .put("via", "mediasession")
                .put("package", lastSession.optString("package"))
            notifyListeners("action", echo)
            call.resolve(echo)
            return
        }
        client.transportAsync(action) { json, error ->
            main.post {
                if (json == null && error != null) {
                    call.reject(error, "remote_action_failed")
                    return@post
                }
                val echo = js(json ?: JSONObject()).put("via", "server")
                notifyListeners("action", echo)
                call.resolve(echo)
            }
        }
    }

    /** 直接转发一个原始按键码（页面自己处理线控语义时用）。 */
    @PluginMethod
    fun forwardKey(call: PluginCall) {
        val keycode = call.getInt("keycode")
            ?: return reject(call, IllegalArgumentException("缺少 keycode"))
        val action = actionFor(keycode)
        if (action == null) {
            call.resolve(JSObject().put("handled", false).put("reason", "not-a-media-key"))
            return
        }
        if (mirror?.dispatchKey(keycode) == true) {
            call.resolve(JSObject().put("handled", true).put("via", "mediasession").put("action", action))
            return
        }
        client.transportAsync(action) { json, error ->
            main.post {
                if (json == null && error != null) {
                    call.reject(error, "remote_action_failed")
                } else {
                    call.resolve(
                        js(json ?: JSONObject())
                            .put("handled", true)
                            .put("via", "server")
                            .put("action", action)
                    )
                }
            }
        }
    }

    /** 申请配对：把要念给管理员听的短码回给页面。 */
    @PluginMethod
    fun pair(call: PluginCall) {
        client.callAsync({ client.requestPairing() }) { json, error ->
            main.post { reply(call, json, error) }
        }
    }

    /** 轮询配对结果：{state: none|pending|granted|expired}。 */
    @PluginMethod
    fun pairStatus(call: PluginCall) {
        client.callAsync({ client.pairingState() }) { json, error ->
            main.post { reply(call, json, error) }
        }
    }

    /** 手动起停轮询（默认跟随前后台，页面一般不需要调）。 */
    @PluginMethod
    fun start(call: PluginCall) {
        startPolling()
        call.resolve(JSObject().put("polling", true).put("pollMs", pollMs))
    }

    @PluginMethod
    fun stop(call: PluginCall) {
        stopPolling()
        call.resolve(JSObject().put("polling", false))
    }

    // ---- 硬件按键 ----------------------------------------------------------

    /**
     * 由 [MainActivity.dispatchKeyEvent] 转发进来的硬件按键。返回 true 表示本 App 已消费。
     *
     * 只在 ACTION_DOWN 且非重复事件时动作（线控长按会连发 repeat）。
     * 若既没有同机会话、也没配好服务器目标，就交回系统 —— 让端点自己接走按键，
     * 遥控不去当那个"半路截胡"的角色。
     */
    fun onMediaKey(event: KeyEvent): Boolean {
        if (!forwardMediaKeys || event.action != KeyEvent.ACTION_DOWN || event.repeatCount > 0) return false
        val action = actionFor(event.keyCode) ?: return false
        val hasSession = lastSession.optBoolean("available")
        val hasTarget = client.nodeId.isNotEmpty() && client.baseUrl.isNotEmpty()
        if (!hasSession && !hasTarget) return false
        if (hasSession && keyCodeFor(action) != null && mirror?.dispatchKey(event.keyCode) == true) return true
        if (!hasTarget) return false
        client.transportAsync(action) { _, error ->
            main.post {
                val note = JSObject().put("action", action).put("via", "hardware-key")
                if (error != null) {
                    Log.w(TAG, "硬件按键 $action 失败：$error")
                    notifyListeners("action", note.put("error", error))
                } else {
                    notifyListeners("action", note)
                }
            }
        }
        return true
    }

    // ---- 轮询 --------------------------------------------------------------

    private val tick = object : Runnable {
        override fun run() {
            if (!polling) return
            if (mirrorMetadata) publishSession(mirror?.refresh() ?: lastSession)
            if (client.nodeId.isNotEmpty()) {
                client.statusAsync { json, error ->
                    main.post {
                        if (error != null) {
                            // 网络抖动不值得弹错，页面自己会显示离线态；只留一条日志。
                            Log.i(TAG, "播放态读取失败：$error")
                        } else {
                            notifyListeners("session", js(json ?: JSONObject()).put("source", "server"))
                        }
                    }
                }
            }
            main.postDelayed(this, pollMs.toLong())
        }
    }

    private fun startPolling() {
        if (polling) return
        polling = true
        main.post(tick)
    }

    private fun stopPolling() {
        polling = false
        main.removeCallbacks(tick)
    }

    private fun publishSession(json: JSONObject) {
        lastSession = json
        notifyListeners("session", js(json))
    }

    /** JSONObject → JSObject：Capacitor 只暴露 fromJSONObject（没有 JSONObject 构造器）。 */
    private fun js(json: JSONObject): JSObject = try {
        JSObject.fromJSONObject(json)
    } catch (e: Exception) {
        JSObject()
    }

    /** 异步回包统一收尾：成功 resolve，失败带原因 reject。 */
    private fun reply(call: PluginCall, json: JSONObject?, error: String?) {
        if (json == null) {
            call.reject(error ?: "请求失败", "remote_request_failed")
        } else {
            call.resolve(js(json))
        }
    }

    private fun result(ok: Boolean) = JSObject().put("ok", ok)

    private fun reject(call: PluginCall, t: Throwable) {
        Log.w(TAG, "${call.methodName}: ${t.message}")
        call.reject(t.message ?: t.javaClass.simpleName, "media_session_mirror_failed")
    }

    /** 反向映射：动作语义 → 可交给同机会话的按键码（volume 走服务器音量，不经按键）。 */
    private fun keyCodeFor(action: String): Int? = when (action) {
        "toggle" -> KeyEvent.KEYCODE_MEDIA_PLAY_PAUSE
        "play", "resume" -> KeyEvent.KEYCODE_MEDIA_PLAY
        "pause" -> KeyEvent.KEYCODE_MEDIA_PAUSE
        "stop" -> KeyEvent.KEYCODE_MEDIA_STOP
        "next" -> KeyEvent.KEYCODE_MEDIA_NEXT
        "prev", "previous" -> KeyEvent.KEYCODE_MEDIA_PREVIOUS
        else -> null
    }
}
