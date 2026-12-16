package netwatch

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"
)

// Output of `route -n get default` on the Mac, while the tunnel's /1 routes
// were installed on utun6.
const macDefault = `   route to: default
destination: default
       mask: default
    gateway: 10.165.192.1
  interface: en0
      flags: <UP,GATEWAY,DONE,STATIC,PRCLONING,GLOBAL>
 recvpipe  sendpipe  ssthresh  rtt,msec    rttvar  hopcount      mtu     expire
       0         0         0         0         0         0      1500         0
`

// The server route after the Wi-Fi switch purged the pin: it now matches
// 0.0.0.0/1 and loops into the tunnel.
const macEndpointInTunnel = `   route to: 203.0.113.10
destination: 0.0.0.0
       mask: 128.0.0.0
  interface: utun6
      flags: <UP,DONE,STATIC,PRCLONING>
`

var (
	built  = Route{Iface: "en0", Gateway: "10.165.192.1"}
	myAddr = netip.MustParseAddr("10.165.192.77")
	path   = Path{Route: built, Addrs: []netip.Addr{myAddr}}
)

func steady() Sample { return Sample{Default: built, Endpoint: built, Addrs: []netip.Addr{myAddr}} }

// SC-025-a: a reading of the real macOS output keeps interface and gateway.
func TestParseRouteReadsMacOutput(t *testing.T) {
	if got := ParseRoute(macDefault); got != built {
		t.Fatalf("ParseRoute(default) = %+v, want %+v", got, built)
	}
	got := ParseRoute(macEndpointInTunnel)
	if got.Iface != "utun6" || got.Gateway != "" {
		t.Fatalf("ParseRoute(endpoint) = %+v, want utun6 with no gateway", got)
	}
	if got := ParseRoute("route: writing to routing socket: not in table\n"); got != (Route{}) {
		t.Fatalf("a failed lookup parsed as %+v, want the zero route", got)
	}
}

// SC-025-b: joining another network moves the default route, so the tunnel's
// path is gone even though its routes are still installed.
func TestNetworkSwitchIsAMove(t *testing.T) {
	for name, s := range map[string]Sample{
		"new gateway":   {Default: Route{"en0", "10.205.82.213"}, Endpoint: built, Addrs: []netip.Addr{myAddr}},
		"new interface": {Default: Route{"en7", "10.165.192.1"}, Endpoint: built, Addrs: []netip.Addr{myAddr}},
	} {
		v, why := Judge(path, s)
		if v != Moved {
			t.Errorf("%s: verdict %v, want Moved", name, v)
		}
		if !strings.Contains(why, "network changed") {
			t.Errorf("%s: reason %q does not say the network changed", name, why)
		}
	}
}

// SC-025-c: two networks can share a gateway address (every iPhone hotspot is
// 172.20.10.1). The pin is purged with the old address, so the server route
// leaving the gateway is the signal there.
func TestServerRouteLeavingTheGatewayIsAMove(t *testing.T) {
	s := Sample{Default: built, Endpoint: ParseRoute(macEndpointInTunnel), Addrs: []netip.Addr{myAddr}}
	v, why := Judge(path, s)
	if v != Moved {
		t.Fatalf("verdict %v, want Moved", v)
	}
	if !strings.Contains(why, "utun6") {
		t.Fatalf("reason %q does not name where the server route went", why)
	}
}

// SC-025-o: a switch between two networks that share a gateway address
// (192.168.1.1 on most home routers) leaves both routes reading the same if
// the pin outlives the old address. The address the transport left from is
// gone, and with it the connection, so that alone is a move. The network can
// still be joining, with no address yet; that is a wait, not a move.
func TestSameGatewayNewAddressIsAMove(t *testing.T) {
	home := Route{Iface: "en0", Gateway: "192.168.1.1"}
	base := Path{Route: home, Addrs: []netip.Addr{netip.MustParseAddr("192.168.1.23")}}
	s := Sample{Default: home, Endpoint: home, Addrs: []netip.Addr{netip.MustParseAddr("192.168.1.57")}}
	v, why := Judge(base, s)
	if v != Moved {
		t.Fatalf("verdict %v, want Moved", v)
	}
	if !strings.Contains(why, "192.168.1.57") || !strings.Contains(why, "192.168.1.23") {
		t.Fatalf("reason %q does not name the old and new addresses", why)
	}
	s.Addrs = append(s.Addrs, netip.MustParseAddr("192.168.1.23"))
	if v, why := Judge(base, s); v != Steady {
		t.Fatalf("an extra address with the original kept judged %v (%q), want Steady", v, why)
	}
	if v, _ := Judge(base, Sample{Endpoint: home}); v != Offline {
		t.Fatalf("no default route and no address judged %v, want Offline", v)
	}
	if v, _ := Judge(Path{Route: home}, Sample{Default: home, Endpoint: home}); v != Steady {
		t.Fatalf("with no recorded address the check must be skipped, got %v", v)
	}
}

