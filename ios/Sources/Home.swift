import PhotosUI
import ReplayKit
import SwiftUI
import UniformTypeIdentifiers

private let amber = Color(red: 1, green: 0.698, blue: 0.141)
extension Color {
    /// The amber of the Android app, dark enough to read on white.
    static let accent = Color(UIColor { $0.userInterfaceStyle == .dark ? UIColor(red: 1, green: 0.698, blue: 0.141, alpha: 1) : UIColor(red: 0.478, green: 0.322, blue: 0, alpha: 1) })
}

private let ink = Color(red: 0.102, green: 0.071, blue: 0)

struct Home: View {
    @ObservedObject var studio: Studio
    @ObservedObject var finder: Finder
    @State private var chosen: Device?
    @State private var page: Place?
    @State private var after: (() -> Void)?
    @State private var newer: Newer?

    enum Place: String, Identifiable { case remote, settings, second, add; var id: String { rawValue } }

    var body: some View {
        NavigationView {
            List {
                if !studio.error.isEmpty {
                    HStack {
                        Text(studio.error).foregroundColor(.red)
                        Spacer()
                        Button("Dismiss") { studio.error = "" }.buttonStyle(.borderless)
                    }
                }
                if studio.report.phase == .connecting || studio.report.phase == .live {
                    NowCasting(studio: studio, report: studio.report).listRowInsets(EdgeInsets()).listRowBackground(Color.clear)
                } else if let newer {
                    Text("Version \(newer.version) is out. Install it from your computer, the way you installed this one.")
                }
                Row("TV remote", "Control a TV from this phone, without its own remote") { page = .remote }
                Section {
                    if finder.devices.isEmpty {
                        Text(finder.searching ? "Looking for Chromecast, Apple TV and AirPlay screens…"
                            : "Nothing found yet. Check that the TV is on, that the phone is on the same Wi-Fi, and that TrickCast is allowed in Settings, Privacy & Security, Local Network.")
                            .foregroundColor(.secondary)
                    }
                    ForEach(finder.devices) { device in
                        Row(device.name, [device.kind.label, device.model].filter { !$0.isEmpty }.joined(separator: "  ·  ")) { chosen = device }
                    }
                } header: {
                    HStack {
                        Text("Screens nearby")
                        Spacer()
                        if finder.searching { ProgressView().accessibilityLabel("Searching") } else { Button("Search again") { finder.restart() }.font(.subheadline) }
                    }.textCase(nil)
                }
                Section {
                    Row("Any web browser", "Fire TV, consoles, laptops: open an address and type a code") { studio.wanted = .browser }
                    Row("Second screen", "Give an Apple TV or AirPlay TV its own browser") { page = .second }
                    Row("Add by IP address", "For a TV that does not show up") { page = .add }
                } header: { Text("Other ways").textCase(nil) }
            }
            .navigationTitle("TrickCast")
            .toolbar { ToolbarItem(placement: .primaryAction) { Button("Settings") { page = .settings } } }
        }
        .navigationViewStyle(.stack)
        .sheet(item: $chosen, onDismiss: { after?(); after = nil }) { device in
            DeviceSheet(device: device, studio: studio) { next in after = next; chosen = nil } onSecond: { after = { page = .second }; chosen = nil }
        }
        .sheet(item: $studio.wanted) { StartSheet(device: $0) }
        .sheet(item: Binding(get: { page == .remote ? nil : page }, set: { page = $0 }), onDismiss: { after?(); after = nil }) { page in
            switch page {
            case .settings: SettingsPage(studio: studio)
            case .second: SecondScreenPage()
            default: AddPage { device in after = { chosen = device }; self.page = nil }
            }
        }
        .fullScreenCover(isPresented: Binding(get: { page == .remote }, set: { if !$0 { page = nil } })) { RemotePage() }
        .background(CodeAsker(kind: studio.report.codeNeeded, tv: studio.report.device?.name ?? "the TV") { studio.answer(code: $0) })
        .onAppear {
            Newer.ask { found, _ in newer = found }
            #if DEBUG
            if let index = CommandLine.arguments.firstIndex(of: "-page"), index + 1 < CommandLine.arguments.count {
                let tv = Device(kind: .cast, name: "Living room TV", host: "192.168.1.50", port: 8009, key: "x", model: "Chromecast")
                DispatchQueue.main.asyncAfter(deadline: .now() + 2) {
                    switch CommandLine.arguments[index + 1] {
                    case "device": chosen = tv
                    case "start": studio.wanted = tv
                    case "live": studio.pretend(Report(phase: .live, device: tv, picture: "1080p", filling: true, sound: true))
                    default: page = Place(rawValue: CommandLine.arguments[index + 1])
                    }
                }
            }
            #endif
        }
    }
}

