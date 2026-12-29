package app.trickcast

import android.content.Context
import kotlinx.coroutines.flow.MutableStateFlow

enum class Kind(val label: String) { CAST("Chromecast"), AIRPLAY("AirPlay"), BROWSER("Browser") }

/** One way to reach one TV. A TV with both Cast and AirPlay appears once for each. */
data class Device(
    val kind: Kind,
    val name: String,
    val host: String,
    val port: Int,
    val id: String = "",
    val model: String = "",
) {
    val key get() = "$kind/${id.ifEmpty { "$host:$port" }}"

    companion object {
        val browser = Device(Kind.BROWSER, "Any web browser", "", 0)
    }
}

enum class Phase { IDLE, CONNECTING, LIVE }

data class CastState(
    val phase: Phase = Phase.IDLE,
    val device: Device? = null,
    /** The file or link being played; null while mirroring. */
    val media: String? = null,
    /** The TV shows a browser of its own rather than the phone's screen. */
    val second: Boolean = false,
    val note: String = "",
    val error: String = "",
    /** "pin" or "password" while the TV waits for one. */
    val codeNeeded: String? = null,
    val address: String = "",
    val browserCode: String = "",
    val viewers: Int = 0,
    val picture: String = "",
    /** The phone is wider than the TV, so its sides can be trimmed. */
    val canFill: Boolean = false,
    val filling: Boolean = false,
    val sound: Boolean = false,
    val playback: String = "",
    val position: Double = 0.0,
    val duration: Double = 0.0,
)

/** What the service is doing, for the screen to show. */
object Live {
    val state = MutableStateFlow(CastState())
}

data class Settings(val fullHd: Boolean, val sharpCast: Boolean, val sound: Boolean, val smooth: Boolean, val olderSound: Boolean, val fill: Boolean) {
    fun save(context: Context) = prefs(context).edit()
        .putBoolean("fullHd", fullHd).putBoolean("sharpCast", sharpCast).putBoolean("sound", sound).putBoolean("smooth", smooth).putBoolean("olderSound", olderSound).putBoolean("fill", fill)
        .apply()

    companion object {
        private fun prefs(context: Context) = context.getSharedPreferences("settings", Context.MODE_PRIVATE)
        fun load(context: Context) = prefs(context).run {
            Settings(getBoolean("fullHd", true), getBoolean("sharpCast", false), getBoolean("sound", true), getBoolean("smooth", false), getBoolean("olderSound", false), getBoolean("fill", false))
        }
    }
}
