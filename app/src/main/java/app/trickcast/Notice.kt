package app.trickcast

import android.content.Context
import android.util.Log
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.launch
import org.json.JSONObject
import java.io.IOException
import java.net.HttpURLConnection
import java.net.URL

/** Whether TrickCast is still offered, which its owner decides on the website. Without an answer the last one stands. */
object Notice {
    data class Ended(val message: String, val link: String)

    val ended = MutableStateFlow<Ended?>(null)
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main)

    private fun kept(context: Context) = context.getSharedPreferences("notice", Context.MODE_PRIVATE)

    fun load(context: Context) {
        val kept = kept(context)
        ended.value = if (kept.getBoolean("ended", false)) Ended(kept.getString("message", "").orEmpty(), kept.getString("link", "").orEmpty()) else null
    }

    fun check(context: Context) {
        val app = context.applicationContext
        scope.launch(Dispatchers.IO) {
            val next = try {
                val connection = URL(BuildConfig.STATUS).openConnection() as HttpURLConnection
                connection.connectTimeout = 15_000
                connection.readTimeout = 15_000
                connection.useCaches = false
                if (connection.responseCode != 200) throw IOException("${connection.responseCode}")
                val about = JSONObject(connection.inputStream.use { it.readBytes().decodeToString() })
                when (about.getString("state")) {
                    "ended" -> Ended(about.optString("message"), about.optString("link").takeIf { it.startsWith("https://") }.orEmpty())
                    "live", "paused" -> null
                    else -> throw IOException("not an answer")
                }
            } catch (e: Exception) {
                Log.i("TrickCast", "status: $e")
                return@launch
            }
            kept(app).edit().putBoolean("ended", next != null).putString("message", next?.message).putString("link", next?.link).apply()
            ended.value = next
            if (next != null && Live.state.value.phase != Phase.IDLE) runCatching { CastService.stop(app) }
        }
    }
}