private struct Row: View {
    let title: String, detail: String, action: () -> Void
    init(_ title: String, _ detail: String, action: @escaping () -> Void) { self.title = title; self.detail = detail; self.action = action }

    var body: some View {
        Button(action: action) {
            VStack(alignment: .leading, spacing: 3) {
                Text(title).font(.body.weight(.medium)).foregroundColor(.primary)
                if !detail.isEmpty { Text(detail).font(.subheadline).foregroundColor(.secondary) }
            }.padding(.vertical, 5).frame(maxWidth: .infinity, alignment: .leading).contentShape(Rectangle())
        }
    }
}

/// The amber card: the one thing on screen that says "you are on air".
private struct NowCasting: View {
    @ObservedObject var studio: Studio
    let report: Report
    @State private var volume = 0.5
    @State private var dragged: Double?

    private var live: Bool { report.phase == .live }
    private var mirroring: Bool { report.media == nil }

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            Text(!live ? "Connecting to" : report.device?.kind == .browser ? "Open this on the other screen" : mirroring ? "Your screen is on" : "Playing on").font(.subheadline)
            if !report.address.isEmpty {
                Text(report.address).font(.system(.title3, design: .monospaced).bold()).textSelection(.enabled)
                Text("Then type this code").font(.subheadline)
                Text(report.browserCode).font(.system(size: 34, weight: .semibold, design: .monospaced)).kerning(4)
                Text(report.viewers == 0 ? "Nobody is watching yet" : report.viewers == 1 ? "1 screen is watching" : "\(report.viewers) screens are watching").font(.subheadline)
            } else {
                Text(report.device?.name ?? "").font(.title2.weight(.semibold))
            }
            if let media = report.media { Text(studio.preparing ? "Getting \(media) ready…" : media).lineLimit(2) }
            if live, mirroring, report.address.isEmpty { Text([report.picture, report.sound ? "with sound" : "no sound"].filter { !$0.isEmpty }.joined(separator: ", ")).font(.subheadline) }
            if !report.note.isEmpty { Text(report.note).font(.subheadline) }
            if !live { ProgressView().progressViewStyle(.linear) }
            if live, mirroring {
                Toggle(isOn: Binding(get: { report.filling }, set: { studio.fill($0) })) {
                    VStack(alignment: .leading) {
                        Text("Fill the TV").fontWeight(.semibold)
                        Text("Trims the black edges of a full-screen video. Other apps held sideways lose their edges.").font(.subheadline)
                    }
                }.tint(ink)
            }
            if live, !mirroring, report.duration > 0 {
                Slider(value: Binding(get: { min(dragged ?? report.position, report.duration) }, set: { dragged = $0 }), in: 0...report.duration) { editing in
                    if !editing, let to = dragged { studio.seek(to); dragged = nil }
                }.tint(ink).accessibilityLabel("Position")
                HStack { Text(clock(dragged ?? report.position)); Spacer(); Text(clock(report.duration)) }.font(.caption)
            }
            if live, report.device?.kind != .browser {
                Text("TV volume").font(.subheadline)
                Slider(value: $volume, in: 0...1) { if !$0 { studio.volume(volume) } }.tint(ink).accessibilityLabel("TV volume")
            }
            HStack(spacing: 10) {
                Button(live ? "Stop" : "Cancel") { studio.stop() }.padding(.horizontal, 22).padding(.vertical, 11)
                    .background(live ? ink : Color.accent).foregroundColor(live ? amber : Color(.systemBackground)).clipShape(Capsule())
                if live, !mirroring {
                    let paused = report.playback == "PAUSED"
                    Button(paused ? "Play" : "Pause") { paused ? studio.resume() : studio.pause() }.padding(.horizontal, 22).padding(.vertical, 11)
                        .overlay(Capsule().stroke(ink))
                }
            }.buttonStyle(.plain).font(.body.weight(.semibold)).padding(.top, 6)
        }
        .padding(20).frame(maxWidth: .infinity, alignment: .leading)
        .foregroundColor(live ? ink : .primary)
        .background(live ? amber : Color(.secondarySystemGroupedBackground))
        .clipShape(RoundedRectangle(cornerRadius: 20))
    }

    private func clock(_ seconds: Double) -> String {
        let s = Int(seconds)
        return s >= 3600 ? String(format: "%d:%02d:%02d", s / 3600, s / 60 % 60, s % 60) : String(format: "%d:%02d", s / 60, s % 60)
    }
}

