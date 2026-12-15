import Foundation

/// The document written by `vpnctl status --json`.
///
/// Decoding uses `.convertFromSnakeCase`, so the Swift names stay idiomatic
/// while the on-disk schema remains stable for anything else that wants to read
/// it.
public struct VPNStatus: Codable, Sendable, Equatable {
    public let schema: String
    public let generatedAt: String
    public let state: String
    public let endpoint: String
    public let interface: String
    public let uptimeSeconds: Int
    public let handshakeAgeSeconds: Int
    public let rxBytes: UInt64
    public let txBytes: UInt64
    public let rxRateBps: UInt64
    public let txRateBps: UInt64
    public let egressIP: String
    public let egressExpected: String
    public let egressOK: Bool
    public let latencyMs: Int
    public let endpointLatencyMs: Int
    public let protection: Protection
    public let lastError: String

    // Raw values are the on-disk snake_case names; the Swift names stay
    // idiomatic. A mismatch here decodes to nil and the whole widget shows
    // "no data", so this mapping is the contract with `vpnctl status`.
    public enum CodingKeys: String, CodingKey {
        case schema
        case generatedAt = "generated_at"
        case state
        case endpoint
        case interface
        case uptimeSeconds = "uptime_seconds"
        case handshakeAgeSeconds = "handshake_age_seconds"
        case rxBytes = "rx_bytes"
        case txBytes = "tx_bytes"
        case rxRateBps = "rx_rate_bps"
        case txRateBps = "tx_rate_bps"
        case egressIP = "egress_ip"
        case egressExpected = "egress_expected"
        case egressOK = "egress_ok"
        case latencyMs = "latency_ms"
        case endpointLatencyMs = "endpoint_latency_ms"
        case protection
        case lastError = "last_error"
    }

    public struct Protection: Codable, Sendable, Equatable {
        public let killSwitch: Bool
        public let ipv6Blocked: Bool
        public let dnsOverridden: Bool

        enum CodingKeys: String, CodingKey {
            case killSwitch = "kill_switch"
            case ipv6Blocked = "ipv6_blocked"
            case dnsOverridden = "dns_overridden"
        }
    }
}

// `interface` is a Swift keyword; the decoder needs an explicit key.
extension VPNStatus {
    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        schema = try c.decode(String.self, forKey: .schema)
        generatedAt = try c.decode(String.self, forKey: .generatedAt)
        state = try c.decode(String.self, forKey: .state)
        endpoint = try c.decode(String.self, forKey: .endpoint)
        interface = try c.decodeIfPresent(String.self, forKey: .interface) ?? ""
        uptimeSeconds = try c.decodeIfPresent(Int.self, forKey: .uptimeSeconds) ?? 0
        handshakeAgeSeconds = try c.decodeIfPresent(Int.self, forKey: .handshakeAgeSeconds) ?? 0
        rxBytes = try c.decodeIfPresent(UInt64.self, forKey: .rxBytes) ?? 0
        txBytes = try c.decodeIfPresent(UInt64.self, forKey: .txBytes) ?? 0
        rxRateBps = try c.decodeIfPresent(UInt64.self, forKey: .rxRateBps) ?? 0
        txRateBps = try c.decodeIfPresent(UInt64.self, forKey: .txRateBps) ?? 0
        egressIP = try c.decodeIfPresent(String.self, forKey: .egressIP) ?? ""
        egressExpected = try c.decodeIfPresent(String.self, forKey: .egressExpected) ?? ""
        egressOK = try c.decodeIfPresent(Bool.self, forKey: .egressOK) ?? false
        latencyMs = try c.decodeIfPresent(Int.self, forKey: .latencyMs) ?? 0
        endpointLatencyMs = try c.decodeIfPresent(Int.self, forKey: .endpointLatencyMs) ?? 0
        protection = try c.decodeIfPresent(Protection.self, forKey: .protection)
            ?? Protection(killSwitch: false, ipv6Blocked: false, dnsOverridden: false)
        lastError = try c.decodeIfPresent(String.self, forKey: .lastError) ?? ""
    }
}

/// How the whole widget should read at a glance.
public enum Health: String, Sendable {
    case connected, degraded, down

    public var label: String {
        switch self {
        case .connected: "CONNECTED"
        case .degraded: "DEGRADED"
        case .down: "DOWN"
        }
    }
}

public extension VPNStatus {
    var health: Health {
        switch state {
        case "connected":
            return egressIP.isEmpty || egressExpected.isEmpty ? .degraded : .connected
        case "degraded": return .degraded
        default: return .down
        }
    }

    /// A tunnel that is up but whose traffic is leaving through the ISP is the
    /// single most important thing this widget can show, so it is not "healthy".
    var egressLeaking: Bool {
        !egressIP.isEmpty && !egressExpected.isEmpty && !egressOK && health != .down
    }
}

/// Loads the snapshot the root producer writes every few seconds.
public struct SnapshotStore: Sendable {
    public static var defaultURL: URL {
        FileManager.default.homeDirectoryForCurrentUser
            .appendingPathComponent("Library/Application Support/VPNWidget/vpn.json")
    }

    public let url: URL

    public init(url: URL = SnapshotStore.defaultURL) {
        self.url = url
    }

    public func load() -> VPNStatus? {
        guard let data = try? Data(contentsOf: url) else { return nil }
        return try? JSONDecoder().decode(VPNStatus.self, from: data)
    }

    /// Age of the snapshot, used to show "updated 3s ago" and to spot a dead
    /// producer. Returns nil when the file is missing.
    public func age(now: Date = Date()) -> TimeInterval? {
        guard let attrs = try? FileManager.default.attributesOfItem(atPath: url.path),
              let modified = attrs[.modificationDate] as? Date else { return nil }
        return now.timeIntervalSince(modified)
    }
}

// MARK: - Formatting

public enum Format {
    public static func bytes(_ value: UInt64) -> String {
        let units = ["B", "KiB", "MiB", "GiB", "TiB"]
        var v = Double(value)
        var i = 0
        while v >= 1024, i < units.count - 1 { v /= 1024; i += 1 }
        return i == 0 ? "\(Int(v)) B" : String(format: "%.1f %@", v, units[i])
    }

    public static func rate(_ bitsPerSecond: UInt64) -> String {
        let v = Double(bitsPerSecond)
        if v >= 1_000_000_000 { return String(format: "%.1f Gbps", v / 1_000_000_000) }
        if v >= 1_000_000 { return String(format: "%.1f Mbps", v / 1_000_000) }
        if v >= 1_000 { return String(format: "%.0f kbps", v / 1_000) }
        return "\(Int(v)) bps"
    }

    public static func duration(_ seconds: Int) -> String {
        guard seconds > 0 else { return "0s" }
        let d = seconds / 86_400, h = (seconds % 86_400) / 3_600
        let m = (seconds % 3_600) / 60, s = seconds % 60
        if d > 0 { return "\(d)d \(h)h" }
        if h > 0 { return "\(h)h \(m)m" }
        if m > 0 { return "\(m)m \(s)s" }
        return "\(s)s"
    }

    public static func latency(_ ms: Int) -> String {
        ms > 0 ? "\(ms) ms" : "—"
    }

    public static func ago(_ seconds: Int) -> String {
        seconds < 1 ? "now" : "\(seconds)s ago"
    }
}
