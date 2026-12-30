import Foundation

/// Finds Chromecast and AirPlay screens while the app is open. All on the main thread.
final class Finder: NSObject, ObservableObject, NetServiceBrowserDelegate, NetServiceDelegate {
    @Published private(set) var devices: [Device] = []
    @Published private(set) var searching = false
    private var browsers: [NetServiceBrowser] = []
    private var services: [NetService] = [] // kept while they are being asked for their address
    private var found: [String: Device] = [:]
    private var searches = 0

    func start() {
        guard browsers.isEmpty else { return }
        for type in ["_googlecast._tcp.", "_airplay._tcp."] {
            let browser = NetServiceBrowser()
            browser.delegate = self
            browser.searchForServices(ofType: type, inDomain: "local.")
            browsers.append(browser)
        }
        searches += 1
        let mine = searches
        searching = true
        DispatchQueue.main.asyncAfter(deadline: .now() + 8) { if mine == self.searches { self.searching = false } }
    }

    func stop() {
        browsers.forEach { $0.stop() }
        browsers = []
        services.forEach { $0.stop() }
        services = []
    }

    func restart() {
        stop()
        found = [:]
        publish()
        start()
    }

    private func publish() {
        devices = found.values.sorted { ($0.name.lowercased(), $0.kind.rawValue) < ($1.name.lowercased(), $1.kind.rawValue) }
    }

    func netServiceBrowser(_ browser: NetServiceBrowser, didFind service: NetService, moreComing: Bool) {
        services.append(service)
        service.delegate = self
        service.resolve(withTimeout: 10)
    }

    func netServiceBrowser(_ browser: NetServiceBrowser, didRemove service: NetService, moreComing: Bool) {
        found[service.type + service.name] = nil
        services.removeAll { $0 == service }
        publish()
    }

    func netServiceDidResolveAddress(_ service: NetService) {
        guard let device = describe(service) else { return }
        found[service.type + service.name] = device
        publish()
    }

    private func describe(_ service: NetService) -> Device? {
        let host = service.addresses?.compactMap { data -> String? in
            data.withUnsafeBytes { raw -> String? in
                guard let address = raw.baseAddress?.assumingMemoryBound(to: sockaddr.self), address.pointee.sa_family == UInt8(AF_INET) else { return nil }
                var text = [CChar](repeating: 0, count: Int(NI_MAXHOST))
                return getnameinfo(address, socklen_t(data.count), &text, socklen_t(text.count), nil, 0, NI_NUMERICHOST) == 0 ? String(cString: text) : nil
            }
        }.first
        guard let host, service.port > 0 else { return nil }
        let notes = service.txtRecordData().map(NetService.dictionary(fromTXTRecord:)) ?? [:]
        func text(_ key: String) -> String { notes[key].flatMap { String(data: $0, encoding: .utf8) } ?? "" }
        if service.type.hasPrefix("_googlecast") {
            if let abilities = Int(text("ca")), abilities & 1 == 0 { return nil } // a speaker
            return Device(kind: .cast, name: text("fn").isEmpty ? service.name : text("fn"), host: host, port: service.port, key: text("id"), model: text("md"))
        }
        if text("model").hasPrefix("AudioAccessory") { return nil } // a HomePod
        let low = text("features").split(separator: ",").first.map { $0.replacingOccurrences(of: "0x", with: "") } ?? ""
        if let features = UInt64(low, radix: 16), features >> 7 & 1 == 0 { return nil } // no screen mirroring
        return Device(kind: .airplay, name: service.name, host: host, port: service.port, key: text("deviceid"), model: text("model"))
    }
}