private struct WideButton: ButtonStyle {
    let main: Bool
    func makeBody(configuration: Configuration) -> some View {
        configuration.label.font(.body.weight(.semibold)).frame(maxWidth: .infinity, minHeight: 52)
            .background(main ? Color.accent : Color(.secondarySystemFill)).foregroundColor(main ? Color(.systemBackground) : .primary)
            .clipShape(RoundedRectangle(cornerRadius: 26)).opacity(configuration.isPressed ? 0.7 : 1)
    }
}

private struct DeviceSheet: View {
    let device: Device
    @ObservedObject var studio: Studio
    /// Closes this first, then does it.
    let leave: (@escaping () -> Void) -> Void
    let onSecond: () -> Void
    @State private var picking: Picking?
    @State private var link = ""
    @State private var linking = false

    enum Picking: String, Identifiable { case photos, files; var id: String { rawValue } }
    private var usable: Bool { link.hasPrefix("http://") || link.hasPrefix("https://") }

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 10) {
                Text(device.name).font(.title2.bold())
                Text("\(device.kind.label), \(device.host)").foregroundColor(.secondary).padding(.bottom, 10)
                Button("Mirror my screen") { leave { studio.wanted = device } }.buttonStyle(WideButton(main: true))
                if device.kind == .cast {
                    Button("Play a photo or video") { picking = .photos }.buttonStyle(WideButton(main: false))
                    Button("Play a file or song") { picking = .files }.buttonStyle(WideButton(main: false))
                    if linking {
                        TextField("Link to a video file or .m3u8", text: $link).textFieldStyle(.roundedBorder).keyboardType(.URL)
                            .textInputAutocapitalization(.never).disableAutocorrection(true).padding(.top, 8)
                        Button("Play link") { let to = link.trimmingCharacters(in: .whitespaces); leave { studio.play(link: to, on: device) } }
                            .buttonStyle(WideButton(main: false)).disabled(!usable)
                    } else {
                        Button("Play a direct video link") { linking = true }.frame(maxWidth: .infinity, minHeight: 48)
                    }
                } else {
                    Button("Use as a second screen", action: onSecond).buttonStyle(WideButton(main: false))
                    Text("To show a video or photo here, mirror your screen and open it full screen.").foregroundColor(.secondary)
                }
            }.padding(24)
        }
        .sheet(item: $picking) { from in
            let done = { (file: URL?) in
                picking = nil
                if let file { leave { studio.play(file: file, on: device) } }
            }
            if from == .photos { PhotoPicker(done: done).ignoresSafeArea() } else { FilePicker(done: done).ignoresSafeArea() }
        }
    }
}

/// A copy that this app may keep while it plays.
private func keep(_ file: URL) -> URL? {
    let folder = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    let copy = folder.appendingPathComponent(file.lastPathComponent)
    do {
        try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
        try FileManager.default.copyItem(at: file, to: copy)
        return copy
    } catch { return nil }
}

private struct PhotoPicker: UIViewControllerRepresentable {
    let done: (URL?) -> Void

    func makeUIViewController(context: Context) -> PHPickerViewController {
        var setup = PHPickerConfiguration()
        setup.filter = .any(of: [.images, .videos])
        setup.preferredAssetRepresentationMode = .compatible // JPEG and H.264, which every Chromecast plays
        let picker = PHPickerViewController(configuration: setup)
        picker.delegate = context.coordinator
        return picker
    }
    func updateUIViewController(_ controller: PHPickerViewController, context: Context) {}
    func makeCoordinator() -> Coordinator { Coordinator(done) }

    final class Coordinator: NSObject, PHPickerViewControllerDelegate {
        private let done: (URL?) -> Void
        init(_ done: @escaping (URL?) -> Void) { self.done = done }
        func picker(_ picker: PHPickerViewController, didFinishPicking results: [PHPickerResult]) {
            guard let item = results.first?.itemProvider else { return done(nil) }
            let type = [UTType.movie, .image].first { item.hasItemConformingToTypeIdentifier($0.identifier) } ?? .image
            let wait = UIActivityIndicatorView(style: .large)
            wait.center = picker.view.center
            wait.startAnimating()
            picker.view.addSubview(wait)
            item.loadFileRepresentation(forTypeIdentifier: type.identifier) { file, _ in
                let copy = file.flatMap(keep) // it is gone when this returns
                DispatchQueue.main.async { self.done(copy) }
            }
        }
    }
}

