package hk.zephyr.streamremote

import android.util.Log
import android.webkit.CookieManager
import org.json.JSONObject
import java.io.BufferedReader
import java.io.IOException
import java.io.InputStreamReader
import java.net.HttpCookie
import java.net.HttpURLConnection
import java.net.URI
import java.net.URL
import java.nio.charset.StandardCharsets
import java.util.concurrent.Executors

/**
 * 遥控 APK 对服务器播放动作 API 的裸 HTTP 客户端。
 *
 * 为什么要在原生侧发请求，而不是全交给 WebView：
 * 随包离线（把控制台产物打进 webDir）时页面源是 Capacitor 本地域（https://localhost），
 * 到局域网服务器属于跨源请求，internal/api/play_access.go 的同源闸门会直接 403，
 * 播放 cookie 也不会跟过去——此时只有原生客户端能以"服务器自身为 Origin"的身份调用。
 * 若改用 server.url 直连控制台页，页面自己 fetch 就够了，本类额外镜像一份 WebView cookie，
 * 让后台按键仍能落地。
 *
 * 三个请求头是有承重作用的，缺一即被闸门挡下（与 cmd/zephyr-remote/api.go 的 do() 同构）：
 *   Origin          必须是服务器自身的 scheme://host[:port]，同源校验吃它
 *   Sec-Fetch-Site  只接受 same-origin 或空
 *   Content-Type    任何非 GET/HEAD 都要求 application/json，哪怕没有请求体
 * 凭证是 HttpOnly 的 zephyr_play_session（Path=/api/v1），HttpURLConnection 侧自持一份
 * java.net.CookieManager，必要时再并入 WebView jar 里的同名值。
 *
 * 本类只做"读状态 + 发动作"，不产生任何安卓媒体会话——那是端点 APK（android-endpoint）的身份。
 */
class RemoteActionClient {

    /** 规范化后的服务器根，形如 http://192.168.1.20:8080（无尾斜杠）。 */
    @Volatile var baseUrl: String = ""
        private set

    /** 目标播放终端（node id）与可选设备键；空表示还没选定。 */
    @Volatile var nodeId: String = ""
        private set
    @Volatile var deviceKey: String = ""
        private set

    // 服务器不下发 Domain 属性（host-only cookie），ACCEPT_ORIGINAL_SERVER 足够且更收敛。
    // Android 的 java.net.CookieManager 没有"只给策略"的构造，store 传 null 即用它自带的内存实现。
    private val jar = java.net.CookieManager(null, java.net.CookiePolicy.ACCEPT_ORIGINAL_SERVER)
    private val io = Executors.newSingleThreadExecutor()
    @Volatile private var closed = false

    companion object {
        private const val TAG = "ZephyrRemoteClient"

        /** 服务器签发的一次性配对 cookie 与长效播放 cookie（见 internal/api/play_access.go）。 */
        const val PAIR_COOKIE = "zephyr_play_pair"
        const val PLAY_COOKIE = "zephyr_play_session"
    }

    /**
     * 由 JS 层写入目标。三项都可省略，省略者保持原值，便于页面切终端时只改 node。
     * [adoptWebViewCookies] 为真时把 WebView 当前域的播放 cookie 并入本地 jar，
     * server.url 模式下可省掉一次本机配对。
     */
    @Throws(IOException::class)
    fun configure(base: String?, node: String?, key: String?, adoptWebViewCookies: Boolean) {
        if (!base.isNullOrBlank()) {
            val trimmed = base.trim().trimEnd('/')
            val url = try {
                URL(trimmed)
            } catch (e: Exception) {
                throw IOException("服务器地址无法解析：$base")
            }
            if (url.protocol != "http" && url.protocol != "https") {
                throw IOException("服务器地址必须是 http(s):// 开头：$base")
            }
            baseUrl = trimmed
        }
        if (baseUrl.isEmpty()) throw IOException("尚未配置服务器地址")
        if (node != null) nodeId = node.trim()
        if (key != null) deviceKey = key.trim()
        if (adoptWebViewCookies) adoptWebViewCookie()
    }

    /** 从 WebView 的 cookie jar 里捞播放/配对 cookie（server.url 模式下页面已登录）。 */
    private fun adoptWebViewCookie() {
        val host = URL(baseUrl).host
        val raw = try {
            CookieManager.getInstance().getCookie(baseUrl)
        } catch (e: Exception) {
            // WebView 尚未初始化（原生先于页面启动）——不算错误，走配对即可。
            Log.i(TAG, "WebView cookie 暂不可用：${e.message}")
            return
        } ?: return
        val uri = URI("$baseUrl/api/v1")
        val keep = raw.split(";").mapNotNull { part ->
            val kv = part.trim().split("=", limit = 2)
            if (kv.size == 2 && (kv[0] == PLAY_COOKIE || kv[0] == PAIR_COOKIE) && kv[1].isNotEmpty()) {
                HttpCookie(kv[0], kv[1]).apply { domain = host; path = "/api/v1" }
            } else {
                null
            }
        }
        // libcore 的 CookieStore.add 一次只收一个 HttpCookie（JDK 是 Map 形式），逐个塞进去。
        keep.forEach { jar.cookieStore.add(uri, it) }
    }

