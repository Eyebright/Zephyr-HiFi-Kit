package hk.zephyr.streamremote

import android.content.ComponentName
import android.content.Context
import android.media.AudioManager
import android.media.MediaMetadata
import android.media.session.MediaController
import android.media.session.MediaSessionManager
import android.media.session.PlaybackState
import android.os.Handler
import android.os.Looper
import android.util.Log
import android.view.KeyEvent
import org.json.JSONObject

/**
 * 遥控 APK 的"controller 镜像"：以 MediaSession 的 **controller 角色**观察并操作
 * 系统里已有的会话（同机共存时那就是端点 APK 的会话），全程不建立自己的会话。
 *
 * 硬约束（本文件的存在理由）：
 *   - 不调用 MediaSession… 的构造，不调 session.setActive(true)，不入队 Queue.Item。
 *     端点 APK（android-endpoint/app/.../PlaybackMediaSession.kt）是设备唯一的媒体身份，
 *     锁屏、耳机、车机按键都归它；遥控再建一个会话就会把这条链路抢走。
 *   - 因此也不声明 ACTION_MEDIA_BUTTON 的 receiver：那是"我要接媒体按键"的公开竞标。
 *   - 只读 metadata / playbackState，只经 controller.dispatchMediaButtonEvent（注意：这是"把按键交给会话主人"，不是自己接键） 把按键
 *     **转交给会话主人**，或经 [RemoteActionClient] 转成服务器动作。
 *
 * 安卓把会话枚举绑在"通知使用权"上：MediaSessionManager.getActiveSessions() 只接受
 * 一个已获授权的 NotificationListenerService 组件（见 [MirrorListenerService]）。
 * 没授权时这里抛 SecurityException，本类把它降级成 available=false + reason，
 * 遥控照常是纯 web 遥控——镜像只是锦上添花，不是通路前提。
 */
