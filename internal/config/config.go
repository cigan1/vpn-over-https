// Package config holds the deployment model and the files rendered from it.
//
// The server was previously configured by running a shell script and editing
// files in place. This package makes that state explicit and testable: peers,
// their addresses, and the exact text of the WireGuard and Caddy configs.
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// Peer is one enrolled device.
type Peer struct {
	Name      string    `json:"name"`
	PublicKey string    `json:"public_key"`
	Address   string    `json:"address"`
	Added     time.Time `json:"added"`
	Revoked   bool      `json:"revoked,omitempty"`
}

// Config is the deployment.
type Config struct {
	Domain     string `json:"domain"`
	PathSecret string `json:"path_secret"`

	Subnet     string `json:"subnet"`
	WGServerIP string `json:"wg_server_ip"`
	WGPort     int    `json:"wg_port"`
	WSPort     int    `json:"ws_port"`
	MTU        int    `json:"mtu"`
	SiteRoot   string `json:"site_root"`

	Peers []Peer `json:"peers"`
}

// Default returns the layout this project ships.
func Default() Config {
	return Config{
		Subnet:     "10.66.0.0/24",
		WGServerIP: "10.66.0.1",
		WGPort:     51820,
		WSPort:     8081,
		MTU:        1280,
		SiteRoot:   "/srv/vpn-site",
	}
}

// Load reads a config file, applying defaults for anything absent.
func Load(path string) (Config, error) {
	c := Default()
	b, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("config: %s is not valid: %w", path, err)
	}
	if c.Subnet == "" {
		c.Subnet = "10.66.0.0/24"
	}
	if c.MTU == 0 {
		c.MTU = 1280
	}
	return c, nil
}

// Save writes the config atomically.
func (c Config) Save(path string) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Active returns the peers still allowed to connect, sorted by name.
func (c Config) Active() []Peer {
	var out []Peer
	for _, p := range c.Peers {
		if !p.Revoked {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Find returns the peer with that name, revoked or not.
func (c Config) Find(name string) *Peer {
	for i := range c.Peers {
		if c.Peers[i].Name == name {
			return &c.Peers[i]
		}
	}
	return nil
}

// WriteProfile writes a client profile with permissions only the owner can
// read. A profile contains a private key.
func WriteProfile(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
