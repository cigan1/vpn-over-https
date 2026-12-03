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
