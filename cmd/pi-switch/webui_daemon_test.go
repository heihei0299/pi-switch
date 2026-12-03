package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/heihei0299/pi-switch/internal/usecase/proxycontrol"
)

// fakeDaemonControl stands in for the process-control boundary only: the CLI
// under test is the real handleWebUI path.
type fakeDaemonControl struct {
	start     proxycontrol.Result
	startErr  error
	startHost string
	startPort uint16
	stopCalls int
}

func (f *fakeDaemonControl) Start(_ proxycontrol.Target, host string, port uint16) (proxycontrol.Result, error) {
	f.startHost, f.startPort = host, port
	return f.start, f.startErr
}

func (f *fakeDaemonControl) Stop(proxycontrol.Target) (proxycontrol.Result, error) {
	f.stopCalls++
	return proxycontrol.Result{}, nil
}

func (f *fakeDaemonControl) Status(proxycontrol.Target) (proxycontrol.Result, error) {
	return proxycontrol.Result{}, nil
}

func stubDaemonControl(t *testing.T, fake *fakeDaemonControl) {
	t.Helper()
	old := newDaemonControl
	newDaemonControl = func() daemonControl { return fake }
	t.Cleanup(func() { newDaemonControl = old })
}

func runWebUIStart(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	return runCLIStreams(t, func() int { return handleWebUI(append([]string{"start"}, args...)) })
}

// O-11: a running webui bound to another address cannot honour --port, so the
// command must fail with the existing binding instead of reporting success for
// a port nothing listens on. It must not stop the daemon it found.
func TestWebUIStartFailsWhenDaemonIsBoundElsewhere(t *testing.T) {
	isolateCLI(t)
	boundHost, boundPort := "127.0.0.1", uint16(43110)
	fake := &fakeDaemonControl{start: proxycontrol.Result{
		Running: true,
		Host:    &boundHost,
		Port:    &boundPort,
		Message: "webui already running (pid 4242) on 127.0.0.1:43110",
	}}
	stubDaemonControl(t, fake)

	code, stdout, stderr := runWebUIStart(t, "--host", "127.0.0.1", "--port", "43199", "--daemon")

	if code == 0 {
		t.Fatalf("webui start with a foreign binding exit = 0, want non-zero (stdout=%q stderr=%q)", stdout, stderr)
	}
	for _, want := range []string{"127.0.0.1:43110", "stop"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr = %q, want it to mention %q", stderr, want)
		}
	}
	if !strings.Contains(stderr, "43199") {
		t.Errorf("stderr = %q, want it to name the requested port 43199", stderr)
	}
	if fake.startPort != 43199 || fake.startHost != "127.0.0.1" {
		t.Errorf("Start got %s:%d, want 127.0.0.1:43199", fake.startHost, fake.startPort)
	}
	if fake.stopCalls != 0 {
		t.Errorf("webui start stopped the existing daemon %d time(s); it must leave it running", fake.stopCalls)
	}
}

// Guard: when the daemon already listens on the requested address, the command
// keeps its success result.
func TestWebUIStartAcceptsDaemonOnRequestedBinding(t *testing.T) {
	isolateCLI(t)
	boundHost, boundPort := "127.0.0.1", uint16(43199)
	fake := &fakeDaemonControl{start: proxycontrol.Result{
		Running: true,
		Host:    &boundHost,
		Port:    &boundPort,
		Message: "webui already running (pid 4242) on 127.0.0.1:43199",
	}}
	stubDaemonControl(t, fake)

	code, stdout, stderr := runWebUIStart(t, "--host", "127.0.0.1", "--port", "43199", "--daemon")

	if code != 0 {
		t.Fatalf("webui start on the bound address exit = %d, want 0 (stdout=%q stderr=%q)", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "webui already running") {
		t.Errorf("stdout = %q, want the daemon message", stdout)
	}
	if fake.stopCalls != 0 {
		t.Errorf("webui start stopped the matching daemon %d time(s)", fake.stopCalls)
	}
}

// Guard: a Start error still fails the command and never stops anything.
func TestWebUIStartReportsStartError(t *testing.T) {
	isolateCLI(t)
	fake := &fakeDaemonControl{startErr: errors.New("webui start: listen tcp 127.0.0.1:43199: bind: permission denied")}
	stubDaemonControl(t, fake)

	code, stdout, stderr := runWebUIStart(t, "--host", "127.0.0.1", "--port", "43199", "--daemon")

	if code == 0 {
		t.Fatalf("webui start with a Start error exit = 0 (stdout=%q)", stdout)
	}
	if !strings.Contains(stderr, "permission denied") {
		t.Errorf("stderr = %q, want the Start error", stderr)
	}
	if fake.stopCalls != 0 {
		t.Errorf("webui start stopped the daemon after a Start error %d time(s)", fake.stopCalls)
	}
}
