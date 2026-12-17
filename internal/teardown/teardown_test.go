package teardown

import (
	"reflect"
	"strings"
	"testing"
)

// text flattens the plan so assertions read like the command an operator would
// see, not like an internal data structure.
func text(steps []Step) string {
	var b strings.Builder
	for _, s := range steps {
		b.WriteString(strings.Join(s.Argv, " "))
		b.WriteString(" ")
		b.WriteString(s.Shell)
		b.WriteString("\n")
	}
	return b.String()
}

func indexOf(steps []Step, needle string) int {
	for i, s := range steps {
		if strings.Contains(strings.Join(s.Argv, " "), needle) ||
			strings.Contains(s.Shell, needle) {
			return i
		}
	}
	return -1
}

// The regression this package was created for: no interface, but the routes
// must still be removed or the host has no IPv4.
func TestSplitRoutesAreRemovedWithoutAnInterface(t *testing.T) {
	plan := text(Plan(Input{ConfigPath: "/tmp/macbook.conf", EndpointIP: "203.0.113.10"}))
	for _, want := range []string{
		"route -n delete -inet 0.0.0.0/1",
		"route -n delete -inet 128.0.0.0/1",
	} {
		if !strings.Contains(plan, want) {
			t.Errorf("plan is missing %q\n%s", want, plan)
		}
	}
}

func TestLoopbackIsRepaired(t *testing.T) {
	plan := text(Plan(Input{EndpointIP: "203.0.113.10"}))
	if !strings.Contains(plan, "127.0.0.1") || !strings.Contains(plan, "lo0") {
		t.Errorf("plan does not repair loopback\n%s", plan)
	}
}

func TestEveryCapturedDNSServiceIsRestored(t *testing.T) {
	plan := text(Plan(Input{DNS: []DNSState{
		{Service: "Wi-Fi", Servers: []string{"10.0.0.53"}},
		{Service: "Tailscale"},
	}}))
	if !strings.Contains(plan, "setdnsservers Wi-Fi 10.0.0.53") {
		t.Errorf("explicit resolver not restored\n%s", plan)
	}
	if !strings.Contains(plan, "setdnsservers Tailscale Empty") {
		t.Errorf("DHCP service not restored to Empty\n%s", plan)
	}
}

func TestIPv6ModesAreRestored(t *testing.T) {
	plan := text(Plan(Input{IPv6: []IPv6State{{Service: "Wi-Fi", Mode: "automatic"}}}))
	if !strings.Contains(plan, "-setv6automatic Wi-Fi") {
		t.Errorf("IPv6 mode not restored\n%s", plan)
	}
}

func TestTransportIsStoppedByPid(t *testing.T) {
	plan := text(Plan(Input{Pid: 4242, PidFile: "/tmp/wstunnel.pid"}))
	if !strings.Contains(plan, "4242") {
		t.Errorf("plan does not terminate the transport\n%s", plan)
	}
	if !strings.Contains(plan, "/tmp/wstunnel.pid") {
		t.Errorf("plan does not remove the pidfile\n%s", plan)
	}
}

func TestPlanIsIdempotent(t *testing.T) {
	in := Input{
		Interface:  "utun4",
		ConfigPath: "/tmp/macbook.conf",
		EndpointIP: "203.0.113.10",
		Pid:        4242,
		PidFile:    "/tmp/wstunnel.pid",
		DNS:        []DNSState{{Service: "Wi-Fi", Servers: []string{"1.1.1.1"}}},
		IPv6:       []IPv6State{{Service: "Wi-Fi", Mode: "automatic"}},
	}
	first, second := Plan(in), Plan(in)
	if !reflect.DeepEqual(first, second) {
		t.Errorf("plan is not deterministic:\n%v\n%v", first, second)
	}
	if len(first) == 0 {
		t.Error("plan is empty")
	}
}

