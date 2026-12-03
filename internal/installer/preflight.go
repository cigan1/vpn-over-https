package installer

import "fmt"

// Listener is one bound TCP port and the unit holding it.
type Listener struct {
	Port int    `json:"port"`
	Unit string `json:"unit"`
}

// PortConflict is returned when a port the gateway needs is already taken.
//
// It names the holder, because "port 443 in use" sends someone hunting, while
// "port 443 is bound by nginx" does not.
type PortConflict struct {
	Port int
	Unit string
}

func (e PortConflict) Error() string {
	return fmt.Sprintf("port %d is bound by %s; refusing to continue", e.Port, e.Unit)
}

// RequiredPorts are the ports the gateway binds itself.
var RequiredPorts = []int{80, 443}

// CheckPorts returns a PortConflict for the first required port already bound
// by something other than our own Caddy.
func CheckPorts(bound []Listener) error {
	for _, want := range RequiredPorts {
		for _, l := range bound {
			if l.Port == want && l.Unit != "caddy" {
				return PortConflict{Port: l.Port, Unit: l.Unit}
			}
		}
	}
	return nil
}
