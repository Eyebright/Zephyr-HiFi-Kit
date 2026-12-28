package hk.zephyr.streamendpoint

import android.content.ClipData
import android.content.Intent
import android.content.pm.PackageInfo
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.provider.Settings
import androidx.activity.result.contract.ActivityResultContracts
import androidx.appcompat.app.AppCompatActivity
import androidx.core.content.FileProvider
import com.google.android.material.dialog.MaterialAlertDialogBuilder
import org.json.JSONObject
import java.io.ByteArrayOutputStream
import java.io.File
import java.io.InputStream
import java.net.HttpURLConnection
import java.net.URL
import java.security.MessageDigest
import java.util.Locale
import java.util.concurrent.ExecutorService
import java.util.regex.Pattern
import java.util.zip.ZipFile

/**
 * In-app update for the stream endpoint, read from the server's endpoint feed.
 *
 * The endpoint is a different package (hk.zephyr.connect) from the Android terminal
 * (hk.zephyr.terminal) and both APKs land in the same dist directory, so each product
 * line has its own manifest and download route. Asking for the terminal's offer here
 * would hand this app an APK whose package name differs from its own, which the
 * installer refuses — or worse, an operator publishes the wrong file and a sink
 * device tries to become a terminal. Hence the package and artifact-name checks below
 * are hard refusals rather than warnings, and the download stays on the paired host.
 */