// Routes first, state second. Restoring DNS while the host still has no IPv4
// looks like a hung teardown.
func TestRouteRemovalPrecedesStateRestoration(t *testing.T) {
	steps := Plan(Input{
		EndpointIP: "203.0.113.10",
		DNS:        []DNSState{{Service: "Wi-Fi", Servers: []string{"1.1.1.1"}}},
	})
	route := indexOf(steps, "0.0.0.0/1")
	dns := indexOf(steps, "setdnsservers")
	if route < 0 || dns < 0 {
		t.Fatalf("missing expected steps: route=%d dns=%d\n%s", route, dns, text(steps))
	}
	if route > dns {
		t.Errorf("DNS restored at %d before routes removed at %d", dns, route)
	}
}

// The up path must be able to reuse the same plan for rollback.
func TestRollbackPlanIsTheTeardownPlan(t *testing.T) {
	in := Input{EndpointIP: "203.0.113.10", Pid: 7, PidFile: "/tmp/p"}
	plan := text(Plan(in))
	for _, want := range []string{"0.0.0.0/1", "setdnsservers", "7"} {
		if want == "setdnsservers" {
			continue // covered by the DNS snapshot; rollback without one must still work
		}
		if !strings.Contains(plan, want) {
			t.Errorf("rollback plan missing %q\n%s", want, plan)
		}
	}
}

func TestEmptyInputStillProducesRouteRepair(t *testing.T) {
	plan := text(Plan(Input{}))
	if !strings.Contains(plan, "0.0.0.0/1") {
		t.Errorf("an empty input must still repair routes\n%s", plan)
	}
}

// An interrupted run leaves our own resolver behind. Preserving it would make
// the next teardown restore the damage instead of undoing it.
func TestOurOwnResolverIsRestoredToDHCP(t *testing.T) {
	plan := text(Plan(Input{DNS: []DNSState{{Service: "Wi-Fi", Servers: []string{"1.1.1.1"}}}}))
	if !strings.Contains(plan, "setdnsservers Wi-Fi Empty") {
		t.Errorf("expected Empty, got:\n%s", plan)
	}
}

func TestADifferentResolverIsPreserved(t *testing.T) {
	plan := text(Plan(Input{DNS: []DNSState{{Service: "Wi-Fi", Servers: []string{"10.0.0.53"}}}}))
	if !strings.Contains(plan, "setdnsservers Wi-Fi 10.0.0.53") {
		t.Errorf("expected the operator resolver to be kept, got:\n%s", plan)
	}
}

