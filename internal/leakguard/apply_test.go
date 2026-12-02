package leakguard

import (
	"os"
	"strings"
	"testing"
)

type fakeRunner struct {
	calls  [][]string
	stdin  []string
	loaded string
}

func (f *fakeRunner) Run(name string, args ...string) (string, error) {
	f.calls = append(f.calls, append([]string{name}, args...))
	if len(args) >= 2 && args[0] == "-a" && args[1] == Anchor && args[2] == "-sr" {
		return f.loaded, nil
	}
	return "", nil
}

func (f *fakeRunner) RunWithStdin(stdin, name string, args ...string) (string, error) {
	f.stdin = append(f.stdin, stdin)
	f.calls = append(f.calls, append([]string{name}, args...))
	return "", nil
}

func TestEnableLoadsIntoTheAppleAnchorAndTurnsPFOn(t *testing.T) {
	r := &fakeRunner{}
	if err := Enable(r, Config{TunnelIface: "utun11", EndpointIP: "203.0.113.10", BlockIPv6: true}); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	var loaded, enabled bool
	for _, c := range r.calls {
		joined := strings.Join(c, " ")
		if joined == "pfctl -a "+Anchor+" -f -" {
			loaded = true
		}
		if joined == "pfctl -E" {
			enabled = true
		}
	}
	if !loaded || !enabled {
		t.Errorf("expected anchor load and -E, calls: %v", r.calls)
	}
	if len(r.stdin) != 1 || !strings.Contains(r.stdin[0], "block drop out quick all") {
		t.Errorf("ruleset not passed on stdin: %v", r.stdin)
	}
}

// The whole reason the guard never armed: an anchor outside com.apple/* is
// loaded but never evaluated by the main ruleset.
func TestAnchorIsUnderTheEvaluatedNamespace(t *testing.T) {
	if !strings.HasPrefix(Anchor, "com.apple/") {
		t.Errorf("anchor %q is outside the namespace /etc/pf.conf evaluates", Anchor)
	}
}

func TestDisableFlushesRulesOnly(t *testing.T) {
	r := &fakeRunner{}
	if err := Disable(r); err != nil {
		t.Fatalf("Disable: %v", err)
	}
	joined := strings.Join(r.calls[0], " ")
	if joined != "pfctl -a "+Anchor+" -F rules" {
		t.Errorf("unexpected command: %s", joined)
	}
	for _, c := range r.calls {
		if c[1] == "-X" {
			t.Error("Disable must not release someone else's pf reference")
		}
	}
}

func TestLoadedCountsRules(t *testing.T) {
	r := &fakeRunner{loaded: "pass out quick on lo0 all\nblock drop out quick all\n"}
	n, err := Loaded(r)
	if err != nil {
		t.Fatalf("Loaded: %v", err)
	}
	if n != 2 {
		t.Errorf("counted %d rules, want 2", n)
	}
}

func TestLANIsPermittedWhenRequested(t *testing.T) {
	out, err := Render(Config{TunnelIface: "utun11", EndpointIP: "203.0.113.10", AllowLAN: true})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	for _, want := range []string{"to 192.168.0.0/16", "to 10.0.0.0/8", "to 172.16.0.0/12"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing LAN rule %q\n%s", want, out)
		}
	}
}

func TestLANRulesAreAbsentByDefault(t *testing.T) {
	out, _ := Render(Config{TunnelIface: "utun11", EndpointIP: "203.0.113.10"})
	if strings.Contains(out, "192.168.0.0/16") {
		t.Errorf("LAN rules should be opt-in\n%s", out)
	}
}

func TestMarkRoundTrip(t *testing.T) {
	dir := t.TempDir()
	if ReadMark(dir) != nil {
		t.Error("expected no mark initially")
	}
	if err := WriteMark(dir, 8); err != nil {
		t.Fatalf("WriteMark: %v", err)
	}
	m := ReadMark(dir)
	if m == nil || m.Rules != 8 || m.Anchor != Anchor {
		t.Fatalf("unexpected mark: %+v", m)
	}
	if err := ClearMark(dir); err != nil {
		t.Fatalf("ClearMark: %v", err)
	}
	if ReadMark(dir) != nil {
		t.Error("mark survived ClearMark")
	}
}

func TestAMarkFromAnotherAnchorIsIgnored(t *testing.T) {
	dir := t.TempDir()
	write(t, MarkPath(dir), `{"anchor":"com.other/thing","rules":3}`)
	if ReadMark(dir) != nil {
		t.Error("a mark for a different anchor must be ignored")
	}
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
}

// DNS is pinned to the gateway, so it leaves directly. A guard that blocks
// everything outside the tunnel would block the resolvers and take name
// resolution down with it.
func TestResolversArePermitted(t *testing.T) {
	out, err := Render(Config{
		TunnelIface: "utun11",
		EndpointIP:  "203.0.113.10",
		Resolvers:   []string{"8.8.8.8", "1.1.1.1"},
	})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	for _, want := range []string{
		"pass out quick inet proto udp to 1.1.1.1 port 53",
		"pass out quick inet proto tcp to 1.1.1.1 port 53",
		"pass out quick inet proto udp to 8.8.8.8 port 53",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing resolver rule %q\n%s", want, out)
		}
	}
	if strings.Index(out, "to 1.1.1.1 port 53") > strings.Index(out, "block drop out quick all") {
		t.Error("resolver rule must precede the terminal block")
	}
}