class AppUpdater(
    private val activity: AppCompatActivity,
    private val executor: ExecutorService,
) {
    private data class Update(
        val baseURL: String,
        val versionName: String,
        val versionCode: Long,
        val apkName: String,
        val size: Long,
        val sha256: String,
        val signingCertSHA256: String,
        val abis: List<String>,
        val releaseNotes: String,
    )

    private val pm = activity.packageManager
    private val versionRE = Pattern.compile("^[0-9]+(?:\\.[0-9]+){1,2}$")
    private val digestRE = Pattern.compile("^[a-fA-F0-9]{64}$")
    @Volatile private var checking = false
    @Volatile private var downloading = false
    @Volatile private var installInProgress = false
    private var promptedVersionCode = 0L
    private var pendingInstall: File? = null
    private var dialog: androidx.appcompat.app.AlertDialog? = null

    private val installPermission = activity.registerForActivityResult(ActivityResultContracts.StartActivityForResult()) {
        if (activity.isFinishing) return@registerForActivityResult
        val file = pendingInstall
        if (canInstallPackages() && file != null) {
            launchInstaller(file)
        } else {
            pendingInstall = null
            toast(R.string.update_install_permission_denied)
        }
    }

    private val installerResult = activity.registerForActivityResult(ActivityResultContracts.StartActivityForResult()) {
        installInProgress = false
        pendingInstall = null
    }

    fun check(serverURL: String, manual: Boolean = false) {
        if (checking || downloading || installInProgress || pendingInstall != null || activity.isFinishing) return
        checking = true
        try {
            executor.execute {
                val result = runCatching { fetchUpdate(serverURL) }
                checking = false
                activity.runOnUiThread {
                    when {
                        result.isFailure -> {
                            promptedVersionCode = 0
                            val error = result.exceptionOrNull()
                            if (manual) {
                                toast(if (error is UpdateUnavailableException) R.string.update_unavailable else R.string.update_check_failed)
                            } else if (error !is UpdateUnavailableException) {
                                toast(error?.message ?: activity.getString(R.string.update_check_failed))
                            }
                        }
                        result.getOrNull() == null -> {
                            if (manual) toast(R.string.update_up_to_date)
                        }
                        else -> {
                            val update = result.getOrNull()!!
                            if (update.versionCode == promptedVersionCode && !manual) return@runOnUiThread
                            showUpdate(update)
                        }
                    }
                }
            }
        } catch (_: java.util.concurrent.RejectedExecutionException) {
            checking = false
        }
    }

    fun shutdown() {
        dialog?.dismiss()
        pendingInstall = null
    }

    private fun fetchUpdate(serverURL: String): Update? {
        val base = normalizeServerURL(serverURL)
        val current = pm.getPackageInfo(activity.packageName, PackageManager.GET_SIGNING_CERTIFICATES)
        val currentCode = current.longVersionCode
        val currentCert = singleSigner(current)
        val conn = sameOriginURL(base, UPDATE_PATH).openConnection() as HttpURLConnection
        conn.requestMethod = "GET"
        conn.connectTimeout = 10_000
        conn.readTimeout = 15_000
        conn.instanceFollowRedirects = false
        conn.useCaches = false
        conn.setRequestProperty("Accept", "application/json")
        conn.setRequestProperty("Cache-Control", "no-store")
        try {
            when (conn.responseCode) {
                HttpURLConnection.HTTP_NOT_FOUND -> throw UpdateUnavailableException()
                HttpURLConnection.HTTP_NO_CONTENT -> return null
                HttpURLConnection.HTTP_OK -> Unit
                else -> throw IllegalStateException(activity.getString(R.string.update_check_failed))
            }
            val raw = readLimited(conn.inputStream, 64 * 1024).toString(Charsets.UTF_8)
            val update = parseUpdate(raw, base.toString(), currentCode, currentCert) ?: return null
            if (update.versionCode <= currentCode) return null
            return update
        } finally {
            conn.disconnect()
        }
    }

    private fun parseUpdate(raw: String, baseURL: String, currentCode: Long, currentCert: ByteArray): Update? {
        val json = JSONObject(raw)
        if (json.optString("package_name") != activity.packageName) fail(R.string.update_invalid_metadata)
        val versionName = json.optString("version_name")
        if (!versionRE.matcher(versionName).matches()) fail(R.string.update_invalid_metadata)
        val versionCode = json.optLong("version_code", 0)
        if (versionCode <= 0 || versionCode != versionCode(versionName)) fail(R.string.update_invalid_metadata)
        if (versionCode <= currentCode) return null
        val apkName = json.optString("apk_name")
        if (apkName != "Zephyr-Connect-Endpoint-$versionName.apk") fail(R.string.update_invalid_metadata)
        val size = json.optLong("size", 0)
        if (size <= 0 || size > 512L * 1024 * 1024) fail(R.string.update_invalid_metadata)
        val sha256 = json.optString("sha256")
        val certSHA256 = json.optString("signing_cert_sha256")
        if (!digestRE.matcher(sha256).matches() || !digestRE.matcher(certSHA256).matches()) {
            fail(R.string.update_invalid_metadata)
        }
        if (!certSHA256.equals(sha256(currentCert), ignoreCase = true)) fail(R.string.update_signature_mismatch)
        val abisArray = json.optJSONArray("abis") ?: fail(R.string.update_invalid_metadata)
        val abis = mutableListOf<String>()
        for (i in 0 until abisArray.length()) {
            val abi = abisArray.optString(i)
            if (abi != "arm64-v8a" && abi != "armeabi-v7a") fail(R.string.update_invalid_metadata)
            abis += abi
        }
        if (abis.none { it in Build.SUPPORTED_ABIS }) fail(R.string.update_abi_unsupported)
        val notes = json.optString("release_notes").take(4000)
        return Update(baseURL, versionName, versionCode, apkName, size, sha256, certSHA256, abis, notes)
    }

    private fun showUpdate(update: Update) {
        if (activity.isFinishing) return
        promptedVersionCode = update.versionCode
        val size = android.text.format.Formatter.formatFileSize(activity, update.size)
        val notes = update.releaseNotes.ifBlank { activity.getString(R.string.update_no_notes) }
        val message = activity.getString(R.string.update_dialog_message, update.versionName, size, notes)
        dialog?.dismiss()
        dialog = MaterialAlertDialogBuilder(activity)
            .setTitle(R.string.update_available)
            .setMessage(message)
            .setNegativeButton(R.string.update_later, null)
            .setPositiveButton(R.string.update_download_install) { _, _ ->
                if (downloading || installInProgress) return@setPositiveButton
                downloading = true
                try {
                    executor.execute {
                        val outcome = runCatching { downloadAndVerify(update) }
                        downloading = false
                        activity.runOnUiThread {
                            outcome.onSuccess { install(it) }
                                .onFailure {
                                    promptedVersionCode = 0
                                    toast(it.message ?: activity.getString(R.string.update_download_failed))
                                }
                        }
                    }
                } catch (_: java.util.concurrent.RejectedExecutionException) {
                    downloading = false
                }
            }
            .show()
    }

    private fun downloadAndVerify(update: Update): File {
        val endpoint = sameOriginURL(normalizeServerURL(update.baseURL), APK_PATH + update.apkName)
        val dir = File(activity.cacheDir, "updates").apply { mkdirs() }
        dir.listFiles()?.forEach { if (it.isFile) it.delete() }
        val part = File(dir, update.apkName + ".part")
        val apk = File(dir, update.apkName)
        part.delete()
        apk.delete()
        val conn = endpoint.openConnection() as HttpURLConnection
        conn.requestMethod = "GET"
        conn.connectTimeout = 15_000
        conn.readTimeout = 30_000
        conn.instanceFollowRedirects = false
        conn.useCaches = false
        conn.setRequestProperty("Accept", "application/vnd.android.package-archive")
        try {
            if (conn.responseCode != HttpURLConnection.HTTP_OK) fail(R.string.update_download_failed)
            val declared = conn.contentLengthLong
            if (declared > 0 && declared != update.size) fail(R.string.update_size_mismatch)
            val digest = MessageDigest.getInstance("SHA-256")
            var total = 0L
            conn.inputStream.use { input ->
                part.outputStream().use { output ->
                    val buf = ByteArray(128 * 1024)
                    while (true) {
                        val n = input.read(buf)
                        if (n < 0) break
                        total += n
                        if (total > update.size) fail(R.string.update_size_mismatch)
                        output.write(buf, 0, n)
                        digest.update(buf, 0, n)
                    }
                }
            }
            if (total != update.size) fail(R.string.update_size_mismatch)
            if (!digest.digest().toHex().equals(update.sha256, ignoreCase = true)) fail(R.string.update_hash_mismatch)
            part.fileOutputSync()
            if (!part.renameTo(apk)) fail(R.string.update_download_failed)
            verifyAPK(apk, update)
            return apk
        } finally {
            conn.disconnect()
            if (part.exists()) part.delete()
        }
    }

    private fun verifyAPK(apk: File, update: Update) {
        val info = pm.getPackageArchiveInfo(apk.absolutePath, PackageManager.GET_SIGNING_CERTIFICATES)
            ?: fail(R.string.update_invalid_apk)
        if (info.packageName != activity.packageName || info.longVersionCode != update.versionCode ||
            info.versionName != update.versionName
        ) {
            fail(R.string.update_invalid_apk)
        }
        if ((info.applicationInfo?.minSdkVersion ?: 0) > Build.VERSION.SDK_INT) {
            fail(R.string.update_abi_unsupported)
        }
        if (!apkSupportsDevice(apk)) fail(R.string.update_abi_unsupported)
        val installed = pm.getPackageInfo(activity.packageName, PackageManager.GET_SIGNING_CERTIFICATES)
        if (!MessageDigest.isEqual(singleSigner(installed), singleSigner(info))) fail(R.string.update_signature_mismatch)
    }

    private fun install(apk: File) {
        if (activity.isFinishing) return
        pendingInstall = apk
        if (Build.VERSION.SDK_INT >= 26 && !canInstallPackages()) {
            MaterialAlertDialogBuilder(activity)
                .setTitle(R.string.update_install_permission_title)
                .setMessage(R.string.update_install_permission_message)
                .setNegativeButton(R.string.update_cancel) { _, _ -> pendingInstall = null }
                .setPositiveButton(R.string.update_open_settings) { _, _ ->
                    val intent = Intent(
                        Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES,
                        Uri.parse("package:${activity.packageName}"),
                    )
                    runCatching { installPermission.launch(intent) }
                        .onFailure {
                            pendingInstall = null
                            toast(R.string.update_install_permission_denied)
                        }
                }
                .show()
            return
        }
        launchInstaller(apk)
    }

    private fun launchInstaller(apk: File) {
        val uri = FileProvider.getUriForFile(activity, "${activity.packageName}.fileprovider", apk)
        val intent = Intent(Intent.ACTION_VIEW)
            .setDataAndType(uri, "application/vnd.android.package-archive")
            .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
        intent.clipData = ClipData.newRawUri(activity.getString(R.string.app_name), uri)
        installInProgress = true
        runCatching { installerResult.launch(intent) }
            .onFailure {
                installInProgress = false
                pendingInstall = null
                toast(R.string.update_install_failed)
            }
    }

    /** The Go core ships as a native library, so an APK built for the wrong ABI
     *  would install and then fail to load it. Checking the archive keeps the
     *  refusal before the installer instead of after. */
    private fun apkSupportsDevice(apk: File): Boolean = ZipFile(apk).use { zip ->
        Build.SUPPORTED_ABIS.any { zip.getEntry("lib/$it/libzatagent.so") != null }
    }

    private fun canInstallPackages(): Boolean =
        Build.VERSION.SDK_INT < 26 || pm.canRequestPackageInstalls()

    private fun singleSigner(info: PackageInfo): ByteArray {
        val signers = info.signingInfo?.apkContentsSigners
        if (signers == null || signers.size != 1) fail(R.string.update_signature_mismatch)
        return signers[0].toByteArray()
    }

    private fun normalizeServerURL(value: String): URL {
        val url = runCatching { URL(value) }.getOrNull() ?: fail(R.string.update_server_missing)
        if ((url.protocol != "https" && url.protocol != "http") || url.host.isNullOrEmpty() ||
            url.userInfo != null || url.ref != null || url.query != null
        ) {
            fail(R.string.update_server_missing)
        }
        return url
    }

    private fun sameOriginURL(base: URL, path: String): URL {
        val target = URL(base, path)
        if (!target.protocol.equals(base.protocol, ignoreCase = true) ||
            !target.host.equals(base.host, ignoreCase = true) || effectivePort(target) != effectivePort(base)
        ) {
            fail(R.string.update_origin_mismatch)
        }
        return target
    }

    private fun effectivePort(url: URL): Int = if (url.port >= 0) url.port else url.defaultPort

    private fun readLimited(input: InputStream, max: Int): ByteArrayOutputStream {
        val out = ByteArrayOutputStream()
        val buf = ByteArray(8 * 1024)
        while (true) {
            val n = input.read(buf)
            if (n < 0) break
            if (out.size() + n > max) fail(R.string.update_invalid_metadata)
            out.write(buf, 0, n)
        }
        return out
    }

    private fun versionCode(version: String): Long {
        val parts = version.split('.')
        val major = parts[0].toLong()
        val minor = parts[1].toLong()
        val patch = if (parts.size == 3) parts[2].toLong() else 0
        // Slot widths must match releaseVersionCode in app/build.gradle.kts: this result is
        // compared against PackageInfo.longVersionCode, so any narrower formula here makes the
        // advertised update look older than what is installed and OTA stops offering it.
        // scripts/versioncode-audit.cjs pins every copy of the formula.
        if (major !in 0..999 || minor !in 0..999 || patch !in 0..999) fail(R.string.update_invalid_metadata)
        return major * 1_000_000 + minor * 1_000 + patch
    }

    private fun sha256(bytes: ByteArray): String =
        MessageDigest.getInstance("SHA-256").digest(bytes).toHex()

    private fun ByteArray.toHex(): String = joinToString("") { "%02x".format(Locale.US, it.toInt() and 0xff) }

    private fun File.fileOutputSync() {
        java.io.FileOutputStream(this, true).use { it.fd.sync() }
    }

    private fun fail(message: Int): Nothing {
        throw IllegalStateException(activity.getString(message))
    }

    private fun toast(message: Int) = android.widget.Toast.makeText(activity, message, android.widget.Toast.LENGTH_LONG).show()

    private fun toast(message: String) = android.widget.Toast.makeText(activity, message, android.widget.Toast.LENGTH_LONG).show()

    private class UpdateUnavailableException : IllegalStateException()

    private companion object {
        const val UPDATE_PATH = "/api/v1/android/endpoint/update"
        const val APK_PATH = "/api/v1/android/endpoint/update/apk/"
    }
}