// SC-025-p: the transport's source is an ordinary IPv4 address. A
// self-assigned 169.254 address appears while DHCP is pending and IPv6 is not
// used by the transport, so neither counts as keeping the old network.
func TestInterfaceAddrsKeepsUsableIPv4(t *testing.T) {
	in := []net.Addr{
		&net.IPNet{IP: net.ParseIP("192.168.1.23"), Mask: net.CIDRMask(24, 32)},
		&net.IPNet{IP: net.ParseIP("169.254.10.2"), Mask: net.CIDRMask(16, 32)},
		&net.IPNet{IP: net.ParseIP("fe80::1"), Mask: net.CIDRMask(64, 128)},
		&net.IPNet{IP: net.ParseIP("2001:db8::7"), Mask: net.CIDRMask(64, 128)},
	}
	got := usableIPv4(in)
	if len(got) != 1 || got[0] != netip.MustParseAddr("192.168.1.23") {
		t.Fatalf("usableIPv4 = %v, want [192.168.1.23]", got)
	}
	if got := InterfaceAddrs("nosuch99"); got != nil {
		t.Fatalf("a missing interface has addresses %v", got)
	}
	ifs, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	for _, ifi := range ifs {
		if ifi.Flags&net.FlagLoopback != 0 {
			if got := InterfaceAddrs(ifi.Name); !slices.Contains(got, netip.MustParseAddr("127.0.0.1")) {
				t.Fatalf("InterfaceAddrs(%s) = %v, want 127.0.0.1 among them", ifi.Name, got)
			}
			return
		}
	}
	t.Skip("no loopback interface")
}

// SC-025-d: with no default route there is nothing to fall back to yet, and
// the same network often returns. That is not a reason to disconnect.
func TestNoDefaultRouteWaits(t *testing.T) {
	v, _ := Judge(path, Sample{Endpoint: ParseRoute(macEndpointInTunnel)})
	if v != Offline {
		t.Fatalf("verdict %v, want Offline", v)
	}
	if v, _ := Judge(path, steady()); v != Steady {
		t.Fatalf("unchanged path judged %v, want Steady", v)
	}
}

// feed returns a sampler that plays back samples and then repeats the last.
func feed(samples ...Sample) func(context.Context) Sample {
	i := 0
	return func(context.Context) Sample {
		s := samples[min(i, len(samples)-1)]
		i++
		return s
	}
}

func always(context.Context) bool { return true }

var moved = Sample{Default: Route{"en0", "10.205.82.213"}, Endpoint: built, Addrs: []netip.Addr{myAddr}}

// SC-025-e: a switch rewrites the routing table in steps. A single reading
// taken mid-way, followed by the original path, must not end the tunnel.
func TestOneMovedReadingDoesNotDisconnect(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	w := Watcher{Base: path, Interval: time.Millisecond, Confirm: 3,
		Active: func(context.Context) bool {
			calls++
			if calls > 12 {
				cancel()
			}
			return true
		},
		Sample: feed(moved, moved, steady(), moved, moved, steady()),
	}
	if why := w.Wait(ctx); why != "" {
		t.Fatalf("disconnected on interrupted readings: %q", why)
	}
}

// SC-025-f: a move that persists ends the tunnel, and readings with no default
// route in between neither confirm nor cancel it.
func TestPersistentMoveDisconnects(t *testing.T) {
	offline := Sample{}
	w := Watcher{Base: path, Interval: time.Millisecond, Confirm: 3, Active: always,
		Sample: feed(moved, offline, moved, moved, steady())}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	why := w.Wait(ctx)
	if !strings.Contains(why, "10.205.82.213") {
		t.Fatalf("Wait = %q, want a reason naming the new gateway", why)
	}
}

// SC-025-n: readings with no default route are not evidence of a new network. One move
// followed by a long outage must not add up to a disconnect.
func TestOfflineReadingsDoNotConfirmAMove(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	offline := Sample{}
	calls := 0
	w := Watcher{Base: path, Interval: time.Millisecond, Confirm: 3,
		Active: func(context.Context) bool {
			calls++
			if calls > 8 {
				cancel()
			}
			return true
		},
		Sample: feed(moved, offline, offline, moved, steady()),
	}
	if why := w.Wait(ctx); why != "" {
		t.Fatalf("disconnected on two moves around an outage: %q", why)
	}
}

// SC-025-g: a watcher that outlives its session must not tear down whatever
// is connected next.
func TestWatcherStopsWhenTheSessionEnds(t *testing.T) {
	sampled := false
	w := Watcher{Base: path, Interval: time.Millisecond, Confirm: 1,
		Active: func(context.Context) bool { return false },
		Sample: func(context.Context) Sample { sampled = true; return moved }}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if why := w.Wait(ctx); why != "" {
		t.Fatalf("Wait = %q after the session ended, want empty", why)
	}
	if sampled {
		t.Fatal("sampled routes for a session that had already ended")
	}
}

// The first reading waits one interval, so the pidfile the starting shell
// writes after launching the watcher exists before the session check runs.
func TestFirstReadingWaitsOneInterval(t *testing.T) {
	start := time.Now()
	var first time.Duration
	w := Watcher{Base: path, Interval: 30 * time.Millisecond, Confirm: 1,
		Active: func(context.Context) bool {
			if first == 0 {
				first = time.Since(start)
			}
			return true
		},
		Sample: feed(moved)}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	w.Wait(ctx)
	if first < 30*time.Millisecond {
		t.Fatalf("first session check after %v, want at least one interval", first)
	}
}

func TestCancelledWatcherReturnsNothing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w := Watcher{Base: path, Interval: time.Hour, Confirm: 1, Active: always, Sample: feed(moved)}
	if why := w.Wait(ctx); why != "" {
		t.Fatalf("Wait = %q after cancel, want empty", why)
	}
}
