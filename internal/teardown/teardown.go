// Package teardown builds the ordered list of commands that puts a macOS host
// back the way it was found.
//
// It exists because this logic failed in the field: the teardown skipped
// itself whenever the tunnel interface could not be identified, leaving the
// 0.0.0.0/1 and 128.0.0.0/1 routes installed and the machine with no IPv4.
// Building the plan from data — never from a successful detection — makes that
// class of bug testable.
package teardown

import (
	"strings"

	"github.com/cigan1/vpn-over-https/internal/wgdown"
)

// Input is everything the plan may need. Empty fields are expected: a host
// that lost its tunnel is exactly the case where detection failed.
type Input struct {
	// Interface may be empty.
	Interface string
	// ConfigPath is the wg-quick config, used for a best-effort teardown.
	ConfigPath string
	// EndpointIP is the pinned endpoint route to remove.
	EndpointIP string
	// Pid is the transport process; zero means nothing to stop.
	Pid     int
	PidFile string
	// Vpnctl is this binary's path. The plan stops WireGuard with
	// `vpnctl wgdown`, which checks that the tunnel really went away.
	Vpnctl string
	// WgQuick and Bash are used only when Vpnctl is empty. wg-quick needs
	// bash 4, and its "#!/usr/bin/env bash" finds macOS's bash 3.2 under any
	// PATH without /opt/homebrew/bin, so the plan names the interpreter.
	WgQuick string
	Bash    string
	DNS     []DNSState
	IPv6    []IPv6State
}

// DNSState is one captured network service.
type DNSState struct {
	Service string
	Servers []string
}

// IPv6State is one captured IPv6 mode.
type IPv6State struct {
	Service string
	Mode    string
}

// Step is one command. Shell is used when a step needs a guard that cannot be
// expressed as a single argv.
type Step struct {
	Argv          []string
	Shell         string
	IgnoreFailure bool
	// ShowErrors keeps stderr for a step whose failure is ignored. Steps
	// that are expected to fail, such as deleting a route that is already
	// gone, are silenced.
	ShowErrors bool
	Why        string
}

// TunnelResolver is the resolver the tunnel config installs. A snapshot that
// contains exactly this value is our own leftover from an interrupted run, not
// a deliberate operator choice, so it must be restored to DHCP rather than
// preserved.
const TunnelResolver = "1.1.1.1"

// restoreServers decides what a captured service should go back to.
func restoreServers(servers []string) []string {
	if len(servers) == 0 {
		return []string{"Empty"}
	}
	if len(servers) == 1 && servers[0] == TunnelResolver {
		return []string{"Empty"}
	}
	return servers
}

