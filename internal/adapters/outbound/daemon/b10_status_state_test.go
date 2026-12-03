//go:build linux

package daemon

import (
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Slice 5 (Status): a live PID whose recorded identity cannot be confirmed must
// keep its pidfile across Status calls. Status must not report it stopped or
// cleaned, and must not touch the process.
func TestStatusKeepsStateForUnconfirmedIdentity(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PI_SWITCH_CONFIG_DIR", dir)
	fixture := startB10DeletedExeProxy(t)
	info := b10ManagedInfo(t, fixture)
	info.StartToken += "-not-this-instance"
	if err := writePidFile(Proxy, info); err != nil {
		t.Fatal(err)
	}

	if _, err := Stop(Proxy); err == nil {
		t.Fatal("precondition failed: Stop accepted an unconfirmed identity")
	}
	if !pidFileExists(t) {
		t.Fatal("precondition failed: Stop removed the pid file")
	}

	for attempt := 1; attempt <= 2; attempt++ {
		result, err := Status(Proxy)
		if err == nil {
			t.Fatalf("Status call %d reported success for an unconfirmed identity: %+v", attempt, result)
		}
		message := result.Message
		if message == "" {
			message = err.Error()
		}
		lower := strings.ToLower(message)
		if result.Running || !strings.Contains(lower, "identity") {
			t.Fatalf("Status call %d does not report the identity problem: %+v, %v", attempt, result, err)
		}
		if strings.Contains(lower, "cleaned") || strings.Contains(lower, "stopped") || strings.Contains(lower, "not running") {
			t.Fatalf("Status call %d claims a terminal state: %q", attempt, message)
		}
		if !pidFileExists(t) {
			t.Fatalf("Status call %d removed the pid file of a live unconfirmed process", attempt)
		}
		assertB10Alive(t, fixture.pid, fixture.exited)
	}
}

// Requirement guard: when the recorded executable was deleted but the starttime
// still matches, Status must keep reporting the instance as managed (the GUI
// refresh must not lose it before Stop runs), and Stop must still terminate it.
func TestStatusReportsDeletedExeInstanceAsManaged(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PI_SWITCH_CONFIG_DIR", dir)
	fixture := startB10DeletedExeProxy(t)
	info := b10ManagedInfo(t, fixture)
	if err := writePidFile(Proxy, info); err != nil {
		t.Fatal(err)
	}
	// Delete the executable directly; the fixture ignores SIGTERM and keeps
	// running, exactly like a daemon whose binary was replaced by an upgrade.
	if err := syscall.Kill(int(fixture.pid), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(fixture.deletedAt); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("fixture did not delete its executable")
		}
		time.Sleep(5 * time.Millisecond)
	}

	status, err := Status(Proxy)
	if err != nil {
		t.Fatalf("Status on a managed instance whose executable was deleted: %v", err)
	}
	if !status.Running {
		t.Fatalf("Status lost the managed instance after its executable was deleted: %+v", status)
	}
	if !pidFileExists(t) {
		t.Fatal("Status removed the pid file of a managed (deleted-exe) instance")
	}

	stopped, err := Stop(Proxy)
	if err != nil {
		t.Fatalf("Stop on a managed instance whose executable was deleted: %v", err)
	}
	if stopped.Running {
		t.Fatalf("Stop reported running: %+v", stopped)
	}
	select {
	case <-fixture.exited:
	case <-time.After(time.Second):
		t.Fatalf("Stop returned %q while PID %d was still alive", stopped.Message, fixture.pid)
	}
	if _, statErr := os.Stat(pidPath(Proxy)); !os.IsNotExist(statErr) {
		t.Fatalf("pid file remains after a confirmed stop: %v", statErr)
	}
}