    // ---- 授权 -------------------------------------------------------------

    /** 申请配对：服务器返回一个待管理员批准的短码（POST /api/v1/play/pair）。 */
    @Throws(IOException::class)
    fun requestPairing(): JSONObject = JSONObject(exchange("POST", "/api/v1/play/pair", "{}").text)

    /** 轮询配对状态：none / pending / granted / expired（GET /api/v1/play/pair）。 */
    @Throws(IOException::class)
    fun pairingState(): JSONObject = JSONObject(exchange("GET", "/api/v1/play/pair", null).text)

    /** 本地是否已有播放授权（只查 cookie，不发请求）。 */
    fun hasPlayGrant(): Boolean = cookieNames().contains(PLAY_COOKIE)

    // ---- 播放态与动作 ------------------------------------------------------

    /** GET /api/v1/nodes/{id}/play —— 与 cmd/zephyr-remote 的 playStatus 同一份载荷。 */
    @Throws(IOException::class)
    fun status(): JSONObject {
        requireNode()
        return JSONObject(exchange("GET", "/api/v1/nodes/$nodeId/play${deviceQuery()}", null).text)
    }

    /**
     * 把一次媒体按键语义翻成服务器动作，返回服务器 JSON 回执。
     *
     * toggle / volume± 需要先读一次播放态，其余是直白的 POST。路径口径取自
     * internal/api/api.go 的路由表：pause/resume/stop/seek/volume 在 /api/v1/nodes/{id}/…，
     * 切歌在 /api/v1/nodes/{id}/queue/next|prev。
     */
    @Throws(IOException::class)
    fun transport(action: String): JSONObject {
        requireNode()
        return when (action) {
            "play", "resume" -> post("/api/v1/nodes/$nodeId/resume")
            "pause" -> post("/api/v1/nodes/$nodeId/pause")
            "stop" -> post("/api/v1/nodes/$nodeId/stop")
            "next" -> post("/api/v1/nodes/$nodeId/queue/next")
            "prev", "previous" -> post("/api/v1/nodes/$nodeId/queue/prev")
            "toggle" -> {
                val st = status()
                if (st.optBoolean("playing") || st.optString("state") == "playing") {
                    post("/api/v1/nodes/$nodeId/pause")
                } else {
                    post("/api/v1/nodes/$nodeId/resume")
                }
            }
            "volumeUp", "volumeDown" -> {
                val delta = if (action == "volumeUp") 5 else -5
                val next = (status().optInt("volume", 100) + delta).coerceIn(0, 100)
                val body = JSONObject().put("volume", next).toString()
                JSONObject(exchange("POST", "/api/v1/nodes/$nodeId/volume", body).text)
            }
            else -> throw IOException("未知的播放动作：$action")
        }
    }

    /** 绝对定位（毫秒）；线控长按快进一类语义由 JS 层换算后调用。 */
    @Throws(IOException::class)
    fun seek(positionMs: Int): JSONObject {
        requireNode()
        val body = JSONObject().put("position_ms", positionMs.coerceAtLeast(0)).toString()
        return JSONObject(exchange("POST", "/api/v1/nodes/$nodeId/seek", body).text)
    }

    /** 异步执行一个动作。[onResult] 在 IO 线程回调，插件层自己切回主线程。 */
    fun transportAsync(action: String, onResult: (JSONObject?, String?) -> Unit) =
        callAsync({ transport(action) }, onResult)

    /** 异步读一次播放态，供镜像轮询使用；未选终端时回一个空对象（纯镜像不算失败）。 */
    fun statusAsync(onResult: (JSONObject?, String?) -> Unit) =
        callAsync({ if (nodeId.isEmpty()) JSONObject() else status() }, onResult)

    /**
     * 通用异步位：Capacitor 的插件方法跑在主线程上，任何网络调用都必须离开主线程，
     * 否则 Android 直接抛 NetworkOnMainThreadException。单线程执行器保证同一时刻只有一份
     * 请求在飞，配对与状态轮询因此天然串行，不会互相插队。
     */
    fun <T> callAsync(block: () -> T, onResult: (T?, String?) -> Unit) {
        if (closed) {
            onResult(null, "客户端已释放")
            return
        }
        io.execute {
            try {
                onResult(block(), null)
            } catch (e: Exception) {
                onResult(null, e.message ?: e.javaClass.simpleName)
            }
        }
    }

