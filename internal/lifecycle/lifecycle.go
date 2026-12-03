// Package lifecycle resolves and runs the connect/disconnect scripts.
//
// The connect path touches the system (routes, DNS, interfaces), so it stays in
// shell for now. This package exists so the operator has one command surface
// instead of remembering which script lives where.
package lifecycle

import (
	"fmt"
	"os"
	"path/filepath"
)

// ScriptPath finds a sibling script next to the installed binary.
//
// The binary lives in <dir>/bin/vpnctl and the scripts in <dir>, so the lookup
// walks up one level rather than depending on the working directory.
func ScriptPath(name string) (string, error) {
	if dir := os.Getenv("VPN_DIR"); dir != "" {
		p := filepath.Join(dir, name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
		return "", fmt.Errorf("lifecycle: %s not found in $VPN_DIR", name)
	}
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("lifecycle: cannot locate the binary: %w", err)
	}
	return scriptNextTo(exe, name)
}

// scriptNextTo finds name one level above the directory holding exe. A symlink
// such as /usr/local/bin/vpnctl is resolved first; on macOS os.Executable
// returns the path the binary was started by, which would put the lookup in
// /usr/local.
func scriptNextTo(exe, name string) (string, error) {
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	candidate := filepath.Clean(filepath.Join(filepath.Dir(exe), "..", name))
	if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
		return candidate, nil
	}
	return "", fmt.Errorf("lifecycle: %s not found next to the binary (looked in %s)", name, candidate)
}

// ErrNotRoot is returned when the caller lacks the privileges to change the
// network.
type ErrNotRoot struct{ Action string }

func (e ErrNotRoot) Error() string {
	return fmt.Sprintf("%s changes routing and DNS; run it with sudo", e.Action)
}

// RequireRoot reports whether the process may proceed.
func RequireRoot(action string, euid int) error {
	if euid != 0 {
		return ErrNotRoot{Action: action}
	}
	return nil
}
