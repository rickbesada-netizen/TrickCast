package app.trickcast

import android.Manifest
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.content.pm.ServiceInfo
import android.hardware.display.DisplayManager
import android.hardware.display.VirtualDisplay
import android.media.projection.MediaProjection
import android.media.projection.MediaProjectionManager
import android.net.Uri
import android.net.wifi.WifiManager
import android.os.Build
import android.os.Handler
import android.os.IBinder
import android.os.Looper
import android.os.PowerManager
import android.provider.OpenableColumns
import android.util.Log
import android.view.Display
import android.view.Surface
import androidx.core.content.ContextCompat
import androidx.core.content.IntentCompat
import app.trickcast.engine.trickcast.Listener
import app.trickcast.engine.trickcast.Session
import app.trickcast.engine.trickcast.Trickcast
import kotlinx.coroutines.flow.update
import java.io.File
import java.net.DatagramSocket
import java.net.InetSocketAddress
import java.net.NetworkInterface
import kotlin.math.roundToInt

/** Holds the one running cast, so it carries on while other apps are in front. */
class CastService : Service() {
    private val main = Handler(Looper.getMainLooper())
    private var session: Session? = null
    private var projection: MediaProjection? = null
    private var encoder: ScreenEncoder? = null
    private var sound: SoundCapture? = null
    private var screen: SecondScreen? = null
    private var second = false
    private var wakeLock: PowerManager.WakeLock? = null
    private var wifiLock: WifiManager.WifiLock? = null
    private var rotation = 0
    private var run = 0 // callbacks from an earlier cast are ignored

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        when (intent?.action) {
            MIRROR -> mirror(intent)
            SECOND -> second(intent)
            PLAY -> play(intent)
            STOP -> session?.stop() ?: finish("")
            CODE -> {
                Live.state.update { it.copy(codeNeeded = null) }
                session?.submitCode(intent.getStringExtra("code").orEmpty())
            }
            VOLUME -> session?.setVolume(intent.getDoubleExtra("level", 1.0))
            PAUSE -> session?.pause()
            RESUME -> session?.play()
            FILL -> encoder?.let { made ->
                made.setFill(intent.getBooleanExtra("on", false))
                Live.state.update { it.copy(filling = made.filling) }
            }
            SEEK -> session?.seek(intent.getDoubleExtra("seconds", 0.0))
            else -> if (session == null) stopSelf()
        }
        return START_NOT_STICKY
    }

    private val turned = Runnable {
        encoder?.let { made ->
            made.replace()
            Live.state.update { it.copy(filling = made.filling) }
        }
    }
    private val turns = object : DisplayManager.DisplayListener {
        override fun onDisplayAdded(id: Int) = Unit
        override fun onDisplayRemoved(id: Int) = Unit
        override fun onDisplayChanged(id: Int) {
            if (id != Display.DEFAULT_DISPLAY) return
            val now = getSystemService(DisplayManager::class.java).getDisplay(id)?.rotation ?: return
            if (now == rotation) return
            rotation = now
            main.removeCallbacks(turned)
            main.postDelayed(turned, 700) // once the turn is over
            main.postDelayed(turned, 2200) // and for a slow phone
            main.postDelayed(turned, 5000)
        }
    }

    override fun onCreate() {
        super.onCreate()
        val displays = getSystemService(DisplayManager::class.java)
        rotation = displays.getDisplay(Display.DEFAULT_DISPLAY)?.rotation ?: 0
        displays.registerDisplayListener(turns, main)
    }

    private fun begin(device: Device, media: String?, type: Int, second: Boolean = false) {
        run++
        release()
        session = null
        this.second = second
        Live.state.value = CastState(phase = Phase.CONNECTING, device = device, media = media, second = second)
        val notice = notification(device.name, if (second) "Second screen" else if (media == null) "Sharing your screen" else "Playing $media")
        if (Build.VERSION.SDK_INT >= 29) startForeground(NOTICE, notice, type) else startForeground(NOTICE, notice)
        wakeLock = getSystemService(PowerManager::class.java)
            .newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "trickcast:cast").apply { acquire(12 * 60 * 60 * 1000L) }
        @Suppress("DEPRECATION")
        val mode = if (Build.VERSION.SDK_INT >= 29) WifiManager.WIFI_MODE_FULL_LOW_LATENCY else WifiManager.WIFI_MODE_FULL_HIGH_PERF
        wifiLock = applicationContext.getSystemService(WifiManager::class.java)
            .createWifiLock(mode, "trickcast").apply { acquire() }
    }

    private fun mirror(intent: Intent) {
        session?.stop()
        val device = intent.device()
        begin(device, null, if (Build.VERSION.SDK_INT >= 29) ServiceInfo.FOREGROUND_SERVICE_TYPE_MEDIA_PROJECTION else 0)
        val consent = IntentCompat.getParcelableExtra(intent, "consent", Intent::class.java)
        val shared = consent?.let {
            runCatching { getSystemService(MediaProjectionManager::class.java).getMediaProjection(intent.getIntExtra("result", 0), it) }.getOrNull()
        } ?: return finish("Android did not share the screen. Try again.")
        val mine = run
        shared.registerCallback(object : MediaProjection.Callback() {
            override fun onStop() { if (mine == run) session?.stop() } // ended from Android's own controls
        }, main)
        projection = shared
        stream(device)
    }

    /** The TV gets a browser of its own. Sharing the screen is asked for only because Android ties sound to it. */
    private fun second(intent: Intent) {
        session?.stop()
        val device = intent.device()
        val consent = IntentCompat.getParcelableExtra(intent, "consent", Intent::class.java)
        var type = 0
        if (Build.VERSION.SDK_INT >= 29) {
            type = ServiceInfo.FOREGROUND_SERVICE_TYPE_MEDIA_PLAYBACK
            if (consent != null) type = type or ServiceInfo.FOREGROUND_SERVICE_TYPE_MEDIA_PROJECTION
        }
        begin(device, null, type, second = true)
        val shared = consent?.let {
            runCatching { getSystemService(MediaProjectionManager::class.java).getMediaProjection(intent.getIntExtra("result", 0), it) }.getOrNull()
        }
        val mine = run
        shared?.registerCallback(object : MediaProjection.Callback() {
            override fun onStop() { // the picture does not need it
                if (mine != run) return
                projection = null
                sound?.release()
                sound = null
                Live.state.update { it.copy(sound = false) }
            }
        }, main)
        projection = shared
        stream(device)
    }

    private fun stream(device: Device) {
        val s = Settings.load(this)
        val withSound = s.sound && projection != null && Build.VERSION.SDK_INT >= 29 &&
            ContextCompat.checkSelfPermission(this, Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED
        val codec = if (device.kind == Kind.CAST && !s.sharpCast) "vp8" else "h264"
        // Software encoding of 1080p would fall behind on many phones.
        val full = s.fullHd && (codec == "h264" || ScreenEncoder.isFast(codec))
        val (width, height) = if (full) 1920L to 1080L else 1280L to 720L
        val fps = if (s.smooth) 60L else 30L
        val kbps = (if (full) 8000L else 4500L) * (if (s.smooth) 3 else 2) / 2
        val listener = Events(run)
        runCatching {
            session = when (device.kind) {
                Kind.CAST -> Trickcast.startChromecast(device.host, device.port.toLong(), codec, width, height, fps, kbps, withSound, listener)
                Kind.AIRPLAY -> Trickcast.startAirPlay(device.host, device.port.toLong(), device.id, pairings(this).path, Build.MODEL,
                    width, height, fps, kbps, withSound, s.olderSound, listener)
                Kind.BROWSER -> {
                    val ip = wifiAddress() ?: throw IllegalStateException("Connect the phone to Wi-Fi first.")
                    val started = Trickcast.startBrowser(8080, width, height, fps, kbps, listener)
                    Live.state.update { it.copy(address = "http://$ip:${started.browserPort}", browserCode = started.browserCode) }
                    started
                }
            }
        }.onFailure { finish(it.message ?: "Could not start.") }
    }

    private fun play(intent: Intent) {
        session?.stop()
        val device = intent.device()
        val uri = intent.data ?: return stopSelf()
        val link = uri.scheme == "http" || uri.scheme == "https"
        var name = uri.lastPathSegment.orEmpty()
        var size = 0L
        if (!link) runCatching {
            contentResolver.query(uri, arrayOf(OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE), null, null, null)?.use {
                if (it.moveToFirst()) {
                    name = it.getString(0) ?: name
                    if (!it.isNull(1)) size = it.getLong(1)
                }
            }
        }
        begin(device, name.ifEmpty { "Your file" }, if (Build.VERSION.SDK_INT >= 29) ServiceInfo.FOREGROUND_SERVICE_TYPE_MEDIA_PLAYBACK else 0)
        val listener = Events(run)
        runCatching {
            session = if (link) {
                Trickcast.playLink(uri.toString(), device.host, device.port.toLong(), linkType(uri), name, listener)
            } else {
                val ip = addressTowards(device.host) ?: throw IllegalStateException("The phone is not on the TV's network.")
                val type = contentResolver.getType(uri) ?: "video/mp4"
                val fd = contentResolver.openFileDescriptor(uri, "r")!!
                if (size <= 0) size = fd.statSize
                Trickcast.playFile(fd.detachFd().toLong(), size, ip, device.host, device.port.toLong(), type, name, listener)
            }
        }.onFailure { finish(it.message ?: "Could not open that file.") }
    }

    private inner class Events(private val mine: Int) : Listener {
        private fun ui(block: () -> Unit) { main.post { if (mine == run) block() } }

        override fun onStatus(status: String, message: String) = ui {
            when (status) {
                "live" -> Live.state.update { it.copy(phase = Phase.LIVE, note = message, codeNeeded = null) }
                "ended" -> finish(message)
            }
        }

        override fun onCodeNeeded(kind: String) = ui { Live.state.update { it.copy(codeNeeded = kind) } }

        override fun onVideoWanted(codec: String, width: Long, height: Long, fps: Long, kbps: Long) = ui {
            val live = session
            val shared = projection
            if (live == null || shared == null && !second) return@ui
            val make: (Surface, Int) -> VirtualDisplay? = { surface, wide ->
                if (second) getSystemService(DisplayManager::class.java).createVirtualDisplay("TrickCast second screen", width.toInt(), height.toInt(),
                    width.toInt() / 6, surface, DisplayManager.VIRTUAL_DISPLAY_FLAG_OWN_CONTENT_ONLY)
                else shared!!.createVirtualDisplay("TrickCast", wide, height.toInt(), 320, DisplayManager.VIRTUAL_DISPLAY_FLAG_AUTO_MIRROR, surface, null, null)
            }
            try {
                val made = ScreenEncoder(make, codec, width.toInt(), height.toInt(), fps.toInt(), kbps.toInt(),
                    onFrame = live::writeVideo, onFailure = { ui { fail(it) } }, redraw = if (second) ({ screen?.redraw() }) else null,
                    fullWidth = if (second) 0 else phoneWidth(height.toInt()), fill = Settings.load(this@CastService).fill)
                encoder = made
                if (second) {
                    screen = SecondScreen(this@CastService, made.display.display) { ui { fail("The page on the TV stopped. Start the second screen again.") } }.apply { show() }
                    SecondScreen.current.value = screen
                }
                Live.state.update { it.copy(picture = "${height}p", canFill = made.canFill, filling = made.filling) }
            } catch (e: Exception) {
                fail(e.message ?: "The screen could not be encoded.")
            }
        }

        override fun onAudioWanted(format: String) = ui { startSound(format, 0) }

        /** Android can cut a recording off, or refuse it for a moment, so it is tried again. */
        private fun startSound(format: String, attempt: Int) {
            val live = session
            val shared = projection
            if (shared == null || live == null || Build.VERSION.SDK_INT < 29) return
            fun again() {
                Live.state.update { it.copy(sound = false) }
                if (attempt < 8) main.postDelayed({ if (mine == run) startSound(format, attempt + 1) }, 500L * (attempt + 1))
                else Live.state.update { it.copy(note = "The phone would not share its sound, so only the picture is sent.") }
            }
            try {
                sound = SoundCapture(shared, format == "opus", second, live::writeAudio, onLost = { ui { again() } })
                Live.state.update { it.copy(sound = true) }
            } catch (e: Exception) {
                Log.w("TrickCast", "no sound", e)
                again()
            }
        }

        override fun onKeyframeWanted() = ui { encoder?.requestKeyframe() }
        override fun onBitrateWanted(kbps: Long) = ui { encoder?.setBitrate(kbps.toInt()) }
        override fun onViewers(count: Long) = ui { Live.state.update { it.copy(viewers = count.toInt()) } }
        override fun onPlayback(state: String, position: Double, duration: Double) = ui {
            Live.state.update { it.copy(playback = state, position = position, duration = duration) }
        }
    }

    /** How wide the phone's screen is when it lies down and is this high. */
    private fun phoneWidth(height: Int): Int {
        val mode = getSystemService(DisplayManager::class.java).getDisplay(Display.DEFAULT_DISPLAY).mode
        val long = maxOf(mode.physicalWidth, mode.physicalHeight)
        val short = minOf(mode.physicalWidth, mode.physicalHeight)
        return (height.toDouble() * long / short / 2).roundToInt() * 2
    }

    private fun fail(message: String) {
        session?.stop()
        finish(message)
    }

    private fun release() {
        SecondScreen.current.value = null
        screen?.close()
        screen = null
        encoder?.release()
        encoder = null
        sound?.release()
        sound = null
        projection?.let { runCatching { it.stop() } }
        projection = null
        wakeLock?.let { if (it.isHeld) it.release() }
        wifiLock?.let { if (it.isHeld) it.release() }
    }

    private fun finish(error: String) {
        run++
        release()
        session = null
        Live.state.value = CastState(error = error)
        stopForeground(STOP_FOREGROUND_REMOVE)
        stopSelf()
    }

    override fun onDestroy() {
        getSystemService(DisplayManager::class.java).unregisterDisplayListener(turns)
        main.removeCallbacks(turned)
        session?.stop()
        run++
        release()
        if (Live.state.value.phase != Phase.IDLE) Live.state.value = CastState()
        super.onDestroy()
    }

    private fun notification(name: String, title: String): Notification {
        getSystemService(NotificationManager::class.java)
            .createNotificationChannel(NotificationChannel("cast", "Casting", NotificationManager.IMPORTANCE_LOW))
        val open = PendingIntent.getActivity(this, 0, Intent(this, MainActivity::class.java), PendingIntent.FLAG_IMMUTABLE)
        val stop = PendingIntent.getService(this, 1, Intent(this, CastService::class.java).setAction(STOP), PendingIntent.FLAG_IMMUTABLE)
        return Notification.Builder(this, "cast")
            .setSmallIcon(R.drawable.ic_notification)
            .setContentTitle(title)
            .setContentText(name)
            .setContentIntent(open)
            .setOngoing(true)
            .addAction(Notification.Action.Builder(null, "Stop", stop).build())
            .build()
    }

    /** The phone's own address on the route to host. Sends nothing. */
    private fun addressTowards(host: String): String? = runCatching {
        DatagramSocket().use {
            it.connect(InetSocketAddress(host, 9))
            it.localAddress.hostAddress?.substringBefore('%')
        }
    }.getOrNull()

    /** The address other devices on the Wi-Fi (or the phone's hotspot) can open. */
    private fun wifiAddress(): String? = runCatching {
        NetworkInterface.getNetworkInterfaces().asSequence()
            .filter { it.isUp && !it.isLoopback && !it.isPointToPoint && !it.name.startsWith("rmnet") && !it.name.startsWith("ccmni") }
            .sortedByDescending { it.name.startsWith("wlan") }
            .flatMap { it.inetAddresses.asSequence() }
            .firstOrNull { it.isSiteLocalAddress && it.address.size == 4 }?.hostAddress
    }.getOrNull()

    private fun linkType(uri: Uri): String {
        val path = uri.path.orEmpty().lowercase()
        return when {
            path.endsWith(".m3u8") -> "application/x-mpegurl"
            path.endsWith(".mpd") -> "application/dash+xml"
            path.endsWith(".webm") -> "video/webm"
            path.endsWith(".mp3") -> "audio/mpeg"
            path.endsWith(".m4a") -> "audio/mp4"
            path.endsWith(".jpg") || path.endsWith(".jpeg") -> "image/jpeg"
            path.endsWith(".png") -> "image/png"
            else -> "video/mp4"
        }
    }

    companion object {
        private const val NOTICE = 1
        private const val MIRROR = "mirror"
        private const val SECOND = "second"
        private const val PLAY = "play"
        private const val STOP = "stop"
        private const val CODE = "code"
        private const val VOLUME = "volume"
        private const val PAUSE = "pause"
        private const val RESUME = "resume"
        private const val SEEK = "seek"
        private const val FILL = "fill"

        fun pairings(context: Context) = File(context.noBackupFilesDir, "airplay-pairings.json")

        private fun intent(context: Context, action: String) = Intent(context, CastService::class.java).setAction(action)
        private fun Intent.put(d: Device) = putExtra("kind", d.kind.name).putExtra("name", d.name).putExtra("host", d.host)
            .putExtra("port", d.port).putExtra("id", d.id).putExtra("model", d.model)
        private fun Intent.device() = Device(Kind.valueOf(getStringExtra("kind")!!), getStringExtra("name").orEmpty(),
            getStringExtra("host").orEmpty(), getIntExtra("port", 0), getStringExtra("id").orEmpty(), getStringExtra("model").orEmpty())

        fun mirror(context: Context, device: Device, result: Int, consent: Intent) = ContextCompat.startForegroundService(
            context, intent(context, MIRROR).put(device).putExtra("result", result).putExtra("consent", consent))

        /** Without consent there is no sound. */
        fun second(context: Context, device: Device, result: Int, consent: Intent?) = ContextCompat.startForegroundService(
            context, intent(context, SECOND).put(device).putExtra("result", result).putExtra("consent", consent))

        fun play(context: Context, device: Device, uri: Uri) = ContextCompat.startForegroundService(
            context, intent(context, PLAY).put(device).setData(uri).addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION))

        fun stop(context: Context) { context.startService(intent(context, STOP)) }
        fun code(context: Context, code: String) { context.startService(intent(context, CODE).putExtra("code", code)) }
        fun volume(context: Context, level: Double) { context.startService(intent(context, VOLUME).putExtra("level", level)) }
        fun fill(context: Context, on: Boolean) { context.startService(intent(context, FILL).putExtra("on", on)) }
        fun pause(context: Context) { context.startService(intent(context, PAUSE)) }
        fun resume(context: Context) { context.startService(intent(context, RESUME)) }
        fun seek(context: Context, seconds: Double) { context.startService(intent(context, SEEK).putExtra("seconds", seconds)) }
    }
}
