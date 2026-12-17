---
spec: spec-clarifier/v1
feature: vpn-over-https
title: VPN over HTTPS gateway
status: complete
prompt: inline
prompt_sha256: 6a8c8869bd7ba81229af5399ff42f89065bcf82af781b645c19a45946c596555
created: 2026-12-01
---

# PRD: VPN over HTTPS gateway

## 0. Source

The maintainer's request: run a VPN over HTTPS through a host they already own, on their own domain, and route a Mac's traffic through it. Published as open source.

## 1. Problem

There is no way to get a trustworthy internet egress from a network that allows only HTTPS, terminates TLS at an inspecting appliance, and blocks VPN products by category. Today the options are: work unencrypted on a guest network, use a commercial VPN that the appliance blocks, or use an SSH SOCKS proxy that most applications ignore.

The cost is concrete. A full working day at a client site or hotel either runs without a trusted egress, or does not happen at all. The gateway host is already paid for, already has a valid certificate, and already has ports 80 and 443 free; nothing uses them. The missing piece is software, not infrastructure.

The filtering reality was established directly, not assumed: the appliance re-signs TLS with a corporate CA, so any tunnel that pins a certificate fails, and any endpoint it can classify as a VPN is blocked. A brand new domain that serves nothing is itself a classification signal.

## 2. Target user

- **Primary:** Yoni, operating a macOS laptop as a single user, from a corporate or guest network whose only permitted egress is HTTPS through an inspecting proxy.
- **Secondary:** Other operators who own an Ubuntu host and want the same capability without assembling three tools by hand; they read the README and run the installer.
- **Explicitly not for:** Teams wanting a managed multi-tenant VPN, mobile users, Windows or Linux desktop users, and anyone wanting a web dashboard.
- **Job-to-be-done:** When I am on a restrictive network, I want all of my Mac's traffic to leave through my own server over ordinary HTTPS, so I can work with a trusted egress without changing how I use the machine.

## 3. Outcome and success metric

- **Outcome this moves:** A Mac on a filtered network reaches the public internet through the gateway host, with a trusted exit IP and no traffic leaving outside the tunnel.
- **Primary KPI:** Tunnel establishment success rate. Definition: `vpnctl doctor --json` reports `checks.connect.state == "connected"` within 15 seconds, on a network where a direct UDP path is unavailable.
- **Baseline:** The capability does not exist; zero attempts and zero successes as of 2026-12-01.
- **Target:** 9 of 10 consecutive connect attempts succeed from the corporate network by 2026-12-31.
- **Guardrail metrics:** Inbound mail delivery on the gateway host continues with zero new postfix errors, measured by `vpnctl preflight --verify` against a captured baseline; and non-tunneled latency does not exceed 1.5x the pre-install RTT to `1.1.1.1`.

## 4. Goals and non-goals

**Goals**

1. A Mac on a TLS-inspecting network reaches the internet through the gateway host over TLS on port 443, using only the corporate proxy's CONNECT where one exists.
2. `vpn.example.com` is a normal-looking HTTPS host: valid certificate, a real page at `/`, and a tunnel upgrade path that returns the same page to an unauthorised probe.
3. The operator can add a device, revoke a device, and confirm the tunnel works, using one CLI on the server and one on the Mac.
4. The repository is publishable as open source under Apache-2.0 with passing PR checks on the day it goes public.
5. Installing or removing the gateway leaves the existing mail stack byte-identical, verified by a pre/post snapshot rather than by inspection.

**Non-goals**

1. No iOS or Android clients: the stated requirement is the Mac, and a second platform doubles the client matrix.
2. No web UI and no user management: configuration is files and CLI verbs, and there are no accounts to manage.
3. No site-to-site or LAN access: the tunnel provides internet egress only, not reachability into the gateway host's Docker services or a home network.
4. No split tunnelling: every packet leaves through the gateway host, with no per-app or per-subnet bypass.
5. No Windows or Linux desktop client: those platforms get a documentation pointer that is marked untested.
6. No new tunnel protocol: the project composes WireGuard, `wstunnel` and Caddy rather than writing its own transport.

