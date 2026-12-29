package app.trickcast

import android.graphics.SurfaceTexture
import android.opengl.EGL14
import android.opengl.EGLConfig
import android.opengl.EGLExt
import android.opengl.GLES11Ext
import android.opengl.GLES20
import android.os.Handler
import android.os.HandlerThread
import android.view.Surface
import java.io.IOException
import java.nio.ByteBuffer
import java.nio.ByteOrder
import java.util.concurrent.FutureTask
import java.util.concurrent.TimeUnit

/**
 * Passes on the middle of a picture. A phone is wider than a TV, so a full-screen video has black beside it on the phone,
 * and mirroring the whole phone makes it small on the TV. Whatever is drawn on [input], fullWidth wide, comes out on [out]
 * with both sides cut to leave width. Nothing is scaled. An upright phone is narrower than that, so it loses nothing.
 */
class SideTrimmer(
    out: Surface, private val fullWidth: Int, private val width: Int, private val height: Int,
    /** Called on another thread when the picture has stopped changing: Android may have left out its last change. */
    private val onStill: () -> Unit = {},
) {
    private val thread = HandlerThread("side-trimmer").apply { start() }
    private val handler = Handler(thread.looper)
    private var egl = EGL14.EGL_NO_DISPLAY
    private var context = EGL14.EGL_NO_CONTEXT
    private var window = EGL14.EGL_NO_SURFACE
    private var texture: SurfaceTexture? = null
    private val matrix = FloatArray(16)
    private var program = 0
    private var drawn = false
    private var lastTime = 0L
    private var holdUntil = 0L
    private val still = Runnable { onStill() }
    private val afterHold = Runnable { draw() }
    lateinit var input: Surface
        private set

    init {
        try {
            onThread { start(out) }
        } catch (e: Exception) {
            release()
            throw IOException("This phone cannot trim the picture", e)
        }
    }

    private fun onThread(block: () -> Unit) {
        val task = FutureTask(block, Unit)
        handler.post(task)
        task.get(3, TimeUnit.SECONDS)
    }

    private fun start(out: Surface) {
        egl = EGL14.eglGetDisplay(EGL14.EGL_DEFAULT_DISPLAY)
        val version = IntArray(2)
        check(EGL14.eglInitialize(egl, version, 0, version, 1)) { "no EGL" }
        val configs = arrayOfNulls<EGLConfig>(1)
        val found = IntArray(1)
        val wanted = intArrayOf(
            EGL14.EGL_RED_SIZE, 8, EGL14.EGL_GREEN_SIZE, 8, EGL14.EGL_BLUE_SIZE, 8, EGL14.EGL_ALPHA_SIZE, 8,
            EGL14.EGL_RENDERABLE_TYPE, EGL14.EGL_OPENGL_ES2_BIT, EGLExt.EGL_RECORDABLE_ANDROID, 1, EGL14.EGL_NONE,
        )
        check(EGL14.eglChooseConfig(egl, wanted, 0, configs, 0, 1, found, 0) && found[0] > 0) { "no EGL format" }
        context = EGL14.eglCreateContext(egl, configs[0], EGL14.EGL_NO_CONTEXT, intArrayOf(EGL14.EGL_CONTEXT_CLIENT_VERSION, 2, EGL14.EGL_NONE), 0)
        window = EGL14.eglCreateWindowSurface(egl, configs[0], out, intArrayOf(EGL14.EGL_NONE), 0)
        check(EGL14.eglMakeCurrent(egl, window, window, context)) { "no EGL surface" }

        program = GLES20.glCreateProgram()
        for ((kind, source) in listOf(GLES20.GL_VERTEX_SHADER to VERTEX, GLES20.GL_FRAGMENT_SHADER to FRAGMENT)) {
            val shader = GLES20.glCreateShader(kind)
            GLES20.glShaderSource(shader, source)
            GLES20.glCompileShader(shader)
            GLES20.glAttachShader(program, shader)
        }
        GLES20.glLinkProgram(program)
        val linked = IntArray(1)
        GLES20.glGetProgramiv(program, GLES20.GL_LINK_STATUS, linked, 0)
        check(linked[0] != 0) { GLES20.glGetProgramInfoLog(program) }
        GLES20.glUseProgram(program)

        val side = (fullWidth - width) / 2f / fullWidth
        val corners = floatArrayOf(-1f, -1f, side, 0f, 1f, -1f, 1 - side, 0f, -1f, 1f, side, 1f, 1f, 1f, 1 - side, 1f)
        val buffer = ByteBuffer.allocateDirect(corners.size * 4).order(ByteOrder.nativeOrder()).asFloatBuffer().put(corners)
        for ((name, at) in listOf("place" to 0, "spot" to 2)) {
            val slot = GLES20.glGetAttribLocation(program, name)
            buffer.position(at)
            GLES20.glEnableVertexAttribArray(slot)
            GLES20.glVertexAttribPointer(slot, 2, GLES20.GL_FLOAT, false, 16, buffer)
        }

        val names = IntArray(1)
        GLES20.glGenTextures(1, names, 0)
        GLES20.glBindTexture(GLES11Ext.GL_TEXTURE_EXTERNAL_OES, names[0])
        for (filter in listOf(GLES20.GL_TEXTURE_MIN_FILTER, GLES20.GL_TEXTURE_MAG_FILTER))
            GLES20.glTexParameteri(GLES11Ext.GL_TEXTURE_EXTERNAL_OES, filter, GLES20.GL_LINEAR)
        for (wrap in listOf(GLES20.GL_TEXTURE_WRAP_S, GLES20.GL_TEXTURE_WRAP_T))
            GLES20.glTexParameteri(GLES11Ext.GL_TEXTURE_EXTERNAL_OES, wrap, GLES20.GL_CLAMP_TO_EDGE)
        val made = SurfaceTexture(names[0])
        made.setDefaultBufferSize(fullWidth, height)
        made.setOnFrameAvailableListener({ arrived() }, handler)
        texture = made
        input = Surface(made)
    }

    private fun arrived() {
        val from = texture ?: return
        if (runCatching { from.updateTexImage() }.isFailure) return
        drawn = true
        if (System.nanoTime() < holdUntil) return
        draw(from.timestamp)
        handler.removeCallbacks(still)
        handler.postDelayed(still, STILL_MS)
    }

    /** Before the display is attached again: its first picture can be black, so the TV keeps the one it has a little longer. */
    fun hold() = onThread {
        holdUntil = System.nanoTime() + HOLD_MS * 1_000_000
        handler.removeCallbacks(still)
        handler.removeCallbacks(afterHold)
        handler.postDelayed(afterHold, HOLD_MS)
    }

    private fun draw(taken: Long = 0) {
        val from = texture ?: return
        if (!drawn) return
        from.getTransformMatrix(matrix)
        GLES20.glViewport(0, 0, width, height)
        GLES20.glUniformMatrix4fv(GLES20.glGetUniformLocation(program, "matrix"), 1, false, matrix, 0)
        GLES20.glDrawArrays(GLES20.GL_TRIANGLE_STRIP, 0, 4)
        // The time it was shown on the phone keeps picture and sound together.
        val now = System.nanoTime()
        val shown = if (taken in now - 500_000_000L..now) taken else now
        lastTime = maxOf(shown, lastTime + 1000)
        EGLExt.eglPresentationTimeANDROID(egl, window, lastTime)
        EGL14.eglSwapBuffers(egl, window)
    }

    /** Sends the last picture again, for a screen where nothing moves. */
    fun redraw() { handler.post { if (System.nanoTime() >= holdUntil) draw() } }

    fun release() {
        handler.removeCallbacksAndMessages(null)
        handler.post {
            texture?.release()
            texture = null
            if (::input.isInitialized) input.release()
            if (egl != EGL14.EGL_NO_DISPLAY) {
                EGL14.eglMakeCurrent(egl, EGL14.EGL_NO_SURFACE, EGL14.EGL_NO_SURFACE, EGL14.EGL_NO_CONTEXT)
                if (window != EGL14.EGL_NO_SURFACE) EGL14.eglDestroySurface(egl, window)
                if (context != EGL14.EGL_NO_CONTEXT) EGL14.eglDestroyContext(egl, context)
                EGL14.eglReleaseThread()
            }
        }
        thread.quitSafely()
        thread.join(1000)
    }

    private companion object {
        const val STILL_MS = 300L
        const val HOLD_MS = 250L
        const val VERTEX = """
            attribute vec4 place; attribute vec4 spot; uniform mat4 matrix; varying vec2 at;
            void main() { gl_Position = place; at = (matrix * spot).xy; }"""
        const val FRAGMENT = "#extension GL_OES_EGL_image_external : require\n" + """
            precision highp float; varying vec2 at; uniform samplerExternalOES picture;
            void main() { gl_FragColor = vec4(texture2D(picture, at).rgb, 1.0); }"""
    }
}
