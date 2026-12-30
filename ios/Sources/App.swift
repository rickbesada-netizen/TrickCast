import SwiftUI
import TrickEngine
import UIKit
import WebKit

@main
struct TrickCastApp: App {
    @UIApplicationDelegateAdaptor(AppDelegate.self) private var delegate
    @StateObject private var studio = Studio()
    @StateObject private var finder = Finder()
    @State private var ended = Notice.kept()
    @Environment(\.scenePhase) private var phase

    var body: some Scene {
        WindowGroup {
            Group {
                if let ended { EndedPage(ended: ended) } else { Home(studio: studio, finder: finder) }
            }
            .tint(Color("Accent"))
            .onChange(of: phase) { phase in
                if phase == .active { wake() }
                if phase == .background { finder.stop(); studio.watch(false) }
            }
            .onAppear { wake() }
        }
    }

    private func wake() {
        Notice.ask { ended = $0; if $0 != nil { studio.stop() } }
        guard ended == nil else { return }
        finder.start()
        studio.watch(true)
        #if DEBUG
        SelfTest.run(studio)
        #endif
    }
}

/// The TV remote: the engine runs it and serves its page to this app only; this shows the page.
struct RemotePage: View {
    @StateObject private var remote = Remote()
    @Environment(\.dismiss) private var dismiss
    @Environment(\.scenePhase) private var phase

    var body: some View {
        VStack(spacing: 0) {
            HStack {
                Button("Close") { dismiss() }
                Spacer()
            }.padding(.horizontal, 20).padding(.vertical, 8)
            if let address = remote.address {
                Page(address: address).id(address).ignoresSafeArea(edges: .bottom)
            } else if let problem = remote.problem {
                Text("The remote could not start: \(problem)").padding().frame(maxHeight: .infinity)
            } else {
                ProgressView().frame(maxHeight: .infinity)
            }
        }
        .onChange(of: phase) { phase in
            // iOS closes an app's connections in the background, so start afresh.
            if phase == .active { remote.start() }
            if phase == .background { remote.stop() }
        }
        .onAppear { remote.start() }
        .onDisappear { remote.stop() }
    }
}

final class Remote: ObservableObject {
    @Published var address: URL?
    @Published var problem: String?
    private var remote: TvremoteRemote?

    func start() {
        guard remote == nil else { return }
        let folder = FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask)[0]
        try? FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
        var error: NSError?
        remote = TvremoteStart(folder.path, "TrickCast on \(UIDevice.current.model)", nil, &error)
        address = remote.flatMap { URL(string: $0.address) }
        problem = remote == nil ? error?.localizedDescription ?? "unknown" : nil
    }

    func stop() {
        remote?.stop()
        remote = nil
    }
}

/// Whether TrickCast is still offered, which its owner decides on the website. Without an answer the last one stands.
struct Notice: Codable, Equatable {
    var state: String
    var message: String
    var link: String

    static func kept() -> Notice? {
        UserDefaults.standard.data(forKey: "ended").flatMap { try? JSONDecoder().decode(Notice.self, from: $0) }
    }

    /// Answers on the main thread with nil while TrickCast goes on, and not at all if the website cannot be reached.
    static func ask(_ then: @escaping (Notice?) -> Void) {
        let page = URLRequest(url: URL(string: "https://trickcast.netlify.app/api/status")!, cachePolicy: .reloadIgnoringLocalCacheData, timeoutInterval: 15)
        URLSession.shared.dataTask(with: page) { data, response, _ in
            guard (response as? HTTPURLResponse)?.statusCode == 200, let data, let answer = try? JSONDecoder().decode(Notice.self, from: data),
                  ["live", "paused", "ended"].contains(answer.state) else { return }
            DispatchQueue.main.async {
                let over = answer.state == "ended"
                if over { UserDefaults.standard.set(data, forKey: "ended") } else { UserDefaults.standard.removeObject(forKey: "ended") }
                then(over ? answer : nil)
            }
        }.resume()
    }
}

struct EndedPage: View {
    let ended: Notice

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            Text("TrickCast has been discontinued").font(.title.bold())
            Text(ended.message.isEmpty ? "It can no longer be used." : ended.message)
            if ended.link.hasPrefix("https://"), let link = URL(string: ended.link) { Link("See what replaces it", destination: link).font(.headline) }
        }
        .padding(28).frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .leading)
    }
}

struct Page: UIViewRepresentable {
    let address: URL

    func makeCoordinator() -> Coordinator { Coordinator(address) }

    func makeUIView(context: Context) -> WKWebView {
        let setup = WKWebViewConfiguration()
        setup.allowsInlineMediaPlayback = true
        setup.mediaTypesRequiringUserActionForPlayback = []
        let web = WKWebView(frame: .zero, configuration: setup)
        web.uiDelegate = context.coordinator
        web.navigationDelegate = context.coordinator
        web.isOpaque = false
        web.backgroundColor = .systemBackground
        web.scrollView.contentInsetAdjustmentBehavior = .never
        web.load(URLRequest(url: address))
        return web
    }

    func updateUIView(_ web: WKWebView, context: Context) {}

    final class Coordinator: NSObject, WKUIDelegate, WKNavigationDelegate {
        private let address: URL
        init(_ address: URL) { self.address = address }

        func webView(_ webView: WKWebView, requestMediaCapturePermissionFor origin: WKSecurityOrigin, initiatedByFrame frame: WKFrameInfo,
                     type: WKMediaCaptureType, decisionHandler: @escaping (WKPermissionDecision) -> Void) {
            decisionHandler(origin.host == address.host && origin.port == address.port && type == .microphone ? .grant : .deny)
        }

        func webView(_ webView: WKWebView, decidePolicyFor action: WKNavigationAction, decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
            let to = action.request.url
            decisionHandler(to?.host == address.host && to?.port == address.port ? .allow : .cancel)
        }
    }
}
