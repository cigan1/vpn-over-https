package dnsstate

import (
	"path/filepath"
	"strings"
	"testing"
)

type fakeRunner struct {
	outputs map[string]string
	calls   [][]string
}

func (f *fakeRunner) Output(name string, args ...string) (string, error) {
	f.calls = append(f.calls, append([]string{name}, args...))
	return f.outputs[strings.Join(append([]string{name}, args...), " ")], nil
}

func TestCaptureTreatsTheNoneSetMessageAsDHCP(t *testing.T) {
	r := &fakeRunner{outputs: map[string]string{
		"networksetup -getdnsservers Wi-Fi": "There aren't any DNS Servers set on Wi-Fi.\n",
	}}
	st, err := Capture(r, []string{"Wi-Fi"})
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}
	if got := len(st.Services[0].Servers); got != 0 {
		t.Errorf("expected no explicit servers, got %d: %v", got, st.Services[0].Servers)
	}
}

func TestCaptureReadsExplicitServers(t *testing.T) {
	r := &fakeRunner{outputs: map[string]string{
		"networksetup -getdnsservers Wi-Fi": "1.1.1.1\n8.8.8.8\n",
	}}
	st, err := Capture(r, []string{"Wi-Fi"})
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}
	got := st.Services[0].Servers
	if len(got) != 2 || got[0] != "1.1.1.1" || got[1] != "8.8.8.8" {
		t.Errorf("unexpected servers: %v", got)
	}
}

// The whole reason this package exists: an empty list must go back to DHCP,
// not to an empty explicit list, or the machine is left with no resolver.
func TestRestoreSendsEmptyForDHCP(t *testing.T) {
	r := &fakeRunner{outputs: map[string]string{}}
	st := State{Services: []Service{{Name: "Wi-Fi"}}}
	if err := Restore(r, st); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	want := "networksetup -setdnsservers Wi-Fi Empty"
	var found bool
	for _, c := range r.calls {
		if strings.Join(c, " ") == want {
			found = true
		}
	}
	if !found {
		t.Errorf("expected %q, calls were %v", want, r.calls)
	}
}

func TestRestoreReplaysExplicitServers(t *testing.T) {
	r := &fakeRunner{outputs: map[string]string{}}
	st := State{Services: []Service{{Name: "Wi-Fi", Servers: []string{"10.0.0.53"}}}}
	if err := Restore(r, st); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	want := "networksetup -setdnsservers Wi-Fi 10.0.0.53"
	var found bool
	for _, c := range r.calls {
		if strings.Join(c, " ") == want {
			found = true
		}
	}
	if !found {
		t.Errorf("expected %q, calls were %v", want, r.calls)
	}
}

func TestSnapshotRoundTripsThroughDisk(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dns.json")
	in := State{Services: []Service{
		{Name: "Wi-Fi", Servers: []string{"1.1.1.1"}},
		{Name: "Tailscale"},
	}}
	if err := Save(path, in); err != nil {
		t.Fatalf("Save: %v", err)
	}
	out, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(out.Services) != 2 || out.Services[0].Name != "Wi-Fi" ||
		len(out.Services[0].Servers) != 1 || out.Services[1].Name != "Tailscale" {
		t.Errorf("round trip mismatch: %+v", out)
	}
}

func TestLoadRejectsGarbage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dns.json")
	if err := Save(path, State{}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if _, err := Load(filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Error("expected an error for a missing file")
	}
}
