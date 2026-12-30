package app.trickcast

import android.hardware.display.VirtualDisplay
import android.media.MediaCodec
import android.media.MediaCodecInfo
import android.media.MediaCodecList
import android.media.MediaFormat
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.HandlerThread
import android.os.Looper
import android.os.SystemClock
import android.util.Log
import android.view.Surface
import app.trickcast.engine.trickcast.Trickcast
import java.io.IOException

/** Encodes a display, a copy of the phone's screen or one of its own, and hands over each frame. */
class ScreenEncoder(
    makeDisplay: (surface: Surface, width: Int) -> VirtualDisplay?,
    private val codecName: String,
    private val width: Int,
    private val height: Int,
    private val fps: Int,
    private var kbps: Int,
    private val onFrame: (data: ByteArray, kind: Long, ageMicros: Long) -> Unit,
    private val onFailure: (String) -> Unit,
    /** How to have a still picture drawn again; without it, the display is reattached. */
    private val redraw: (() -> Unit)? = null,
    /** How wide the phone lying down is at this height; if that is more than width, the sides can be trimmed. */
    private val fullWidth: Int = 0,
    fill: Boolean = false,
) {
    private val thread = HandlerThread("screen-encoder").apply { start() }
    @Volatile private var codec: MediaCodec
    private var surface: Surface
    private var trimmer: SideTrimmer? = null
    private var lastReplaced = 0L
    private val main = Handler(Looper.getMainLooper())
    val display: VirtualDisplay
    @Volatile private var released = false

    init {
        codec = try {
            open(mimeOf(codecName), width, height, fps, kbps)
        } catch (e: Exception) {
            thread.quitSafely()
            throw IOException("This phone cannot encode ${width}x$height $codecName video", e)
        }
        surface = codec.createInputSurface()
        codec.start()
        if (fill) trim()
        display = makeDisplay(trimmer?.input ?: surface, if (trimmer != null) fullWidth else width)
            ?: throw IOException("Android did not share the screen")
    }

    val canFill get() = fullWidth > width
    val filling get() = trimmer != null

    /** Leaves the picture whole on a phone that cannot do it. */
    private fun trim() {
        if (canFill) trimmer = runCatching { SideTrimmer(surface, fullWidth, width, height) }
            .onFailure { Log.w("TrickCast", "cannot trim", it) }.getOrNull()
    }

    /**
     * After the phone is turned, Android can go on giving a still screen as it was half-way. Taking the screen away for a
     * moment makes it place the picture again. While trimming that is not enough, but a new trimmer with new buffers is.
     */
    fun replace() {
        if (released || redraw != null) return
        lastReplaced = SystemClock.elapsedRealtime()
        if (BuildConfig.DEBUG) Log.i("TrickCast", "trimmer: placing again, filling $filling, ${trimmer?.pictures} pictures")
        if (filling) runCatching {
            display.surface = null
            trimmer?.release()
            trimmer = null
            trim()
            if (!filling) display.resize(width, height, 320)
            display.surface = trimmer?.input ?: surface
        }.onFailure { Log.w("TrickCast", "cannot place again", it) }
        else {
            runCatching { display.surface = null }
            main.postDelayed({ if (!released) runCatching { display.surface = trimmer?.input ?: surface } }, GAP_MS)
        }
    }

    /** Trims the sides, or stops trimming, while the TV goes on showing the picture. */
    fun setFill(on: Boolean) {
        if (released || !canFill || on == filling) return
        try {
            display.surface = null
            trimmer?.release()
            trimmer = null
            // A surface takes pictures from one source only, so the other source gets a new encoder.
            val old = codec
            runCatching { old.stop() }
            old.release()
            surface.release()
            codec = open(mimeOf(codecName), width, height, fps, kbps)
            surface = codec.createInputSurface()
            codec.start()
            if (on) trim()
            display.resize(if (filling) fullWidth else width, height, 320)
            display.surface = trimmer?.input ?: surface
        } catch (e: Exception) {
            onFailure("The phone's video encoder could not start again. Mirror once more.")
        }
    }

    private val callback get() = object : MediaCodec.Callback() {
        override fun onInputBufferAvailable(codec: MediaCodec, index: Int) = Unit
        override fun onOutputFormatChanged(codec: MediaCodec, format: MediaFormat) = Unit

        override fun onOutputBufferAvailable(codec: MediaCodec, index: Int, info: MediaCodec.BufferInfo) {
            if (released) return
            runCatching { // an encoder that setFill has replaced throws here
                val buffer = codec.getOutputBuffer(index)
                if (buffer != null && info.size > 0) {
                    val data = ByteArray(info.size)
                    buffer.position(info.offset)
                    buffer.get(data)
                    val kind = when {
                        info.flags and MediaCodec.BUFFER_FLAG_CODEC_CONFIG != 0 -> Trickcast.Config
                        info.flags and MediaCodec.BUFFER_FLAG_KEY_FRAME != 0 -> Trickcast.Key
                        else -> Trickcast.Delta
                    }
                    onFrame(data, kind, System.nanoTime() / 1000 - info.presentationTimeUs)
                }
                codec.releaseOutputBuffer(index, false)
            }
        }

        override fun onError(codec: MediaCodec, e: MediaCodec.CodecException) {
            if (!released && codec === this@ScreenEncoder.codec) onFailure("The phone's video encoder stopped (${e.diagnosticInfo}).")
        }
    }

    /** Asks for real-time settings first, and drops the ones this phone's encoder refuses. */
    private fun open(mime: String, width: Int, height: Int, fps: Int, kbps: Int): MediaCodec {
        var failure: Exception? = null
        for (level in 0..2) {
            val format = MediaFormat.createVideoFormat(mime, width, height).apply {
                setInteger(MediaFormat.KEY_COLOR_FORMAT, MediaCodecInfo.CodecCapabilities.COLOR_FormatSurface)
                setInteger(MediaFormat.KEY_BIT_RATE, kbps * 1000)
                setInteger(MediaFormat.KEY_FRAME_RATE, fps)
                setInteger(MediaFormat.KEY_I_FRAME_INTERVAL, 3)
                // A still screen makes no frames; the TV wants some all the same.
                setLong(MediaFormat.KEY_REPEAT_PREVIOUS_FRAME_AFTER, 100_000)
                if (level < 2) {
                    setInteger(MediaFormat.KEY_PRIORITY, 0)
                    setInteger(MediaFormat.KEY_BITRATE_MODE, MediaCodecInfo.EncoderCapabilities.BITRATE_MODE_CBR)
                    if (Build.VERSION.SDK_INT >= 29) setFloat(MediaFormat.KEY_MAX_FPS_TO_ENCODER, fps.toFloat())
                    if (Build.VERSION.SDK_INT >= 30) setInteger(MediaFormat.KEY_LOW_LATENCY, 1)
                }
                if (level < 1 && mime == MediaFormat.MIMETYPE_VIDEO_AVC) {
                    // Baseline has no reordered frames, which would add delay.
                    setInteger(MediaFormat.KEY_PROFILE, MediaCodecInfo.CodecProfileLevel.AVCProfileBaseline)
                    setInteger(MediaFormat.KEY_LEVEL, if (fps > 30) MediaCodecInfo.CodecProfileLevel.AVCLevel42 else MediaCodecInfo.CodecProfileLevel.AVCLevel4)
                }
            }
            val codec = MediaCodec.createEncoderByType(mime)
            try {
                codec.setCallback(callback, Handler(thread.looper))
                codec.configure(format, null, null, MediaCodec.CONFIGURE_FLAG_ENCODE)
                return codec
            } catch (e: Exception) {
                codec.release()
                failure = e
            }
        }
        throw failure!!
    }

    fun requestKeyframe() {
        if (released) return
        set(MediaCodec.PARAMETER_KEY_REQUEST_SYNC_FRAME, 0)
        redraw?.let { it(); return }
        trimmer?.let {
            it.redraw()
            if (SystemClock.elapsedRealtime() - lastReplaced > 30_000) replace()
            return
        }
        // A still screen gives the encoder nothing to encode; reattaching makes Android draw it again.
        runCatching {
            display.surface = null
            display.surface = surface
        }
    }
    fun setBitrate(kbps: Int) {
        this.kbps = kbps
        set(MediaCodec.PARAMETER_KEY_VIDEO_BITRATE, kbps * 1000)
    }

    private fun set(key: String, value: Int) {
        if (!released) runCatching { codec.setParameters(Bundle().apply { putInt(key, value) }) }
    }

    fun release() {
        if (released) return
        released = true
        runCatching { display.release() }
        trimmer?.release()
        runCatching { codec.stop() }
        runCatching { codec.release() }
        surface.release()
        thread.quitSafely()
    }

    companion object {
        private const val GAP_MS = 250L

        private fun mimeOf(name: String) =
            if (name == "vp8") MediaFormat.MIMETYPE_VIDEO_VP8 else MediaFormat.MIMETYPE_VIDEO_AVC

        /** A chip encodes this format, so 1080p is no strain. */
        fun isFast(name: String): Boolean = Build.VERSION.SDK_INT >= 29 &&
            MediaCodecList(MediaCodecList.REGULAR_CODECS).codecInfos.any { info ->
                info.isEncoder && info.isHardwareAccelerated && info.supportedTypes.any { it.equals(mimeOf(name), true) }
            }
    }
}
