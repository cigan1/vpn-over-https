package doctor

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// A macOS client with working routes, a live transport and a recent handshake.
// None of that implies that a new lookup or HTTPS request will succeed.
func clientProbe(_ context.Context, path string, args ...string) (string, int) {
	switch filepath.Base(path) {
	case "scutil":
		if args[0] == "--dns" {
			return "search domain[0] : PRIVATE\nnameserver[0] : 1.1.1.1\nnameserver[0] : 1.1.1.1\n", 0
		}
		return "HTTPSEnable : 1\nProxyAutoConfigURLString : https://PRIVATE\n", 0
	case "route":
		switch args[2] {
		case "default", "203.0.113.10":
			return "gateway: 10.0.0.1\ninterface: en0", 0
		case "127.0.0.1":
			return "interface: lo0", 0
		}
		return "interface: utun9", 0
	case "head":
		return "1234\n", 0
	case "lsof":
		if slices.Contains(args, "-a") && slices.Contains(args, "1234") {
			return "p1234\nn10.0.0.2:53011->203.0.113.10:443\n", 0
		}
	case "cat":
		if args[0] == "/var/run/wireguard/macbook.name" {
			return "utun9\n", 0
		}
	case "wg":
		switch strings.Join(args, " ") {
		case "show utun9 transfer":
			return "PRIVATE7=\t123\t456\n", 0
		case "show utun9 latest-handshakes":
			return fmt.Sprintf("PRIVATE7=\t%d\n", time.Now().Unix()), 0
		}
	case "pfctl":
		return "pass PRIVATE\n", 0
	case "nc":
		return "", 0
	case "dig":
		return "PRIVATE\n192.0.2.1\n", 0
	case "curl":
		if slices.Contains(args, "https://api.ipify.org") {
			return "203.0.113.10\n200 0.001 0.002 0.003 0.010 192.0.2.1", 0
		}
		return "PRIVATE\n200 0.001 0.002 0.003 0.010 192.0.2.2", 0
	}
	return "PRIVATE", 1
}

func TestRecorderDistinguishesDNSOutageFromLostTunnel(t *testing.T) {
	r := Recorder{StateDir: "/client with spaces/state", ExpectedIP: "203.0.113.10", TunnelDNS: "1.1.1.1", run: clientProbe}
	var log bytes.Buffer
	server, err := r.sample(context.Background(), &log, "")
	if err != nil || server != "192.0.2.1" {
		t.Fatalf("baseline server=%q err=%v\n%s", server, err, &log)
	}
	r.run = func(ctx context.Context, path string, args ...string) (string, int) {
		if path == "/usr/bin/dig" {
			return "PRIVATE", 9
		}
		if path == "/usr/bin/curl" && !slices.Contains(args, "api.ipify.org:443:192.0.2.1") {
			return "PRIVATE\n000 0 0 0 2.5 ", 6
		}
		return clientProbe(ctx, path, args...)
	}
	if _, err := r.sample(context.Background(), &log, server); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"endpoint=en0@10.0.0.1 loopback=lo0 dns=utun9 low=utun9 high=utun9",
		"resolvers=1.1.1.1 proxy=HTTPS guard_rules=1",
		"established443:1 [203.0.113.10]", "wg=utun9", "rx=123 tx=456",
		"result: VPN egress and Apple HTTPS verified", "direct_tunnel_dns=exit=9",
		"ipify: curl=6 (DNS)", "fixed: curl=0", "result: fixed-IP HTTPS works",
	} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("missing %q in:\n%s", want, &log)
		}
	}
	if strings.Contains(log.String(), "PRIVATE") {
		t.Fatal("log contains a raw peer key, response, proxy URL or search domain")
	}
}

func TestOfflineRecordPersistsLocalEvidenceWhileNetworkIsStuck(t *testing.T) {
	r := Recorder{StateDir: t.TempDir(), ExpectedIP: "203.0.113.10", TunnelDNS: "1.1.1.1"}
	r.run = func(ctx context.Context, path string, args ...string) (string, int) {
		switch filepath.Base(path) {
		case "curl", "nc", "dig":
			<-ctx.Done()
			return "", -1
		}
		return clientProbe(ctx, path, args...)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	local := make(chan string, 2)
	done := make(chan error, 1)
	go func() { done <- r.Record(ctx, notifyLocal(local)) }()
	select {
	case line := <-local:
		if !strings.Contains(line, "wg=utun9") {
			t.Fatalf("missing local evidence: %s", line)
		}
	case <-time.After(time.Second):
		t.Fatal("network probes blocked local recording")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("recording did not stop on cancellation")
	}
}

type notifyLocal chan string

func (w notifyLocal) Write(b []byte) (int, error) {
	if bytes.Contains(b, []byte("route default=")) {
		w <- string(b)
	}
	return len(b), nil
}

func TestRecorderDoesNotTreatHTTPErrorAsVerifiedEgress(t *testing.T) {
	r := Recorder{ExpectedIP: "203.0.113.10", run: func(context.Context, string, ...string) (string, int) {
		return "203.0.113.10\n503 0.01 0.02 0.03 0.04 192.0.2.1", 0
	}}
	p := r.https(context.Background(), "api.ipify.org", "")
	if p.ip != "" || !strings.Contains(r.assess(p, request{}, p), "failed") {
		t.Fatalf("HTTP failure accepted: %+v", p)
	}
}
