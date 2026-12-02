import AppKit
import SwiftUI
import VPNWidgetCore

@main
struct VPNWidgetMain: App {
    @NSApplicationDelegateAdaptor(AppDelegate.self) private var delegate

    var body: some Scene {
        // A menu bar app has no windows; Settings is the smallest scene that
        // satisfies the App protocol without showing anything.
        Settings { EmptyView() }
    }
}

@MainActor
final class StatusModel: ObservableObject {
    @Published private(set) var status: VPNStatus?
    @Published private(set) var ageText = "no data"

    private let store = SnapshotStore()
    private var timer: Timer?

    func start() {
        refresh()
        // The producer writes every 5s. Reading at the same cadence keeps the
        // display current without competing with it.
        timer = Timer.scheduledTimer(withTimeInterval: 5, repeats: true) { [weak self] _ in
            Task { @MainActor in self?.refresh() }
        }
        RunLoop.main.add(timer!, forMode: .common)
    }

    func refresh() {
        status = store.load()
        if let age = store.age() {
            ageText = age < 1.5 ? "updated now" : "updated \(Int(age))s ago"
        } else {
            ageText = "no data"
        }
    }
}

@MainActor
final class AppDelegate: NSObject, NSApplicationDelegate {
    private var statusItem: NSStatusItem!
    private var popover: NSPopover!
    private let model = StatusModel()

    func applicationDidFinishLaunching(_ notification: Notification) {
        // Headless preview: render the popover to a PNG and exit. Used to
        // review the layout without clicking the menu bar.
        if let i = CommandLine.arguments.firstIndex(of: "--render"),
           i + 1 < CommandLine.arguments.count {
            renderPreview(to: CommandLine.arguments[i + 1])
            NSApp.terminate(nil)
            return
        }

        NSApp.setActivationPolicy(.accessory)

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

        model.start()
        updateIcon()

        // Keep the menu bar icon honest even when the popover is closed.
        Timer.scheduledTimer(withTimeInterval: 5, repeats: true) { [weak self] _ in
            Task { @MainActor in self?.updateIcon() }
        }
    }

    private func renderPreview(to path: String) {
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

    @objc private func togglePopover() {
        guard let button = statusItem.button else { return }
        if popover.isShown {
            popover.performClose(nil)
        } else {
            model.refresh()
            popover.show(relativeTo: button.bounds, of: button, preferredEdge: .minY)
            popover.contentViewController?.view.window?.makeKey()
        }
    }

    private func updateIcon() {
        let status = model.status
        let symbol: String
        let color: NSColor
        switch status?.health {
        case .connected:
            symbol = status?.egressLeaking == true ? "shield.slash.fill" : "shield.lefthalf.filled"
            color = status?.egressLeaking == true ? .systemRed : .systemGreen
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

    func applicationWillTerminate(_ notification: Notification) {
        popover?.close()
    }
}
