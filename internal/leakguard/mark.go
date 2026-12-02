package leakguard

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// Mark is the on-disk record that the guard was armed.
//
// `pfctl` needs root even to read an anchor, so an unprivileged menu bar app
// cannot observe pf directly. The root-owned enable path writes this instead,
// and the reader trusts it only while the tunnel is up. It records an action we
// took, not a guarantee about pf; the live check happens where root exists.
type Mark struct {
	Anchor string    `json:"anchor"`
	Rules  int       `json:"rules"`
	Armed  time.Time `json:"armed"`
}

// MarkPath is the record location for a state directory.
func MarkPath(stateDir string) string { return filepath.Join(stateDir, "leakguard.json") }

// WriteMark records an armed guard.
func WriteMark(stateDir string, rules int) error {
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(Mark{Anchor: Anchor, Rules: rules, Armed: time.Now().UTC()}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(MarkPath(stateDir), append(b, '\n'), 0o644)
}

// ReadMark returns the record, or nil when the guard is not armed.
func ReadMark(stateDir string) *Mark {
	b, err := os.ReadFile(MarkPath(stateDir))
	if err != nil {
		return nil
	}
	var m Mark
	if err := json.Unmarshal(b, &m); err != nil {
		return nil
	}
	// A record written by a different anchor is stale.
	if m.Anchor != Anchor {
		return nil
	}
	return &m
}

// ClearMark removes the record.
func ClearMark(stateDir string) error {
	err := os.Remove(MarkPath(stateDir))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}
