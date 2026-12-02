// Package routing builds the host routes the client needs before the tunnel's
// default route exists.
package routing

import "fmt"

// Plan returns the route commands, in order.
//
// Two routes matter and both were learned the hard way: loopback must keep
// pointing at lo0 once catch-all routes exist, and the endpoint has to leave via
// the physical gateway or the transport's own connection is routed into the
// tunnel it is trying to build.
func Plan(endpointIP, gateway string) []string {
	return []string{
		fmt.Sprintf("/sbin/route -n delete -inet 127.0.0.1 2>/dev/null || true"),
		"/sbin/route -n add -inet 127.0.0.1 -interface lo0",
		fmt.Sprintf("/sbin/route -n delete -inet %s 2>/dev/null || true", endpointIP),
		fmt.Sprintf("/sbin/route -n add -inet %s -gateway %s", endpointIP, gateway),
	}
}
