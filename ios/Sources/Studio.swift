import AVFoundation
import SwiftUI
import TrickEngine
import UniformTypeIdentifiers

/// What is being cast, whether the broadcast does it (the screen) or this app (a file or a link). All on the main thread.
final class Studio: NSObject, ObservableObject, TrickcastListenerProtocol {
    @Published private(set) var report = Report()
    @Published var error = ""
    @Published var settings = Settings.load() { didSet { settings.save() } }
    /// The screen that a broadcast, once started, is meant for.
    @Published var wanted: Device?
    @Published private(set) var preparing = false

    private var player: TrickcastSession?
    private var run = 0
    private var timer: Timer?
    private var temporary: URL?
    private let awake = Awake()

    private var token: String {
        if let kept = UserDefaults.standard.string(forKey: "token") { return kept }
        let made = UUID().uuidString
        UserDefaults.standard.set(made, forKey: "token")
        return made
    }

    // MARK: The broadcast

    func watch(_ on: Bool) {
        timer?.invalidate()
        timer = on ? .scheduledTimer(withTimeInterval: 0.7, repeats: true) { [weak self] _ in self?.ask(.status) } : nil
        if on { ask(.status) }
    }

    private func ask(_ kind: Command.Kind, job: Job? = nil, text: String? = nil, value: Double? = nil) {
        guard player == nil else { return }
        Wire.send(Command(kind: kind, token: token, job: job, text: text, value: value)) { [weak self] answer in
            guard let self, self.player == nil else { return }
            if answer?.phase == .waiting, let device = self.wanted, kind == .status {
                let forget = UserDefaults.standard.bool(forKey: "forget")
                UserDefaults.standard.removeObject(forKey: "forget")
                return self.ask(.job, job: Job(device: device, settings: self.settings, phone: UIDevice.current.name, forgetPairings: forget))
            }
            let new = answer ?? Report()
            if new.phase != .idle, new.phase != .waiting { self.wanted = nil; self.error = "" }
            if new != self.report { self.report = new }
        }
    }

    // MARK: Files and links

    private func begin(_ device: Device, _ media: String) -> Int {
        stop()
        run += 1
        error = ""
        report = Report(phase: .connecting, device: device, media: media)
        awake.hold()
        return run
    }

    func play(link: String, on device: Device) {
        guard let url = URL(string: link) else { error = "That link cannot be opened."; return }
        _ = begin(device, url.lastPathComponent.isEmpty ? link : url.lastPathComponent)
        let types = ["m3u8": "application/x-mpegurl", "mpd": "application/dash+xml", "webm": "video/webm", "mp3": "audio/mpeg", "m4a": "audio/mp4",
                     "jpg": "image/jpeg", "jpeg": "image/jpeg", "png": "image/png"]
        player = TrickcastPlayLink(link, device.host, device.port, types[url.pathExtension.lowercased()] ?? "video/mp4", report.media, listener())
    }

    /// `file` becomes this app's to delete.
    func play(file: URL, on device: Device) {
        let mine = begin(device, file.deletingPathExtension().lastPathComponent)
        preparing = true
        Self.suited(file) { ready in
            DispatchQueue.main.async {
                self.preparing = false
                guard mine == self.run else { try? FileManager.default.removeItem(at: ready); return }
                self.temporary = ready
                guard let ip = wifiAddress() else { return self.finish("Connect the phone to Wi-Fi first.") }
                let type = UTType(filenameExtension: ready.pathExtension)?.preferredMIMEType ?? "video/mp4"
                var problem: NSError?
                self.player = TrickcastPlayPath(ready.path, ip, device.host, device.port, type, self.report.media, self.listener(), &problem)
                if self.player == nil { self.finish(problem?.localizedDescription ?? "Could not open that file.") }
            }
        }
    }

    /// iPhones keep photos and films in kinds that a Chromecast cannot open.
    private static func suited(_ file: URL, then: @escaping (URL) -> Void) {
        let type = UTType(filenameExtension: file.pathExtension)
        let base = file.deletingPathExtension()
        func swap(_ new: URL, _ worked: Bool) {
            if worked { try? FileManager.default.removeItem(at: file) }
            then(worked ? new : file)
        }
        if type?.conforms(to: .heic) == true || type?.conforms(to: .heif) == true || type?.conforms(to: .tiff) == true {
            DispatchQueue.global().async {
                let new = base.appendingPathExtension("jpg")
                let data = UIImage(contentsOfFile: file.path)?.jpegData(compressionQuality: 0.9)
                swap(new, data.map { (try? $0.write(to: new)) != nil } ?? false)
            }
        } else if type?.conforms(to: .quickTimeMovie) == true,
                  let export = AVAssetExportSession(asset: AVURLAsset(url: file), presetName: AVAssetExportPresetPassthrough) {
            let new = base.appendingPathExtension("mp4")
            try? FileManager.default.removeItem(at: new)
            export.outputURL = new
            export.outputFileType = .mp4
            export.shouldOptimizeForNetworkUse = true
            export.exportAsynchronously { swap(new, export.status == .completed) }
        } else { then(file) }
    }

