import ReplayKit
import TrickEngine

/// iOS runs this, apart from the app, for as long as the screen is broadcast. It may use only 50 MB.
final class SampleHandler: RPBroadcastSampleHandler {
    private let queue = DispatchQueue(label: "cast", qos: .userInteractive)
    private var server: LinkServer?
    private var caster: Caster?

    override func broadcastStarted(withSetupInfo setupInfo: [String: NSObject]?) {
        TrickcastUseLittleMemory()
        let server = LinkServer(queue: queue) { [weak self] in self?.answer($0) ?? Report() }
        self.server = server
        do { try server.start() } catch { return finish("TrickCast could not start. Try once more.") }
        queue.asyncAfter(deadline: .now() + 20) { [weak self] in
            if let self, self.caster == nil { self.finish("Open TrickCast and choose a screen first.") }
        }
    }

    private func answer(_ command: Command) -> Report {
        if let caster {
            caster.obey(command)
            return caster.report
        }
        guard command.kind == .job, let job = command.job else { return Report(phase: .waiting) }
        let made = Caster(job, queue: queue) { [weak self] reason in self?.finish(reason.isEmpty ? "Mirroring was stopped." : reason) }
        caster = made
        made.start()
        return made.report
    }

    override func processSampleBuffer(_ sample: CMSampleBuffer, with type: RPSampleBufferType) {
        guard CMSampleBufferDataIsReady(sample) else { return }
        // Waiting here makes iOS drop pictures rather than pile them up in memory.
        queue.sync {
            autoreleasepool {
                if type == .video { caster?.show(sample) } else if type == .audioApp { caster?.hear(sample) }
            }
        }
    }

    override func broadcastFinished() { queue.sync { finished = true; caster?.end(""); server?.stop() } }

    private var finished = false
    /// iOS shows the reason; there is no way to end without one.
    private func finish(_ reason: String) {
        guard !finished else { return }
        finished = true
        server?.stop()
        finishBroadcastWithError(NSError(domain: "TrickCast", code: 1, userInfo: [NSLocalizedFailureReasonErrorKey: reason]))
    }
}
