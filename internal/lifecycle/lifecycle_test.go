package lifecycle

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScriptIsFoundInVPNdir(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "vpn-up.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VPN_DIR", dir)
	got, err := ScriptPath("vpn-up.sh")
	if err != nil {
		t.Fatalf("ScriptPath: %v", err)
	}
	if got != filepath.Join(dir, "vpn-up.sh") {
		t.Errorf("path = %q", got)
	}
}

func TestMissingScriptNamesWhereItLooked(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("VPN_DIR", dir)
	_, err := ScriptPath("vpn-up.sh")
	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), "vpn-up.sh") {
		t.Errorf("error should name the script: %v", err)
	}
}

func TestNonRootIsRefusedWithAnActionableMessage(t *testing.T) {
	err := RequireRoot("up", 501)
	var notRoot ErrNotRoot
	if !errors.As(err, &notRoot) {
		t.Fatalf("err = %v, want ErrNotRoot", err)
	}
	if !strings.Contains(err.Error(), "sudo") {
		t.Errorf("message should say what to do: %v", err)
	}
	if err := RequireRoot("up", 0); err != nil {
		t.Errorf("root should be allowed: %v", err)
	}
}

// SC-024-a: a binary started through a symlink on PATH, such as
// /usr/local/bin/vpnctl, still finds the scripts beside its real location.
func TestScriptIsFoundThroughASymlinkedBinary(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(home, "bin", "vpnctl")
	for _, f := range []string{real, filepath.Join(home, "vpn-up.sh")} {
		if err := os.WriteFile(f, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(t.TempDir(), "vpnctl")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	got, err := scriptNextTo(link, "vpn-up.sh")
	if err != nil {
		t.Fatalf("scriptNextTo via symlink: %v", err)
	}
	want, _ := filepath.EvalSymlinks(filepath.Join(home, "vpn-up.sh"))
	if g, _ := filepath.EvalSymlinks(got); g != want {
		t.Errorf("path = %q, want %q", got, want)
	}
}
