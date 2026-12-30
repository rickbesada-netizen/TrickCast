import AVFoundation
import CoreMedia

/// Turns the phone's sound into what a TV takes, 20 ms at a time: 44.1 kHz PCM for AirPlay, 48 kHz Opus for Cast.
final class Sound {
    private let plain: AVAudioFormat
    private let block: Int
    private let onSound: (_ data: Data, _ samples: Int, _ ageMicros: Int64) -> Void
    private var from: AVAudioFormat?
    private var toPlain: AVAudioConverter?
    private var toOpus: AVAudioConverter?
    private var waiting = Data()

    init?(opus: Bool, onSound: @escaping (Data, Int, Int64) -> Void) {
        let rate = opus ? 48_000.0 : 44_100.0
        guard let plain = AVAudioFormat(commonFormat: .pcmFormatInt16, sampleRate: rate, channels: 2, interleaved: true) else { return nil }
        self.plain = plain
        self.onSound = onSound
        block = Int(rate) / 50
        guard opus else { return }
        var shape = AudioStreamBasicDescription(mSampleRate: rate, mFormatID: kAudioFormatOpus, mFormatFlags: 0, mBytesPerPacket: 0,
            mFramesPerPacket: UInt32(block), mBytesPerFrame: 0, mChannelsPerFrame: 2, mBitsPerChannel: 0, mReserved: 0)
        guard let packed = AVAudioFormat(streamDescription: &shape), let made = AVAudioConverter(from: plain, to: packed) else { return nil }
        made.bitRate = 128_000
        toOpus = made
    }

    func hear(_ sample: CMSampleBuffer) {
        guard let shape = CMSampleBufferGetFormatDescription(sample) else { return }
        let count = CMSampleBufferGetNumSamples(sample)
        let format = AVAudioFormat(cmAudioFormatDescription: shape)
        guard count > 0, let heard = AVAudioPCMBuffer(pcmFormat: format, frameCapacity: AVAudioFrameCount(count)) else { return }
        heard.frameLength = AVAudioFrameCount(count)
        guard CMSampleBufferCopyPCMDataIntoAudioBufferList(sample, at: 0, frameCount: Int32(count), into: heard.mutableAudioBufferList) == noErr else { return }
        hear(heard)
    }

    func hear(_ heard: AVAudioPCMBuffer) {
        if from != heard.format { // it changes when the phone's own output does
            from = heard.format
            toPlain = AVAudioConverter(from: heard.format, to: plain)
        }
        let room = AVAudioFrameCount(Double(heard.frameLength) * plain.sampleRate / heard.format.sampleRate) + 64
        guard let toPlain, let out = AVAudioPCMBuffer(pcmFormat: plain, frameCapacity: room), convert(toPlain, heard, out) else { return }
        waiting.append(Data(bytes: out.int16ChannelData![0], count: Int(out.frameLength) * 4))
        while waiting.count >= block * 4 {
            let piece = Data(waiting.prefix(block * 4))
            waiting = Data(waiting.dropFirst(block * 4))
            // What is still waiting was recorded after this piece.
            let age = Int64(20_000 + waiting.count / 4 * 1_000_000 / Int(plain.sampleRate))
            if toOpus == nil { onSound(piece, block, age) } else if let packet = pack(piece) { onSound(packet, block, age) }
        }
    }

    private func pack(_ piece: Data) -> Data? {
        guard let toOpus, let raw = AVAudioPCMBuffer(pcmFormat: plain, frameCapacity: AVAudioFrameCount(block)) else { return nil }
        raw.frameLength = AVAudioFrameCount(block)
        piece.copyBytes(to: UnsafeMutableRawPointer(raw.int16ChannelData![0]).assumingMemoryBound(to: UInt8.self), count: piece.count)
        let packed = AVAudioCompressedBuffer(format: toOpus.outputFormat, packetCapacity: 1, maximumPacketSize: max(1500, toOpus.maximumOutputPacketSize))
        guard convert(toOpus, raw, packed), packed.byteLength > 0 else { return nil }
        return Data(bytes: packed.data, count: Int(packed.byteLength))
    }

    private func convert(_ converter: AVAudioConverter, _ input: AVAudioBuffer, _ output: AVAudioBuffer) -> Bool {
        var given = false
        var error: NSError?
        let status = converter.convert(to: output, error: &error) { _, state in
            state.pointee = given ? .noDataNow : .haveData
            defer { given = true }
            return given ? nil : input
        }
        return status != .error && error == nil
    }
}