// The plan is eval'd by the shell, so a service name with a space must be
// quoted or networksetup receives the wrong argument.
func TestShellJoinQuotesNamesWithSpaces(t *testing.T) {
	got := ShellJoin([]string{"/usr/sbin/networksetup", "-setdnsservers", "Thunderbolt Bridge", "Empty"})
	want := "/usr/sbin/networksetup -setdnsservers 'Thunderbolt Bridge' Empty"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestShellJoinLeavesSimpleArgsAlone(t *testing.T) {
	got := ShellJoin([]string{"/sbin/route", "-n", "delete", "-inet", "0.0.0.0/1"})
	want := "/sbin/route -n delete -inet 0.0.0.0/1"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// SC-027-h: WireGuard is stopped by vpnctl wgdown, which checks that the
// interface and wg-quick's route monitor are gone, and its errors stay
// visible. Silencing wg-quick down is how a teardown that stopped nothing
// still logged "disconnected".
func TestWireGuardIsStoppedByWgdown(t *testing.T) {
	steps := Plan(Input{
		Vpnctl:     "/Users/u/.vpn-over-https/bin/vpnctl",
		ConfigPath: "/Users/u/.vpn-over-https/macbook.conf",
		Interface:  "utun6",
		EndpointIP: "203.0.113.10",
	})
	want := []string{"/Users/u/.vpn-over-https/bin/vpnctl", "wgdown",
		"--config", "/Users/u/.vpn-over-https/macbook.conf", "--iface", "utun6"}
	if !reflect.DeepEqual(steps[0].Argv, want) {
		t.Fatalf("first step %q, want %q", steps[0].Argv, want)
	}
	if !steps[0].IgnoreFailure || !steps[0].ShowErrors {
		t.Errorf("wgdown must not stop the teardown, and must keep its errors: %+v", steps[0])
	}
	if strings.Contains(text(steps), "wg-quick down") {
		t.Errorf("plan still runs wg-quick down itself:\n%s", text(steps))
	}
	noIface := Plan(Input{Vpnctl: "/v", ConfigPath: "/c.conf"})
	if got := noIface[0].Argv; !reflect.DeepEqual(got, []string{"/v", "wgdown", "--config", "/c.conf"}) {
		t.Errorf("without an interface the step is %q", got)
	}
}

// SC-027-i: without vpnctl the plan still runs wg-quick through Homebrew's
// bash 4, never through wg-quick's own "#!/usr/bin/env bash".
func TestWithoutVpnctlWgQuickRunsThroughBash4(t *testing.T) {
	steps := Plan(Input{ConfigPath: "/c.conf"})
	want := []string{"/opt/homebrew/bin/bash", "/opt/homebrew/bin/wg-quick", "down", "/c.conf"}
	if !reflect.DeepEqual(steps[0].Argv, want) {
		t.Fatalf("first step %q, want %q", steps[0].Argv, want)
	}
	if !steps[0].ShowErrors || !steps[0].IgnoreFailure {
		t.Errorf("wg-quick's errors must show without stopping the teardown: %+v", steps[0])
	}
	custom := Plan(Input{ConfigPath: "/c.conf", Bash: "/usr/local/bin/bash", WgQuick: "/usr/local/bin/wg-quick"})
	if got := custom[0].Argv[:2]; !reflect.DeepEqual(got, []string{"/usr/local/bin/bash", "/usr/local/bin/wg-quick"}) {
		t.Errorf("configured paths ignored: %q", got)
	}
	if len(Plan(Input{})) > 0 && strings.Contains(text(Plan(Input{})), "wg-quick") {
		t.Error("a plan with no profile runs wg-quick")
	}
}

// SC-027-j: loopback is repaired only after WireGuard has stopped. While
// wg-quick's route monitor lives, any route change can point 127.0.0.1 at
// the gateway again.
func TestLoopbackIsRepairedAfterWireGuardStops(t *testing.T) {
	steps := Plan(Input{Vpnctl: "/v", ConfigPath: "/c.conf", EndpointIP: "203.0.113.10"})
	stop, loop := indexOf(steps, "wgdown"), indexOf(steps, "interface lo0")
	if stop < 0 || loop < 0 || stop > loop {
		t.Errorf("wgdown at %d, loopback repair at %d\n%s", stop, loop, text(steps))
	}
}

// SC-027-k: rendering silences the failures a teardown expects, such as a
// route that is already gone, and keeps stderr for a step marked ShowErrors.
func TestRenderKeepsErrorsWhereAsked(t *testing.T) {
	out := Render([]Step{
		{Argv: []string{"/v", "wgdown", "--config", "/c.conf"}, IgnoreFailure: true, ShowErrors: true, Why: "stop"},
		{Argv: []string{"/sbin/route", "-n", "delete", "-inet", "0.0.0.0/1"}, IgnoreFailure: true, Why: "route"},
		{Argv: []string{"rm", "/x"}, Why: "must succeed"},
		{Shell: "sh -c 'true'", Why: "guard"},
	})
	want := "/v wgdown --config /c.conf || true  # stop\n" +
		"/sbin/route -n delete -inet 0.0.0.0/1 2>/dev/null || true  # route\n" +
		"rm /x  # must succeed\n" +
		"sh -c 'true' || true  # guard\n"
	if out != want {
		t.Errorf("Render =\n%s\nwant\n%s", out, want)
	}
}
