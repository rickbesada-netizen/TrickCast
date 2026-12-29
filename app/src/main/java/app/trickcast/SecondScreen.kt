package app.trickcast

import android.annotation.SuppressLint
import android.app.Presentation
import android.content.Context
import android.graphics.Bitmap
import android.graphics.Color
import android.graphics.Matrix
import android.net.Uri
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.view.Display
import android.view.MotionEvent
import android.view.PixelCopy
import android.view.View
import android.view.WindowManager
import android.webkit.RenderProcessGoneDetail
import android.webkit.WebChromeClient
import android.webkit.WebResourceRequest
import android.webkit.WebView
import android.webkit.WebViewClient
import android.widget.FrameLayout
import kotlinx.coroutines.flow.MutableStateFlow
import org.json.JSONObject

/**
 * What a TV used as a second screen shows: a browser of its own, on a display that only the TV
 * sees, so the phone is free for other things. Android lets an app put only its own windows on
 * such a display, never other apps. Used on the main thread.
 */
class SecondScreen(context: Context, display: Display, private val onGone: () -> Unit) : Presentation(context, display) {
    private lateinit var frame: FrameLayout
    lateinit var web: WebView
        private set
    private var fullScreen: View? = null
    private var leaveFullScreen: WebChromeClient.CustomViewCallback? = null

    @SuppressLint("SetJavaScriptEnabled")
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        // Never takes the keyboard away from what the person is doing on the phone.
        window!!.addFlags(WindowManager.LayoutParams.FLAG_NOT_FOCUSABLE or WindowManager.LayoutParams.FLAG_HARDWARE_ACCELERATED)
        window!!.setLayout(WindowManager.LayoutParams.MATCH_PARENT, WindowManager.LayoutParams.MATCH_PARENT)
        frame = FrameLayout(context).apply { setBackgroundColor(Color.BLACK) }
        web = WebView(context)
        web.settings.apply {
            javaScriptEnabled = true
            domStorageEnabled = true
            mediaPlaybackRequiresUserGesture = false
            useWideViewPort = true
            loadWithOverviewMode = true
            builtInZoomControls = true
            displayZoomControls = false
            allowFileAccess = false
            allowContentAccess = false
            userAgentString = userAgentString.replace(" Mobile", "") // pages laid out for a big screen
        }
        web.webViewClient = object : WebViewClient() {
            override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest) = request.url.scheme !in setOf("http", "https")
            override fun doUpdateVisitedHistory(view: WebView, url: String, isReload: Boolean) { address.value = url }
            override fun onRenderProcessGone(view: WebView, detail: RenderProcessGoneDetail): Boolean { onGone(); return true }
        }
        web.webChromeClient = object : WebChromeClient() {
            override fun onShowCustomView(view: View, callback: CustomViewCallback) {
                if (fullScreen != null) { callback.onCustomViewHidden(); return }
                fullScreen = view
                leaveFullScreen = callback
                frame.addView(view, FrameLayout.LayoutParams(-1, -1))
            }
            override fun onHideCustomView() {
                fullScreen?.let { frame.removeView(it) }
                fullScreen = null
                leaveFullScreen = null
            }
        }
        frame.addView(web, FrameLayout.LayoutParams(-1, -1))
        setContentView(frame)
        web.requestFocus()
        web.loadUrl(address.value)
    }

    override fun onStart() {
        super.onStart()
        web.post { web.dispatchWindowFocusChanged(true) } // the window has no focus, but its page should act as if
    }

    fun open(typed: String) = web.loadUrl(asAddress(typed))

    fun back() {
        val leave = leaveFullScreen
        if (leave != null) leave.onCustomViewHidden() else if (web.canGoBack()) web.goBack()
    }

    /** Passes on a touch made on a picture of this screen that is width wide. */
    fun touch(event: MotionEvent, width: Int) {
        val scale = frame.width / width.toFloat()
        val here = MotionEvent.obtain(event)
        here.transform(Matrix().apply { setScale(scale, scale) })
        window?.decorView?.dispatchTouchEvent(here)
        here.recycle()
    }

    /** Puts text in the box that was tapped on the page. */
    fun type(text: String) = web.evaluateJavascript("""(function(t){
        var e=document.activeElement; if(!e) return;
        if(e.isContentEditable){document.execCommand('insertText',false,t);return}
        if(!('value' in e)) return;
        var kind=e instanceof HTMLTextAreaElement?HTMLTextAreaElement:HTMLInputElement;
        Object.getOwnPropertyDescriptor(kind.prototype,'value').set.call(e,t);
        e.dispatchEvent(new Event('input',{bubbles:true}));e.dispatchEvent(new Event('change',{bubbles:true}));
    })(${JSONObject.quote(text)})""", null)

    fun enter() = web.evaluateJavascript("""(function(){
        var e=document.activeElement; if(!e) return;
        var o={key:'Enter',code:'Enter',keyCode:13,which:13,bubbles:true,cancelable:true};
        var go=e.dispatchEvent(new KeyboardEvent('keydown',o));
        if(go) go=e.dispatchEvent(new KeyboardEvent('keypress',o));
        e.dispatchEvent(new KeyboardEvent('keyup',o));
        if(go&&e.form) e.form.requestSubmit();
    })()""", null)

    /** Copies what the TV shows into a picture; done says whether it could. */
    fun copyTo(picture: Bitmap, done: (Boolean) -> Unit) {
        val from = window
        if (from == null || !isShowing) return done(false)
        try {
            PixelCopy.request(from, picture, { done(it == PixelCopy.SUCCESS) }, Handler(Looper.getMainLooper()))
        } catch (_: IllegalArgumentException) { // nothing drawn yet
            done(false)
        }
    }

    fun redraw() { window?.decorView?.invalidate(); web.invalidate() }

    fun close() {
        runCatching { dismiss() }
        frame.removeAllViews()
        web.destroy()
    }

    companion object {
        const val HOME = "https://www.youtube.com/"
        /** The one being shown on a TV, for the phone's controls. */
        val current = MutableStateFlow<SecondScreen?>(null)
        val address = MutableStateFlow(HOME)

        /** An address as it is, or a search for anything else. */
        fun asAddress(typed: String): String {
            val text = typed.trim()
            return when {
                text.startsWith("https://") || text.startsWith("http://") -> text
                ' ' !in text && Regex("""[^/]+\.[A-Za-z]{2,}([:/?#].*)?""").matches(text) -> "https://$text"
                else -> "https://www.google.com/search?q=" + Uri.encode(text)
            }
        }
    }
}
