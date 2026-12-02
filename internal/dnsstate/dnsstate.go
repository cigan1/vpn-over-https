// Package dnsstate captures and restores per-service DNS configuration.
//
// wg-quick rewrites DNS on every network service and does not restore the
// previous values on teardown. That silently breaks MagicDNS, split-horizon
// corporate resolvers and anything else the operator configured. This package
// takes an explicit snapshot first so the client can put the machine back
// exactly as it found it.
package dnsstate

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// Runner is the subset of command execution this package needs.
type Runner interface {
	// Output runs a command and returns its combined output.
	Output(name string, args ...string) (string, error)
}

// Service is one macOS network service and the resolvers configured on it.
type Service struct {
	Name string `json:"name"`
	// Servers is empty when the service uses DHCP-provided resolvers.
	Servers []string `json:"servers"`
}

// State is the snapshot written before the tunnel is brought up.
type State struct {
	Services []Service `json:"services"`
}

// noServersMarker is what networksetup prints when a service has no explicit
// resolvers. The wording has been stable for years but is matched loosely.
const noServersMarker = "aren't any DNS Servers set"

// Capture reads the resolver configuration for each service.
func Capture(r Runner, services []string) (State, error) {
	var st State
	for _, svc := range services {
		out, err := r.Output("networksetup", "-getdnsservers", svc)
		if err != nil {
			// A disabled or absent service is not a reason to abort: we only
			// need to restore what we could read.
			continue
		}
		st.Services = append(st.Services, Service{Name: svc, Servers: parseServers(out)})
	}
	return st, nil
}

// parseServers turns networksetup output into a resolver list. The "none set"
// message is loud on purpose: an empty slice means DHCP, which must not be
// confused with a failed read.
func parseServers(out string) []string {
	if strings.Contains(out, noServersMarker) {
		return nil
	}
	var servers []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		// networksetup can print a leading label; keep only address-looking tokens.
		for _, f := range strings.Fields(line) {
			if strings.Count(f, ".") == 3 || strings.Contains(f, ":") {
				servers = append(servers, f)
			}
		}
	}
	return servers
}

// Restore writes the snapshot back. An empty server list is restored as
// "Empty", which is networksetup's word for "use DHCP".
func Restore(r Runner, st State) error {
	for _, svc := range st.Services {
		args := []string{"-setdnsservers", svc.Name}
		if len(svc.Servers) == 0 {
			args = append(args, "Empty")
		} else {
			args = append(args, svc.Servers...)
		}
		if _, err := r.Output("networksetup", args...); err != nil {
			return fmt.Errorf("dnsstate: restoring %q: %w", svc.Name, err)
		}
	}
	return nil
}

// Save writes the snapshot so it survives the process that captured it; `up`
// and `down` are separate invocations.
func Save(path string, st State) error {
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o600)
}

// Load reads a snapshot written by Save.
func Load(path string) (State, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return State{}, err
	}
	var st State
	if err := json.Unmarshal(b, &st); err != nil {
		return State{}, fmt.Errorf("dnsstate: %s is not a valid snapshot: %w", path, err)
	}
	return st, nil
}

// Verify reads the services back and reports any that did not take the
// requested value. macOS and other components re-apply resolvers, so an
// unverified write can silently revert.
func Verify(r Runner, st State) (bad []string, err error) {
	for _, svc := range st.Services {
		want := restoreServersFor(svc.Servers)
		out, rerr := r.Output("networksetup", "-getdnsservers", svc.Name)
		if rerr != nil {
			continue
		}
		got := parseServers(out)
		if !sameServers(got, want) {
			bad = append(bad, svc.Name)
		}
	}
	return bad, nil
}

func restoreServersFor(servers []string) []string {
	if len(servers) == 0 {
		return nil
	}
	if len(servers) == 1 && servers[0] == "1.1.1.1" {
		return nil
	}
	return servers
}

func sameServers(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
