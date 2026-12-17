package wgdown

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const conf = "/Users/u/.vpn-over-https/macbook.conf"

// fake is a host with one tunnel, utun6, started from conf. wireguard-go is
// modelled the way it behaves on macOS: the interface lasts until its control
// socket is removed, and then for downAfter more checks.
type fake struct {
	t         *testing.T
	runDir    string
	ran       [][]string
	runErr    error
	stuck     bool // the interface never goes away
	downAfter int
	checks    int
	procs     []Process
	alive     map[int]bool
	ignores   map[int]bool // ignores SIGTERM
	termed    []int
	slept     time.Duration
	log       strings.Builder
}

func newFake(t *testing.T) *fake {
	t.Helper()
	f := &fake{t: t, runDir: t.TempDir(), alive: map[int]bool{}, ignores: map[int]bool{}}
	f.write("macbook.name", "utun6\n")
	f.write("utun6.sock", "")
	return f
}

func (f *fake) write(name, body string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.runDir, name), []byte(body), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fake) exists(name string) bool {
	_, err := os.Stat(filepath.Join(f.runDir, name))
	return err == nil
}

func (f *fake) host() Host {
	return Host{
		RunDir:  f.runDir,
		Bash:    DefaultBash,
		WgQuick: DefaultWgQuick,
		Run: func(name string, args ...string) error {
			f.ran = append(f.ran, append([]string{name}, args...))
			if f.runErr != nil {
				return f.runErr
			}
			// What a working wg-quick down does on macOS.
			os.Remove(filepath.Join(f.runDir, "utun6.sock"))
			os.Remove(filepath.Join(f.runDir, "macbook.name"))
			return nil
		},
		InterfaceExists: func(name string) bool {
			if name != "utun6" {
				return false
			}
			if f.stuck || f.exists("utun6.sock") {
				return true
			}
			f.checks++
			return f.checks <= f.downAfter
		},
		Processes: func() ([]Process, error) { return f.procs, nil },
		Terminate: func(pid int) error {
			f.termed = append(f.termed, pid)
			if !f.ignores[pid] {
				f.alive[pid] = false
			}
			return nil
		},
		Alive: func(pid int) bool { return f.alive[pid] },
		Sleep: func(d time.Duration) { f.slept += d },
		Log:   &f.log,
	}
}

func (f *fake) addProc(pid int, command string) {
	f.procs = append(f.procs, Process{Pid: pid, Command: command})
	f.alive[pid] = true
}

// SC-027-a: wg-quick is started through Homebrew's bash, never through its
// own "#!/usr/bin/env bash" line, which finds macOS's bash 3.2 under the
// network watch's PATH. A clean run reports that the tunnel stopped.
func TestDownRunsWgQuickThroughHomebrewBash(t *testing.T) {
	f := newFake(t)
	err := Stop(f.host(), conf, "")
	if err != nil {
		t.Fatalf("Stop: %v\n%s", err, f.log.String())
	}
	want := [][]string{{"/opt/homebrew/bin/bash", "/opt/homebrew/bin/wg-quick", "down", conf}}
	if !reflect.DeepEqual(f.ran, want) {
		t.Errorf("ran %q, want %q", f.ran, want)
	}
	if !strings.Contains(f.log.String(), "wireguard: stopped utun6") {
		t.Errorf("no confirmation in the log:\n%s", f.log.String())
	}
	sys := System(io.Discard)
	if sys.Bash != "/opt/homebrew/bin/bash" || sys.WgQuick != "/opt/homebrew/bin/wg-quick" ||
		sys.RunDir != "/var/run/wireguard" {
		t.Errorf("System() paths = %q %q %q", sys.Bash, sys.WgQuick, sys.RunDir)
	}
}

