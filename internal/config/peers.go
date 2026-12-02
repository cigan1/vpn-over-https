package config

import (
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// Generator produces a WireGuard keypair. It is an interface so tests do not
// need `wg` installed, which matters because CI runs on Linux without it.
type Generator interface {
	Generate() (privateKey, publicKey string, err error)
}

// WGGenerator shells out to the real tools.
type WGGenerator struct{}

func (WGGenerator) Generate() (string, string, error) {
	priv, err := exec.Command("wg", "genkey").Output()
	if err != nil {
		return "", "", fmt.Errorf("config: wg genkey: %w", err)
	}
	cmd := exec.Command("wg", "pubkey")
	cmd.Stdin = strings.NewReader(string(priv))
	pub, err := cmd.Output()
	if err != nil {
		return "", "", fmt.Errorf("config: wg pubkey: %w", err)
	}
	return trimNewline(string(priv)), trimNewline(string(pub)), nil
}

func trimNewline(s string) string {
	for len(s) > 0 && (s[len(s)-1] == '\n' || s[len(s)-1] == '\r') {
		s = s[:len(s)-1]
	}
	return s
}

// ErrPeerExists is returned when a name is already enrolled.
type ErrPeerExists struct{ Name string }

func (e ErrPeerExists) Error() string {
	return fmt.Sprintf("peer %s already exists; use --rotate to replace its key", e.Name)
}

// ErrPeerNotFound is returned when a name is not enrolled.
type ErrPeerNotFound struct {
	Name  string
	Known []string
}

func (e ErrPeerNotFound) Error() string {
	return fmt.Sprintf("peer %s not found; enrolled: %v", e.Name, e.Known)
}

// NextAddress returns the next free address in the tunnel subnet, skipping the
// server address and anything already assigned.
func (c Config) NextAddress() (string, error) {
	base, err := parseSubnetBase(c.Subnet)
	if err != nil {
		return "", err
	}
	used := map[int]bool{1: true} // the server
	for _, p := range c.Peers {
		if n, ok := addressHost(p.Address); ok {
			used[n] = true
		}
	}
	for host := 2; host < 255; host++ {
		if !used[host] {
			return fmt.Sprintf("%s.%d/32", base, host), nil
		}
	}
	return "", fmt.Errorf("config: %s has no free addresses", c.Subnet)
}

// parseSubnetBase turns 10.66.0.0/24 into 10.66.0.
func parseSubnetBase(subnet string) (string, error) {
	var a, b, c, d, bits int
	n, err := fmt.Sscanf(subnet, "%d.%d.%d.%d/%d", &a, &b, &c, &d, &bits)
	if n < 4 || err != nil {
		return "", fmt.Errorf("config: cannot parse subnet %q", subnet)
	}
	if bits != 24 {
		return "", fmt.Errorf("config: only /24 subnets are supported, got %q", subnet)
	}
	return fmt.Sprintf("%d.%d.%d", a, b, c), nil
}

// addressHost returns the host octet of an address like 10.66.0.2/32.
func addressHost(addr string) (int, bool) {
	var a, b, c, host int
	n, err := fmt.Sscanf(addr, "%d.%d.%d.%d/32", &a, &b, &c, &host)
	if n != 4 || err != nil {
		return 0, false
	}
	return host, true
}

// AddEnrolment appends a peer and returns it with a freshly generated keypair.
func (c *Config) AddEnrolment(gen Generator, name string, now time.Time) (Peer, string, error) {
	if c.Find(name) != nil {
		return Peer{}, "", ErrPeerExists{Name: name}
	}
	priv, pub, err := gen.Generate()
	if err != nil {
		return Peer{}, "", err
	}
	addr, err := c.NextAddress()
	if err != nil {
		return Peer{}, "", err
	}
	peer := Peer{
		Name:      name,
		PublicKey: pub,
		Address:   addr,
		Added:     now.UTC(),
	}
	c.Peers = append(c.Peers, peer)
	return peer, priv, nil
}

// Revoke marks a peer revoked, leaving its record and key in place so the
// public key can be recognised later if it ever reappears.
func (c *Config) Revoke(name string) error {
	p := c.Find(name)
	if p == nil {
		known := make([]string, 0, len(c.Peers))
		for _, peer := range c.Peers {
			known = append(known, peer.Name)
		}
		return ErrPeerNotFound{Name: name, Known: known}
	}
	p.Revoked = true
	return nil
}
