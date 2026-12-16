# Changelog

All notable changes to this project are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and this project uses
[semantic versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Fixed

- Switching Wi-Fi networks no longer leaves the Mac offline behind a dead
  tunnel. `vpn-up.sh` starts a network watch that disconnects the VPN, restores
  the host and posts a notification once the Mac is on another network,
  including one that uses the same gateway address. It stays off while the kill
  switch is armed.
- `vpn-down.sh` gives a network that is still joining about half a minute
  before reporting IPv4 as broken, and says whether the default route, DNS or
  HTTPS is the missing part.
- `vpnctl up` and `down` now find the client scripts when `vpnctl` is started
  through a symlink such as `/usr/local/bin/vpnctl`.
- The human-readable transfer parser rejects `NaN`, `Inf`, negative and
  overflowing byte counts instead of returning an arbitrary number.

### Added

- `vpnctl netwatch`, the network watch that `vpn-up.sh` starts.
- Go fuzz targets for the WireGuard status parsers.
- README install steps for the client scripts and the CLI, and status badges.
- A disclosure process and direct advisory link in `SECURITY.md`.
- Server bootstrap for Ubuntu 24.04: Caddy terminating TLS on 443 with ACME over
  `tls-alpn-01`, `wstunnel` on loopback, WireGuard on loopback with NAT.
- macOS client scripts that snapshot host DNS and IPv6, pin the endpoint route to
  the physical gateway, reconnect, and restore the host exactly on teardown.
- `vpnctl` with `status`, `dns`, `teardown`, `leakguard`, `ruleset` and `wgstat`.
- pf leak guard that permits loopback, the tunnel, local subnets and the HTTPS
  endpoint, and drops everything else.
- Menu bar widget showing tunnel state, throughput, egress verification and
  leak-guard status; it appears with the tunnel and quits with it.
- Clarified specification and a TDD artifact covering the intended v1 scope.
- Apache-2.0 licence and release-readiness files.

### Verified

- Full-tunnel IPv4 egress from macOS through the gateway host, on a network that only allows
  HTTPS and drops ICMP.
- Teardown that restores IPv4, DNS and IPv6 without a re-login.

### Known gaps

- The TDD artifact specifies peers, an installer snapshot/verify step, HTTP
  CONNECT proxy support, PAC evaluation, a seven-check doctor and certificate
  status. Those are not implemented yet; the artifact is the plan, not a claim.
