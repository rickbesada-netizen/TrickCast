import SwiftUI
import UIKit
import WebKit

/// A browser of the TV's own. iOS gives an app a separate screen only on a TV it is mirroring to by AirPlay itself, and only
/// while the app is in front.
final class SecondScreen: NSObject, ObservableObject, WKNavigationDelegate, WKUIDelegate {
    static let shared = SecondScreen()
    static let home = "https://www.youtube.com/"
    @Published private(set) var connected = false
    @Published private(set) var address = home
    @Published private(set) var picture: UIImage?
    private var window: UIWindow?
    private var web: WKWebView?
    private var watch: NSKeyValueObservation?
    private var timer: Timer?

    func attach(_ scene: UIWindowScene) {
        let setup = WKWebViewConfiguration()
        setup.allowsInlineMediaPlayback = true
        setup.mediaTypesRequiringUserActionForPlayback = []
        setup.preferences.isElementFullscreenEnabledIfPossible()
        setup.defaultWebpagePreferences.preferredContentMode = .desktop
        let web = WKWebView(frame: scene.screen.bounds, configuration: setup)
        web.navigationDelegate = self
        web.uiDelegate = self
        web.scrollView.contentInsetAdjustmentBehavior = .never
        let page = UIViewController()
        page.view = web
        let window = UIWindow(windowScene: scene)
        scene.screen.overscanCompensation = .none
        window.rootViewController = page
        window.isHidden = false
        self.window = window
        self.web = web
        watch = web.observe(\.url) { [weak self] web, _ in web.url.map { self?.address = $0.absoluteString } }
        connected = true
        open(Self.home)
    }

    func detach() {
        window?.isHidden = true
        window = nil
        web = nil
        watch = nil
        picture = nil
        connected = false
    }

    /// The small live picture on the phone.
    func show(_ on: Bool) {
        timer?.invalidate()
        timer = on ? .scheduledTimer(withTimeInterval: 0.25, repeats: true) { [weak self] _ in
            guard let web = self?.web else { return }
            let small = WKSnapshotConfiguration()
            small.snapshotWidth = 480
            web.takeSnapshot(with: small) { image, _ in if let image { self?.picture = image } }
        } : nil
    }

    func open(_ typed: String) {
        let text = typed.trimmingCharacters(in: .whitespaces)
        var url: URL?
        if text.hasPrefix("https://") || text.hasPrefix("http://") { url = URL(string: text) }
        else if text.contains("."), !text.contains(" ") { url = URL(string: "https://" + text) }
        if url == nil {
            var search = URLComponents(string: "https://www.google.com/search")!
            search.queryItems = [URLQueryItem(name: "q", value: text)]
            url = search.url
        }
        if let url { web?.load(URLRequest(url: url)) }
    }

    func back() { if web?.canGoBack == true { web?.goBack() } }

    func scroll(by share: CGSize) {
        guard let web else { return }
        run("window.scrollBy(a,b)", [-share.width * web.bounds.width, -share.height * web.bounds.height])
    }

    func tap(at share: CGPoint) {
        guard let web else { return }
        run("""
        var e=document.elementFromPoint(a,b); if(!e) return;
        var o={bubbles:true,cancelable:true,composed:true,view:window,clientX:a,clientY:b,button:0,pointerId:1,isPrimary:true,pointerType:'mouse'};
        e.dispatchEvent(new PointerEvent('pointerdown',o));e.dispatchEvent(new MouseEvent('mousedown',o));
        var f=e.closest('input,textarea,select,[contenteditable],a,button'); if(f&&f.focus) f.focus();
        e.dispatchEvent(new PointerEvent('pointerup',o));e.dispatchEvent(new MouseEvent('mouseup',o));e.click();
        """, [share.x * web.bounds.width, share.y * web.bounds.height])
    }

    func type(_ text: String) {
        run("""
        var e=document.activeElement; if(!e) return;
        if(e.isContentEditable){document.execCommand('selectAll');document.execCommand('insertText',false,a);return}
        if(!('value' in e)) return;
        var kind=e instanceof HTMLTextAreaElement?HTMLTextAreaElement:HTMLInputElement;
        Object.getOwnPropertyDescriptor(kind.prototype,'value').set.call(e,a);
        e.dispatchEvent(new Event('input',{bubbles:true}));e.dispatchEvent(new Event('change',{bubbles:true}));
        """, [text, ""])
    }

    func enter() {
        run("""
        var e=document.activeElement; if(!e) return;
        var o={key:'Enter',code:'Enter',keyCode:13,which:13,bubbles:true,cancelable:true};
        var go=e.dispatchEvent(new KeyboardEvent('keydown',o));
        if(go) go=e.dispatchEvent(new KeyboardEvent('keypress',o));
        e.dispatchEvent(new KeyboardEvent('keyup',o));
        if(go&&e.form) e.form.requestSubmit();
        """, ["", ""])
    }

    private func run(_ script: String, _ given: [Any]) {
        web?.callAsyncJavaScript(script, arguments: ["a": given[0], "b": given[1]], in: nil, in: .page, completionHandler: nil)
    }