private struct FilePicker: UIViewControllerRepresentable {
    let done: (URL?) -> Void

    func makeUIViewController(context: Context) -> UIDocumentPickerViewController {
        let picker = UIDocumentPickerViewController(forOpeningContentTypes: [.movie, .audio, .image], asCopy: true)
        picker.delegate = context.coordinator
        return picker
    }
    func updateUIViewController(_ controller: UIDocumentPickerViewController, context: Context) {}
    func makeCoordinator() -> Coordinator { Coordinator(done) }

    final class Coordinator: NSObject, UIDocumentPickerDelegate {
        private let done: (URL?) -> Void
        init(_ done: @escaping (URL?) -> Void) { self.done = done }
        func documentPicker(_ controller: UIDocumentPickerViewController, didPickDocumentsAt urls: [URL]) { done(urls.first.flatMap(keep)) }
        func documentPickerWasCancelled(_ controller: UIDocumentPickerViewController) { done(nil) }
    }
}

/// iOS lets only its own button start a broadcast, so that button lies, unseen, over ours.
private struct StartSheet: View {
    let device: Device
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            Text(device.kind == .browser ? "Show your screen in a browser" : "Mirror to \(device.name)").font(.title2.bold())
            Text("1. Tap the button below.")
            Text("2. Tap Start Broadcast.")
            Text("3. Tap outside that box to come back here.")
            Text("Your whole screen is shown, notifications too. Apps such as Netflix show as black. To stop, tap Stop here or the red mark at the top of the screen.")
                .foregroundColor(.secondary)
            ZStack {
                Text("Choose TrickCast and start").font(.body.weight(.semibold)).frame(maxWidth: .infinity, minHeight: 56)
                    .background(Color.accent).foregroundColor(Color(.systemBackground)).clipShape(RoundedRectangle(cornerRadius: 28)).accessibilityHidden(true)
                BroadcastButton().frame(maxWidth: .infinity).frame(height: 56)
            }.padding(.top, 8)
            Button("Cancel") { dismiss() }.frame(maxWidth: .infinity, minHeight: 44)
            Spacer()
        }.padding(24)
    }
}

private struct BroadcastButton: UIViewRepresentable {
    func makeUIView(context: Context) -> RPSystemBroadcastPickerView {
        let view = Wide(frame: CGRect(x: 0, y: 0, width: 300, height: 56))
        // Its name changes when the app is signed by whoever installs it.
        let parts = Bundle.main.builtInPlugInsURL.flatMap { try? FileManager.default.contentsOfDirectory(at: $0, includingPropertiesForKeys: nil) } ?? []
        view.preferredExtension = parts.first { $0.pathExtension == "appex" }.flatMap { Bundle(url: $0)?.bundleIdentifier }
        view.showsMicrophoneButton = false
        return view
    }
    func updateUIView(_ view: RPSystemBroadcastPickerView, context: Context) {}

    private final class Wide: RPSystemBroadcastPickerView {
        override func layoutSubviews() {
            super.layoutSubviews()
            for case let button as UIButton in subviews {
                button.frame = bounds
                button.setImage(nil, for: .normal)
                button.imageView?.alpha = 0
                button.accessibilityLabel = "Choose TrickCast and start"
            }
        }
    }
}

/// SwiftUI's own alert has no text box before iOS 16.
private struct CodeAsker: UIViewControllerRepresentable {
    let kind: String?
    let tv: String
    let done: (String) -> Void

    func makeUIViewController(context: Context) -> UIViewController { UIViewController() }
    func makeCoordinator() -> Coordinator { Coordinator() }
    final class Coordinator { var shown: UIAlertController? }

