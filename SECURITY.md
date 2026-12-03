# Security policy

## Supported versions

This project is pre-release. Only the `main` branch is supported; there are no
backported fixes.

## Reporting a vulnerability

Report privately at
<https://github.com/cigan1/vpn-over-https/security/advisories/new>
(the repository's **Security → Report a vulnerability** form). Do not open a
public issue for a suspected vulnerability.

Please include: the affected file or component, the commit, what an attacker
can achieve, and the smallest reproduction you can produce.

## Disclosure process

1. The report stays private in a draft GitHub security advisory, where the
   reporter and the maintainer discuss it.
2. The maintainer confirms or rejects it in the advisory thread.
3. A confirmed issue is fixed on a private fork of the advisory, then merged
   and tagged.
4. The advisory is published with the fixed version and credits the reporter
   unless they ask not to be named. A CVE is requested through GitHub when the
   issue affects released code.

This is a single-maintainer project, so no response time is promised. Reports
are triaged as they arrive, and nothing is made public before a fix is released.

## Scope

In scope: the `vpnctl` binary, the client scripts, the menu bar widget, the
server bootstrap script, and the pf ruleset generator.

Out of scope: vulnerabilities in WireGuard, Caddy, `wstunnel`, or macOS itself —
report those upstream. Misconfiguration of a third-party server is also out of
scope.

## What this project cannot protect you from

A TLS-inspecting appliance can see that a long-lived WebSocket to one domain
exists. It cannot read inside the tunnel, but it can classify and block the
domain. Whether using this on a given network is permitted is your
responsibility, not a security property of the software.
