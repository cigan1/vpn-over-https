package status

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

func TestNoInterfaceIsDown(t *testing.T) {
	s := Derive(Inputs{Now: now, EgressExpected: "104.131.180.113"})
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
		EgressIP:       "104.131.180.113",
		EgressExpected: "104.131.180.113",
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
		EgressExpected: "104.131.180.113",
	})
	if s.EgressOK {
		t.Error("egress must not match")
	}
}

func TestEmptyEgressIsNotOK(t *testing.T) {
	s := Derive(Inputs{Now: now, EgressExpected: "104.131.180.113"})
	if s.EgressOK {
		t.Error("unknown egress must not be reported as OK")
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
		EgressIP:       "104.131.180.113",
		EgressExpected: "104.131.180.113",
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
		EgressIP:       "104.131.180.113",
		EgressExpected: "104.131.180.113",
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
