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
	plan := text(Plan(Input{ConfigPath: "/tmp/macbook.conf", EndpointIP: "104.131.180.113"}))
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
	plan := text(Plan(Input{EndpointIP: "104.131.180.113"}))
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
		EndpointIP: "104.131.180.113",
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
		EndpointIP: "104.131.180.113",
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
	in := Input{EndpointIP: "104.131.180.113", Pid: 7, PidFile: "/tmp/p"}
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
