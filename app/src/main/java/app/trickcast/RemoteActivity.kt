package app.trickcast

import android.Manifest
import android.annotation.SuppressLint
import android.content.pm.PackageManager
import android.graphics.Color
import android.hardware.ConsumerIrManager
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.view.KeyEvent
import android.view.ViewGroup
import android.webkit.JavascriptInterface
import android.webkit.PermissionRequest
import android.webkit.WebChromeClient
import android.webkit.WebResourceRequest
import android.webkit.WebView
import android.webkit.WebViewClient
import android.widget.FrameLayout
import android.widget.TextView
import androidx.activity.ComponentActivity
import androidx.activity.addCallback
import androidx.activity.enableEdgeToEdge
import androidx.activity.result.contract.ActivityResultContracts
import androidx.core.content.ContextCompat
import androidx.core.view.ViewCompat
import androidx.core.view.WindowInsetsCompat
import app.trickcast.engine.tvremote.Blaster
import app.trickcast.engine.tvremote.Remote
import app.trickcast.engine.tvremote.Tvremote

/** The TV remote: the engine runs it and serves its page to this app only; this shows the page. */
class RemoteActivity : ComponentActivity() {
    private var remote: Remote? = null
    private lateinit var web: WebView
    @Volatile private var connected = false

    private var microphone: PermissionRequest? = null
    private val askMicrophone = registerForActivityResult(ActivityResultContracts.RequestPermission()) { allowed ->
        microphone?.let { if (allowed) it.grant(arrayOf(PermissionRequest.RESOURCE_AUDIO_CAPTURE)) else it.deny() }
        microphone = null
    }

    @SuppressLint("SetJavaScriptEnabled")
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        Notice.load(this)
        if (Notice.ended.value != null) { finish(); return }
        val night = resources.configuration.isNightModeActive()
        val frame = FrameLayout(this).apply { setBackgroundColor(Color.parseColor(if (night) "#0F1115" else "#FAFAF8")) }
        ViewCompat.setOnApplyWindowInsetsListener(frame) { view, insets ->
            val room = insets.getInsets(WindowInsetsCompat.Type.systemBars() or WindowInsetsCompat.Type.displayCutout() or WindowInsetsCompat.Type.ime())
            view.setPadding(room.left, room.top, room.right, room.bottom)
            WindowInsetsCompat.CONSUMED
        }
        setContentView(frame)

        val folder = noBackupFilesDir.path // pairings stay on this phone
        val started = runCatching { Tvremote.start(folder, "TrickCast on ${Build.MODEL}", infrared()) }.getOrElse {
            frame.addView(TextView(this).apply { text = "The remote could not start: ${it.message}"; setPadding(48, 48, 48, 48) })
            return
        }
        remote = started
        val page = Uri.parse(started.address)
        web = WebView(this).apply {
            setBackgroundColor(Color.TRANSPARENT)
            settings.javaScriptEnabled = true
            settings.mediaPlaybackRequiresUserGesture = false
            settings.allowFileAccess = false
            addJavascriptInterface(Host(), "TrickHost")
            webViewClient = object : WebViewClient() { // the remote's own page and nothing else
                override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest) = request.url.authority != page.authority
            }
            webChromeClient = object : WebChromeClient() {
                override fun onPermissionRequest(request: PermissionRequest) {
                    val ours = request.origin.authority == page.authority && request.resources.contentEquals(arrayOf(PermissionRequest.RESOURCE_AUDIO_CAPTURE))
                    when {
                        !ours -> request.deny()
                        ContextCompat.checkSelfPermission(this@RemoteActivity, Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED -> request.grant(request.resources)
                        else -> { microphone = request; askMicrophone.launch(Manifest.permission.RECORD_AUDIO) }
                    }
                }
            }
        }
        frame.addView(web, ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT)
        web.loadUrl(started.address)
        onBackPressedDispatcher.addCallback(this) {
            web.evaluateJavascript("window.remoteBack ? remoteBack() : false") { stayed -> if (stayed != "true") finish() }
        }
    }

    override fun onDestroy() {
        if (::web.isInitialized) {
            (web.parent as? ViewGroup)?.removeView(web)
            web.destroy()
        }
        remote?.let { Thread { it.stop() }.start() }
        super.onDestroy()
    }

    /** While a TV is connected, the phone's volume buttons are the TV's. */
    override fun dispatchKeyEvent(event: KeyEvent): Boolean {
        val name = when (event.keyCode) {
            KeyEvent.KEYCODE_VOLUME_UP -> "volup"
            KeyEvent.KEYCODE_VOLUME_DOWN -> "voldown"
            else -> null
        }
        if (name == null || !connected) return super.dispatchKeyEvent(event)
        if (event.action == KeyEvent.ACTION_DOWN) web.evaluateJavascript("remoteKey('$name')", null)
        return true
    }

    private inner class Host {
        @JavascriptInterface fun close() = runOnUiThread { finish() }
        @JavascriptInterface fun connected(yes: Boolean) { connected = yes }
    }

    private fun infrared(): Blaster? {
        val light = getSystemService(ConsumerIrManager::class.java)?.takeIf { it.hasIrEmitter() } ?: return null
        return Blaster { frequency, pattern -> light.transmit(frequency.toInt(), pattern.split(',').map { it.toInt() }.toIntArray()) }
    }

    private fun android.content.res.Configuration.isNightModeActive() =
        uiMode and android.content.res.Configuration.UI_MODE_NIGHT_MASK == android.content.res.Configuration.UI_MODE_NIGHT_YES
}
