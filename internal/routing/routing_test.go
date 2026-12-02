package routing

import (
	"strings"
	"testing"
)

func TestPlanPinsLoopbackAndEndpoint(t *testing.T) {
	plan := strings.Join(Plan("203.0.113.10", "192.0.2.1"), "\n")
	if !strings.Contains(plan, "route -n add -inet 127.0.0.1 -interface lo0") {
		t.Errorf("loopback not pinned:\n%s", plan)
	}
	if !strings.Contains(plan, "route -n add -inet 203.0.113.10 -gateway 192.0.2.1") {
		t.Errorf("endpoint not pinned:\n%s", plan)
	}
}

func TestPlanClearsStaleRoutesFirst(t *testing.T) {
	plan := Plan("203.0.113.10", "192.0.2.1")
	for i, line := range plan {
		if strings.Contains(line, "add") {
			for _, earlier := range plan[:i] {
				if strings.Contains(earlier, "delete") && strings.Contains(earlier, strings.Split(line, " ")[4]) {
					return
				}
			}
			t.Errorf("add at %d has no matching delete before it:\n%v", i, plan)
		}
	}
}
