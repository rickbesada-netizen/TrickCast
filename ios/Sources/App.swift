import SwiftUI
import Tvremote
import UIKit
import WebKit

/// The TV remote: the engine runs it and serves its page to this app only; this shows the page.
@main
struct TrickCastApp: App {
    @StateObject private var engine = Engine()
    @Environment(\.scenePhase) private var phase

    var body: some Scene {
        WindowGroup {
            Group {
                if let address = engine.address {
                    Page(address: address).id(address).ignoresSafeArea()
                } else if let problem = engine.problem {
                    Text("The remote could not start: \(problem)").padding()
                } else {
                    ProgressView()
                }
            }
            .onChange(of: phase) { phase in
                // iOS closes an app's connections in the background, so start afresh.
                if phase == .active { engine.start() }
                if phase == .background { engine.stop() }
            }
            .onAppear { engine.start() }
        }
    }
}

final class Engine: ObservableObject {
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
