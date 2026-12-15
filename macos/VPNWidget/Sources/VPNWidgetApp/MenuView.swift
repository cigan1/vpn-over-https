import SwiftUI
import VPNWidgetCore

private enum Palette {
    static let bg = Color(red: 0.055, green: 0.063, blue: 0.082)
    static let card = Color(red: 0.082, green: 0.094, blue: 0.125)
    static let stroke = Color.white.opacity(0.06)
    static let text = Color(red: 0.93, green: 0.94, blue: 0.96)
    static let dim = Color(red: 0.55, green: 0.58, blue: 0.64)
    static let teal = Color(red: 0.20, green: 0.80, blue: 0.78)
    static let green = Color(red: 0.35, green: 0.86, blue: 0.52)
    static let amber = Color(red: 0.96, green: 0.75, blue: 0.30)
    static let red = Color(red: 0.95, green: 0.38, blue: 0.38)
    static let blue = Color(red: 0.42, green: 0.62, blue: 0.98)
}

struct MenuView: View {
    @ObservedObject var model: StatusModel
    @State private var spin = false

    private var status: VPNStatus? { model.status }

    private var healthColor: Color {
        switch status?.health {
        case .connected: status?.egressLeaking == true ? Palette.red : Palette.green
        case .degraded: Palette.amber
        default: Palette.dim
        }
    }

    var body: some View {
        VStack(spacing: 0) {
            header
            Rectangle().fill(Palette.stroke).frame(height: 1)
            VStack(spacing: 10) {
                tunnelCard
                trafficCard
                egressCard
                protectionCard
                if let error = status?.lastError, !error.isEmpty {
                    Text(error)
                        .font(.system(size: 11, design: .monospaced))
                        .foregroundStyle(Palette.red)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(.horizontal, 4)
                }
            }
            .padding(16)
            Rectangle().fill(Palette.stroke).frame(height: 1)
            footer
        }
        .frame(width: 420)
        .background(Palette.bg)
        .preferredColorScheme(.dark)
    }

    private var header: some View {
        HStack(spacing: 12) {
            ZStack {
                Circle().fill(Palette.teal.opacity(0.16)).frame(width: 38, height: 38)
                Image(systemName: "lock.shield.fill")
                    .font(.system(size: 17, weight: .semibold))
                    .foregroundStyle(Palette.teal)
            }
            VStack(alignment: .leading, spacing: 2) {
                Text("VPN OVER HTTPS")
                    .font(.system(size: 15, weight: .bold))
                    .foregroundStyle(Palette.text)
                Text(status?.endpoint.isEmpty == false ? status!.endpoint : "endpoint not configured")
                    .font(.system(size: 11))
                    .foregroundStyle(Palette.dim)
            }
            Spacer()
            HStack(spacing: 6) {
                Circle().fill(healthColor).frame(width: 7, height: 7)
                Text(model.ageText)
                    .font(.system(size: 11))
                    .foregroundStyle(Palette.dim)
            }
            Button {
                model.refresh()
                withAnimation(.linear(duration: 0.4)) { spin.toggle() }
            } label: {
                Image(systemName: "arrow.clockwise")
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(Palette.dim)
            }
            .buttonStyle(.plain)
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 14)
    }

    private var tunnelCard: some View {
        StatCard(
            accent: healthColor,
            symbol: "point.3.connected.trianglepath.dotted",
            symbolTint: Palette.blue,
            title: "TUNNEL",
            subtitle: tunnelSubtitle,
            value: status?.health.label ?? "NO DATA",
            valueColor: healthColor,
            detail: tunnelDetail,
            badge: status?.health == .connected ? "UP" : (status?.health == .degraded ? "STALE" : "DOWN"),
            badgeTint: healthColor
        )
    }

    private var tunnelSubtitle: String {
        guard let status else { return "producer not running" }
        return status.interface.isEmpty ? "interface unknown" : status.interface
    }

    private var tunnelDetail: String {
        guard let status else { return "producer not running — run scripts/install-widget.sh" }
        var parts: [String] = []
        if status.uptimeSeconds > 0 { parts.append("up \(Format.duration(status.uptimeSeconds))") }
        if status.handshakeAgeSeconds > 0 { parts.append("handshake \(Format.ago(status.handshakeAgeSeconds))") }
        if status.endpointLatencyMs > 0 { parts.append("endpoint \(Format.latency(status.endpointLatencyMs))") }
        return parts.isEmpty ? "no handshake yet" : parts.joined(separator: " · ")
    }

    private var trafficCard: some View {
        StatCard(
            accent: Palette.teal,
            symbol: "arrow.up.arrow.down",
            symbolTint: Palette.teal,
            title: "TRAFFIC",
            subtitle: "since this tunnel came up",
            value: Format.rate((status?.rxRateBps ?? 0) + (status?.txRateBps ?? 0)),
            valueColor: Palette.teal,
            detail: "↓ \(Format.bytes(status?.rxBytes ?? 0)) · ↑ \(Format.bytes(status?.txBytes ?? 0))"
                + latencySuffix,
            badge: (status?.health == .connected) ? "LIVE" : "IDLE",
            badgeTint: Palette.teal
        )
    }