## 5. User stories and acceptance criteria

- **[P0]** As the operator, I want to install the gateway on the gateway host without disturbing the mail server.
  - [ ] Given a clean gateway host with postfix running, when I run `vpnctl install`, then the installer captures a pre-install snapshot of postfix unit state, listening ports and DNS records, aborts before writing if port 443 or 80 is already bound, and reports `install: ok`.
  - [ ] Given a completed install, when I run `vpnctl preflight --verify`, then the snapshot comparison reports zero changed postfix units and zero new non-VPN listeners, and exits 0.
  - [ ] Error: given port 443 is already in use, then the installer exits 3 with `port 443 is bound by <unit>; refusing to continue` and writes nothing.

- **[P0]** As the operator, I want to enrol a Mac and get a working profile in one step.
  - [ ] Given a server with one device slot free, when I run `vpnctl peer add macbook --qr --out macbook.conf` on the server, then it writes a WireGuard profile and a companion `wstunnel` client config, prints the profile path, and records the peer in `/etc/vpn-over-https/peers.json`.
  - [ ] Given a profile copied to the Mac, when I run `vpnctl client install macbook.conf`, then it installs the `wstunnel` client as a LaunchDaemon, stages the profile for the WireGuard app, and prints the two follow-up actions needed to activate it.
  - [ ] Error: given a device name that already exists, then the command exits 4 with `peer macbook already exists; use --rotate to replace its key`.

- **[P0]** As the operator, I want the Mac's traffic to leave through the gateway host when I am on an unrestricted network.
  - [ ] Given the tunnel is down and a direct path exists, when I toggle the tunnel on, then `vpnctl doctor` reports `connect.state == connected` within 15 seconds and the observed egress IP equals `203.0.113.10`.
  - [ ] Given the tunnel is connected, when I run `vpnctl doctor --check egress`, then it fetches an IP echo service through the tunnel and reports the same address the server sees.

- **[P0]** As the operator, I want it to work through the corporate proxy.
  - [ ] Given a Mac whose system settings expose an HTTPS proxy on port 8080 that requires authentication, when I run `vpnctl connect`, then the client issues an HTTP CONNECT to `vpn.example.com:443` through that proxy, completes the WebSocket upgrade, and reaches `connected`.
  - [ ] Given a PAC file is configured instead of a fixed proxy, when I run `vpnctl connect --auto`, then it evaluates the PAC's `FindProxyForURL` for `https://vpn.example.com` using the Mac's JavaScript runtime and uses the returned proxy.
  - [ ] Error: given the proxy rejects the CONNECT with 407 and no credential is supplied, then `vpnctl connect` exits 5 with `proxy requires authentication; rerun with --proxy-user` and does not fall back to a direct connection.

- **[P0]** As the operator, I want to know when TLS is being inspected rather than guessing.
  - [ ] Given the appliance re-signs the connection, when I run `vpnctl doctor --check tls`, then it compares the presented certificate's issuer against the system trust store, reports `tls.inspected: true` with the issuer common name, and states that tunnel contents remain protected by WireGuard while the endpoint name is visible.
  - [ ] Given the certificate is replaced by an issuer not in the system trust store, then `doctor` reports `tls.verified: false` and exits 6 instead of connecting.
  - [ ] Error: given certificate verification is disabled by a config flag, then `doctor` prints a warning line containing `verification disabled` on every run and the flag is refused unless `--insecure` is passed explicitly.

- **[P0]** As the operator, I want no traffic to leak when the tunnel drops.
  - [ ] Given the kill switch is armed, when I stop the tunnel and attempt to reach `example.com`, then the connection fails and `vpnctl status` reports `leak_guard: armed`.
  - [ ] Given the kill switch is armed, when the tunnel is down and I run `vpnctl connect`, then traffic to the configured proxy address and the configured DNS resolver is permitted while everything else remains blocked.
  - [ ] Error: given the kill switch is armed and the client cannot reach the proxy, then `vpnctl status` reports `state: stranded` with the proxy address it could not reach, and `vpnctl leakguard off` restores direct connectivity.

