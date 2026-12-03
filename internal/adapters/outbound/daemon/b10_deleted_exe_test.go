//go:build linux

package daemon

import (
	"io"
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

// B10 seam: daemon.Stop with a real child whose executable is unlinked while it
// runs (the upgrade/self-delete case). No process control is mocked.

// b10FixtureListener keeps the child's listener reachable for its whole life.
var b10FixtureListener net.Listener

// TestB10DeletedExeFixture is the child. On SIGTERM it unlinks its own
// executable, records that it did, and stays alive: only SIGKILL can end it.
func TestB10DeletedExeFixture(t *testing.T) {
	if os.Getenv("PI_SWITCH_TEST_B10_FIXTURE") != "1" {
		return
	}
	dir := os.Getenv("PI_SWITCH_TEST_B10_DIR")
	if dir == "" {
		t.Fatal("B10 fixture directory missing")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("B10 fixture listen: %v", err)
	}
	b10FixtureListener = listener
	if err := os.WriteFile(filepath.Join(dir, "ready"), []byte(listener.Addr().String()), 0600); err != nil {
		t.Fatalf("B10 fixture ready: %v", err)
	}
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM)
	defer signal.Stop(signals)
	<-signals
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("B10 fixture executable: %v", err)
	}
	if err := os.Remove(exe); err != nil {
		t.Fatalf("B10 fixture unlink %q: %v", exe, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "deleted"), []byte(exe), 0600); err != nil {
		t.Fatalf("B10 fixture deleted marker: %v", err)
	}
	select {}
}

// stageB10Executable puts the test binary at a private path so the child can
// unlink its own /proc/<pid>/exe without touching the binary the suite runs.
func stageB10Executable(t *testing.T) string {
	t.Helper()
	src, err := os.Executable()
	if err != nil {
		t.Fatalf("test executable: %v", err)
	}
	dest := filepath.Join(t.TempDir(), "b10-proxy")
	if err := os.Link(src, dest); err == nil {
		return dest
	}
	in, err := os.Open(src)
	if err != nil {
		t.Fatalf("open test executable: %v", err)
	}
	defer in.Close()
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0755)
	if err != nil {
		t.Fatalf("stage test executable: %v", err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		t.Fatalf("stage test executable: %v", err)
	}
	if err := out.Close(); err != nil {
		t.Fatalf("stage test executable: %v", err)
	}
	return dest
}

type b10Fixture struct {
	pid       uint32
	port      uint16
	dir       string
	exited    chan struct{}
	deletedAt string
}

func startB10DeletedExeProxy(t *testing.T) *b10Fixture {
	t.Helper()
	dir := t.TempDir()
	executable := stageB10Executable(t)
	cmd := exec.Command(executable, "-test.run=^TestB10DeletedExeFixture$")
	cmd.Env = append(os.Environ(),
		"PI_SWITCH_TEST_B10_FIXTURE=1",
		"PI_SWITCH_TEST_B10_DIR="+dir,
	)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start B10 fixture: %v", err)
	}
	fixture := &b10Fixture{
		pid:       uint32(cmd.Process.Pid),
		dir:       dir,
		exited:    make(chan struct{}),
		deletedAt: filepath.Join(dir, "deleted"),
	}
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
				t.Fatalf("B10 fixture address %q: %v", data, err)
			}
			port, err := strconv.Atoi(portText)
			if err != nil {
				t.Fatalf("B10 fixture port %q: %v", portText, err)
			}
			fixture.port = uint16(port)
			return fixture
		}
		select {
		case <-fixture.exited:
			t.Fatal("B10 fixture exited before becoming ready")
		case <-time.After(10 * time.Millisecond):
		}
	}
	t.Fatal("B10 fixture did not become ready")
	return nil
}

func b10ManagedInfo(t *testing.T, fixture *b10Fixture) DaemonInfo {
	t.Helper()
	identity := processIdentity(fixture.pid)
	if identity.Executable == "" || identity.StartToken == "" {
		t.Fatalf("B10 fixture PID %d has no readable identity: %+v", fixture.pid, identity)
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

// Slice 1: the managed proxy unlinks its own executable when it receives
// SIGTERM. The pidfile still names PID + starttime, so Stop must keep treating
// it as ours, escalate to SIGKILL, and only report success after the exit.
func TestStopKillsProxyWhoseExecutableWasDeleted(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PI_SWITCH_CONFIG_DIR", dir)

	fixture := startB10DeletedExeProxy(t)
	info := b10ManagedInfo(t, fixture)
	if err := writePidFile(Proxy, info); err != nil {
		t.Fatal(err)
	}

	result, err := Stop(Proxy)
	if err != nil {
		t.Fatalf("Stop on a proxy that deleted its executable: %v", err)
	}

	// The bug under test is a "success" returned while the process still runs.
	select {
	case <-fixture.exited:
	case <-time.After(time.Second):
		t.Fatalf("Stop returned success (%q) while PID %d was still alive", result.Message, fixture.pid)
	}
	if !strings.Contains(result.Message, "force killed") {
		t.Fatalf("Stop message does not report the escalation: %q", result.Message)
	}
	if _, err := os.Stat(pidPath(Proxy)); !os.IsNotExist(err) {
		t.Fatalf("pid file remains after a confirmed stop: %v", err)
	}
	if _, err := os.ReadFile(fixture.deletedAt); err != nil {
		t.Fatalf("fixture never unlinked its executable, so the scenario was not exercised: %v", err)
	}
}
