package hk.zephyr.streamremote

import android.content.ComponentName
import android.content.Context
import android.provider.Settings
import android.service.notification.NotificationListenerService
import android.service.notification.StatusBarNotification

/**
 * 一个"空壳"通知监听服务：它不读任何通知内容，存在的唯一理由是给
 * [MediaSessionManager.getActiveSessions] 一个组件名——安卓把"枚举系统媒体会话"的权限
 * 绑在已获授权的通知监听服务上，而遥控需要以 controller 身份看到端点 APK 的会话。
 *
 * 用户没在"设置 → 通知 → 通知读取权限"里放行本服务时，[MediaControllerMirror.refresh]
 * 拿不到会话并降级为 available=false，遥控仍是完整可用的 web 页面。
 *
 * 注意它与媒体会话无关：这里没有任何 MediaSession/MediaController 的构造，
 * 也不接 ACTION_MEDIA_BUTTON，因此不会与端点 APK 争抢系统媒体身份。
 */
class MirrorListenerService : NotificationListenerService() {

    /** 通知监听被系统标记为已启用时才有 ComponentName 可用，否则镜像一律静默降级。 */
    override fun onNotificationPosted(sbn: StatusBarNotification?) {
        // 故意什么都不做：本服务只是会话枚举的身份凭证。
    }

    companion object {
        fun component(context: Context) =
            ComponentName(context.packageName, MirrorListenerService::class.java.name)

        /** 授权检查（用于把"为什么镜像不可见"讲清楚，而不是让用户猜）。 */
        fun isAuthorized(context: Context): Boolean {
            val enabled = try {
                Settings.Secure.getString(context.contentResolver, "enabled_notification_listeners")
            } catch (e: Exception) {
                null
            } ?: return false
            val flat = component(context).flattenToShortString()
            return enabled.split(":").any { it == flat }
        }
    }
}