- **[P0]** As the operator, I want the tunnel to recover on its own.
  - [ ] Given a connected tunnel and a 60 second network outage, when connectivity returns, then the client reconnects without operator action and `vpnctl status` returns to `connected` within 90 seconds.
  - [ ] Given the server is unreachable, when the client exhausts retries, then it reports `state: failed` with the last error and the number of attempts, and keeps retrying at a maximum interval of 5 minutes.

- **[P0]** As the operator, I want one command that tells me which layer broke.
  - [ ] Given a failure at any layer, when I run `vpnctl doctor`, then it prints one line per check in the fixed order `dns`, `tcp`, `proxy`, `tls`, `upgrade`, `handshake`, `egress`, each with `pass`, `fail` or `skip`, and exits with the code of the first failing check.
  - [ ] Given `--json`, then the output is a single JSON object with a `checks` map keyed by those seven names and a top-level `exit_code`.

- **[P0]** As the operator, I want to revoke a device.
  - [ ] Given two enrolled peers, when I run `vpnctl peer revoke macbook`, then the peer is removed from the WireGuard configuration, the server reloads without dropping the other peer, and the revoked profile no longer completes a handshake within 60 seconds.
  - [ ] Error: given a peer name that does not exist, then the command exits 4 with `peer <name> not found` and lists the enrolled names.

- **[P0]** As a maintainer, I want the repository to pass its own release gate on the first public push.
  - [ ] Given a clone of the repository, when CI runs on a pull request, then lint, unit tests, shell tests, a build of every artifact, the required-community-file check and the workflow permission check all pass with read-only token permissions.
  - [ ] Given the repository is public, when Scorecard runs on the default branch, then Branch-Protection, Dangerous-Workflow and Pinned-Dependencies report a score above zero and the workflow set is pinned to full commit SHAs.

- **[P0]** As the operator, I want certificate renewal to happen without me.
  - [ ] Given Caddy holds the certificate, when 30 days remain before expiry, then renewal completes and `vpnctl doctor --check tls` reports a new `not_after` without restarting the tunnel.

- **[P0]** As a reader, I want to reproduce the setup from the README alone.
  - [ ] Given a fresh Ubuntu 24.04 host and a domain, when I follow only the README quickstart, then I reach a connected client without reading any other file.

- **[P2]** As a security-conscious operator, I want mutual TLS on networks that do not inspect traffic.
  - [ ] Given mTLS is enabled, when the client connects through an inspecting proxy, then the connection is refused and `vpnctl doctor` explains that client certificates cannot survive TLS inspection.

## 6. Experience notes

Three surfaces, all thin:

- **`vpnctl` on the server.** Verbs: `install`, `uninstall`, `preflight`, `preflight --verify`, `peer add`, `peer revoke`, `peer list`, `cert status`, `status`, `doctor`. Runs as root for anything that writes `/etc` or reloads a unit. Output is one line per action, exit codes are stable and documented.
- **`vpnctl` on the Mac.** Verbs: `client install`, `connect`, `disconnect`, `status`, `doctor`, `leakguard on|off`, `logs`. Reads proxy settings by itself. `connect` with no arguments uses auto-detection.
- **Menu bar.** The existing open-source WireGuard for macOS app is the toggle; the installer stages the profile and the operator activates it once. The `wstunnel` client runs as a LaunchDaemon so there is only one control to operate.
- **The website.** `https://vpn.example.com/` returns a plain static page with a title, one paragraph and a 200 status. Any other path returns 404. An unauthorised WebSocket upgrade on the tunnel path returns the same 404 and never a wstunnel error.
- **Empty, loading, error states.** `status` with no tunnel reports `state: down`. `connect` prints a single progress line per layer and replaces it in place; it never prints a spinner. `doctor` always prints all seven checks, including the ones it skipped.

- **Accessibility bar:** CLI output is plain ASCII with no colour required to read it; `--no-colour` is honoured and respected when `NO_COLOR` is set.

## 7. Scope

**In scope:** server installer for Ubuntu 24.04, Caddy with automatic ACME, `wstunnel` server on loopback, WireGuard on loopback with NAT, device enrolment and revocation, macOS client installer, proxy and PAC auto-detection, kill switch, seven-check doctor, static site behind the domain, DNSCove record for the endpoint, open-source release scaffolding and CI.

