package installer

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
)

// Unit is one systemd unit and its state.
type Unit struct {
	Name  string `json:"name"`
	State string `json:"state"`
}

// File is one watched path and its content digest.
type File struct {
	Path   string `json:"path"`
	Digest string `json:"digest"`
}

// Snapshot records what the host looked like before anything was installed.
type Snapshot struct {
	Units     []Unit     `json:"units"`
	Listeners []Listener `json:"listeners"`
	Files     []File     `json:"files"`
}

// Prober is the host, behind an interface so tests need no systemd and no root.
type Prober interface {
	Units() ([]Unit, error)
	Listeners() ([]Listener, error)
	ReadFile(path string) ([]byte, error)
}

// Take captures a snapshot.
func Take(p Prober, watched []string) (Snapshot, error) {
	var s Snapshot
	units, err := p.Units()
	if err != nil {
		return s, err
	}
	s.Units = units
	listeners, err := p.Listeners()
	if err != nil {
		return s, err
	}
	s.Listeners = listeners
	for _, path := range watched {
		b, err := p.ReadFile(path)
		if err != nil {
			continue
		}
		sum := sha256.Sum256(b)
		s.Files = append(s.Files, File{Path: path, Digest: hex.EncodeToString(sum[:])})
	}
	sort.Slice(s.Files, func(i, j int) bool { return s.Files[i].Path < s.Files[j].Path })
	return s, nil
}

// Diff is what changed between two snapshots.
type Diff struct {
	ChangedUnits []string   `json:"changed_units"`
	NewListeners []Listener `json:"new_listeners"`
	ChangedFiles []string   `json:"changed_files"`
	OK           bool       `json:"ok"`
}

// Verify compares before and after.
//
// A changed unit is the signal that installing the gateway disturbed something
// else on the host, which on a mail server is the whole point of checking.
func Verify(before, after Snapshot) Diff {
	d := Diff{OK: true}

	prev := map[string]string{}
	for _, u := range before.Units {
		prev[u.Name] = u.State
	}
	for _, u := range after.Units {
		if state, known := prev[u.Name]; known && state != u.State {
			d.ChangedUnits = append(d.ChangedUnits, u.Name)
		}
	}

	had := map[int]bool{}
	for _, l := range before.Listeners {
		had[l.Port] = true
	}
	for _, l := range after.Listeners {
		if !had[l.Port] && !isOurUnit(l.Unit) {
			d.NewListeners = append(d.NewListeners, l)
		}
	}

	prevDigest := map[string]string{}
	for _, f := range before.Files {
		prevDigest[f.Path] = f.Digest
	}
	for _, f := range after.Files {
		if sum, known := prevDigest[f.Path]; known && sum != f.Digest {
			d.ChangedFiles = append(d.ChangedFiles, f.Path)
		}
	}

	sort.Strings(d.ChangedUnits)
	sort.Strings(d.ChangedFiles)
	d.OK = len(d.ChangedUnits) == 0 && len(d.NewListeners) == 0 && len(d.ChangedFiles) == 0
	return d
}

func isOurUnit(name string) bool {
	return name == "caddy" || name == "wstunnel" || name == "wg-quick@wg0"
}
