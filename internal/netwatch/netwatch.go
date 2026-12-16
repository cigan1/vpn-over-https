// Package netwatch decides when the network under the tunnel has gone.
//
// The tunnel's two /1 routes outlive the network they were built on. After a
// Wi-Fi switch the transport's source address no longer exists, and the route
// to the server either names the old gateway or was purged with the old
// address and now loops into the tunnel itself. Every packet then goes into a
// tunnel that cannot carry it: the Mac looks connected and nothing loads.
// Disconnecting is the only state that leaves the user online, so this
// package watches for that switch.
package netwatch

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"
)

// Route is where traffic for one destination leaves the host. The zero Route
// means the lookup found nothing.
type Route struct {
	Iface   string
	Gateway string
}

func (r Route) String() string {
	switch {
	case r.Iface == "":
		return "none"
	case r.Gateway == "":
		return r.Iface
	}
	return r.Iface + "@" + r.Gateway
}

// ParseRoute reads `route -n get` output. Only the interface and a gateway
// address are kept: a route into utun has no gateway line, and an on-link
// route's "link#14" is not an address.
func ParseRoute(out string) Route {
	var r Route
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) != 2 {
			continue
		}
		switch f[0] {
		case "interface:":
			r.Iface = f[1]
		case "gateway:":
			if a, err := netip.ParseAddr(f[1]); err == nil {
				r.Gateway = a.String()
			}
		}
	}
	return r
}

// Path is what the tunnel was built on: the physical route, and this Mac's
// IPv4 addresses on its interface.
type Path struct {
	Route
	// Addrs are this Mac's addresses on Route.Iface when the tunnel came up.
	// The transport's connection leaves from one of them. Many networks share
	// a gateway address (most home routers use 192.168.1.1 or 192.168.0.1),
	// so after a switch between two of them the routes can read the same
	// while the source address is gone and the connection with it. Empty
	// skips the check.
	Addrs []netip.Addr
}

// Sample is one reading of the two routes the tunnel depends on, and of the
// addresses on the interface it was built on.
type Sample struct {
	// Default is the physical default route. The tunnel installs /1 routes,
	// not a default, so this still shows the network the Mac is on.
	Default Route
	// Endpoint is the route to the VPN server, pinned to the physical gateway
	// when the tunnel came up.
	Endpoint Route
	// Addrs are the IPv4 addresses on the tunnel's physical interface now.
	Addrs []netip.Addr
}

// Verdict is what a sample means for a tunnel built on a given path.
type Verdict int

const (
	// Steady: the tunnel still runs over the path it was built on.
	Steady Verdict = iota
	// Offline: no default route. Nothing would work after a disconnect
	// either, and the same network often comes back, so wait.
	Offline
	// Moved: the Mac is on another network, its address on the tunnel's
	// interface is gone, or the server is no longer reached through the
	// gateway the tunnel was built on.
	Moved
)

func (v Verdict) String() string {
	switch v {
	case Steady:
		return "steady"
	case Offline:
		return "offline"
	}
	return "moved"
}

// Judge compares a sample with the path the tunnel was built on.
func Judge(base Path, s Sample) (Verdict, string) {
	if s.Default.Iface == "" {
		return Offline, "no default route"
	}
	if s.Default != base.Route {
		return Moved, fmt.Sprintf("network changed: default route is %s, the tunnel was built on %s", s.Default, base.Route)
	}
	if len(base.Addrs) > 0 && !anyIn(base.Addrs, s.Addrs) {
		return Moved, fmt.Sprintf("this Mac's address on %s is %s, the tunnel was built from %s",
			base.Iface, addrList(s.Addrs), addrList(base.Addrs))
	}
	if s.Endpoint != base.Route {
		return Moved, fmt.Sprintf("the server route is %s, not %s", s.Endpoint, base.Route)
	}
	return Steady, ""
}

func anyIn(want, have []netip.Addr) bool {
	for _, w := range want {
		if slices.Contains(have, w) {
			return true
		}
	}
	return false
}

func addrList(a []netip.Addr) string {
	if len(a) == 0 {
		return "none"
	}
	s := make([]string, len(a))
	for i, x := range a {
		s[i] = x.String()
	}
	return strings.Join(s, ", ")
}

// InterfaceAddrs returns the IPv4 addresses on the named interface, leaving
// out self-assigned 169.254/16 ones: macOS adds one while DHCP is pending, and
// the transport never leaves from it. A missing interface has none.
func InterfaceAddrs(name string) []netip.Addr {
	ifi, err := net.InterfaceByName(name)
	if err != nil {
		return nil
	}
	addrs, err := ifi.Addrs()
	if err != nil {
		return nil
	}
	return usableIPv4(addrs)
}

func usableIPv4(addrs []net.Addr) []netip.Addr {
	var out []netip.Addr
	for _, a := range addrs {
		// Interfaces list their addresses as *net.IPNet on macOS and Linux.
		if n, ok := a.(*net.IPNet); ok {
			if ip, ok := netip.AddrFromSlice(n.IP.To4()); ok && !ip.IsLinkLocalUnicast() {
				out = append(out, ip)
			}
		}
	}
	return out
}

// Watcher samples the routes until the tunnel's path has stayed moved.
type Watcher struct {
	// Base is the physical path the tunnel was built on.
	Base     Path
	Interval time.Duration
	// Confirm is how many Moved readings are needed. A switch rewrites the
	// routing table in steps; one reading taken mid-way must not end a
	// working tunnel. Steady resets the count; Offline leaves it alone.
	Confirm int
	Sample  func(context.Context) Sample
	// Active reports whether the session still exists. A watcher that
	// outlives its tunnel must not tear down the next one.
	Active func(context.Context) bool
	// Log, if set, receives each change of verdict.
	Log func(v Verdict, why string)
}

// Wait blocks until the tunnel should be disconnected and returns the reason.
// It returns "" when the session ends or ctx is done first.
func (w Watcher) Wait(ctx context.Context) string {
	tick := time.NewTicker(w.Interval)
	defer tick.Stop()
	moved, last := 0, Steady
	for {
		select {
		case <-ctx.Done():
			return ""
		case <-tick.C:
		}
		if !w.Active(ctx) {
			return ""
		}
		v, why := Judge(w.Base, w.Sample(ctx))
		if ctx.Err() != nil {
			return ""
		}
		if v != last && w.Log != nil {
			w.Log(v, why)
		}
		last = v
		switch v {
		case Steady:
			moved = 0
		case Moved:
			moved++
			// moved is at least 1 here, so a Confirm below 1 acts as 1.
			if moved >= w.Confirm {
				return why
			}
		}
	}
}
