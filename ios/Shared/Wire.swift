import Foundation
import Network

enum Kind: String, Codable, CaseIterable {
    case cast, airplay, browser
    var label: String { ["cast": "Chromecast", "airplay": "AirPlay", "browser": "Browser"][rawValue]! }
}

/// One way to reach one TV. A TV with both Cast and AirPlay appears once for each.
struct Device: Codable, Identifiable, Equatable {
    var kind: Kind
    var name: String
    var host: String
    var port: Int
    var key = ""
    var model = ""
    var id: String { "\(kind.rawValue)/\(key.isEmpty ? "\(host):\(port)" : key)" }
    static let browser = Device(kind: .browser, name: "Any web browser", host: "", port: 0)
}

struct Settings: Codable, Equatable {
    var fullHD = true, fill = false, sound = true, smooth = false, olderSound = false

    static func load() -> Settings {
        UserDefaults.standard.data(forKey: "settings").flatMap { try? JSONDecoder().decode(Settings.self, from: $0) } ?? Settings()
    }
    func save() { UserDefaults.standard.set(try? JSONEncoder().encode(self), forKey: "settings") }
}

/// What the broadcast is to do.
struct Job: Codable {
    var device: Device
    var settings: Settings
    var phone: String
    var forgetPairings = false
}

/// What the broadcast is doing.
struct Report: Codable, Equatable {
    enum Phase: String, Codable { case idle, waiting, connecting, live }
    var phase = Phase.idle
    var device: Device?
    var media: String?
    var note = ""
    /// "pin" or "password" while the TV waits for one.
    var codeNeeded: String?
    var address = "", browserCode = ""
    var viewers = 0
    var picture = ""
    var filling = false, sound = false
    var playback = ""
    var position = 0.0, duration = 0.0
}

struct Command: Codable {
    enum Kind: String, Codable { case status, job, code, volume, fill, stop }
    var kind: Kind
    var token: String
    var job: Job?
    var text: String?
    var value: Double?
}

/// The app and the broadcast are two programs. Sharing a folder needs a permission that is lost when an app is signed by
/// whoever installs it, so they talk over the phone's own loopback address: one line of JSON each way.
enum Wire {
    static let port = NWEndpoint.Port(rawValue: 47_613)!

    static func readLine(_ from: NWConnection, _ so: Data = Data(), then: @escaping (Data?) -> Void) {
        from.receive(minimumIncompleteLength: 1, maximumLength: 65_536) { data, _, done, error in
            let all = so + (data ?? Data())
            if let end = all.firstIndex(of: 10) { then(all.prefix(upTo: end)) }
            else if done || error != nil || all.count > 65_536 { then(nil) }
            else { readLine(from, all, then: then) }
        }
    }

    /// Asks the broadcast; answers on the main thread, with nil when none is running.
    static func send(_ command: Command, then: @escaping (Report?) -> Void) {
        let line = NWConnection(host: "127.0.0.1", port: port, using: .tcp)
        var answered = false
        let finish = { (report: Report?) in
            DispatchQueue.main.async {
                guard !answered else { return }
                answered = true
                line.cancel()
                then(report)
            }
        }
        line.stateUpdateHandler = { state in
            switch state {
            case .ready:
                line.send(content: (try? JSONEncoder().encode(command)).map { $0 + [10] }, completion: .contentProcessed { _ in })
                readLine(line) { finish($0.flatMap { try? JSONDecoder().decode(Report.self, from: $0) }) }
            case .waiting, .failed, .cancelled: finish(nil)
            default: break
            }
        }
        line.start(queue: .global())
        DispatchQueue.main.asyncAfter(deadline: .now() + 2) { finish(nil) }
    }
}

/// The broadcast's end. The first app to bring a job sets the token; nobody else is answered after that.
final class WireServer {
    private var listener: NWListener?
    private let queue: DispatchQueue
    private let answer: (Command) -> Report
    private var token: String?

    init(queue: DispatchQueue, answer: @escaping (Command) -> Report) {
        self.queue = queue
        self.answer = answer
    }

    func start() throws {
        let setup = NWParameters.tcp
        setup.allowLocalEndpointReuse = true
        setup.requiredLocalEndpoint = .hostPort(host: "127.0.0.1", port: Wire.port)
        let made = try NWListener(using: setup)
        made.newConnectionHandler = { [weak self] line in
            guard let self else { return line.cancel() }
            line.start(queue: self.queue)
            Wire.readLine(line) { data in
                guard let command = data.flatMap({ try? JSONDecoder().decode(Command.self, from: $0) }),
                      self.token == nil || self.token == command.token else { return line.cancel() }
                if command.kind == .job { self.token = command.token }
                let reply = (try? JSONEncoder().encode(self.answer(command))) ?? Data()
                line.send(content: reply + [10], completion: .contentProcessed { _ in line.cancel() })
            }
        }
        made.start(queue: queue)
        listener = made
    }

    func stop() { listener?.cancel(); listener = nil }
}

/// The address other devices on the Wi-Fi can open.
func wifiAddress() -> String? {
    var first: UnsafeMutablePointer<ifaddrs>?
    guard getifaddrs(&first) == 0 else { return nil }
    defer { freeifaddrs(first) }
    var found: [String: String] = [:]
    for one in sequence(first: first, next: { $0?.pointee.ifa_next }) {
        guard let card = one?.pointee, let address = card.ifa_addr, address.pointee.sa_family == UInt8(AF_INET),
              card.ifa_flags & UInt32(IFF_UP) != 0, card.ifa_flags & UInt32(IFF_LOOPBACK) == 0 else { continue }
        var text = [CChar](repeating: 0, count: Int(NI_MAXHOST))
        if getnameinfo(address, socklen_t(MemoryLayout<sockaddr_in>.size), &text, socklen_t(text.count), nil, 0, NI_NUMERICHOST) == 0 {
            found[String(cString: card.ifa_name)] = String(cString: text)
        }
    }
    return found["en0"] ?? found["bridge100"] ?? found.first { $0.key.hasPrefix("en") }?.value
}
