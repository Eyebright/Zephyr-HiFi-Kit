package hk.zephyr.streamremote

import android.os.Bundle
import android.view.KeyEvent
import com.getcapacitor.BridgeActivity

/**
 * 遥控 APK 的唯一 Activity：Capacitor 的 WebView 容器 + 硬件媒体键的入口。
 *
 * 与端点 APK（android-endpoint，包名 hk.zephyr.connect）的分工：端点持有设备的
 * MediaSession 与播放内核，本 Activity 只做 controller。因此这里刻意**不**做两件事：
 *   - 不创建/激活任何 MediaSession（连 PlaybackMediaSession 的等价物都没有）；
 *   - 不把按键据为己有——只有当同机没有可镜像的会话、且已选定服务器终端时才消费，
 *     否则原样交给 super，让系统按常规把 KEYCODE_MEDIA_* 投给端点。
 *
 * 插件注册必须在 super.onCreate 之前：BridgeActivity.onCreate 会立刻用 bridgeBuilder
 * 建桥，之后再 registerPlugin 就进不了初始插件表。
 */
class MainActivity : BridgeActivity() {

    override fun onCreate(savedInstanceState: Bundle?) {
        registerPlugin(MediaSessionMirrorPlugin::class.java)
        super.onCreate(savedInstanceState)
    }

    /**
     * 线控/蓝牙/车机的媒体键在有焦点窗口时也会走这条路（部分机型在没有活动
     * 会话时也会把按键投给前台 Activity）。真正被消费与否由插件判断，见
     * [MediaSessionMirrorPlugin.onMediaKey]。
     */
    override fun dispatchKeyEvent(event: KeyEvent): Boolean {
        if (MediaSessionMirrorPlugin.instance?.onMediaKey(event) == true) return true
        return super.dispatchKeyEvent(event)
    }
}