class MediaControllerMirror(
    context: Context,
    private val listenerComponent: ComponentName,
    private val onUpdate: (JSONObject) -> Unit
) {
    private val appContext = context.applicationContext
    private val manager = appContext.getSystemService(Context.MEDIA_SESSION_SERVICE) as MediaSessionManager
    private val audio = appContext.getSystemService(Context.AUDIO_SERVICE) as AudioManager
    private val main = Handler(Looper.getMainLooper())

    private var controller: MediaController? = null
    private var callback: MediaController.Callback? = null

    /** 同机端点包名（可配），优先镜像它的会话；空表示"谁在放就跟谁"。 */
    @Volatile var preferredPackage: String = ""

    @Volatile var lastError: String = ""
        private set

    companion object {
        private const val TAG = "ZephyrMediaMirror"
        /** 端点 APK 的 applicationId，见 android-endpoint/app/build.gradle.kts。 */
        const val ENDPOINT_PACKAGE = "hk.zephyr.connect"
    }

    /**
     * 重新枚举一次系统会话并跟住最合适的那个。返回给 JS 的快照同时用作方法结果，
     * 所以调用方不需要另外再读一次状态。
     */
    fun refresh(): JSONObject {
        val sessions: List<MediaController> = try {
            manager.getActiveSessions(listenerComponent)
        } catch (e: SecurityException) {
            // 通知使用权没开：静默降级，不刷错误日志（每次轮询都会走到这里）。
            detach()
            lastError = "notification-access-required"
            return snapshot(available = false, session = null, reason = lastError)
        } catch (e: Exception) {
            detach()
            lastError = e.message ?: e.javaClass.simpleName
            return snapshot(available = false, session = null, reason = lastError)
        }
        lastError = ""
        val pick = choose(sessions)
        if (pick?.sessionToken != controller?.sessionToken) attach(pick)
        return snapshot(available = pick != null, session = pick, reason = if (pick == null) "no-session" else "")
    }

    /**
     * 同机会话优先给端点；否则挑正在播的那个；再不行挑第一个不是本包的。
     * 本包永不出现在候选里——我们根本不建会话，出现在那里就说明有代码写错了。
     */
    private fun choose(sessions: List<MediaController>): MediaController? {
        val ours = appContext.packageName
        val pool = sessions.filter { it.packageName != ours }
        if (pool.isEmpty()) return null
        val wanted = preferredPackage.ifBlank { ENDPOINT_PACKAGE }
        pool.firstOrNull { it.packageName == wanted }?.let { return it }
        return pool.firstOrNull { isActivePlayback(it) } ?: pool.firstOrNull()
    }

    private fun isActivePlayback(c: MediaController): Boolean {
        val state = c.playbackState?.state
        return state == PlaybackState.STATE_PLAYING || state == PlaybackState.STATE_BUFFERING
    }

    private fun attach(c: MediaController?) {
        detach()
        if (c == null) return
        val cb = object : MediaController.Callback() {
            override fun onMetadataChanged(metadata: MediaMetadata?) = push()
            override fun onPlaybackStateChanged(state: PlaybackState?) = push()
        }
        try {
            c.registerCallback(cb, main)
            callback = cb
        } catch (e: Exception) {
            Log.w(TAG, "回调注册失败：${e.message}")
        }
        controller = c
    }

    private fun detach() {
        val c = controller
        val cb = callback
        if (c != null && cb != null) {
            try {
                c.unregisterCallback(cb)
            } catch (_: Exception) {
                // 会话主人已经退出，注销失败无所谓。
            }
        }
        controller = null
        callback = null
    }

    private fun push() {
        val c = controller ?: return
        onUpdate(snapshot(available = true, session = c, reason = ""))
    }

    /**
     * 把一次硬件媒体键交给当前会话的主人（即端点 APK）。
     * 返回 false 表示本机根本没有可镜像的会话，调用方（[MediaSessionMirrorPlugin]）
     * 于是把它改道成服务器动作——这正是"同机跟会话、跨机跟服务器"的分工。
     */
    fun dispatchKey(keyCode: Int): Boolean {
        val c = controller ?: return false
        return try {
            // 一次性发 DOWN+UP，行为等同于系统把按键投给会话；我们不劫持、不排队。
            val eventTime = System.currentTimeMillis()
            c.dispatchMediaButtonEvent(KeyEvent(eventTime, eventTime, keyCode, KeyEvent.ACTION_DOWN, 0))
            c.dispatchMediaButtonEvent(KeyEvent(eventTime, eventTime, keyCode, KeyEvent.ACTION_UP, 0))
            true
        } catch (e: Exception) {
            Log.w(TAG, "按键转交失败：${e.message}")
            false
        }
    }

    /** 音量键也走 controller 通道，避免直接调 AudioManager 影响别的播放方。 */
    fun adjustVolume(steps: Int): Boolean {
        val c = controller ?: return false
        val code = if (steps >= 0) KeyEvent.KEYCODE_VOLUME_UP else KeyEvent.KEYCODE_VOLUME_DOWN
        val times = minOf(Math.abs(steps), 10)
        if (times == 0) return true
        val now = System.currentTimeMillis()
        repeat(times) {
            c.dispatchMediaButtonEvent(KeyEvent(now, now, code, KeyEvent.ACTION_DOWN, 0))
            c.dispatchMediaButtonEvent(KeyEvent(now, now, code, KeyEvent.ACTION_UP, 0))
        }
        return true
    }

    private fun snapshot(available: Boolean, session: MediaController?, reason: String): JSONObject {
        val md = session?.metadata
        val st = session?.playbackState
        val pos = st?.let {
            // 镜像的是别人的时钟：播放中把上次更新到现在的流逝时间补上，暂停时原样返回。
            val elapsed = if (it.state == PlaybackState.STATE_PLAYING) {
                ((System.currentTimeMillis() - it.lastPositionUpdateTime) *
                    it.playbackSpeed.coerceAtLeast(0.1f)).toLong()
            } else {
                0L
            }
            it.position + elapsed
        } ?: 0L
        return JSONObject()
            .put("source", "mediasession")
            .put("available", available)
            .put("reason", reason)
            .put("package", session?.packageName ?: "")
            .put("title", md?.getString(MediaMetadata.METADATA_KEY_TITLE) ?: "")
            .put("artist", md?.getString(MediaMetadata.METADATA_KEY_ARTIST) ?: "")
            .put("album", md?.getString(MediaMetadata.METADATA_KEY_ALBUM) ?: "")
            .put("durationMs", md?.getLong(MediaMetadata.METADATA_KEY_DURATION) ?: 0L)
            .put("positionMs", pos)
            .put("state", stateName(st?.state ?: PlaybackState.STATE_NONE))
            .put("playing", st?.state == PlaybackState.STATE_PLAYING)
            .put("audioActive", audio.isMusicActive)
            .put("canSkip", st != null && st.actions and PlaybackState.ACTION_SKIP_TO_NEXT != 0L)
            .put("canPrev", st != null && st.actions and PlaybackState.ACTION_SKIP_TO_PREVIOUS != 0L)
    }

    private fun stateName(state: Int): String = when (state) {
        PlaybackState.STATE_NONE -> "none"
        PlaybackState.STATE_STOPPED -> "stopped"
        PlaybackState.STATE_PAUSED -> "paused"
        PlaybackState.STATE_PLAYING -> "playing"
        PlaybackState.STATE_BUFFERING -> "buffering"
        PlaybackState.STATE_CONNECTING -> "connecting"
        PlaybackState.STATE_ERROR -> "error"
        else -> "other"
    }

    fun release() = detach()
}