    fun shutdown() {
        closed = true
        io.shutdownNow()
    }

    // ---- 内部 --------------------------------------------------------------

    private fun requireNode() {
        if (nodeId.isEmpty()) throw IOException("尚未选择播放终端（nodeId 为空）")
    }

    private fun deviceQuery(): String =
        if (deviceKey.isEmpty()) "" else "?device_key=" + java.net.URLEncoder.encode(deviceKey, "UTF-8")

    @Throws(IOException::class)
    private fun post(path: String): JSONObject =
        JSONObject(exchange("POST", path, "{}").text)

    @Throws(IOException::class)
    private fun exchange(method: String, path: String, body: String?): Exchange {
        val url = URL(baseUrl + path)
        val conn = url.openConnection() as HttpURLConnection
        conn.requestMethod = method
        conn.connectTimeout = 6000
        conn.readTimeout = 10000
        conn.instanceFollowRedirects = false
        conn.setRequestProperty("Origin", baseUrl)
        conn.setRequestProperty("Sec-Fetch-Site", "same-origin")
        conn.setRequestProperty("Accept", "application/json")
        conn.setRequestProperty("User-Agent", "ZephyrRemote/1.0 (Android)")
        val cookie = requestCookieHeader(url.toURI())
        if (cookie.isNotEmpty()) conn.setRequestProperty("Cookie", cookie)
        // 闸门要求"任何非 GET 都是 JSON"，空动作体也得带上这个头。
        if (body != null || (method != "GET" && method != "HEAD")) {
            conn.setRequestProperty("Content-Type", "application/json")
        }
        if (body != null) {
            conn.doOutput = true
            val bytes = body.toByteArray(StandardCharsets.UTF_8)
            conn.setFixedLengthStreamingMode(bytes.size)
            conn.outputStream.use { it.write(bytes) }
        }
        val code = conn.responseCode
        val text = readBody(conn)
        storeResponseCookies(conn, url.toURI())
        conn.disconnect()
        if (code >= 400) throw IOException("HTTP $code $path: ${text.take(240)}")
        return Exchange(code, text)
    }

    private fun readBody(conn: HttpURLConnection): String {
        val stream = if (conn.responseCode >= 400) conn.errorStream else conn.inputStream
        if (stream == null) return ""
        return BufferedReader(InputStreamReader(stream, StandardCharsets.UTF_8)).use { it.readText() }
    }

    // 注意安卓的 java.net.CookieStore 与 JDK 版本并不同式：libcore 提供 getCookies()
    // 全量入口，却没有 JDK 的 getCookies(URI)/add(URI, Map)。这里按 libcore 的形状写。
    private fun cookieNames(): List<String> = jar.cookieStore.cookies.map { it.name }

    /** 本地 jar 优先；WebView jar 里的同名值只作补充，两边不会互相覆盖。 */
    private fun requestCookieHeader(uri: URI): String {
        val merged = LinkedHashMap<String, String>()
        for (c in jar.cookieStore.get(uri)) merged[c.name] = c.value
        val web = try {
            CookieManager.getInstance().getCookie(baseUrl)
        } catch (e: Exception) {
            null
        }
        if (web != null) {
            for (part in web.split(";")) {
                val kv = part.trim().split("=", limit = 2)
                if (kv.size == 2 && kv[1].isNotEmpty() && !merged.containsKey(kv[0])) {
                    merged[kv[0]] = kv[1]
                }
            }
        }
        return merged.entries.joinToString("; ") { "${it.key}=${it.value}" }
    }

    /**
     * 手工收纳 Set-Cookie：Android 上的 HttpURLConnection 只有在装了全局
     * CookieHandler 时才自动管 cookie，而把全局 handler 设进来说服 WebView 共用一个
     * jar 会越界（本 App 之外的一切连接都会受影响）。播放授权就一个 cookie，
     * 自己收、自己发最省心。
     */
    private fun storeResponseCookies(conn: HttpURLConnection, uri: URI) {
        val headers = conn.headerFields ?: return
        val raw = headers["Set-Cookie"] ?: headers.entries
            .firstOrNull { it.key.equals("Set-Cookie", ignoreCase = true) }?.value
        if (raw.isNullOrEmpty()) return
        val keep = raw.flatMap { line ->
            try {
                HttpCookie.parse(line)
            } catch (e: Exception) {
                emptyList()
            }
        }.filter { it.name == PLAY_COOKIE || it.name == PAIR_COOKIE }
        keep.forEach { jar.cookieStore.add(uri, it) }
    }

    private data class Exchange(val code: Int, val text: String)
}