    func updateUIViewController(_ here: UIViewController, context: Context) {
        let state = context.coordinator
        guard let kind else {
            state.shown?.dismiss(animated: true)
            state.shown = nil
            return
        }
        guard state.shown == nil else { return }
        let pin = kind == "pin"
        let alert = UIAlertController(title: pin ? "Type the code on \(tv)" : "Password for \(tv)",
            message: pin ? "You only need to do this once for this TV." : "This is the AirPlay password set on the TV.", preferredStyle: .alert)
        alert.addTextField { box in
            box.keyboardType = pin ? .numberPad : .default
            box.isSecureTextEntry = !pin
        }
        let answer = { (text: String) in state.shown = nil; done(text) }
        alert.addAction(UIAlertAction(title: "Cancel", style: .cancel) { _ in answer("") })
        alert.addAction(UIAlertAction(title: "Connect", style: .default) { _ in answer(alert.textFields?.first?.text ?? "") })
        state.shown = alert
        DispatchQueue.main.async {
            guard state.shown === alert else { return } // answered already
            var top = here.view.window?.rootViewController
            while let next = top?.presentedViewController, !next.isBeingDismissed { top = next }
            if let top { top.present(alert, animated: true) } else { state.shown = nil }
        }
    }
}

private struct AddPage: View {
    let onAdd: (Device) -> Void
    @State private var address = ""
    @State private var kind = Kind.cast

    private var device: Device? {
        let parts = address.trimmingCharacters(in: .whitespaces).split(separator: ":", omittingEmptySubsequences: false)
        guard let host = parts.first, parts.count < 3 else { return nil }
        let numbers = host.split(separator: ".", omittingEmptySubsequences: false)
        guard numbers.count == 4, numbers.allSatisfy({ UInt8($0) != nil }) else { return nil }
        let port = parts.count == 2 ? Int(parts[1]) ?? 0 : kind == .cast ? 8009 : 7000
        return (1...65_535).contains(port) ? Device(kind: kind, name: String(host), host: String(host), port: port) : nil
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            Text("Add by IP address").font(.title2.bold())
            Text("The TV shows its address in its network settings.")
            TextField("Address, like 192.168.1.50", text: $address).textFieldStyle(.roundedBorder).keyboardType(.numbersAndPunctuation).disableAutocorrection(true)
            Picker("Kind", selection: $kind) { ForEach([Kind.cast, .airplay], id: \.self) { Text($0.label) } }.pickerStyle(.segmented)
            Button("Continue") { device.map(onAdd) }.buttonStyle(WideButton(main: true)).disabled(device == nil).opacity(device == nil ? 0.4 : 1)
            Spacer()
        }.padding(24)
    }
}

private struct SettingsPage: View {
    @ObservedObject var studio: Studio
    @Environment(\.dismiss) private var dismiss
    @State private var forgotten = false
    @State private var news = ""

    var body: some View {
        NavigationView {
            Form {
                Section {
                    line("Full HD picture", "1080p. Turn off for 720p on weak Wi-Fi.", $studio.settings.fullHD)
                    line("Fill the TV", "Trims the black edges of a full-screen video held sideways. You can also change it while mirroring.",
                         Binding(get: { studio.settings.fill }, set: { studio.fill($0) }))
                    line("Send sound", "Some apps, such as Netflix and Spotify, do not allow it.", $studio.settings.sound)
                    line("Smoother motion", "60 frames a second. Uses more battery and Wi-Fi.", $studio.settings.smooth)
                    line("Other Apple TV sound", "Try this if an Apple TV shows the picture but plays no sound.", $studio.settings.olderSound)
                } footer: { Text("Changes apply the next time you connect.") }
                Section {
                    Button(forgotten ? "AirPlay pairings are forgotten the next time you mirror" : "Forget AirPlay pairings") {
                        UserDefaults.standard.set(true, forKey: "forget")
                        forgotten = true
                    }.disabled(forgotten)
                    Button("Check for updates") {
                        news = "Checking…"
                        Newer.ask { found, reached in
                            news = found.map { "Version \($0.version) is out. Install it from your computer, the way you installed this one." }
                                ?? (reached ? "You have the newest version." : "Could not check. Try again later.")
                        }
                    }
                    if !news.isEmpty { Text(news).foregroundColor(.secondary) }
                } footer: {
                    Text("Version \(Bundle.main.infoDictionary?["CFBundleShortVersionString"] as? String ?? ""). Free software under the GPL; AirPlay support comes from the doubletake project.")
                }
            }
            .navigationTitle("Settings").navigationBarTitleDisplayMode(.inline)
            .toolbar { ToolbarItem(placement: .confirmationAction) { Button("Done") { dismiss() } } }
        }.navigationViewStyle(.stack)
    }

    private func line(_ title: String, _ detail: String, _ on: Binding<Bool>) -> some View {
        Toggle(isOn: on) {
            VStack(alignment: .leading) {
                Text(title)
                Text(detail).font(.subheadline).foregroundColor(.secondary)
            }
        }
    }
}
