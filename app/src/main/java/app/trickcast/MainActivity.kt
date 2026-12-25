package app.trickcast

import android.Manifest
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.media.projection.MediaProjectionConfig
import android.media.projection.MediaProjectionManager
import android.net.Uri
import android.os.Build
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.activity.result.contract.ActivityResultContracts
import androidx.core.content.ContextCompat
import app.trickcast.engine.trickcast.Trickcast

class MainActivity : ComponentActivity() {
    private lateinit var discovery: Discovery
    private var target: Device? = null

    private val askScreen = registerForActivityResult(ActivityResultContracts.StartActivityForResult()) { result ->
        val device = target
        val consent = result.data
        if (result.resultCode == RESULT_OK && consent != null && device != null) {
            CastService.mirror(this, device, result.resultCode, consent)
        }
    }
    // Neither permission is needed for the picture, so the answer does not stop anything.
    private val askPermissions = registerForActivityResult(ActivityResultContracts.RequestMultiplePermissions()) { requestScreen() }
    private val pickFile = registerForActivityResult(ActivityResultContracts.OpenDocument()) { uri ->
        target?.let { device -> if (uri != null) CastService.play(this, device, uri) }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        Trickcast.setDebug(BuildConfig.DEBUG)
        target = savedInstanceState?.getStringArray("target")?.let { Device(Kind.valueOf(it[0]), it[1], it[2], it[3].toInt(), it[4]) }
        discovery = Discovery(this)
        setContent { TrickCastTheme { App(discovery, actions) } }
    }

    override fun onSaveInstanceState(outState: Bundle) {
        super.onSaveInstanceState(outState)
        target?.let { outState.putStringArray("target", arrayOf(it.kind.name, it.name, it.host, it.port.toString(), it.id)) }
    }

    override fun onStart() { super.onStart(); discovery.start(); Updates.check(asked = false) }
    override fun onStop() { discovery.stop(); super.onStop() }

    private val actions = object : Actions {
        override fun mirror(device: Device) {
            target = device
            val wanted = buildList {
                if (Build.VERSION.SDK_INT >= 33) add(Manifest.permission.POST_NOTIFICATIONS)
                if (Build.VERSION.SDK_INT >= 29 && device.kind != Kind.BROWSER && Settings.load(this@MainActivity).sound) add(Manifest.permission.RECORD_AUDIO)
            }.filter { ContextCompat.checkSelfPermission(this@MainActivity, it) != PackageManager.PERMISSION_GRANTED }
            if (wanted.isEmpty()) requestScreen() else askPermissions.launch(wanted.toTypedArray())
        }
        override fun playFile(device: Device) {
            target = device
            pickFile.launch(arrayOf("video/*", "image/*", "audio/*"))
        }
        override fun playLink(device: Device, link: String) = CastService.play(this@MainActivity, device, Uri.parse(link))
        override fun openRemote() = startActivity(Intent(this@MainActivity, RemoteActivity::class.java))
        override fun openWirelessDisplay(): Boolean {
            for (action in listOf("android.settings.CAST_SETTINGS", "android.settings.WIFI_DISPLAY_SETTINGS")) {
                if (runCatching { startActivity(Intent(action)) }.isSuccess) return true
            }
            return false
        }
    }

    private fun requestScreen() {
        val manager = getSystemService(Context.MEDIA_PROJECTION_SERVICE) as MediaProjectionManager
        val request = if (Build.VERSION.SDK_INT >= 34) {
            manager.createScreenCaptureIntent(MediaProjectionConfig.createConfigForDefaultDisplay())
        } else manager.createScreenCaptureIntent()
        askScreen.launch(request)
    }
}

interface Actions {
    fun mirror(device: Device)
    fun playFile(device: Device)
    fun playLink(device: Device, link: String)
    fun openRemote()
    fun openWirelessDisplay(): Boolean
}
