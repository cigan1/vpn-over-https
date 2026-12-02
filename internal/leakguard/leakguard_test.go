package leakguard

import (
	"strings"
	"testing"
)

func TestRulesetPermitsLoopbackTunnelAndEndpoint(t *testing.T) {
	out, err := Render(Config{TunnelIface: "utun4", EndpointIP: "104.131.180.113"})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	for _, want := range []string{
		"pass out quick on lo0 all",
		"pass out quick on utun4 all",
		"pass out quick inet proto tcp to 104.131.180.113 port 443",
		"block drop out quick all",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("ruleset missing %q\n%s", want, out)
		}
	}
}

// pf is first-match. A pass after the terminal block is dead text, which looks
// correct in review and silently leaks nothing but also protects nothing.
func TestEveryPassPrecedesTheTerminalBlock(t *testing.T) {
	out, err := Render(Config{
		TunnelIface: "utun4",
		EndpointIP:  "104.131.180.113",
		Proxies:     []string{"proxy.corp:8080"},
		BlockIPv6:   true,
	})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	final := strings.LastIndex(out, "block drop out quick all")
	if final < 0 {
		t.Fatalf("no terminal block\n%s", out)
	}
	for i, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "pass out quick") {
			pos := strings.Index(out, line)
			if pos > final {
				t.Errorf("line %d pass appears after the terminal block: %q", i, line)
			}
		}
	}
}

func TestIPv6IsBlockedWhenRequested(t *testing.T) {
	out, err := Render(Config{TunnelIface: "utun4", EndpointIP: "104.131.180.113", BlockIPv6: true})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if !strings.Contains(out, "block drop out quick inet6 all") {
		t.Errorf("expected an IPv6 drop rule\n%s", out)
	}
}

func TestIPv6RuleIsAbsentWhenNotRequested(t *testing.T) {
	out, _ := Render(Config{TunnelIface: "utun4", EndpointIP: "104.131.180.113"})
	if strings.Contains(out, "inet6") {
		t.Errorf("unexpected IPv6 rule\n%s", out)
	}
}

func TestProxyIsAllowedAndSorted(t *testing.T) {
	out, err := Render(Config{
		TunnelIface: "utun4",
		EndpointIP:  "104.131.180.113",
		Proxies:     []string{"zproxy:3128", "aproxy:8080"},
	})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	a := strings.Index(out, "to aproxy port 8080")
	z := strings.Index(out, "to zproxy port 3128")
	if a < 0 || z < 0 {
		t.Fatalf("proxy rules missing\n%s", out)
	}
	if a > z {
		t.Errorf("proxies not sorted: aproxy at %d, zproxy at %d", a, z)
	}
}

func TestMissingInputsAreRejected(t *testing.T) {
	if _, err := Render(Config{EndpointIP: "1.2.3.4"}); err == nil {
		t.Error("expected an error for a missing interface")
	}
	if _, err := Render(Config{TunnelIface: "utun4"}); err == nil {
		t.Error("expected an error for a missing endpoint")
	}
	if _, err := Render(Config{TunnelIface: "utun4", EndpointIP: "1.2.3.4", Proxies: []string{"noport"}}); err == nil {
		t.Error("expected an error for a malformed proxy")
	}
}

func TestEndpointPortDefaultsTo443(t *testing.T) {
	out, _ := Render(Config{TunnelIface: "utun4", EndpointIP: "1.2.3.4"})
	if !strings.Contains(out, "port 443") {
		t.Errorf("expected default port 443\n%s", out)
	}
}