// SC-027-b: the field failure. wg-quick exits at once and leaves everything
// running; Stop still removes the socket wireguard-go serves, waits for the
// interface to go, and stops this profile's route monitor and nothing else.
func TestFailedDownStillStopsTheTunnel(t *testing.T) {
	f := newFake(t)
	f.runErr = errors.New("exit status 1")
	f.downAfter = 20 // wireguard-go takes the whole five seconds to exit
	f.addProc(101, "bash /opt/homebrew/bin/wg-quick up "+conf)
	f.addProc(102, "bash /opt/homebrew/bin/wg-quick up /etc/wireguard/work.conf")
	f.addProc(103, "/usr/sbin/mDNSResponder")

	if err := Stop(f.host(), conf, ""); err != nil {
		t.Fatalf("Stop: %v\n%s", err, f.log.String())
	}
	if f.exists("utun6.sock") || f.exists("macbook.name") {
		t.Error("the socket or the name file is still there, so wireguard-go is still running")
	}
	if !reflect.DeepEqual(f.termed, []int{101}) {
		t.Errorf("terminated %v, want only this profile's monitor [101]", f.termed)
	}
	if !strings.Contains(f.log.String(), "wg-quick down failed") {
		t.Errorf("the failure is not in the log:\n%s", f.log.String())
	}
}

// SC-027-c: what survives is named, after a bounded wait, so the log can no
// longer say "disconnected" over a running tunnel.
func TestStopNamesWhatSurvives(t *testing.T) {
	f := newFake(t)
	f.runErr = errors.New("exit status 1")
	f.stuck = true
	f.addProc(101, "/opt/homebrew/bin/bash /opt/homebrew/bin/wg-quick up "+conf)
	f.ignores[101] = true

	err := Stop(f.host(), conf, "")
	if err == nil {
		t.Fatal("Stop succeeded while the interface and the monitor were still running")
	}
	for _, want := range []string{"utun6 is still up", "pid 101"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not say %q", err, want)
		}
	}
	if f.slept < 2*time.Second || f.slept > 20*time.Second {
		t.Errorf("waited %v in total; want a few seconds, not none and not forever", f.slept)
	}

	// A process table that cannot be read is reported too: the monitor
	// may still be running.
	g := newFake(t)
	h := g.host()
	h.Processes = func() ([]Process, error) { return nil, errors.New("ps: not found") }
	if err := Stop(h, conf, ""); err == nil || !strings.Contains(err.Error(), "ps: not found") {
		t.Errorf("Stop with an unreadable process table = %v", err)
	}
}

// SC-027-d: with nothing running, as on a failed bring-up before WireGuard
// started, Stop runs nothing and stops nothing.
func TestNothingRunningIsLeftAlone(t *testing.T) {
	f := &fake{t: t, runDir: t.TempDir(), alive: map[int]bool{}, ignores: map[int]bool{}}
	f.addProc(102, "bash /opt/homebrew/bin/wg-quick up /etc/wireguard/work.conf")
	if err := Stop(f.host(), conf, ""); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if len(f.ran) != 0 || len(f.termed) != 0 {
		t.Errorf("ran %q and terminated %v with no tunnel up", f.ran, f.termed)
	}
}

// SC-027-n: an interface named by the caller is stopped even when wg-quick's
// name file is gone, which is when wg-quick down cannot find it.
func TestNamedInterfaceIsStoppedWithoutTheNameFile(t *testing.T) {
	f := newFake(t)
	os.Remove(filepath.Join(f.runDir, "macbook.name"))
	if err := Stop(f.host(), conf, "utun6"); err != nil {
		t.Fatalf("Stop: %v\n%s", err, f.log.String())
	}
	if len(f.ran) != 0 {
		t.Errorf("ran wg-quick without a name file: %q", f.ran)
	}
	if f.exists("utun6.sock") {
		t.Error("utun6.sock was not removed")
	}
}

