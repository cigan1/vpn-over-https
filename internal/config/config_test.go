package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakeGen struct {
	keys [][2]string
	n    int
}

func (f *fakeGen) Generate() (string, string, error) {
	k := f.keys[f.n%len(f.keys)]
	f.n++
	return k[0], k[1], nil
}

func newGen() *fakeGen {
	return &fakeGen{keys: [][2]string{
		{"privA", "pubA"}, {"privB", "pubB"}, {"privC", "pubC"},
	}}
}

func cfg() Config {
	c := Default()
	c.Domain = "vpn.example.com"
	c.PathSecret = "s3cr3t"
	return c
}

func TestFirstPeerGetsTheFirstFreeAddress(t *testing.T) {
	c := cfg()
	p, priv, err := c.AddEnrolment(newGen(), "macbook", time.Unix(0, 0))
	if err != nil {
		t.Fatalf("AddEnrolment: %v", err)
	}
	if p.Address != "10.66.0.2/32" {
		t.Errorf("address = %q, want 10.66.0.2/32", p.Address)
	}
	if priv != "privA" {
		t.Errorf("private key = %q", priv)
	}
	if c.Find("macbook") == nil {
		t.Error("peer not recorded")
	}
}

func TestSecondPeerGetsTheNextAddressWithoutMovingTheFirst(t *testing.T) {
	c := cfg()
	g := newGen()
	if _, _, err := c.AddEnrolment(g, "macbook", time.Unix(0, 0)); err != nil {
		t.Fatal(err)
	}
	p, _, err := c.AddEnrolment(g, "mac-mini", time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	if p.Address != "10.66.0.3/32" {
		t.Errorf("second address = %q, want 10.66.0.3/32", p.Address)
	}
	if got := c.Find("macbook").Address; got != "10.66.0.2/32" {
		t.Errorf("first peer moved to %q", got)
	}
}

func TestDuplicateNameIsRefusedAndTheKeyIsUntouched(t *testing.T) {
	c := cfg()
	g := newGen()
	first, _, err := c.AddEnrolment(g, "macbook", time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = c.AddEnrolment(g, "macbook", time.Unix(0, 0))
	var exists ErrPeerExists
	if !errors.As(err, &exists) {
		t.Fatalf("err = %v, want ErrPeerExists", err)
	}
	if c.Find("macbook").PublicKey != first.PublicKey {
		t.Error("duplicate attempt replaced the existing key")
	}
	if len(c.Peers) != 1 {
		t.Errorf("peer count = %d, want 1", len(c.Peers))
	}
}

func TestRevokeKeepsTheOtherPeers(t *testing.T) {
	c := cfg()
	g := newGen()
	if _, _, err := c.AddEnrolment(g, "macbook", time.Unix(0, 0)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.AddEnrolment(g, "mac-mini", time.Unix(0, 0)); err != nil {
		t.Fatal(err)
	}
	if err := c.Revoke("macbook"); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	active := c.Active()
	if len(active) != 1 || active[0].Name != "mac-mini" {
		t.Errorf("active peers = %+v, want only mac-mini", active)
	}
}

func TestRevokingAnUnknownPeerListsTheEnrolledOnes(t *testing.T) {
	c := cfg()
	if _, _, err := c.AddEnrolment(newGen(), "macbook", time.Unix(0, 0)); err != nil {
		t.Fatal(err)
	}
	err := c.Revoke("ipad")
	var missing ErrPeerNotFound
	if !errors.As(err, &missing) {
		t.Fatalf("err = %v, want ErrPeerNotFound", err)
	}
	if !strings.Contains(err.Error(), "macbook") {
		t.Errorf("error does not name the enrolled peers: %v", err)
	}
}

func TestServerConfigCarriesMTU(t *testing.T) {
	c := cfg()
	out := c.RenderServerWireGuard("serverPriv")
	if !strings.Contains(out, "MTU = 1280") {
		t.Errorf("missing MTU 1280:\n%s", out)
	}
}

func TestServerConfigBindsNoPublicAddress(t *testing.T) {
	c := cfg()
	out := c.RenderServerWireGuard("serverPriv")
	if strings.Contains(out, "0.0.0.0") {
		t.Errorf("server config binds a public address:\n%s", out)
	}
}

func TestRevokedPeerIsAbsentFromTheRenderedConfig(t *testing.T) {
	c := cfg()
	g := newGen()
	if _, _, err := c.AddEnrolment(g, "macbook", time.Unix(0, 0)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.AddEnrolment(g, "mac-mini", time.Unix(0, 0)); err != nil {
		t.Fatal(err)
	}
	if err := c.Revoke("macbook"); err != nil {
		t.Fatal(err)
	}
	out := c.RenderServerWireGuard("serverPriv")
	if strings.Contains(out, "pubA") {
		t.Errorf("revoked key still rendered:\n%s", out)
	}
	if !strings.Contains(out, "pubB") {
		t.Errorf("active key missing:\n%s", out)
	}
}

func TestClientProfileCarriesNoDNS(t *testing.T) {
	c := cfg()
	p, _, err := c.AddEnrolment(newGen(), "macbook", time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	out := c.RenderClientProfile(p, "privA", "serverPub")
	if strings.Contains(out, "DNS") {
		t.Errorf("profile sets DNS, which wg-quick applies before the tunnel is usable:\n%s", out)
	}
	if !strings.Contains(out, "AllowedIPs = 0.0.0.0/0") {
		t.Errorf("full tunnel expected:\n%s", out)
	}
}

func TestCaddyfileServesTheDomainAndForwardsTheTunnelPath(t *testing.T) {
	out := cfg().RenderCaddyfile("admin@example.com")
	for _, want := range []string{
		"vpn.example.com {",
		"root * /srv/vpn-site",
		"reverse_proxy @tunnel 127.0.0.1:8081",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
}

func TestCaddyfileRenewsThirtyDaysBeforeExpiry(t *testing.T) {
	out := cfg().RenderCaddyfile("admin@example.com")
	if !strings.Contains(out, "renew_before 720h") {
		t.Errorf("renewal window missing:\n%s", out)
	}
}

func TestSummaryCarriesNoKeyMaterial(t *testing.T) {
	c := cfg()
	p, priv, err := c.AddEnrolment(newGen(), "macbook", time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	out := Summary(p, "/tmp/macbook.conf")
	if strings.Contains(out, priv) || strings.Contains(out, p.PublicKey) {
		t.Errorf("summary leaks key material: %q", out)
	}
	if !strings.Contains(out, p.Address) {
		t.Errorf("summary should name the address: %q", out)
	}
}

func TestProfileIsWrittenOwnerReadableOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "macbook.conf")
	if err := WriteProfile(path, "[Interface]\nPrivateKey = abc\n"); err != nil {
		t.Fatalf("WriteProfile: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("mode = %o, want 600", perm)
	}
}

func TestSubnetThatIsNot24IsRejected(t *testing.T) {
	c := cfg()
	c.Subnet = "10.66.0.0/16"
	if _, err := c.NextAddress(); err == nil {
		t.Error("expected an error for a /16 subnet")
	}
}

// SC-028-a: the profile sets Table = off, so wg-quick adds no routes and its
// route monitor never re-adds the endpoint's host route. With a 127.0.0.1
// endpoint that route sent loopback to the Wi-Fi gateway after every network
// change. The PostUp that re-pointed 127.0.0.1 at lo0 once is no longer needed.
func TestClientProfileLeavesRoutesToTheClient(t *testing.T) {
	c := cfg()
	p, _, err := c.AddEnrolment(newGen(), "macbook", time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	out := c.RenderClientProfile(p, "privA", "serverPub")
	iface := out[:strings.Index(out, "[Peer]")]
	if !strings.Contains(iface, "\nTable = off\n") {
		t.Errorf("[Interface] does not set Table = off:\n%s", out)
	}
	for _, gone := range []string{"PostUp", "PostDown", "lo0"} {
		if strings.Contains(out, gone) {
			t.Errorf("profile still carries %q:\n%s", gone, out)
		}
	}
	if err := CheckClientProfile(out); err != nil {
		t.Errorf("the rendered profile fails the client's own check: %v", err)
	}
}

// SC-028-b: the check reads Table the way wg-quick does: in [Interface]
// only, the key in any case, comments stripped, the last line winning, and
// the value exactly "off".
func TestProfileCheckReadsTableLikeWgQuick(t *testing.T) {
	const peer = "\n[Peer]\nEndpoint = 127.0.0.1:51820\n"
	for _, tc := range []struct {
		name, profile string
		ok            bool
	}{
		{"set", "[Interface]\nTable = off\n" + peer, true},
		{"spacing and key case", "[Interface]\n  table=off  \n" + peer, true},
		{"trailing comment", "[Interface]\nTable = off # routes are vpn-up.sh's\n" + peer, true},
		{"section case", "[interface]\nTable = off\n" + peer, true},
		{"missing", "[Interface]\nMTU = 1280\n" + peer, false},
		{"auto", "[Interface]\nTable = auto\n" + peer, false},
		{"value case", "[Interface]\nTable = Off\n" + peer, false},
		{"commented out", "[Interface]\n# Table = off\n" + peer, false},
		{"in [Peer]", "[Interface]\nMTU = 1280\n" + peer + "Table = off\n", false},
		{"overridden", "[Interface]\nTable = off\nTable = main\n" + peer, false},
		{"set last", "[Interface]\nTable = main\nTable = off\n" + peer, true},
		{"empty", "", false},
	} {
		err := CheckClientProfile(tc.profile)
		if (err == nil) != tc.ok {
			t.Errorf("%s: CheckClientProfile = %v, want ok=%v", tc.name, err, tc.ok)
		}
		if err != nil && !strings.Contains(err.Error(), "Table = off") {
			t.Errorf("%s: error %q does not say what to add", tc.name, err)
		}
	}
}