// Plan returns the teardown steps in execution order.
//
// Nothing here depends on detection having succeeded. Routes are removed
// first, because that is what restores IPv4; host state is restored after.
func Plan(in Input) []Step {
	var steps []Step
	// WireGuard goes first and its step blocks until the interface and
	// wg-quick's route monitor are gone. While the monitor lives, a change
	// of gateway re-adds the endpoint's host route, which for a 127.0.0.1
	// endpoint sends loopback to the gateway. The loopback repair below must
	// come after it.
	if in.ConfigPath != "" {
		steps = append(steps, stopWireGuard(in))
	}
	// Unconditional. These two routes are what blackhole IPv4 when left behind.
	for _, r := range []string{"0.0.0.0/1", "128.0.0.0/1"} {
		steps = append(steps, Step{
			Argv:          []string{"/sbin/route", "-n", "delete", "-inet", r},
			IgnoreFailure: true,
			Why:           "remove split default route",
		})
	}
	if in.EndpointIP != "" {
		steps = append(steps, Step{
			Argv:          []string{"/sbin/route", "-n", "delete", "-inet", in.EndpointIP},
			IgnoreFailure: true,
			Why:           "remove the pinned endpoint route",
		})
	}

	steps = append(steps, Step{
		Shell: "sh -c '/sbin/route -n get 127.0.0.1 2>/dev/null | grep -q \"interface: lo0\" || " +
			"{ /sbin/route -n delete -inet 127.0.0.1 2>/dev/null; /sbin/route -n add -inet 127.0.0.1 -interface lo0; }'",
		IgnoreFailure: true,
		Why:           "loopback must never route through a stale host route",
	})

	if in.Pid > 0 {
		steps = append(steps, Step{
			Argv:          []string{"kill", itoa(in.Pid)},
			IgnoreFailure: true,
			Why:           "stop the transport so the tunnel cannot half-live",
		})
	}
	if in.PidFile != "" {
		steps = append(steps, Step{
			Argv:          []string{"rm", "-f", in.PidFile},
			IgnoreFailure: true,
			Why:           "clear the stale pidfile",
		})
	}

	for _, v6 := range in.IPv6 {
		var arg string
		switch strings.ToLower(v6.Mode) {
		case "automatic":
			arg = "-setv6automatic"
		case "off":
			arg = "-setv6off"
		default:
			continue // manual was never changed on the way up
		}
		steps = append(steps, Step{
			Argv:          []string{"/usr/sbin/networksetup", arg, v6.Service},
			IgnoreFailure: true,
			Why:           "restore the captured IPv6 mode",
		})
	}

	for _, d := range in.DNS {
		argv := append([]string{"/usr/sbin/networksetup", "-setdnsservers", d.Service}, restoreServers(d.Servers)...)
		steps = append(steps, Step{
			Argv:          argv,
			IgnoreFailure: true,
			Why:           "restore the captured resolver configuration",
		})
	}

	return steps
}

func stopWireGuard(in Input) Step {
	if in.Vpnctl != "" {
		argv := []string{in.Vpnctl, "wgdown", "--config", in.ConfigPath}
		if in.Interface != "" {
			argv = append(argv, "--iface", in.Interface)
		}
		return Step{
			Argv:          argv,
			IgnoreFailure: true,
			ShowErrors:    true,
			Why:           "stop WireGuard and wg-quick's route monitor, and say if either survives",
		}
	}
	bash, wgQuick := in.Bash, in.WgQuick
	if bash == "" {
		bash = wgdown.DefaultBash
	}
	if wgQuick == "" {
		wgQuick = wgdown.DefaultWgQuick
	}
	return Step{
		Argv:          []string{bash, wgQuick, "down", in.ConfigPath},
		IgnoreFailure: true,
		ShowErrors:    true,
		Why:           "best-effort interface teardown",
	}
}

// Render writes the plan as the shell that lib.sh evals, one step per line,
// each with its reason as a comment.
func Render(steps []Step) string {
	var b strings.Builder
	for _, s := range steps {
		line := s.Shell
		if line == "" {
			line = ShellJoin(s.Argv)
		}
		switch {
		case s.Shell != "" || (s.IgnoreFailure && s.ShowErrors):
			line += " || true"
		case s.IgnoreFailure:
			line += " 2>/dev/null || true"
		}
		b.WriteString(line + "  # " + s.Why + "\n")
	}
	return b.String()
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	neg := n < 0
	if neg {
		n = -n
	}
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

// ShellJoin renders an argv as a sh command line, quoting arguments that
// contain spaces. Service names like "Thunderbolt Bridge" must survive eval:
// unquoted, networksetup receives "Thunderbolt" and silently changes nothing.
func ShellJoin(argv []string) string {
	parts := make([]string, 0, len(argv))
	for _, a := range argv {
		if a != "" && strings.IndexFunc(a, func(r rune) bool {
			return r == ' ' || r == '\t' || r == '\'' || r == '"' || r == '$' || r == '&' || r == ';' || r == '|' || r == '*' || r == '?'
		}) < 0 {
			parts = append(parts, a)
			continue
		}
		parts = append(parts, "'"+strings.ReplaceAll(a, "'", `'\''`)+"'")
	}
	return strings.Join(parts, " ")
}
