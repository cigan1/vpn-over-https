package leakguard

import (
	"fmt"
	"strconv"
	"strings"
)

// Runner executes pfctl. It exists so the command sequence can be tested
// without touching the live firewall.
type Runner interface {
	// Run executes a command and returns combined output.
	Run(name string, args ...string) (string, error)
	// RunWithStdin executes a command with the ruleset on standard input.
	RunWithStdin(stdin, name string, args ...string) (string, error)
}

// Enable loads the ruleset and turns pf on.
func Enable(r Runner, c Config) error {
	rules, err := Render(c)
	if err != nil {
		return err
	}
	if _, err := r.RunWithStdin(rules, "pfctl", "-a", Anchor, "-f", "-"); err != nil {
		return fmt.Errorf("leakguard: loading rules: %w", err)
	}
	// -E takes a reference and returns a token; a failure here only means pf
	// was already enabled, which is fine.
	_, _ = r.Run("pfctl", "-E")
	return nil
}

// Disable flushes the anchor. It does not call -X, because something else on
// the system may hold a reference; leaving pf enabled with no rules is the
// same as disabled for our purposes and cannot break other components.
func Disable(r Runner) error {
	if _, err := r.Run("pfctl", "-a", Anchor, "-F", "rules"); err != nil {
		return fmt.Errorf("leakguard: flushing rules: %w", err)
	}
	return nil
}

// Loaded reports how many rules are loaded in the anchor.
func Loaded(r Runner) (int, error) {
	out, err := r.Run("pfctl", "-a", Anchor, "-sr")
	if err != nil {
		return 0, err
	}
	n := 0
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) != "" {
			n++
		}
	}
	return n, nil
}

// ExitCodeOf is a helper for callers that need the raw code in messages.
func ExitCodeOf(code int) string { return strconv.Itoa(code) }
