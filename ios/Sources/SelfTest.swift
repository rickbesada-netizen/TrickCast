#if DEBUG
import AVFoundation
import CoreImage
import UIKit

/// `-cast browser` or `-cast airplay`: sends a made-up screen the way the broadcast does, because a simulated iPhone cannot
/// broadcast. The app talks to it over Link, as it does to the broadcast.
enum SelfTest {
    private static var kept: [Any] = []

    static func run(_ studio: Studio) {
        guard kept.isEmpty, let index = CommandLine.arguments.firstIndex(of: "-cast") else { return }
        let queue = DispatchQueue(label: "cast")
        var caster: Caster?
        let server = WireServer(queue: queue) { command in
            if let caster { caster.obey(command); return caster.report }
            guard let job = command.job else { return Report(phase: .waiting) }
            let made = Caster(job, queue: queue) { print("SELFTEST ended \($0)"); caster = nil }
            caster = made
            made.start()
            return made.report
        }
        do { try server.start() } catch { print("SELFTEST no link \(error)") }
        studio.settings = Settings(fill: CommandLine.arguments.contains("-fill"))
        studio.wanted = CommandLine.arguments[index + 1] == "browser" ? .browser : Device(kind: .airplay, name: "Test TV", host: "127.0.0.1", port: 7000)

        // A phone on its side, as iOS gives it: an upright buffer with a note on how to turn it. Red ends, a blue top and a green rest.
        let size = CGSize(width: 1920, height: 886)
        let context = CIContext()
        func colour(_ c: CIColor, _ r: CGRect) -> CIImage { CIImage(color: c).cropped(to: r) }
        let screen = colour(.blue, CGRect(x: 172, y: 786, width: 1576, height: 100))
            .composited(over: colour(.green, CGRect(x: 172, y: 0, width: 1576, height: 886)))
            .composited(over: colour(.red, CGRect(origin: .zero, size: size)))
        let upright = screen.oriented(.left)
        let moved = upright.transformed(by: CGAffineTransform(translationX: -upright.extent.minX, y: -upright.extent.minY))
        var buffer: CVPixelBuffer?
        CVPixelBufferCreate(nil, 886, 1920, kCVPixelFormatType_420YpCbCr8BiPlanarFullRange, [kCVPixelBufferIOSurfacePropertiesKey: [:] as CFDictionary] as CFDictionary, &buffer)
        context.render(moved, to: buffer!)

        // iOS gives sound as big-endian 44.1 kHz.
        var shape = AudioStreamBasicDescription(mSampleRate: 44_100, mFormatID: kAudioFormatLinearPCM,
            mFormatFlags: kAudioFormatFlagIsSignedInteger | kAudioFormatFlagIsPacked | kAudioFormatFlagIsBigEndian,
            mBytesPerPacket: 4, mFramesPerPacket: 1, mBytesPerFrame: 4, mChannelsPerFrame: 2, mBitsPerChannel: 16, mReserved: 0)
        let format = AVAudioFormat(streamDescription: &shape)!
        let tone = AVAudioPCMBuffer(pcmFormat: format, frameCapacity: 1470)!
        tone.frameLength = 1470
        let numbers = tone.mutableAudioBufferList.pointee.mBuffers.mData!.assumingMemoryBound(to: Int16.self)
        for i in 0..<1470 { let v = Int16(8000 * sin(Double(i) * 2 * .pi / 105)).bigEndian; numbers[2 * i] = v; numbers[2 * i + 1] = v }

        for opus in [true, false] {
            var count = 0, bytes = 0
            let sound = Sound(opus: opus) { data, _, _ in count += 1; bytes += data.count }
            for _ in 0..<30 { sound?.hear(tone) }
            print("SELFTEST \(opus ? "opus" : "pcm") blocks=\(count) bytes=\(bytes)")
        }

        let beat = DispatchSource.makeTimerSource(queue: queue)
        beat.schedule(deadline: .now(), repeating: 1.0 / 30)
        beat.setEventHandler {
            caster?.show(buffer!, turned: .right, at: CMClockGetTime(CMClockGetHostTimeClock()))
            caster?.hear(tone)
        }
        beat.resume()
        // What a still screen does: no pictures at all after a while.
        if CommandLine.arguments.contains("-still") { queue.asyncAfter(deadline: .now() + 8) { beat.setEventHandler { caster?.hear(tone) } } }
        kept = [server, beat]
        Timer.scheduledTimer(withTimeInterval: 1, repeats: true) { _ in
            print("SELFTEST phase=\(studio.report.phase.rawValue) code=\(studio.report.browserCode) asks=\(studio.report.codeNeeded ?? "") sound=\(studio.report.sound) picture=\(studio.report.picture) error=\(studio.error)")
            fflush(stdout)
            if studio.report.codeNeeded == "pin" { studio.answer(code: "1234") }
        }
    }
}
#endif
