package installer

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBoundPortIsRefusedAndNamesTheHolder(t *testing.T) {
	err := CheckPorts([]Listener{{Port: 443, Unit: "nginx"}})
	var conflict PortConflict
	if !errors.As(err, &conflict) {
		t.Fatalf("err = %v, want PortConflict", err)
	}
	if conflict.Port != 443 || conflict.Unit != "nginx" {
		t.Errorf("conflict = %+v, want port 443 by nginx", conflict)
	}
	if !strings.Contains(err.Error(), "443") || !strings.Contains(err.Error(), "nginx") {
		t.Errorf("message should name both: %v", err)
	}
}

func TestOurOwnCaddyDoesNotConflict(t *testing.T) {
	if err := CheckPorts([]Listener{{Port: 80, Unit: "caddy"}, {Port: 443, Unit: "caddy"}}); err != nil {
		t.Errorf("re-running the installer should be allowed: %v", err)
	}
}

type fakeProber struct {
	units     []Unit
	listeners []Listener
	files     map[string]string
}

func (f fakeProber) Units() ([]Unit, error)         { return f.units, nil }
func (f fakeProber) Listeners() ([]Listener, error) { return f.listeners, nil }
func (f fakeProber) ReadFile(p string) ([]byte, error) {
	if v, ok := f.files[p]; ok {
		return []byte(v), nil
	}
	return nil, os.ErrNotExist
}

func prober() fakeProber {
	return fakeProber{
		units:     []Unit{{"postfix", "active"}, {"dovecot", "active"}, {"ssh", "active"}},
		listeners: []Listener{{25, "postfix"}, {22, "ssh"}},
		files:     map[string]string{"/etc/postfix/main.cf": "mydomain = example.com\n"},
	}
}

func TestSnapshotRecordsUnitsListenersAndDigests(t *testing.T) {
	s, err := Take(prober(), []string{"/etc/postfix/main.cf", "/etc/missing"})
	if err != nil {
		t.Fatalf("Take: %v", err)
	}
	if len(s.Units) != 3 {
		t.Errorf("units = %d, want 3", len(s.Units))
	}
	if len(s.Listeners) != 2 {
		t.Errorf("listeners = %d, want 2", len(s.Listeners))
	}
	if len(s.Files) != 1 {
		t.Fatalf("files = %d, want 1 (missing paths are skipped)", len(s.Files))
	}
	sum := sha256.Sum256([]byte("mydomain = example.com\n"))
	if s.Files[0].Digest != hex.EncodeToString(sum[:]) {
		t.Errorf("digest mismatch")
	}
}

func TestVerifyReportsNoChangeWhenNothingMoved(t *testing.T) {
	p := prober()
	paths := []string{"/etc/postfix/main.cf"}
	before, _ := Take(p, paths)
	after, _ := Take(p, paths)
	d := Verify(before, after)
	if !d.OK || len(d.ChangedUnits) != 0 || len(d.NewListeners) != 0 {
		t.Errorf("diff = %+v, want clean", d)
	}
}

func TestVerifyNamesTheUnitThatChanged(t *testing.T) {
	p := prober()
	before, _ := Take(p, nil)
	p.units = []Unit{{"postfix", "failed"}, {"dovecot", "active"}, {"ssh", "active"}}
	after, _ := Take(p, nil)
	d := Verify(before, after)
	if d.OK {
		t.Error("a failed postfix must not report OK")
	}
	if len(d.ChangedUnits) != 1 || d.ChangedUnits[0] != "postfix" {
		t.Errorf("changed units = %v, want [postfix]", d.ChangedUnits)
	}
}

func TestOurOwnListenersAreNotCountedAsNew(t *testing.T) {
	before, _ := Take(prober(), nil)
	p := prober()
	p.listeners = append(p.listeners, Listener{443, "caddy"}, Listener{25, "postfix"})
	after, _ := Take(p, nil)
	d := Verify(before, after)
	if !d.OK {
		t.Errorf("our own listener should be ignored: %+v", d)
	}
}

func TestInstallThenUninstallLeavesTheTreeUntouched(t *testing.T) {
	root := t.TempDir()
	postfix := filepath.Join(root, "etc/postfix/main.cf")
	if err := os.MkdirAll(filepath.Dir(postfix), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(postfix, []byte("mydomain = example.com\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("mydomain = example.com\n"))

	written, err := Install(root, map[string]string{
		"etc/vpn-over-https/config.json":      "{}",
		"etc/vpn-over-https/wg0.conf":         "[Interface]",
		"etc/systemd/system/wstunnel.service": "[Unit]",
	})
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if err := Uninstall(root, written); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}

	got, err := os.ReadFile(postfix)
	if err != nil {
		t.Fatalf("postfix config disappeared: %v", err)
	}
	if sha256.Sum256(got) != sum {
		t.Error("postfix config was modified")
	}

	var remaining []string
	filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() && strings.Contains(path, "vpn-over-https") {
			remaining = append(remaining, path)
		}
		return nil
	})
	if len(remaining) != 0 {
		t.Errorf("vpn files left behind: %v", remaining)
	}
}
