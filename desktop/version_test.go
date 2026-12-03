package main

import (
	"bytes"
	"strings"
	"testing"
)

// stubDesktopGUISeams replaces only the two process-boundary calls: the
// single-instance lock and the event loop. Everything between them stays the
// production code path, so a test observes whether --version reached the GUI.
func stubDesktopGUISeams(t *testing.T) (lockCalls, runCalls *int) {
	t.Helper()
	locks, runs := 0, 0
	oldLock, oldRun := desktopRequestSingleInstanceLock, desktopRunApp
	desktopRequestSingleInstanceLock = func() bool {
		locks++
		return true
	}
	desktopRunApp = func() error {
		runs++
		return nil
	}
	t.Cleanup(func() {
		desktopRequestSingleInstanceLock, desktopRunApp = oldLock, oldRun
	})
	return &locks, &runs
}

// O-10: `--version` answers a question about the binary. It must print the
// build identity and return 0 without touching the single-instance lock, a
// shell or the event loop, so it also works in a terminal with no display.
func TestRunDesktopVersionPrintsBuildIdentityWithoutGUI(t *testing.T) {
	lockCalls, runCalls := stubDesktopGUISeams(t)
	var stdout, stderr bytes.Buffer

	code := runDesktop([]string{"--version"}, &stdout, &stderr)

	if code != 0 {
		t.Fatalf("runDesktop(--version) exit = %d, want 0 (stdout=%q stderr=%q)", code, stdout.String(), stderr.String())
	}
	for _, want := range []string{"Native binary", "version ", "target ", "commit ", "dirty "} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("--version stdout %q is missing %q", stdout.String(), want)
		}
	}
	if stderr.Len() != 0 {
		t.Errorf("--version wrote to stderr: %q", stderr.String())
	}
	if *lockCalls != 0 {
		t.Errorf("--version requested the single-instance lock %d time(s)", *lockCalls)
	}
	if *runCalls != 0 {
		t.Errorf("--version started the GUI event loop %d time(s)", *runCalls)
	}
}

// Guard: the version shortcut must not swallow an ordinary launch.
func TestRunDesktopWithoutArgsStillLaunches(t *testing.T) {
	lockCalls, runCalls := stubDesktopGUISeams(t)
	var stdout, stderr bytes.Buffer

	code := runDesktop(nil, &stdout, &stderr)

	if code != 0 {
		t.Fatalf("runDesktop() exit = %d, want 0 (stderr=%q)", code, stderr.String())
	}
	if *lockCalls != 1 || *runCalls != 1 {
		t.Errorf("launch reached lock %d time(s) and event loop %d time(s), want 1 and 1", *lockCalls, *runCalls)
	}
	if strings.Contains(stdout.String(), "Native binary") {
		t.Errorf("ordinary launch printed the build identity: %q", stdout.String())
	}
}

// Guard: an unsupported flag still fails before the lock and prints its reason.
func TestRunDesktopRejectsRetiredFlagBeforeGUI(t *testing.T) {
	lockCalls, runCalls := stubDesktopGUISeams(t)
	var stdout, stderr bytes.Buffer

	code := runDesktop([]string{"--web"}, &stdout, &stderr)

	if code != 1 {
		t.Fatalf("runDesktop(--web) exit = %d, want 1 (stdout=%q stderr=%q)", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stderr.String(), "--web is no longer supported") {
		t.Errorf("stderr = %q, want the retired-flag reason", stderr.String())
	}
	if *lockCalls != 0 || *runCalls != 0 {
		t.Errorf("--web reached lock %d time(s) and event loop %d time(s)", *lockCalls, *runCalls)
	}
}
