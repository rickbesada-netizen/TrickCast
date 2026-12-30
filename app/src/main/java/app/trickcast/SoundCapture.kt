package app.trickcast

import android.annotation.SuppressLint
import android.media.AudioAttributes
import android.media.AudioFormat
import android.media.AudioPlaybackCaptureConfiguration
import android.media.AudioRecord
import android.media.MediaCodec
import android.media.MediaFormat
import android.media.projection.MediaProjection
import androidx.annotation.RequiresApi

/**
 * Records what the phone's apps play (never the microphone) and hands it over as 44.1 kHz PCM or
 * 48 kHz Opus. Apps can refuse to be recorded; those are silent.
 */
@RequiresApi(29)
@SuppressLint("MissingPermission") // the service checks before making one
class SoundCapture(
    projection: MediaProjection,
    private val opus: Boolean,
    /** Only what this app itself plays, leaving out the rest of the phone. */
    ownOnly: Boolean,
    private val onSound: (data: ByteArray, samples: Long, ageMicros: Long) -> Unit,
    private val onLost: () -> Unit,
) {
    private val rate = if (opus) 48000 else 44100
    private val blockSamples = rate / 50 // 20 ms
    private val record: AudioRecord
    private var encoder: MediaCodec? = null
    @Volatile private var running = true
    private val thread: Thread

    init {
        val config = AudioPlaybackCaptureConfiguration.Builder(projection)
            .addMatchingUsage(AudioAttributes.USAGE_MEDIA)
            .addMatchingUsage(AudioAttributes.USAGE_GAME)
            .addMatchingUsage(AudioAttributes.USAGE_UNKNOWN)
            .apply { if (ownOnly) addMatchingUid(android.os.Process.myUid()) }
            .build()
        val format = AudioFormat.Builder().setEncoding(AudioFormat.ENCODING_PCM_16BIT).setSampleRate(rate)
            .setChannelMask(AudioFormat.CHANNEL_IN_STEREO).build()
        val smallest = AudioRecord.getMinBufferSize(rate, AudioFormat.CHANNEL_IN_STEREO, AudioFormat.ENCODING_PCM_16BIT)
        record = AudioRecord.Builder().setAudioFormat(format).setBufferSizeInBytes(maxOf(smallest, blockSamples * 4 * 4))
            .setAudioPlaybackCaptureConfig(config).build()
        try {
            if (opus) encoder = opusEncoder()
            record.startRecording()
        } catch (e: Exception) {
            record.release()
            encoder?.release()
            throw e
        }
        thread = Thread(::run, "sound").apply { start() }
    }

    private fun opusEncoder(): MediaCodec {
        val format = MediaFormat.createAudioFormat(MediaFormat.MIMETYPE_AUDIO_OPUS, rate, 2).apply {
            setInteger(MediaFormat.KEY_BIT_RATE, 128_000)
            setInteger(MediaFormat.KEY_PCM_ENCODING, AudioFormat.ENCODING_PCM_16BIT)
            setInteger(MediaFormat.KEY_MAX_INPUT_SIZE, blockSamples * 4)
        }
        val codec = MediaCodec.createEncoderByType(MediaFormat.MIMETYPE_AUDIO_OPUS)
        try {
            codec.configure(format, null, null, MediaCodec.CONFIGURE_FLAG_ENCODE)
            codec.start()
        } catch (e: Exception) {
            codec.release()
            throw e
        }
        return codec
    }

    private fun run() {
        android.os.Process.setThreadPriority(android.os.Process.THREAD_PRIORITY_URGENT_AUDIO)
        val block = ByteArray(blockSamples * 4)
        val info = MediaCodec.BufferInfo()
        try {
            while (running) {
                var filled = 0
                while (running && filled < block.size) {
                    val n = record.read(block, filled, block.size - filled)
                    if (n <= 0) return
                    filled += n
                }
                val firstSampleAt = System.nanoTime() / 1000 - 20_000
                val codec = encoder
                if (codec == null) {
                    onSound(block, blockSamples.toLong(), 20_000)
                    continue
                }
                val input = codec.dequeueInputBuffer(20_000)
                if (input >= 0) {
                    codec.getInputBuffer(input)!!.apply { clear(); put(block) }
                    codec.queueInputBuffer(input, 0, block.size, firstSampleAt, 0)
                }
                while (true) {
                    val output = codec.dequeueOutputBuffer(info, 0)
                    if (output == MediaCodec.INFO_TRY_AGAIN_LATER) break
                    if (output < 0) continue
                    if (info.size > 0 && info.flags and MediaCodec.BUFFER_FLAG_CODEC_CONFIG == 0) {
                        val packet = ByteArray(info.size)
                        codec.getOutputBuffer(output)!!.apply { position(info.offset); get(packet) }
                        onSound(packet, blockSamples.toLong(), System.nanoTime() / 1000 - info.presentationTimeUs)
                    }
                    codec.releaseOutputBuffer(output, false)
                }
            }
        } catch (_: IllegalStateException) {
            // released while recording
        } finally {
            runCatching { record.stop() }
            record.release()
            encoder?.let { runCatching { it.stop() }; it.release() }
            if (running) onLost()
        }
    }

    fun release() {
        running = false
        thread.join(500)
    }
}
