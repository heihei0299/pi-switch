//go:build linux

package daemon

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// B3 closure: the force-kill exit confirmation is injected at the process
// control boundary, so the failure paths become observable without mocking a
// process or changing the default behaviour.

// useB3Seams replaces the process-control boundaries for one test and restores
// them (and the grace period) afterwards.
func useB3Seams(t *testing.T, wait func(int, time.Duration) (bool, error), send func(int, unix.Signal, *unix.Siginfo, int) error) {
	t.Helper()
	oldWait, oldSend, oldGrace := waitManagedExitFn, sendManagedSignalFn, stopGracePeriod
	if wait != nil {
		waitManagedExitFn = wait
	}
	if send != nil {
		sendManagedSignalFn = send
	}
	stopGracePeriod = 20 * time.Millisecond
	t.Cleanup(func() {
		waitManagedExitFn, sendManagedSignalFn, stopGracePeriod = oldWait, oldSend, oldGrace
	})
}

func startB3StubbornFixture(t *testing.T) (DaemonInfo, <-chan struct{}) {
	t.Helper()
	pid, exited, _ := startStopSignalProcess(t, true)
	identity := processIdentity(pid)
	if identity.Executable == "" || identity.StartToken == "" {
		t.Fatalf("fixture PID %d has no readable identity: %+v", pid, identity)
	}
	return DaemonInfo{
		Pid:        pid,
		Host:       "127.0.0.1",
		Port:       43112,
		StartedAt:  1,
		Executable: identity.Executable,
		StartToken: identity.StartToken,
		State:      "running",
	}, exited
}

func pidFileMissing(t *testing.T) bool {
	t.Helper()
	_, err := os.Stat(pidPath(Proxy))
	return os.IsNotExist(err)
}

// Test A: the kill was sent and the wait confirms the exit. Stop reports the
// escalation, removes the pidfile, and the process is gone.
func TestStopReportsForceKilledAfterConfirmedExit(t *testing.T) {
	t.Setenv("PI_SWITCH_CONFIG_DIR", t.TempDir())
	info, exited := startB3StubbornFixture(t)
	if err := writePidFile(Proxy, info); err != nil {
		t.Fatal(err)
	}
	useB3Seams(t, func(int, time.Duration) (bool, error) { return true, nil }, nil)

	result, err := Stop(Proxy)
	if err != nil {
		t.Fatalf("Stop with a confirmed exit: %v", err)
	}
	if result.Running || !strings.Contains(result.Message, "force killed") {
		t.Fatalf("Stop result = %+v, want a force-killed report", result)
	}
	if !pidFileMissing(t) {
		t.Fatal("pid file remains after a confirmed force kill")
	}
	select {
	case <-exited:
	case <-time.After(time.Second):
		t.Fatalf("confirmed force kill left PID %d running", info.Pid)
	}
	if isAlive(info.Pid) {
		t.Fatalf("PID %d is still alive after Stop returned success", info.Pid)
	}
}

// Test B: the kill was sent but the wait cannot confirm the exit. Stop must
// return an error, keep the pidfile, and never report "force killed" or
// "cleaned"; no second signal is sent after the failed confirmation.
func TestStopKeepsStateWhenExitCannotBeConfirmed(t *testing.T) {
	t.Setenv("PI_SWITCH_CONFIG_DIR", t.TempDir())
	info, exited := startB3StubbornFixture(t)
	if err := writePidFile(Proxy, info); err != nil {
		t.Fatal(err)
	}
	var sent []unix.Signal
	wait := func(int, time.Duration) (bool, error) { return false, errors.New("timeout") }
	send := func(pidfd int, sig unix.Signal, si *unix.Siginfo, flags int) error {
		sent = append(sent, sig)
		return unix.PidfdSendSignal(pidfd, sig, si, flags)
	}
	useB3Seams(t, wait, send)

	result, err := Stop(Proxy)
	if err == nil {
		t.Fatalf("Stop reported success (%+v) although the exit could not be confirmed", result)
	}
	message := strings.ToLower(err.Error())
	if strings.Contains(message, "force killed") || strings.Contains(message, "cleaned") {
		t.Fatalf("unconfirmed exit error claims a completed cleanup: %v", err)
	}
	if pidFileMissing(t) {
		t.Fatal("pid file was removed although the exit could not be confirmed")
	}
	if len(sent) != 2 || sent[0] != unix.SIGTERM || sent[1] != unix.SIGKILL {
		t.Fatalf("signals sent = %v, want exactly [SIGTERM SIGKILL] and no retry after the failed wait", sent)
	}
	// The real SIGKILL was delivered; let the fixture be reaped.
	<-exited
}

// Test C: the SIGKILL itself cannot be sent. Stop must return an error and keep
// the pidfile; the process has only received the ignored SIGTERM.
func TestStopKeepsStateWhenSignalFails(t *testing.T) {
	t.Setenv("PI_SWITCH_CONFIG_DIR", t.TempDir())
	info, exited := startB3StubbornFixture(t)
	if err := writePidFile(Proxy, info); err != nil {
		t.Fatal(err)
	}
	var sent []unix.Signal
	send := func(pidfd int, sig unix.Signal, si *unix.Siginfo, flags int) error {
		sent = append(sent, sig)
		if sig == unix.SIGKILL {
			return unix.EPERM
		}
		return unix.PidfdSendSignal(pidfd, sig, si, flags)
	}
	useB3Seams(t, nil, send)

	result, err := Stop(Proxy)
	if err == nil {
		t.Fatalf("Stop reported success (%+v) although SIGKILL could not be sent", result)
	}
	message := strings.ToLower(err.Error())
	if strings.Contains(message, "force killed") || strings.Contains(message, "cleaned") {
		t.Fatalf("signal failure error claims a completed cleanup: %v", err)
	}
	if pidFileMissing(t) {
		t.Fatal("pid file was removed although SIGKILL could not be sent")
	}
	if len(sent) != 2 || sent[0] != unix.SIGTERM || sent[1] != unix.SIGKILL {
		t.Fatalf("signals sent = %v, want [SIGTERM SIGKILL]", sent)
	}
	select {
	case <-exited:
		t.Fatalf("PID %d exited although SIGKILL was never sent", info.Pid)
	case <-time.After(100 * time.Millisecond):
	}
}
