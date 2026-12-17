// Package wgdown stops the WireGuard tunnel a wg-quick profile started and
// checks that it is gone.
//
// It exists because a teardown logged "disconnected" while the tunnel was
// still running. The network watch starts vpn-down.sh with a system-only
// PATH. Under that PATH, wg-quick's "#!/usr/bin/env bash" finds macOS's bash
// 3.2, and wg-quick exits at its bash 4 check before doing anything. Its
// error went to /dev/null. wireguard-go and wg-quick's background route
// monitor kept running. On the next network change the monitor routed
// 127.0.0.1, the WireGuard endpoint, through the Wi-Fi gateway, and nothing
// on the Mac could reach localhost until that route was deleted by hand.
package wgdown

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Homebrew's wireguard-tools depends on Homebrew's bash, so both are present
// wherever wg-quick is installed.
const (
	DefaultBash    = "/opt/homebrew/bin/bash"
	DefaultWgQuick = "/opt/homebrew/bin/wg-quick"
	DefaultRunDir  = "/var/run/wireguard"
)

// Each wait polls every pollEvery for up to pollTries times, about five
// seconds. wireguard-go exits within a second of losing its socket.
const (
	pollEvery = 250 * time.Millisecond
	pollTries = 20
)

// Process is one entry in the process table.
type Process struct {
	Pid     int
	Command string
}

// Host is everything Stop touches. Tests replace all of it.
type Host struct {
	// RunDir holds wg-quick's <profile>.name files and wireguard-go's
	// <interface>.sock control sockets.
	RunDir  string
	Bash    string
	WgQuick string
	// Run runs a command with its output passed through.
	Run             func(name string, args ...string) error
	InterfaceExists func(name string) bool
	Processes       func() ([]Process, error)
	// Terminate sends SIGTERM. wg-quick's monitor traps it, removes the
	// routes it added and exits.
	Terminate func(pid int) error
	Alive     func(pid int) bool
	Sleep     func(time.Duration)
	Log       io.Writer
}

// Stop brings down the tunnel that wg-quick started from config, then checks
// that the interface and wg-quick's route monitor are both gone. iface may
// be empty, in which case it is read from wg-quick's name file.
//
// The error names whatever is still running. Callers keep going on error,
// because the rest of the teardown still has to restore the host.
func Stop(h Host, config, iface string) error {
	nameFile := filepath.Join(h.RunDir, strings.TrimSuffix(filepath.Base(config), ".conf")+".name")
	if iface == "" {
		if b, err := os.ReadFile(nameFile); err == nil {
			iface = strings.TrimSpace(string(b))
		}
	}

	// wg-quick down is the clean path, because it runs the profile's
	// PreDown and PostDown hooks. Without a name file it cannot find the
	// interface and only prints an error.
	if _, err := os.Stat(nameFile); err == nil {
		if err := h.Run(h.Bash, h.WgQuick, "down", config); err != nil {
			fmt.Fprintf(h.Log, "wireguard: wg-quick down failed (%v); stopping it directly\n", err)
		}
	}
	// This repeats what wg-quick down does on macOS, so a failed run still
	// stops wireguard-go, which exits when its control socket is removed.
	// Both removals are no-ops after a run that worked.
	if iface != "" {
		os.Remove(filepath.Join(h.RunDir, iface+".sock"))
	}
	os.Remove(nameFile)

	var errs []error
	if iface != "" && !wait(h, func() bool { return !h.InterfaceExists(iface) }) {
		errs = append(errs, fmt.Errorf("%s is still up", iface))
	}

	// The monitor exits at its next route event once the interface is gone,
	// but until it does, a change of gateway makes it re-add the endpoint's
	// host route. Stop it now, so that the loopback repair that follows
	// cannot be undone.
	procs, err := h.Processes()
	if err != nil {
		errs = append(errs, fmt.Errorf("cannot list processes to find wg-quick's route monitor: %w", err))
	}
	for _, p := range procs {
		if !IsMonitor(p.Command, config) {
			continue
		}
		h.Terminate(p.Pid) // a monitor that already exited reports ESRCH
		if !wait(h, func() bool { return !h.Alive(p.Pid) }) {
			errs = append(errs, fmt.Errorf("wg-quick's route monitor (pid %d) is still running", p.Pid))
		}
	}

	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	if iface != "" {
		fmt.Fprintf(h.Log, "wireguard: stopped %s\n", iface)
	}
	return nil
}

// wait reports whether done became true within the poll budget.
func wait(h Host, done func() bool) bool {
	for i := 0; i < pollTries; i++ {
		if done() {
			return true
		}
		h.Sleep(pollEvery)
	}
	return done()
}

// IsMonitor reports whether a process command line is wg-quick up for this
// exact profile. wg-quick's route monitor is a forked subshell, so the
// process table shows it with the arguments of the original
// "wg-quick up <config>".
func IsMonitor(command, config string) bool {
	return strings.HasSuffix(command, "wg-quick up "+config)
}

// ParsePS reads `ps -A -ww -o pid= -o command=` output. Lines that do not
// start with a pid are skipped.
func ParsePS(out string) []Process {
	var procs []Process
	for _, line := range strings.Split(out, "\n") {
		pidText, command, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok {
			continue
		}
		pid, err := strconv.Atoi(pidText)
		if err != nil {
			continue
		}
		procs = append(procs, Process{Pid: pid, Command: strings.TrimSpace(command)})
	}
	return procs
}

// System returns a Host that acts on this machine.
func System(log io.Writer) Host {
	return Host{
		RunDir:  DefaultRunDir,
		Bash:    DefaultBash,
		WgQuick: DefaultWgQuick,
		Run: func(name string, args ...string) error {
			cmd := exec.Command(name, args...)
			cmd.Stdout, cmd.Stderr = log, log
			return cmd.Run()
		},
		InterfaceExists: func(name string) bool {
			_, err := net.InterfaceByName(name)
			return err == nil
		},
		Processes: func() ([]Process, error) {
			// -ww: never cut a command line at the terminal width, or the
			// profile path at its end could be lost.
			out, err := exec.Command("ps", "-A", "-ww", "-o", "pid=", "-o", "command=").Output()
			if err != nil {
				return nil, err
			}
			return ParsePS(string(out)), nil
		},
		Terminate: func(pid int) error { return syscall.Kill(pid, syscall.SIGTERM) },
		Alive: func(pid int) bool {
			err := syscall.Kill(pid, 0)
			return err == nil || errors.Is(err, syscall.EPERM)
		},
		Sleep: time.Sleep,
		Log:   log,
	}
}