**Out of scope:** mobile clients, Windows and Linux desktop clients, web UI, multi-tenancy, site-to-site, split tunnelling, a custom tunnel protocol, and moving the mail stack.

**Dependencies:** an existing mail server as the gateway host; `example.com` on DNSCove for the `vpn` record; Caddy (Apache-2.0), `wstunnel` (BSD-3-Clause), WireGuard tools (GPL-2.0, executed not linked), the WireGuard macOS app, and a corporate proxy the operator is authorised to use.

**Constraints:** Tailscale is blocked on the target network and cannot be a management path; the tunnel is the only remote route to the gateway host. Ubuntu 24.04 systemd, no containers. Apache-2.0 for this repository. The endpoint hostname is `vpn.example.com`. The tunnel must survive a TLS-inspecting appliance, which rules out REALITY, NaiveProxy certificate pinning and client-certificate authentication on inspected networks.

## 8. Risks and open questions

| ID | Risk or question | Type | Owner | Resolve by |
|---|---|---|---|---|
| R-001 | Using this on an employer's network may breach the acceptable-use policy or a local law. The operator accepts this risk and the README states it plainly. | Risk | Yoni | Before first use |
| R-002 | A TLS-inspecting appliance can see that a long-lived WebSocket to one domain exists, and can classify or block that domain by reputation. Detection is possible even when decryption is not. | Risk | Yoni | Ongoing |
| R-003 | The tunnel egress shares an IP with a mail server. Traffic that draws abuse reports can put mail delivery at risk. Mitigation: the README states the shared-IP risk and the operator keeps high-risk browsing off this path. | Risk | Yoni | Before first use |
| R-004 | The gateway host has 2 vCPU and 1.9 GB RAM with 731 MB in use. Peak tunnel throughput will be bounded by CPU, not by the link. | Risk | Yoni | At benchmark |
| R-005 | TCP inside TCP is sensitive to loss. On a lossy corporate link throughput can collapse in a way plain WireGuard would not. | Risk | Yoni | At benchmark |
| R-006 | Under inspection the WebSocket path secret is visible to the appliance. It protects the server from being an open relay, not the tunnel contents; WireGuard keys are the real authentication. | Risk | Yoni | At review |
| R-007 | A new domain with no history is a classification signal. The static page reduces this but does not remove it. | Risk | Yoni | Ongoing |
| R-008 | `wg-quick` on macOS installs a host route for the WireGuard endpoint. With a loopback endpoint that route points at the LAN gateway and breaks loopback, and with catch-all AllowedIPs the tunnel's own TCP transport then routes into the tunnel and times out. The client must re-point 127.0.0.1 at lo0 and pin the server IP to the physical gateway captured before the default route changes. Verified on 2026-12-02. The lo0 fix in PostUp held only until wg-quick's route monitor re-added the endpoint route after a gateway change; see R-014. | Risk | Yoni | Superseded by R-014 |
| R-012 | Tailscale is unavailable where this will be used, so reachability to the gateway host depends on the tunnel working. A broken WireGuard config leaves no remote path and forces recovery through the provider console. Mitigation: the operator reaches the host at 10.66.0.1 over the tunnel. A break-glass SSH forward was considered and rejected (DL-015), so recovery from a broken tunnel is the provider console, accepted deliberately. | Risk | Yoni | Ongoing |
| R-010 | `wg-quick` sets DNS during `up`, before the handshake completes, and does not restore it on `down`. Lookups in that window fail and macOS caches the failure: 7083 `getaddrinfo ENOTFOUND` entries and repeated client service restarts were traced to it on 2026-12-02. The profile now sets no `DNS`; the client switches the resolver only after the tunnel is proven, verifies resolution, and flushes the cache on both bring-up and teardown. | Risk | Yoni | Resolved in client design |
| R-009 | The gateway host has no IPv6 path: eth0 carries no global address and there is no default IPv6 route. Carrying ::/0 blackholes IPv6, while omitting it lets IPv6 leave outside the tunnel. The client must block IPv6 while the tunnel is up rather than carry it. Verified on 2026-12-02. | Risk | Yoni | Resolved in client config |
| R-013 | The tunnel's `/1` routes outlive the network they were built on. After a Wi-Fi switch on 2026-12-15 the transport lost its source address (`Can't assign requested address`), the server route still named the old gateway, and every packet went into a tunnel that could not reach the server, so the Mac was offline until `vpn-down.sh` ran. The client now runs a network watch that disconnects and restores the host once the default route or the server route has left the network the tunnel was built on, or the Mac's address on that interface is gone, except while the kill switch is armed. The address check covers a switch between two networks that use the same gateway address, which most home routers do. | Risk | Yoni | Resolved in client design |
| R-014 | A teardown reported success while WireGuard kept running, and `wg-quick`'s route monitor sent loopback to the gateway. On 2026-12-16 the network watch ran `vpn-down.sh` with a system-only PATH. `wg-quick down` found macOS's bash 3.2 through `#!/usr/bin/env bash` and exited before doing anything, and its error was discarded. wireguard-go and the route monitor kept running. When the Mac joined another network, the monitor routed 127.0.0.1 through the new gateway, and loopback stayed broken until the route was deleted by hand. The same monitor re-points 127.0.0.1 in a live session whenever the gateway changes. The client now runs wg-quick through Homebrew's bash and stops WireGuard with `vpnctl wgdown`, which checks that the interface and the monitor are gone and names whichever survived. The profile sets `Table = off`, so wg-quick manages no routes; `vpn-up.sh` adds the `/1` routes itself and refuses a profile without that line. | Risk | Yoni | Resolved in client design |

