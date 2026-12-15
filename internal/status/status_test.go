package status

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

func TestDNSProtectionRequiresTheTunnelRoute(t *testing.T) {
	for _, tc := range []struct {
		route string
		want  bool
	}{{"en0", false}, {"utun7", false}, {"utun6", true}} {
		t.Run(tc.route, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("PATH", dir)
			for name, body := range map[string]string{
				"networksetup": `echo "1.1.1.1"`,
				"scutil":       `echo "nameserver[0] : 1.1.1.1"`,
				"route":        `echo "interface: ` + tc.route + `"`,
			} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			c := Collector{StateDir: dir}
			if got := c.readProtection(context.Background(), "utun6").DNSOverridden; got != tc.want {
				t.Fatalf("resolver routed over %s: DNS via tunnel = %t, want %t", tc.route, got, tc.want)
			}
		})
	}
}

func TestWidgetLoadsClientIdentityWithoutStateConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".vpn-over-https")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config"), []byte("ENDPOINT_DOMAIN=vpn.example.com\nEXPECTED_IP=203.0.113.10\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := LoadConfig(filepath.Join(home, "Library", "Application Support", "VPNWidget"))
	if cfg.ExpectedEgress != "203.0.113.10" || cfg.Endpoint != "vpn.example.com" {
		t.Fatalf("widget has no deployment identity: %+v", cfg)
	}
	if cfg := LoadConfig(t.TempDir()); cfg != (Config{}) {
		t.Fatalf("unrelated state directory inherited widget settings: %+v", cfg)
	}
}

func TestNoInterfaceIsDown(t *testing.T) {
	s := Derive(Inputs{Now: now, EgressExpected: "203.0.113.10"})
	if s.State != Down {
		t.Errorf("state = %q, want down", s.State)
	}
}

func TestFreshHandshakeIsConnected(t *testing.T) {
	s := Derive(Inputs{
		Now:       now,
		Interface: "utun11",
		Handshake: now.Add(-10 * time.Second),
	})
	if s.State != Connected {
		t.Errorf("state = %q, want connected", s.State)
	}
	if s.HandshakeAgeSeconds != 10 {
		t.Errorf("handshake age = %d, want 10", s.HandshakeAgeSeconds)
	}
}

// An interface with a dead handshake looks present but carries nothing; this is
// the state a naive "is utun up" check would report as healthy.
func TestStaleHandshakeIsDegraded(t *testing.T) {
	s := Derive(Inputs{
		Now:       now,
		Interface: "utun11",
		Handshake: now.Add(-10 * time.Minute),
	})
	if s.State != Degraded {
		t.Errorf("state = %q, want degraded", s.State)
	}
}

func TestInterfaceWithoutHandshakeIsDegraded(t *testing.T) {
	s := Derive(Inputs{Now: now, Interface: "utun11"})
	if s.State != Degraded {
		t.Errorf("state = %q, want degraded", s.State)
	}
}

func TestUptimeCountsFromFirstConnected(t *testing.T) {
	s := Derive(Inputs{
		Now:         now,
		Interface:   "utun11",
		Handshake:   now,
		ConnectedAt: now.Add(-2 * time.Hour),
	})
	if s.UptimeSeconds != 7200 {
		t.Errorf("uptime = %d, want 7200", s.UptimeSeconds)
	}
}

func TestRatesUseThePreviousSample(t *testing.T) {
	s := Derive(Inputs{
		Now:       now,
		Interface: "utun11",
		Handshake: now,
		RxBytes:   2_000_000,
		TxBytes:   1_000_000,
		Previous: &Sample{
			At:      now.Add(-5 * time.Second),
			RxBytes: 1_000_000,
			TxBytes: 500_000,
		},
	})
	// 1,000,000 bytes in 5s = 1,600,000 bits/s
	if s.RxRateBps != 1_600_000 {
		t.Errorf("rx rate = %d, want 1600000", s.RxRateBps)
	}
	if s.TxRateBps != 800_000 {
		t.Errorf("tx rate = %d, want 800000", s.TxRateBps)
	}
}

func TestNoPreviousSampleMeansNoRate(t *testing.T) {
	s := Derive(Inputs{Now: now, Interface: "utun11", Handshake: now, RxBytes: 999})
	if s.RxRateBps != 0 {
		t.Errorf("rx rate = %d, want 0 on first sample", s.RxRateBps)
	}
}

// Counters reset when the interface is recreated; a decrease must not produce a
// huge bogus rate.
func TestCounterResetDoesNotProduceANegativeRate(t *testing.T) {
	s := Derive(Inputs{
		Now:       now,
		Interface: "utun11",
		Handshake: now,
		RxBytes:   100,
		Previous:  &Sample{At: now.Add(-5 * time.Second), RxBytes: 1_000_000},
	})
	if s.RxRateBps != 0 {
		t.Errorf("rx rate = %d, want 0 after a counter reset", s.RxRateBps)
	}
}

func TestEgressMatchIsReportedOK(t *testing.T) {
	s := Derive(Inputs{
		Now:            now,
		Interface:      "utun11",
		Handshake:      now,
		EgressIP:       "203.0.113.10",
		EgressExpected: "203.0.113.10",
	})
	if !s.EgressOK {
		t.Error("egress should match")
	}
}

// A wrong egress is the failure the widget exists to surface: the tunnel is up
// but traffic is leaving through the ISP.
func TestEgressMismatchIsNotOK(t *testing.T) {
	s := Derive(Inputs{
		Now:            now,
		Interface:      "utun11",
		Handshake:      now,
		EgressIP:       "98.115.135.188",
		EgressExpected: "203.0.113.10",
	})
	if s.EgressOK {
		t.Error("egress must not match")
	}
}