    func webView(_ webView: WKWebView, decidePolicyFor action: WKNavigationAction, decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
        decisionHandler(["http", "https", "about", "blob", "data"].contains(action.request.url?.scheme ?? "") ? .allow : .cancel)
    }

    /// The TV has no tabs, so a link that wants a new one opens here.
    func webView(_ webView: WKWebView, createWebViewWith configuration: WKWebViewConfiguration, for action: WKNavigationAction, windowFeatures: WKWindowFeatures) -> WKWebView? {
        webView.load(action.request)
        return nil
    }
}

private extension WKPreferences {
    func isElementFullscreenEnabledIfPossible() { if #available(iOS 15.4, *) { isElementFullscreenEnabled = true } }
}

final class SecondScreenScene: UIResponder, UIWindowSceneDelegate {
    func scene(_ scene: UIScene, willConnectTo session: UISceneSession, options: UIScene.ConnectionOptions) {
        if let scene = scene as? UIWindowScene { SecondScreen.shared.attach(scene) }
    }
    func sceneDidDisconnect(_ scene: UIScene) { SecondScreen.shared.detach() }
}

final class AppDelegate: NSObject, UIApplicationDelegate {
    func application(_ application: UIApplication, configurationForConnecting session: UISceneSession, options: UIScene.ConnectionOptions) -> UISceneConfiguration {
        let setup = UISceneConfiguration(name: nil, sessionRole: session.role)
        if session.role != .windowApplication { setup.delegateClass = SecondScreenScene.self }
        return setup
    }
}

struct SecondScreenPage: View {
    @ObservedObject private var tv = SecondScreen.shared
    @Environment(\.dismiss) private var dismiss
    @State private var typed = SecondScreen.home
    @State private var text = ""
    @State private var before = CGSize.zero

    var body: some View {
        NavigationView {
            ScrollView {
                VStack(alignment: .leading, spacing: 16) {
                    if tv.connected { controls } else { howTo }
                }.padding(20)
            }
            .navigationTitle("Second screen").navigationBarTitleDisplayMode(.inline)
            .toolbar { ToolbarItem(placement: .cancellationAction) { Button("Close") { dismiss() } } }
        }
        .navigationViewStyle(.stack)
        .onAppear { tv.show(true) }
        .onDisappear { tv.show(false) }
        .onChange(of: tv.address) { typed = $0 }
    }

    private var howTo: some View {
        VStack(alignment: .leading, spacing: 14) {
            Text("Give the TV its own browser").font(.title2.bold())
            Text("1. Open Control Centre: swipe down from the top right corner.")
            Text("2. Tap Screen Mirroring and choose your Apple TV or AirPlay TV.")
            Text("3. Come back here. The TV changes to its own full-width page.")
            Text("This uses the iPhone's own AirPlay, so it does not work on a Chromecast. Keep TrickCast open: when you leave it, the TV goes back to showing your phone.")
                .foregroundColor(.secondary)
        }
    }

    @ViewBuilder private var controls: some View {
        GeometryReader { box in
            ZStack {
                Color.black
                if let picture = tv.picture { Image(uiImage: picture).resizable() } else { ProgressView().tint(.white) }
            }
            .contentShape(Rectangle())
            .gesture(DragGesture(minimumDistance: 0)
                .onChanged { move in
                    let step = CGSize(width: move.translation.width - before.width, height: move.translation.height - before.height)
                    if abs(move.translation.width) + abs(move.translation.height) > 8 {
                        tv.scroll(by: CGSize(width: step.width / box.size.width, height: step.height / box.size.height))
                        before = move.translation
                    }
                }
                .onEnded { move in
                    if abs(move.translation.width) + abs(move.translation.height) <= 8 {
                        tv.tap(at: CGPoint(x: move.location.x / box.size.width, y: move.location.y / box.size.height))
                    }
                    before = .zero
                })
            .accessibilityLabel("What the TV shows. Touch it to use the page.")
        }
        .aspectRatio(16 / 9, contentMode: .fit).clipShape(RoundedRectangle(cornerRadius: 10))
        Text("Tap and scroll on the picture. Keep TrickCast open while you use it.").font(.subheadline).foregroundColor(.secondary)
        TextField("Web address or search", text: $typed).textFieldStyle(.roundedBorder).keyboardType(.webSearch)
            .textInputAutocapitalization(.never).disableAutocorrection(true).submitLabel(.go).onSubmit { tv.open(typed) }
        HStack {
            Button("Go") { tv.open(typed) }.buttonStyle(.borderedProminent)
            Button("Back") { tv.back() }.buttonStyle(.bordered)
            Button("YouTube") { tv.open(SecondScreen.home) }.buttonStyle(.bordered)
        }
        TextField("Type on the TV (tap a box in the picture first)", text: $text).textFieldStyle(.roundedBorder)
            .textInputAutocapitalization(.never).disableAutocorrection(true).submitLabel(.send)
            .onChange(of: text) { if !$0.isEmpty { tv.type($0) } }
            .onSubmit { tv.enter(); text = "" }
    }
}