## 9. Instrumentation

| Event | Trigger | Properties | Purpose |
|---|---|---|---|
| `doctor.run` | `vpnctl doctor` completes | `checks` map, `exit_code`, `elapsed_ms`, `network_kind` (`direct`, `proxy`, `pac`) | Success rate and which layer fails |
| `connect.result` | `connect` reaches a terminal state | `state`, `duration_ms`, `retries`, `proxy_used`, `tls_inspected` | Primary KPI |
| `leakguard.transition` | Kill switch armed or disarmed | `from`, `to`, `reason` | Guardrail: no silent leak |
| `peer.change` | A peer is added, rotated or revoked | `action`, `peer`, `operator` | Audit trail on the server |
| `preflight.diff` | `preflight --verify` runs | `changed_units`, `new_listeners`, `result` | Guardrail: mail stack untouched |

## 10. Rollout and rollback

- **Strategy:** Single host, single user, no flag. Install on the gateway host, connect from the Mac, and run the seven-check doctor from the corporate network before declaring it done.
- **Rollback trigger:** Any `preflight --verify` result showing a changed postfix unit or a new non-VPN listener reverts immediately. So does any connect attempt that reports an egress IP other than `203.0.113.10`, or any observed leak with the kill switch armed.
- **Rollback mechanism:** `vpnctl uninstall` stops and removes the VPN units, closes 80 and 443, and leaves postfix untouched. The DNS record is removed separately through DNSCove. The rollback is tested once on a scratch host before the first real install.
- **Migration or backfill:** None. There is no existing state to migrate.

## 11. Compliance gates

- [ ] Licence compatibility review: Caddy Apache-2.0, `wstunnel` BSD-3-Clause, WireGuard GPL-2.0 executed as a separate process. Notices file records each.
- [ ] Apache-2.0 licence text and matching SPDX metadata in every package file.
- [ ] Export-control note: the repository publishes publicly available encryption source code and states that it is not subject to the EAR encryption registration requirement on that basis.
- [ ] Acceptable-use warning in the README: the operator is responsible for whether use of this tool is permitted on a given network.
- [ ] No trademark use: the project name is not registered and does not imply affiliation with WireGuard, Caddy or `wstunnel`.
- [ ] No personal data is collected or transmitted by the project itself.

## 12. Data and integrations