func TestEmptyEgressIsNotOK(t *testing.T) {
	s := Derive(Inputs{Now: now, EgressExpected: "203.0.113.10"})
	if s.EgressOK {
		t.Error("unknown egress must not be reported as OK")
	}
}

func TestFailedRefreshCannotKeepTheWidgetGreen(t *testing.T) {
	dir := t.TempDir()
	// Fail even with a fresh handshake, just as a DNS outage can.
	if err := os.WriteFile(filepath.Join(dir, "curl"), []byte("#!/bin/sh\nexit 6\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	wg := filepath.Join(dir, "wg")
	script := `#!/bin/sh
case "$*" in
  'show interfaces') echo utun9 ;;
  'show utun9 latest-handshakes') echo 'peer7= ` + strconv.FormatInt(time.Now().Unix(), 10) + `' ;;
  'show utun9 transfer') echo 'peer7= 123 456' ;;
esac`
	if err := os.WriteFile(wg, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	c := Collector{StateDir: dir, ExpectedEgress: "127.0.0.1", WG: wg}
	c.writeMarks(marks{Interface: "utun9", EgressIP: c.ExpectedEgress, EgressAt: time.Now().Add(-2 * time.Minute)})
	s := c.Collect(context.Background())
	if s.EgressOK || s.State != Degraded || s.EgressIP != "" || s.EgressCheckedAt != "" ||
		!strings.Contains(s.LastError, "egress") || s.HandshakeAgeSeconds > 5 {
		t.Fatalf("failed refresh reused old verification: %+v", s)
	}
	if c.readMarks().EgressIP != "" {
		t.Fatal("expired egress still stored as verified")
	}
}

func TestUnprivilegedWidgetRechecksOnInterfaceChange(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	for name, script := range map[string]string{
		"ifconfig": `echo 'utun1: flags=8051
    inet 10.66.0.20
en0: flags=8863
    inet 10.66.0.2
utun9: flags=8051
    inet 10.66.0.2 --> 10.66.0.2'`,
		"curl": "exit 28",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	c := Collector{StateDir: dir, ExpectedEgress: "127.0.0.1", WG: filepath.Join(dir, "missing-wg")}
	c.writeMarks(marks{Interface: "utun2", EgressIP: c.ExpectedEgress, EgressAt: time.Now()})
	s := c.Collect(context.Background())
	if s.Interface != "utun9" || s.State != Degraded || s.EgressOK {
		t.Fatalf("new tunnel inherited the last tunnel's success: %+v", s)
	}
}

func TestSnapshotIsWrittenAtomicallyAndIsReadable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vpn.json")
	s := Derive(Inputs{Now: now, Interface: "utun11", Handshake: now})
	if err := WriteAtomically(path, s); err != nil {
		t.Fatalf("write: %v", err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	var back Snapshot
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if back.Schema != "vpn-status/v1" || back.State != Connected {
		t.Errorf("unexpected round trip: %+v", back)
	}
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Error("temporary file was left behind")
	}
}

// Unprivileged reads cannot see the interface, but a matching egress address
// still proves the tunnel is carrying traffic.
func TestMatchingEgressOutranksAMissingInterface(t *testing.T) {
	s := Derive(Inputs{
		Now:            now,
		EgressIP:       "203.0.113.10",
		EgressExpected: "203.0.113.10",
	})
	if s.State != Connected {
		t.Errorf("state = %q, want connected when egress matches", s.State)
	}
}

func TestStaleHandshakeStillConnectedWhenEgressMatches(t *testing.T) {
	s := Derive(Inputs{
		Now:            now,
		Interface:      "utun11",
		Handshake:      now.Add(-time.Hour),
		EgressIP:       "203.0.113.10",
		EgressExpected: "203.0.113.10",
	})
	if s.State != Connected {
		t.Errorf("state = %q, want connected", s.State)
	}
}

// Real `netstat -ib` shape: two rows per interface, only the addressed one has
// the full column set.
func TestParseNetstatBytesReadsTheAddressedRow(t *testing.T) {
	out := "Name       Mtu   Network       Address            Ipkts Ierrs     Ibytes    Opkts Oerrs     Obytes  Coll\n" +
		"utun11     1280  <Link#36>                       232614     0  203099000   117318     0   99959838     0\n" +
		"utun11     1280  10.66.0.2/32  10.66.0.2         232614     -  203099000   117318     -   99959838     -\n"
	rx, tx := ParseNetstatBytes(out, "utun11")
	if rx != 203099000 || tx != 99959838 {
		t.Errorf("got rx=%d tx=%d, want 203099000/99959838", rx, tx)
	}
}

func TestParseNetstatBytesIgnoresOtherInterfaces(t *testing.T) {
	out := "en0  1500  192.168.1.5  192.168.1.5  10 0 100 10 0 200 0\n"
	rx, tx := ParseNetstatBytes(out, "utun11")
	if rx != 0 || tx != 0 {
		t.Errorf("got %d/%d for a missing interface", rx, tx)
	}
}

// The endpoint accepts only 443, so an ICMP probe waits out its timeout on
// every collection. A TCP handshake is both correct and fast.
func TestTCPLatencyMeasuresAHandshake(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			conn.Close()
		}
	}()
	_, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)
	c := &Collector{}
	if got := c.tcpLatency("127.0.0.1", port); got < 0 {
		t.Errorf("latency = %d, want >= 0", got)
	}
}

func TestTCPLatencyOnAClosedPortReturnsZeroQuickly(t *testing.T) {
	c := &Collector{}
	start := time.Now()
	got := c.tcpLatency("127.0.0.1", 1)
	if got != 0 {
		t.Errorf("latency = %d, want 0 for a refused port", got)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("probe took %v, expected it to fail fast", elapsed)
	}
}
