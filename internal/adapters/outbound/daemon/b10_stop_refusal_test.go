//go:build linux

package daemon

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// B10 guards: Stop may only report success for a process it can still identify
// as the pidfile's instance. Anything else is "cannot confirm" and must keep the
// pidfile so the operator can inspect it; it must never kill or silently forget
// a process it cannot identify.

// TestB10ExecDriftFixture keeps the PID and starttime but replaces the image, so
// the executable recorded in the pidfile no longer describes the process.
func TestB10ExecDriftFixture(t *testing.T) {
	if os.Getenv("PI_SWITCH_TEST_B10_DRIFT_FIXTURE") != "1" {
		return
	}
	dir := os.Getenv("PI_SWITCH_TEST_B10_DRIFT_DIR")
	if dir == "" {
		t.Fatal("B10 drift fixture directory missing")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("B10 drift fixture listen: %v", err)
	}
	b10FixtureListener = listener
	if err := os.WriteFile(filepath.Join(dir, "ready"), []byte(listener.Addr().String()), 0600); err != nil {
		t.Fatalf("B10 drift fixture ready: %v", err)
	}
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM)
	defer signal.Stop(signals)
	<-signals
	if err := syscall.Exec("/bin/sh", []string{"sh", "-c", "exec sleep 30"}, os.Environ()); err != nil {
		t.Fatalf("B10 drift fixture exec: %v", err)
	}
}

type b10DriftFixture struct {
	pid    uint32
	port   uint16
	exited chan struct{}
}

func startB10ExecDriftProxy(t *testing.T) *b10DriftFixture {
	t.Helper()
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestB10ExecDriftFixture$")
	cmd.Env = append(os.Environ(),
		"PI_SWITCH_TEST_B10_DRIFT_FIXTURE=1",
		"PI_SWITCH_TEST_B10_DRIFT_DIR="+dir,
	)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start B10 drift fixture: %v", err)
	}
	fixture := &b10DriftFixture{pid: uint32(cmd.Process.Pid), exited: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		close(fixture.exited)
	}()
	t.Cleanup(func() {
		select {
		case <-fixture.exited:
			return
		default:
		}
		_ = cmd.Process.Kill()
		<-fixture.exited
	})
	ready := filepath.Join(dir, "ready")
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(ready)
		if err == nil {
			_, portText, err := net.SplitHostPort(strings.TrimSpace(string(data)))
			if err != nil {
				t.Fatalf("B10 drift fixture address %q: %v", data, err)
			}
			port, err := strconv.Atoi(portText)
			if err != nil {
				t.Fatalf("B10 drift fixture port %q: %v", portText, err)
			}
			fixture.port = uint16(port)
			return fixture
		}
		select {
		case <-fixture.exited:
			t.Fatal("B10 drift fixture exited before becoming ready")
		case <-time.After(10 * time.Millisecond):
		}
	}
	t.Fatal("B10 drift fixture did not become ready")
	return nil
}

func b10DriftInfo(t *testing.T, fixture *b10DriftFixture) DaemonInfo {
	t.Helper()
	identity := processIdentity(fixture.pid)
	if identity.Executable == "" || identity.StartToken == "" {
		t.Fatalf("B10 drift fixture PID %d has no readable identity: %+v", fixture.pid, identity)
	}
	return DaemonInfo{
		Pid:        fixture.pid,
		Host:       "127.0.0.1",
		Port:       fixture.port,
		StartedAt:  1,
		Executable: identity.Executable,
		StartToken: identity.StartToken,
		State:      "running",
	}
}

func assertB10Alive(t *testing.T, pid uint32, exited <-chan struct{}) {
	t.Helper()
	select {
	case <-exited:
		t.Fatalf("PID %d was terminated although its identity could not be confirmed", pid)
	case <-time.After(100 * time.Millisecond):
	}
}