    private var latencySuffix: String {
        guard let status, status.latencyMs > 0 else { return "" }
        return " · rtt \(Format.latency(status.latencyMs))"
    }

    private var egressCard: some View {
        let leaking = status?.egressLeaking == true
        let verified = status?.egressOK == true
        let tint = leaking ? Palette.red : (verified ? Palette.green : Palette.amber)
        return StatCard(
            accent: tint,
            symbol: leaking ? "exclamationmark.triangle.fill" : "network",
            symbolTint: tint,
            title: "EGRESS",
            subtitle: leaking ? "unexpected exit address" : "where your traffic exits",
            value: status?.egressIP.isEmpty == false ? status!.egressIP : "unknown",
            valueColor: tint,
            detail: verified
                ? "matches \(status?.egressExpected ?? "—")"
                : "expected \(status?.egressExpected ?? "—")",
            badge: leaking ? "MISMATCH" : (verified ? "VERIFIED" : "UNKNOWN"),
            badgeTint: tint
        )
    }

    private var protectionCard: some View {
        let p = status?.protection
        let armed = [p?.killSwitch, p?.ipv6Blocked, p?.dnsOverridden].filter { $0 == true }.count
        let color: Color = armed == 3 ? Palette.green : (armed == 0 ? Palette.dim : Palette.amber)
        return StatCard(
            accent: color,
            symbol: "hand.raised.fill",
            symbolTint: color,
            title: "PROTECTION",
            subtitle: "leak guards",
            value: armed == 3 ? "ARMED" : "\(armed) OF 3",
            valueColor: color,
            detail: [
                marker(p?.killSwitch, "kill switch"),
                marker(p?.ipv6Blocked, "ipv6 blocked"),
                marker(p?.dnsOverridden, "dns via tunnel"),
            ].joined(separator: " · "),
            badge: armed == 3 ? "ARMED" : "PARTIAL",
            badgeTint: color
        )
    }

    private func marker(_ on: Bool?, _ label: String) -> String {
        (on == true ? "✓ " : "✗ ") + label
    }

    private var footer: some View {
        HStack {
            Text("Updates every 5 seconds")
                .font(.system(size: 11))
                .foregroundStyle(Palette.dim)
            Spacer()
            Button("Quit") { NSApplication.shared.terminate(nil) }
                .buttonStyle(.plain)
                .font(.system(size: 11, weight: .medium))
                .foregroundStyle(Palette.dim)
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 10)
    }
}

private struct StatCard: View {
    let accent: Color
    let symbol: String
    let symbolTint: Color
    let title: String
    let subtitle: String
    let value: String
    let valueColor: Color
    let detail: String
    let badge: String
    let badgeTint: Color

    var body: some View {
        HStack(spacing: 12) {
            RoundedRectangle(cornerRadius: 2)
                .fill(accent)
                .frame(width: 3)
            VStack(alignment: .leading, spacing: 6) {
                HStack(spacing: 8) {
                    ZStack {
                        RoundedRectangle(cornerRadius: 7)
                            .fill(symbolTint.opacity(0.16))
                            .frame(width: 28, height: 28)
                        Image(systemName: symbol)
                            .font(.system(size: 12, weight: .semibold))
                            .foregroundStyle(symbolTint)
                    }
                    VStack(alignment: .leading, spacing: 0) {
                        Text(title)
                            .font(.system(size: 11, weight: .bold))
                            .foregroundStyle(Palette.text)
                        Text(subtitle)
                            .font(.system(size: 10))
                            .foregroundStyle(Palette.dim)
                            .lineLimit(1)
                    }
                    Spacer()
                    Text(badge)
                        .font(.system(size: 9, weight: .bold))
                        .foregroundStyle(badgeTint)
                        .padding(.horizontal, 8)
                        .padding(.vertical, 3)
                        .background(badgeTint.opacity(0.14), in: Capsule())
                }
                Text(value)
                    .font(.system(size: 22, weight: .semibold, design: .rounded))
                    .foregroundStyle(valueColor)
                    .monospacedDigit()
                    .lineLimit(1)
                    .minimumScaleFactor(0.6)
                Text(detail)
                    .font(.system(size: 10.5))
                    .foregroundStyle(Palette.dim)
                    .lineLimit(1)
                    .truncationMode(.middle)
            }
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 11)
        .background(Palette.card, in: RoundedRectangle(cornerRadius: 12))
        .overlay(
            RoundedRectangle(cornerRadius: 12).stroke(Palette.stroke, lineWidth: 1)
        )
    }
}
