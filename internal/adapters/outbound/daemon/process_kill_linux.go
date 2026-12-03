//go:build linux

package daemon

import (
	"errors"
	"fmt"
	"time"

	"golang.org/x/sys/unix"
)

// Process-control boundaries. waitManagedExitFn is the SIGKILL exit
// confirmation; sendManagedSignalFn is the signal send. Both default to the
// real syscalls and are only replaced by tests, which is the only way to
// exercise "the kill was sent but its exit could not be confirmed" — a state a
// SIGKILL-able process cannot be kept in. Production behaviour is unchanged.
var (
	waitManagedExitFn   = waitForPIDFDExit
	sendManagedSignalFn = unix.PidfdSendSignal
)

func signalManagedProcess(s Service, info DaemonInfo) (bool, error) {
	// A pidfd keeps the identity check and graceful signal bound to the same process.
	pidfd, err := unix.PidfdOpen(int(info.Pid), 0)
	if errors.Is(err, unix.ESRCH) {
		return false, nil
	}
	if errors.Is(err, unix.ENOSYS) {
		return false, fmt.Errorf("safe process signaling is unavailable: pidfd_open is unsupported: %w", err)
	}
	if err != nil {
		return false, fmt.Errorf("cannot safely signal %s PID %d (pidfd required): %w", s.Label, info.Pid, err)
	}
	defer unix.Close(pidfd)

	if !managedProcess(info) {
		return false, nil
	}
	// SIGTERM is the graceful stop request. A SIGSTOPped process cannot act on
	// it, so Stop escalates to SIGKILL after stopGracePeriod; the signal alone
	// never counts as a stop.
	if err := sendManagedSignalFn(pidfd, unix.SIGTERM, nil, 0); err != nil {
		if errors.Is(err, unix.ESRCH) {
			return false, nil
		}
		return false, fmt.Errorf("failed to request stop of %s PID %d: %w", s.Label, info.Pid, err)
	}
	return true, nil
}

func forceKillProcess(s Service, info DaemonInfo) (bool, error) {
	pidfd, err := unix.PidfdOpen(int(info.Pid), 0)
	if errors.Is(err, unix.ESRCH) {
		return false, nil
	}
	if errors.Is(err, unix.ENOSYS) {
		return false, fmt.Errorf("safe force termination is unavailable: pidfd_open is unsupported: %w", err)
	}
	if err != nil {
		return false, fmt.Errorf("cannot safely force-terminate %s PID %d (pidfd required): %w", s.Label, info.Pid, err)
	}
	defer unix.Close(pidfd)

	return forceKillWithPIDFD(s, info, pidfd)
}

func waitForPIDFDExit(pidfd int, timeout time.Duration) (bool, error) {
	deadline := time.Now().Add(timeout)
	fds := []unix.PollFd{{Fd: int32(pidfd), Events: unix.POLLIN}}
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return false, nil
		}
		timeoutMS := int(remaining.Milliseconds())
		if timeoutMS == 0 {
			timeoutMS = 1
		}
		n, err := unix.Poll(fds, timeoutMS)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return false, err
		}
		if n == 0 {
			return false, nil
		}
		return fds[0].Revents != 0, nil
	}
}

func forceKillWithPIDFD(s Service, info DaemonInfo, pidfd int) (bool, error) {
	if !managedProcess(info) {
		if processGone(info.Pid) {
			// The process died while the caller was deciding to escalate; the
			// pidfd will report the exit, and there is nothing left to kill.
			return false, nil
		}
		return false, fmt.Errorf("PID %d identity changed; refusing to force-kill %s daemon", info.Pid, s.Label)
	}
	if err := sendManagedSignalFn(pidfd, unix.SIGKILL, nil, 0); err != nil {
		if errors.Is(err, unix.ESRCH) {
			if exited, waitErr := waitForPIDFDExit(pidfd, time.Millisecond); waitErr == nil && exited {
				return false, nil
			}
		}
		if errors.Is(err, unix.ENOSYS) {
			return false, fmt.Errorf("safe force termination is unavailable: pidfd signaling is unsupported: %w", err)
		}
		return false, fmt.Errorf("failed to force-terminate %s PID %d: %w", s.Label, info.Pid, err)
	}
	exited, err := waitManagedExitFn(pidfd, 5*time.Second)
	if err != nil {
		return false, fmt.Errorf("cannot confirm %s PID %d exit after force termination: %w", s.Label, info.Pid, err)
	}
	if !exited {
		return false, fmt.Errorf("cannot confirm %s PID %d exited after force termination", s.Label, info.Pid)
	}
	return true, nil
}

// stopWait is how Stop's graceful phase ended.
type stopWait int

const (
	stopWaitExited stopWait = iota
	stopWaitTimeout
	stopWaitIdentityChanged
)

// waitForManagedExit blocks until info.Pid exits or timeout expires. The pidfd
// is bound to this specific process, so a recycled PID cannot satisfy the wait,
// and the identity is re-checked after opening it: a PID that already belongs to
// another process is never waited on as if it were the daemon.
func waitForManagedExit(s Service, info DaemonInfo, timeout time.Duration) (stopWait, error) {
	pidfd, err := unix.PidfdOpen(int(info.Pid), 0)
	if errors.Is(err, unix.ESRCH) {
		return stopWaitExited, nil
	}
	if errors.Is(err, unix.ENOSYS) {
		return 0, fmt.Errorf("cannot confirm %s PID %d exit: pidfd_open is unsupported: %w", s.Label, info.Pid, err)
	}
	if err != nil {
		return 0, fmt.Errorf("cannot wait for %s PID %d: %w", s.Label, info.Pid, err)
	}
	defer unix.Close(pidfd)
	// A zombie no longer exposes /proc/<pid>/exe, so identity cannot be read
	// even though the pidfd will report the exit. Let the poll decide instead of
	// calling a dead process an unconfirmed identity.
	if !managedProcess(info) && !processGone(info.Pid) {
		return stopWaitIdentityChanged, nil
	}
	exited, err := waitForPIDFDExit(pidfd, timeout)
	if err != nil {
		return 0, fmt.Errorf("cannot confirm %s PID %d exit: %w", s.Label, info.Pid, err)
	}
	if exited {
		return stopWaitExited, nil
	}
	if !managedProcess(info) {
		if processGone(info.Pid) {
			return stopWaitExited, nil
		}
		return stopWaitIdentityChanged, nil
	}
	return stopWaitTimeout, nil
}