- **Stored:** on the server, WireGuard keypairs under `/etc/vpn-over-https/keys/` with mode 0600, `peers.json` holding device names and public keys, the `wstunnel` path secret, and the Caddy ACME account and certificate. On the Mac, a WireGuard profile with a private key and a `wstunnel` client config, both mode 0600. No traffic destinations, no packet contents and no user identity are stored or logged.
- **Retention:** journald keeps service logs for 7 days, configured explicitly rather than by default. Revoked peers are removed from configuration and their public key is recorded as revoked in `peers.json`.
- **Personal data:** none beyond the operator's device names. No analytics, no telemetry, no phone-home.
- **Migration:** none.
- **Integrations:** DNSCove for the `vpn.example.com` A record, authenticated with a scoped API key read from the environment; Let's Encrypt through Caddy's ACME client over HTTP-01 on port 80; the corporate proxy over HTTP CONNECT with optional basic credentials; an IP echo endpoint used only by `doctor`. Tests replace DNSCove with a fake API server, ACME with Caddy's internal issuer, the proxy with a local CONNECT stub, and the echo endpoint with a local HTTP server.

## 13. Non-functional requirements

- Connect time from `connect` to `connected` is 15 seconds or less on a working network, measured by `connect.result.duration_ms`.
- Tunnel throughput is at least 40 Mbit/s and at least 25% of the host's direct throughput, measured with `iperf3` from the Mac and recorded in the README.
- Added round-trip latency through the tunnel is at most 1.5x the direct RTT to `1.1.1.1`, measured by `doctor --check egress` over 20 samples.
- The server components add at most 150 MB of RSS and 15% of one core at idle, measured with `systemd-cgtop` after 24 hours.
- A dropped tunnel returns to `connected` within 90 seconds of network restoration, measured by `connect.result.duration_ms` after an induced outage.
- The kill switch permits 0 packets outside the tunnel, the proxy address and the DNS resolver, verified by a deliberate leak test in CI and documented in the README.
- TLS is 1.2 or higher on the endpoint; WireGuard uses ChaCha20-Poly1305; no plaintext protocol is accepted on any public interface.
- The only public listeners after install are 80 and 443; every other VPN component binds to loopback, verified by `preflight --verify`.
- WireGuard interface MTU is 1280 bytes to survive the added WebSocket and TLS headers without fragmentation.
- Certificate renewal happens 30 days before expiry and requires no restart, verified by `cert status`.
- Repository CI completes in 10 minutes or less on every pull request.

## 14. Assumptions

| ID | Dimension | Assumption | Why this default | Overturn if |
|---|---|---|---|---|
| A-001 | constraints | The repository is named `vpn-over-https` and the CLI is `vpnctl`. | Both are descriptive and were used throughout the clarification. | A different public name is chosen. |
| A-002 | interface | The menu-bar control is the existing open-source WireGuard for macOS app, not a custom app. | It is signed, App Store distributed, and avoids notarising a new binary for v1. | A branded app is wanted, which adds signing and notarisation. |
| A-003 | integrations | Certificates come from Caddy's built-in ACME over HTTP-01 on port 80. | Port 80 is free on the gateway host and certbot is already installed, so either path works; Caddy keeps it in one unit. | Port 80 is blocked at the provider, which forces DNS-01 through DNSCove. |
| A-004 | data | The VPN subnet is 10.66.0.0/24 with the server at 10.66.0.1 and devices from 10.66.0.2. | A private range that is unlikely to collide with a hotel or corporate LAN. | It collides with the network in use, which would require a different range. |
| A-005 | non_functional | TLS verification uses the macOS system trust store with no pinning. | Pinning would break every inspected network, which is the primary case. | The appliance is found to re-sign without installing a trusted root, which makes the tunnel unusable anyway. |
| A-006 | interface | The site behind the domain is a single static page served by Caddy. | It satisfies the real-host requirement without a CMS or a second service. | The domain needs to host actual content. |
| A-007 | permissions | There is no mutual TLS in v1. | Client certificates cannot survive TLS inspection, so they would fail in the primary case. | mTLS is wanted for trusted networks, which is the P2 story. |
| A-008 | errors | Retries follow a 1, 2, 5, 15, 30, 60, 120, 300 second backoff and then hold at 5 minutes. | Geometric backoff recovers quickly from a blip without hammering a blocked endpoint. | The network is found to drop long-lived connections faster than that. |

