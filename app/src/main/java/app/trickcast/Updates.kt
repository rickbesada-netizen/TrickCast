package app.trickcast

import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.pm.PackageInstaller
import android.os.Build
import android.util.Log
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.launch
import org.json.JSONObject
import java.io.File
import java.io.IOException
import java.net.HttpURLConnection
import java.net.URL
import java.security.MessageDigest

/** Finds newer builds where they are published and hands them to Android to install. */
object Updates {
    enum class Phase { IDLE, CHECKING, NONE, AVAILABLE, DOWNLOADING, INSTALLING, FAILED }
    data class State(val phase: Phase = Phase.IDLE, val version: String = "", val percent: Int = 0, val error: String = "")
    private class Release(val version: String, val file: String, val size: Long, val sha256: String)

    val busy = setOf(Phase.CHECKING, Phase.DOWNLOADING, Phase.INSTALLING)
    val state = MutableStateFlow(State())
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main)
    private var release: Release? = null
    private var checkedAt = 0L

    /** A check nobody asked for keeps quiet about having failed, and is not repeated within half an hour. */
    fun check(asked: Boolean) {
        val now = android.os.SystemClock.elapsedRealtime()
        if (state.value.phase in busy || !asked && checkedAt != 0L && now - checkedAt < 30 * 60_000) return
        checkedAt = now
        if (asked) state.value = State(Phase.CHECKING)
        scope.launch(Dispatchers.IO) {
            val next = try {
                val about = JSONObject(open("update-android.json").run { inputStream.use { it.readBytes().decodeToString() } })
                if (about.getInt("build") + 1 <= BuildConfig.VERSION_CODE) State(Phase.NONE) // the version code starts at 1
                else {
                    release = Release(about.getString("version"), about.getString("file"), about.getLong("size"), about.getString("sha256"))
                    State(Phase.AVAILABLE, about.getString("version"))
                }
            } catch (e: Exception) {
                Log.i("TrickCast", "update check: $e")
                checkedAt = 0
                if (asked) State(Phase.FAILED, error = "Could not check for updates. Is the phone online?") else return@launch
            }
            state.value = next
        }
    }

    fun install(context: Context) {
        val app = context.applicationContext
        val wanted = release ?: return
        if (state.value.phase in busy) return
        state.value = State(Phase.DOWNLOADING, wanted.version)
        scope.launch(Dispatchers.IO) {
            val file = File(app.cacheDir, "update.apk")
            try {
                download(wanted, file)
                state.value = State(Phase.INSTALLING, wanted.version)
                handOver(app, file)
            } catch (e: Exception) {
                Log.w("TrickCast", "update", e)
                failed(if (e is IOException) "The update could not be downloaded. Try again in a few minutes." else "The update could not be installed. (${e.message})")
            } finally {
                file.delete()
            }
        }
    }

    fun failed(why: String) { state.value = State(Phase.FAILED, release?.version.orEmpty(), error = why) }

    /** The user said no: offer it again. */
    fun declined() { state.value = State(Phase.AVAILABLE, release?.version.orEmpty()) }

    private fun open(name: String): HttpURLConnection {
        val connection = URL(BuildConfig.UPDATES + name).openConnection() as HttpURLConnection
        connection.connectTimeout = 15_000
        connection.readTimeout = 30_000
        connection.useCaches = false
        if (connection.responseCode != 200) throw IOException("${connection.responseCode} for $name")
        return connection
    }

    private fun download(wanted: Release, to: File) {
        val sum = MessageDigest.getInstance("SHA-256")
        var done = 0L
        open(wanted.file).inputStream.use { from ->
            to.outputStream().use { out ->
                val buffer = ByteArray(64 * 1024)
                while (true) {
                    val n = from.read(buffer)
                    if (n < 0) break
                    out.write(buffer, 0, n)
                    sum.update(buffer, 0, n)
                    done += n
                    if (done > wanted.size) throw IOException("longer than it should be")
                    state.value = State(Phase.DOWNLOADING, wanted.version, (done * 100 / wanted.size).toInt())
                }
            }
        }
        if (sum.digest().joinToString("") { "%02x".format(it) } != wanted.sha256) throw IOException("not what was published")
    }

    private fun handOver(app: Context, file: File) {
        val installer = app.packageManager.packageInstaller
        val about = PackageInstaller.SessionParams(PackageInstaller.SessionParams.MODE_FULL_INSTALL)
        about.setAppPackageName(app.packageName)
        // After the first update Android may let TrickCast do the next ones without asking.
        if (Build.VERSION.SDK_INT >= 31) about.setRequireUserAction(PackageInstaller.SessionParams.USER_ACTION_NOT_REQUIRED)
        val id = installer.createSession(about)
        installer.openSession(id).use { session ->
            session.openWrite("TrickCast.apk", 0, file.length()).use { out ->
                file.inputStream().use { it.copyTo(out) }
                session.fsync(out)
            }
            // Android adds the answer to this intent, so it has to be changeable.
            val flags = PendingIntent.FLAG_UPDATE_CURRENT or if (Build.VERSION.SDK_INT >= 31) PendingIntent.FLAG_MUTABLE else 0
            session.commit(PendingIntent.getBroadcast(app, id, Intent(app, InstallResult::class.java), flags).intentSender)
        }
    }
}

/** What Android says about an update it was handed. When it works, this app is replaced and hears nothing. */
class InstallResult : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        when (val status = intent.getIntExtra(PackageInstaller.EXTRA_STATUS, PackageInstaller.STATUS_FAILURE)) {
            PackageInstaller.STATUS_PENDING_USER_ACTION -> {
                @Suppress("DEPRECATION") val ask = intent.getParcelableExtra<Intent>(Intent.EXTRA_INTENT) ?: return
                context.startActivity(ask.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
            }
            PackageInstaller.STATUS_SUCCESS -> Unit
            PackageInstaller.STATUS_FAILURE_ABORTED -> Updates.declined()
            else -> {
                Log.w("TrickCast", "update refused: $status ${intent.getStringExtra(PackageInstaller.EXTRA_STATUS_MESSAGE)}")
                Updates.failed("Android did not install the update. (${intent.getStringExtra(PackageInstaller.EXTRA_STATUS_MESSAGE) ?: status})")
            }
        }
    }
}
