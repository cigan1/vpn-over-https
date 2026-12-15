import AppKit
import SwiftUI
import VPNWidgetCore

// A plain AppKit entry point, not a SwiftUI `App`. A SwiftUI App always
// contributes a Scene, and any Scene gives the app a Settings window (the empty
// "VPN Settings" panel) plus an app menu this app has no use for.
@main
enum Main {
    static func main() {
        if let i = CommandLine.arguments.firstIndex(of: "--render"),
           i + 1 < CommandLine.arguments.count {
            MainActor.assumeIsolated { Preview.render(to: CommandLine.arguments[i + 1]) }
            return
        }
        let app = NSApplication.shared
        let delegate = AppDelegate()
        app.delegate = delegate
        app.setActivationPolicy(.accessory)
        app.run()
    }
}

/// Runs the bundled `vpnctl status` probe. Keeping it out of process means the
/// widget needs no root daemon and no installed helper: `netstat` and `ifconfig`
/// are readable by any user, which is all the probe needs.
struct Probe {
    static var supportDir: URL {
        FileManager.default.homeDirectoryForCurrentUser
            .appendingPathComponent("Library/Application Support/VPNWidget", isDirectory: true)
    }

    func load() -> VPNStatus? {
        // A failed live probe must not resurrect an old verified connection.
        func recentSnapshot() -> VPNStatus? {
            let store = SnapshotStore()
            guard let age = store.age(), (0...15).contains(age) else { return nil }
            return store.load()
        }
        guard let url = Bundle.main.url(forResource: "vpnctl", withExtension: nil) else {
            return recentSnapshot()
        }
        let p = Process()
        p.executableURL = url
        p.arguments = ["status", "--state", Probe.supportDir.path]
        let pipe = Pipe()
        p.standardOutput = pipe
        p.standardError = FileHandle.nullDevice
        do {
            try p.run()
            let data = pipe.fileHandleForReading.readDataToEndOfFile()
            p.waitUntilExit()
            guard p.terminationStatus == 0 else { return nil }
            return try JSONDecoder().decode(VPNStatus.self, from: data)
        } catch {
            return recentSnapshot()
        }
    }
}

@MainActor
final class StatusModel: ObservableObject {
    @Published private(set) var status: VPNStatus?
    @Published private(set) var ageText = "starting"

    /// Called when the tunnel has looked down for long enough that the widget
    /// should remove itself. The widget exists for the tunnel, not the reverse.
    var onTunnelGone: (() -> Void)?

    private let probe = Probe()
    private var timer: Timer?
    private var downStreak = 0
    private var inFlight = false

    /// 6 polls at 5s: long enough to ride out a reconnect, short enough that a
    /// finished session does not leave a stale icon behind.
    private let downPollLimit = 6

    func start() {
        tick()
        timer = Timer.scheduledTimer(withTimeInterval: 5, repeats: true) { [weak self] _ in
            Task { @MainActor in self?.tick() }
        }
        RunLoop.main.add(timer!, forMode: .common)
    }

    func refresh() { tick() }

    /// Collect off the main actor. Running the probe inline blocked the popover
    /// from appearing until every subprocess had returned.
    private func tick() {
        guard !inFlight else { return }
        inFlight = true
        Task.detached(priority: .utility) { [probe] in
            let next = probe.load()
            await MainActor.run { [weak self] in
                guard let self else { return }
                self.inFlight = false
                self.apply(next)
            }
        }
    }

    private func apply(_ next: VPNStatus?) {
        status = next
        ageText = next == nil ? "no data" : "live"

        if next == nil || next!.health == .down {
            downStreak += 1
        } else {
            downStreak = 0
        }
        if downStreak >= downPollLimit {
            onTunnelGone?()
        }
    }
}

@MainActor
final class AppDelegate: NSObject, NSApplicationDelegate {
    private var statusItem: NSStatusItem!
    private var popover: NSPopover!
    private let model = StatusModel()

    func applicationDidFinishLaunching(_ notification: Notification) {
        popover = NSPopover()
        popover.behavior = .transient
        popover.animates = true
        popover.contentViewController = NSHostingController(rootView: MenuView(model: model))

        statusItem = NSStatusBar.system.statusItem(withLength: NSStatusItem.variableLength)
        if let button = statusItem.button {
            button.target = self
            button.action = #selector(togglePopover)
            button.imagePosition = .imageOnly
        }

        model.onTunnelGone = { [weak self] in
            guard let self else { return }
            self.popover?.performClose(nil)
            NSApp.terminate(nil)
        }
        model.start()
        updateIcon()

        Timer.scheduledTimer(withTimeInterval: 5, repeats: true) { [weak self] _ in
            Task { @MainActor in self?.updateIcon() }
        }
    }

    @objc private func togglePopover() {
        guard let button = statusItem.button else { return }
        if popover.isShown {
            popover.performClose(nil)
        } else {
            // Show first with whatever is on screen, then refresh behind it.
            popover.show(relativeTo: button.bounds, of: button, preferredEdge: .minY)
            popover.contentViewController?.view.window?.makeKey()
            model.refresh()
        }
    }

    private func updateIcon() {
        let status = model.status
        let leaking = status?.egressLeaking == true
        let symbol: String
        let color: NSColor
        switch status?.health {
        case .connected:
            symbol = leaking ? "shield.slash.fill" : "shield.lefthalf.filled"
            color = leaking ? .systemRed : .systemGreen
        case .degraded:
            symbol = "shield.slash.fill"
            color = .systemOrange
        case .down, .none:
            symbol = "shield.slash"
            color = .secondaryLabelColor
        }
        let config = NSImage.SymbolConfiguration(pointSize: 15, weight: .semibold)
            .applying(NSImage.SymbolConfiguration(paletteColors: [color]))
        let image = NSImage(systemSymbolName: symbol, accessibilityDescription: "VPN status")?
            .withSymbolConfiguration(config)
        image?.isTemplate = false
        statusItem.button?.image = image
        statusItem.button?.toolTip = status == nil
            ? "VPN status unavailable"
            : "VPN \(status!.health.label) — \(status!.egressIP.isEmpty ? "no egress" : status!.egressIP)"
    }
}

/// Headless preview used for layout review; renders the panel to a PNG.
@MainActor
enum Preview {
    static func render(to path: String) {
        let model = StatusModel()
        model.refresh()
        let renderer = ImageRenderer(content: MenuView(model: model).frame(width: 420))
        renderer.scale = 2
        guard let image = renderer.nsImage,
              let tiff = image.tiffRepresentation,
              let rep = NSBitmapImageRep(data: tiff),
              let png = rep.representation(using: .png, properties: [:]) else {
            FileHandle.standardError.write(Data("render failed\n".utf8))
            return
        }
        try? png.write(to: URL(fileURLWithPath: path))
    }
}
