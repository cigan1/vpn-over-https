package doctor

import (
	"context"
	"encoding/json"
	"testing"
)

type stub struct{ r Result }

func (s stub) Name() string               { return s.r.Name }
func (s stub) Run(context.Context) Result { return s.r }

func checks(rs ...Result) map[string]Check {
	m := map[string]Check{}
	for _, r := range rs {
		m[r.Name] = stub{r: r}
	}
	return m
}

func TestChecksRunInTheFixedOrder(t *testing.T) {
	m := checks(
		Result{Name: "egress", State: Pass},
		Result{Name: "dns", State: Pass},
		Result{Name: "handshake", State: Pass},
		Result{Name: "tcp", State: Pass},
		Result{Name: "proxy", State: Pass},
		Result{Name: "tls", State: Pass},
		Result{Name: "upgrade", State: Pass},
	)
	var got []string
	for _, r := range Run(context.Background(), m) {
		got = append(got, r.Name)
	}
	want := []string{"dns", "tcp", "proxy", "tls", "upgrade", "handshake", "egress"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order = %v, want %v", got, want)
		}
	}
}

func TestExitCodeIsTheFirstFailure(t *testing.T) {
	results := []Result{
		{Name: "dns", State: Pass},
		{Name: "tcp", State: Pass},
		{Name: "tls", State: Fail, Code: 6},
		{Name: "egress", State: Fail, Code: 7},
	}
	if got := ExitCode(results); got != 6 {
		t.Errorf("exit code = %d, want 6", got)
	}
}

func TestSkippedChecksStillAppear(t *testing.T) {
	results := Run(context.Background(), checks(Result{Name: "dns", State: Pass}))
	var sawProxy bool
	for _, r := range results {
		if r.Name == "proxy" {
			sawProxy = r.State == Skip
		}
	}
	if !sawProxy {
		t.Errorf("proxy should be present and skipped: %+v", results)
	}
	if len(results) != len(Order) {
		t.Errorf("got %d lines, want %d", len(results), len(Order))
	}
}

func TestJSONReportShape(t *testing.T) {
	b, err := Encode([]Result{
		{Name: "dns", State: Pass},
		{Name: "tcp", State: Fail, Code: 4},
	})
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	var rep Report
	if err := json.Unmarshal(b, &rep); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(rep.Checks) != 2 {
		t.Errorf("checks = %d, want 2", len(rep.Checks))
	}
	if rep.ExitCode != 4 {
		t.Errorf("exit_code = %d, want 4", rep.ExitCode)
	}
}