// Slice 3: a live PID whose recorded identity does not match must be refused,
// and the pidfile must stay so the state is not silently discarded.
func TestStopRefusesUnconfirmedIdentityAndKeepsState(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func(*DaemonInfo)
	}{
		{name: "starttime mismatch", mutate: func(info *DaemonInfo) { info.StartToken += "-not-this-instance" }},
		{name: "executable mismatch", mutate: func(info *DaemonInfo) { info.Executable = "/definitely/not/the/managed/proxy" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("PI_SWITCH_CONFIG_DIR", dir)
			fixture := startB10DeletedExeProxy(t)
			info := b10ManagedInfo(t, fixture)
			test.mutate(&info)
			if err := writePidFile(Proxy, info); err != nil {
				t.Fatal(err)
			}

			result, err := Stop(Proxy)
			if err == nil {
				t.Fatalf("Stop reported success (%+v) for a process it cannot identify", result)
			}
			if !strings.Contains(strings.ToLower(err.Error()), "identity") {
				t.Fatalf("Stop error does not name the identity problem: %v", err)
			}
			select {
			case <-fixture.exited:
				t.Fatalf("PID %d was killed although its identity could not be confirmed", fixture.pid)
			case <-time.After(100 * time.Millisecond):
			}
			if _, statErr := os.Stat(pidPath(Proxy)); statErr != nil {
				t.Fatalf("pid file was removed for an unconfirmed identity: %v", statErr)
			}
		})
	}
}

// Slice 3: identity can also change after the stop request was accepted (the
// process execs another image). Stop must not claim success while the process is
// alive; it returns an error and keeps the pidfile.
func TestStopKeepsStateWhenIdentityChangesDuringGrace(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PI_SWITCH_CONFIG_DIR", dir)
	fixture := startB10ExecDriftProxy(t)
	info := b10DriftInfo(t, fixture)
	if err := writePidFile(Proxy, info); err != nil {
		t.Fatal(err)
	}

	result, err := Stop(Proxy)
	if err == nil {
		t.Fatalf("Stop reported success (%+v) after the PID's identity changed and it stayed alive", result)
	}
	if !strings.Contains(strings.ToLower(err.Error()), "identity") {
		t.Fatalf("Stop error does not name the identity problem: %v", err)
	}
	assertB10Alive(t, fixture.pid, fixture.exited)
	if _, statErr := os.Stat(pidPath(Proxy)); statErr != nil {
		t.Fatalf("pid file was removed after an unconfirmed identity change: %v", statErr)
	}
}

// TestB10ZombieFixture blocks until it is killed; its parent deliberately does
// not reap it, so it stays a zombie while Stop runs.
func TestB10ZombieFixture(t *testing.T) {
	if os.Getenv("PI_SWITCH_TEST_B10_ZOMBIE_FIXTURE") != "1" {
		return
	}
	select {}
}

// Slice 4 (zombie half): a zombie is dead even though kill(pid, 0) still
// succeeds. Stop must clean its state and say it already exited, instead of
// treating it as a live process whose identity cannot be confirmed.
func TestStopCleansStateForUnreapedZombie(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PI_SWITCH_CONFIG_DIR", dir)
	cmd := exec.Command(os.Args[0], "-test.run=^TestB10ZombieFixture$")
	cmd.Env = append(os.Environ(), "PI_SWITCH_TEST_B10_ZOMBIE_FIXTURE=1")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start zombie fixture: %v", err)
	}
	pid := uint32(cmd.Process.Pid)
	reaped := false
	t.Cleanup(func() {
		if reaped {
			return
		}
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	identity := processIdentity(pid)
	if identity.Executable == "" || identity.StartToken == "" {
		t.Fatalf("zombie fixture PID %d has no readable identity: %+v", pid, identity)
	}
	info := DaemonInfo{Pid: pid, Host: "127.0.0.1", Port: freePort(t), StartedAt: 1, Executable: identity.Executable, StartToken: identity.StartToken}
	if err := writePidFile(Proxy, info); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(int(pid), syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		if err == nil {
			if end := strings.LastIndexByte(string(data), ')'); end >= 0 {
				fields := strings.Fields(string(data)[end+1:])
				if len(fields) > 0 && fields[0] == "Z" {
					break
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("fixture PID %d did not become a zombie", pid)
		}
		time.Sleep(5 * time.Millisecond)
	}

	// A zombie has exited, so Stop must not report an unconfirmed identity; it
	// cleans the state exactly as for any other dead PID. (This is a regression
	// guard, not a RED: the baseline also cleaned zombie state.)
	result, err := Stop(Proxy)
	if err != nil {
		t.Fatalf("Stop on a zombie returned an unconfirmed-identity error: %v", err)
	}
	if result.Running {
		t.Fatalf("Stop reported a zombie as running: %+v", result)
	}
	if _, statErr := os.Stat(pidPath(Proxy)); !os.IsNotExist(statErr) {
		t.Fatalf("pid file remains after the zombie was confirmed dead: %v", statErr)
	}

	_ = cmd.Wait()
	reaped = true
}
