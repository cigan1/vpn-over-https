// Package doctor runs the ordered diagnostic checks.
//
// The order is the contract: each check tests one layer, and the first failure
// names the layer at fault. Reporting them out of order turns a diagnosis into a
// list of symptoms.
package doctor

import (
	"context"
	"encoding/json"
)

// State is the outcome of one check.
type State string

const (
	Pass State = "pass"
	Fail State = "fail"
	Skip State = "skip"
)

// Result is one line of the report.
type Result struct {
	Name   string `json:"name"`
	State  State  `json:"state"`
	Detail string `json:"detail,omitempty"`
	// Code is the process exit code when this check fails.
	Code int `json:"code,omitempty"`
}

// Check is one layer.
type Check interface {
	Name() string
	Run(ctx context.Context) Result
}

// Order is the fixed sequence the checks run in.
var Order = []string{"dns", "tcp", "proxy", "tls", "upgrade", "handshake", "egress"}

// Run executes every check in Order, including the ones that cannot apply: a
// skipped layer is information, and a missing line looks like a bug in the
// doctor itself.
func Run(ctx context.Context, checks map[string]Check) []Result {
	out := make([]Result, 0, len(Order))
	for _, name := range Order {
		c, ok := checks[name]
		if !ok {
			out = append(out, Result{Name: name, State: Skip, Detail: "not registered"})
			continue
		}
		r := c.Run(ctx)
		r.Name = name
		if r.State == "" {
			r.State = Skip
		}
		out = append(out, r)
	}
	return out
}

// ExitCode returns the code of the first failing check, or 0.
func ExitCode(results []Result) int {
	for _, r := range results {
		if r.State == Fail {
			return r.Code
		}
	}
	return 0
}

// Report is the JSON document printed by `doctor --json`.
type Report struct {
	Checks   map[string]Result `json:"checks"`
	ExitCode int               `json:"exit_code"`
}

// Encode renders the report.
func Encode(results []Result) ([]byte, error) {
	rep := Report{Checks: make(map[string]Result, len(results))}
	for _, r := range results {
		rep.Checks[r.Name] = r
	}
	rep.ExitCode = ExitCode(results)
	return json.MarshalIndent(rep, "", "  ")
}