    private func finish(_ reason: String) {
        run += 1
        player?.stop()
        player = nil
        awake.release()
        temporary.map { try? FileManager.default.removeItem(at: $0) }
        temporary = nil
        report = Report()
        error = reason
    }

    // MARK: The buttons

    func stop() {
        if report.media != nil { finish("") } else if report.phase != .idle { ask(.stop) }
    }
    func answer(code: String) { report.codeNeeded = nil; ask(.code, text: code) }
    func volume(_ level: Double) { if let player { player.setVolume(level) } else { ask(.volume, value: level) } }
    func fill(_ on: Bool) {
        settings.fill = on
        if report.phase == .live, report.media == nil { report.filling = on; ask(.fill, value: on ? 1 : 0) }
    }
    func pause() { player?.pause() }
    func resume() { player?.play() }
    func seek(_ to: Double) { player?.seek(to) }

    // MARK: What the engine says about a file, on any thread

    /// Listeners are not told which session they hear from, so each session gets its own.
    private func listener() -> TrickcastListenerProtocol { Ear(self, run) }
    private final class Ear: NSObject, TrickcastListenerProtocol {
        private weak var studio: Studio?
        private let run: Int
        init(_ studio: Studio, _ run: Int) { self.studio = studio; self.run = run }
        private func tell(_ block: @escaping (Studio) -> Void) {
            DispatchQueue.main.async { if let studio = self.studio, studio.run == self.run { block(studio) } }
        }
        func onStatus(_ status: String?, message: String?) { tell { $0.onStatus(status, message: message) } }
        func onPlayback(_ state: String?, position: Double, duration: Double) { tell { $0.onPlayback(state, position: position, duration: duration) } }
        func onCodeNeeded(_ kind: String?) {}
        func onVideoWanted(_ codec: String?, width: Int, height: Int, fps: Int, kbps: Int) {}
        func onAudioWanted(_ format: String?) {}
        func onKeyframeWanted() {}
        func onBitrateWanted(_ kbps: Int) {}
        func onViewers(_ count: Int) {}
    }

    func onStatus(_ status: String?, message: String?) {
        if status == "live" { report.phase = .live }
        if status == "ended" { finish(message ?? "") }
    }
    func onPlayback(_ state: String?, position: Double, duration: Double) {
        report.playback = state ?? ""
        report.position = position
        report.duration = duration
    }
    func onCodeNeeded(_ kind: String?) {}
    func onVideoWanted(_ codec: String?, width: Int, height: Int, fps: Int, kbps: Int) {}
    func onAudioWanted(_ format: String?) {}
    func onKeyframeWanted() {}
    func onBitrateWanted(_ kbps: Int) {}
    func onViewers(_ count: Int) {}

    /// Only for pictures of the screens in tests.
    func pretend(_ new: Report) { timer?.invalidate(); report = new }
}

/// The TV fetches a file from this app as it plays. iOS stops an app soon after it is left, unless it plays sound, so this plays silence.
final class Awake {
    private let engine = AVAudioEngine()
    private let node = AVAudioPlayerNode()

    func hold() {
        try? AVAudioSession.sharedInstance().setCategory(.playback, options: .mixWithOthers)
        try? AVAudioSession.sharedInstance().setActive(true)
        guard !engine.isRunning, let format = AVAudioFormat(standardFormatWithSampleRate: 44_100, channels: 1),
              let silence = AVAudioPCMBuffer(pcmFormat: format, frameCapacity: 44_100) else { return }
        silence.frameLength = 44_100
        if node.engine == nil { engine.attach(node); engine.connect(node, to: engine.mainMixerNode, format: format) }
        guard (try? engine.start()) != nil else { return }
        node.scheduleBuffer(silence, at: nil, options: .loops)
        node.play()
    }

    func release() {
        guard engine.isRunning else { return }
        node.stop()
        engine.stop()
        try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
    }
}

/// Whether a newer iPhone build is out. Apple lets no app install one itself.
struct Newer: Decodable {
    var build: Int
    var version: String

    static func ask(_ then: @escaping (Newer?, Bool) -> Void) {
        let page = URLRequest(url: URL(string: "https://github.com/rickbesada-netizen/TrickCast/releases/download/latest/update-iphone.json")!,
                              cachePolicy: .reloadIgnoringLocalCacheData, timeoutInterval: 15)
        URLSession.shared.dataTask(with: page) { data, _, _ in
            let newest = data.flatMap { try? JSONDecoder().decode(Newer.self, from: $0) }
            let mine = Int(Bundle.main.infoDictionary?["CFBundleVersion"] as? String ?? "") ?? 0
            DispatchQueue.main.async { then(newest.flatMap { $0.build > mine ? $0 : nil }, newest != nil) }
        }.resume()
    }
}