## 15. Decision log

| ID | Dimension | Question | Options offered | Answer | Applied in |
|---|---|---|---|---|---|
| DL-001 | constraints | "VPN over https" could be four different builds. Which reading is yours? | A. Deployment layer on mature OSS B. Adopt an existing project, docs only C. Proxy, not VPN D. Write our own tunnel daemon | A | §1, §4, §7 |
| DL-002 | purpose | What does the tunnel actually have to survive? | A. Port blocking only B. Censorship-grade DPI C. Port blocking now, DPI-ready later D. Stable egress IP only | B | §1, §13 |
| DL-003 | non_goals | Which of these should v1 explicitly NOT do? | A. No iOS or Android apps B. No web UI or user management C. No site-to-site or LAN access D. No split tunnelling E. No Windows or Linux desktop clients | A, B, C, D, E | §4, §7 |
| DL-004 | constraints | This repo ships as open source. Which licence? | A. Apache-2.0 B. MIT C. AGPL-3.0 D. BSD-3-Clause | A | §7, §11 |
| DL-005 | purpose | What is actually filtering you? | A. State-level ISP filtering B. Corporate TLS-inspecting appliance C. Both D. Nothing yet, build defensively | B | §1, §13 |
| DL-006 | constraints | How much should your own domain be exposed on the wire? | A. vpn.example.com with a real site behind it B. A separate unlinked domain C. No domain on the wire at all D. Both borrowed identity plus own domain | A | §6, §7, §12 |
| DL-007 | interface | How do you want to turn it on and off on the Mac? | A. CLI install, menu-bar app to run B. CLI only, daemon plus kill switch C. WireGuard app profile import | A | §6 |
| DL-008 | integrations | How does the Mac reach the internet at the filtered location? | A. Explicit proxy with authentication B. PAC file, resolved by the OS C. Transparent interception D. Unknown, must auto-detect | D | §5, §12 |
| DL-009 | errors | What should happen to the Mac's traffic when the tunnel is down? | A. Kill switch, proxy and DNS exempt B. Hard kill switch, no exemptions C. Fail open, no kill switch | A | §5, §13 |
| DL-010 | permissions | Who uses this, and on how many devices? | A. Just me, several devices B. Just me, one device C. A few people, per-person keys | A | §2, §5, §12 |
| DL-011 | constraints | How should it install on the gateway host? | A. Native systemd, static binaries B. Docker Compose C. Both | A | §7, §12 |
| DL-012 | interface | When it fails, how do you want to find out and diagnose it? | A. On-demand doctor command B. Doctor plus an uptime monitor C. Logs only | A | §5, §6 |
| DL-013 | rollout | How should you and other people install it? | A. Signed release tarballs and install script B. Homebrew tap for the client C. Git clone and make install | A | §7, §10 |
| DL-015 | constraints | Do you want a break-glass SSH path over 443 before you travel? | A. Add break-glass SSH over 443 B. No, keep one path only C. Defer until vpnctl exists | B | §7, §8 |
| DL-014 | acceptance | Which stories are P0, where release fails without them? | A. The nine capability stories B. All twelve stories including the release gate, renewal and README reproducibility | B | §5 |

## Coverage

| Dimension | Status | Ref |
|---|---|---|
| purpose | specified | §1, §3 |
| actors | specified | §2 |
| permissions | specified | §5, §7, A-007 |
| triggers | specified | §5, §6 |
| inputs | specified | §5, §12 |
| outputs | specified | §5, §6 |
| states | specified | §5 |
| errors | specified | §5, A-008 |
| interface | specified | §6, A-002, A-006, DL-007, DL-012 |
| data | specified | §12, A-004 |
| integrations | specified | §12, A-003, DL-008 |
| non_functional | specified | §13, A-005 |
| constraints | specified | §7, §11, A-001, DL-001, DL-004 |
| non_goals | out-of-scope | DL-003 |
| acceptance | specified | §5 |
| rollout | specified | §10, DL-013 |