// SC-027-e: only wg-quick up for this exact profile is a monitor.
func TestMonitorMatchIsExact(t *testing.T) {
	for _, tc := range []struct {
		command string
		want    bool
	}{
		{"bash /opt/homebrew/bin/wg-quick up " + conf, true},
		{"/opt/homebrew/bin/bash /opt/homebrew/bin/wg-quick up " + conf, true},
		{"bash /opt/homebrew/bin/wg-quick up /etc/wireguard/work.conf", false},
		{"bash /opt/homebrew/bin/wg-quick down " + conf, false},
		{"bash /opt/homebrew/bin/wg-quick up " + conf + ".bak", false},
		{"vim " + conf, false},
		{"/usr/local/bin/other-tool up " + conf, false},
		{"", false},
	} {
		if got := IsMonitor(tc.command, conf); got != tc.want {
			t.Errorf("IsMonitor(%q) = %v, want %v", tc.command, got, tc.want)
		}
	}
}

// SC-027-f: ps output is read into pids and full command lines.
func TestParsePSReadsTheProcessTable(t *testing.T) {
	out := "    1 /sbin/launchd\n" +
		"39193 bash /opt/homebrew/bin/wg-quick up /Users/u/.vpn-over-https/macbook.conf\n" +
		"  not-a-pid stray\n" +
		"\n" +
		"  4242\n" +
		"  77  /usr/libexec/logd\n" +
		"39195 route -n monitor\n"
	want := []Process{
		{1, "/sbin/launchd"},
		{39193, "bash /opt/homebrew/bin/wg-quick up /Users/u/.vpn-over-https/macbook.conf"},
		{77, "/usr/libexec/logd"},
		{39195, "route -n monitor"},
	}
	if got := ParsePS(out); !reflect.DeepEqual(got, want) {
		t.Errorf("ParsePS = %#v\nwant %#v", got, want)
	}
}

// startFakeMonitor runs an executable named wg-quick with "up CONFIG", so the
// process table shows it the way it shows wg-quick's real route monitor.
func startFakeMonitor(t *testing.T, config string) (pid int, done <-chan struct{}) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "wg-quick")
	body := "#!/bin/sh\ntrap 'exit 0' TERM\nwhile :; do sleep 0.1; done\n"
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(path, "up", config)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ch := make(chan struct{})
	go func() { cmd.Wait(); close(ch) }() // reap it, or it stays a zombie that looks alive
	t.Cleanup(func() { cmd.Process.Kill(); <-ch })
	return cmd.Process.Pid, ch
}

// SC-027-g: against the real process table, Stop finds and ends the monitor
// for its profile and leaves another profile's monitor running.
//
// The process table is the developer's own, so signals are guarded: only the
// monitor this test started can receive one. A broken match fails the test
// instead of sending SIGTERM to every other process the user owns, which is
// what an unguarded version of this test did to a machine under a mutant.
func TestSystemStopsARealMonitor(t *testing.T) {
	dir := t.TempDir()
	mine := filepath.Join(dir, "macbook.conf")
	other := filepath.Join(dir, "work.conf")
	minePid, mineDone := startFakeMonitor(t, mine)
	_, otherDone := startFakeMonitor(t, other)
	time.Sleep(200 * time.Millisecond)

	var log strings.Builder
	h := System(&log)
	h.RunDir = t.TempDir()
	h.Run = func(string, ...string) error { t.Error("wg-quick ran with no name file"); return nil }
	terminate, alive := h.Terminate, h.Alive
	h.Terminate = func(pid int) error {
		if pid != minePid {
			t.Errorf("Stop tried to signal pid %d, which is not this test's monitor", pid)
			return nil // not sent
		}
		return terminate(pid)
	}
	h.Alive = func(pid int) bool { return pid == minePid && alive(pid) }

	if err := Stop(h, mine, ""); err != nil {
		t.Fatalf("Stop: %v\n%s", err, log.String())
	}
	select {
	case <-mineDone:
	case <-time.After(5 * time.Second):
		t.Fatal("the monitor for this profile is still running")
	}
	select {
	case <-otherDone:
		t.Fatal("another profile's monitor was stopped")
	case <-time.After(300 * time.Millisecond):
	}
}
