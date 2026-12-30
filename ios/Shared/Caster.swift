import AVFoundation
import CoreMedia
import ReplayKit
import TrickEngine
import UIKit

/// One cast of the screen: it starts the engine's session and gives it what iOS hands over.
final class Caster: NSObject, TrickcastListenerProtocol {
    private(set) var report = Report(phase: .connecting)
    private let job: Job
    private let queue: DispatchQueue
    private let onEnd: (String) -> Void
    private var session: TrickcastSession?
    private var picture: Picture?
    private var sound: Sound?
    private var beat: DispatchSourceTimer?
    private var over = false

    /// Everything happens on `queue`. onEnd is given the reason, or nothing if it was stopped.
    init(_ job: Job, queue: DispatchQueue, onEnd: @escaping (String) -> Void) {
        self.job = job
        self.queue = queue
        self.onEnd = onEnd
        report.device = job.device
        report.filling = job.settings.fill
    }

    static var pairings: String {
        let folder = FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask)[0]
        try? FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
        return folder.appendingPathComponent("airplay-pairings.json").path
    }

    func start() {
        let s = job.settings, to = job.device
        if job.forgetPairings { TrickcastForgetPairings(Self.pairings, nil) }
        let (width, height) = s.fullHD ? (1920, 1080) : (1280, 720)
        let fps = s.smooth ? 60 : 30
        let kbps = (s.fullHD ? 8000 : 4500) * (s.smooth ? 3 : 2) / 2
        switch to.kind {
        case .cast: // iPhones cannot encode the VP8 that the other apps prefer here
            session = TrickcastStartChromecast(to.host, to.port, "h264", width, height, fps, kbps, s.sound, self)
        case .airplay:
            session = TrickcastStartAirPlay(to.host, to.port, to.key, Self.pairings, job.phone, width, height, fps, kbps, s.sound, s.olderSound, self)
        case .browser:
            guard let ip = wifiAddress() else { return end("Connect the phone to Wi-Fi first.") }
            var error: NSError?
            session = TrickcastStartBrowser(8080, width, height, fps, kbps, self, &error)
            guard let session else { return end(error?.localizedDescription ?? "Could not start.") }
            report.address = "http://\(ip):\(session.browserPort)"
            report.browserCode = session.browserCode
        }
    }

    func obey(_ command: Command) {
        switch command.kind {
        case .code:
            report.codeNeeded = nil
            session?.submitCode(command.text ?? "")
        case .volume: session?.setVolume(command.value ?? 1)
        case .fill:
            report.filling = command.value == 1
            picture?.fill = report.filling
        case .stop: end("")
        case .status, .job: break
        }
    }

    func show(_ sample: CMSampleBuffer) {
        guard let buffer = CMSampleBufferGetImageBuffer(sample) else { return }
        let turned = (CMGetAttachment(sample, key: RPVideoSampleOrientationKey as CFString, attachmentModeOut: nil) as? NSNumber)
            .flatMap { CGImagePropertyOrientation(rawValue: $0.uint32Value) } ?? .up
        show(buffer, turned: turned, at: CMSampleBufferGetPresentationTimeStamp(sample))
    }

    func show(_ buffer: CVPixelBuffer, turned: CGImagePropertyOrientation, at time: CMTime) { picture?.show(buffer, turned: turned, at: time) }
    func hear(_ sample: CMSampleBuffer) { sound?.hear(sample) }
    func hear(_ buffer: AVAudioPCMBuffer) { sound?.hear(buffer) }

    func end(_ reason: String) {
        guard !over else { return }
        over = true
        beat?.cancel()
        session?.stop()
        picture?.close()
        picture = nil
        sound = nil
        report = Report()
        onEnd(reason)
    }

    // MARK: What the engine says, on any thread

    private func here(_ block: @escaping () -> Void) { queue.async { if !self.over { block() } } }

    func onStatus(_ status: String?, message: String?) {
        here {
            if status == "live" { self.report.phase = .live; self.report.codeNeeded = nil }
            if status == "ended" { self.end(message ?? "") }
        }
    }

    func onCodeNeeded(_ kind: String?) { here { self.report.codeNeeded = kind } }

    func onVideoWanted(_ codec: String?, width: Int, height: Int, fps: Int, kbps: Int) {
        here {
            guard let session = self.session else { return }
            do {
                self.picture = try Picture(width: width, height: height, fps: fps, kbps: kbps, fill: self.report.filling) { data, kind, age in
                    session.writeVideo(data, kind: Int(kind == .config ? TrickcastConfig : kind == .key ? TrickcastKey : TrickcastDelta), ageMicros: age)
                }
            } catch { return self.end(error.localizedDescription) }
            self.report.picture = "\(height)p"
            let beat = DispatchSource.makeTimerSource(queue: self.queue)
            beat.schedule(deadline: .now() + 0.1, repeating: 0.1)
            beat.setEventHandler { [weak self] in self?.picture?.again() }
            beat.resume()
            self.beat = beat
        }
    }

    func onAudioWanted(_ format: String?) {
        here {
            guard let session = self.session else { return }
            self.sound = Sound(opus: format == "opus") { data, samples, age in session.writeAudio(data, samples: samples, ageMicros: age) }
            self.report.sound = self.sound != nil
            if self.sound == nil { self.report.note = "This phone cannot make the sound the TV takes, so only the picture is sent." }
        }
    }

    func onKeyframeWanted() { here { self.picture?.requestKeyframe() } }
    func onBitrateWanted(_ kbps: Int) { here { self.picture?.setBitrate(kbps) } }
    func onViewers(_ count: Int) { here { self.report.viewers = count } }
    func onPlayback(_ state: String?, position: Double, duration: Double) {}
}
