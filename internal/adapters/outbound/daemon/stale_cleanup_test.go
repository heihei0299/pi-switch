//go:build linux

package daemon

import (
	"net"
	"net/http"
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

// The VM report this file reproduces: a managed Proxy that is alive but cannot
// answer its health endpoint (SIGSTOP is the cheapest way to produce exactly
// that) was reported as "Cleaned up stale PID" while the process kept the port.
// Every test here therefore runs against a real child process, never against the
// test binary itself, so "the process is still alive / really exited" is an
// observation and not an assumption.

// fixtureListener keeps the child's listener reachable for the process lifetime;
// without a live reference the netpoller finalizer may close it.
var fixtureListener net.Listener

// TestProxyCleanupFixture is the child side of the fixtures below. It is inert in
// the parent process because the mode env var is only set for spawned children.
func TestProxyCleanupFixture(t *testing.T) {
	mode := os.Getenv("PI_SWITCH_TEST_PROXY_FIXTURE")
	if mode == "" {
		return
	}
	dir := os.Getenv("PI_SWITCH_TEST_PROXY_FIXTURE_DIR")
	if dir == "" {
		t.Fatal("fixture directory missing")
	}
	ready := filepath.Join(dir, "ready")
	servesHTTP := mode == "serve"
	listens := servesHTTP || mode == "listen"
	address := "ready"
	if listens {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("fixture listen: %v", err)
		}
		fixtureListener = listener
		address = listener.Addr().String()
		if servesHTTP {
			mux := http.NewServeMux()
			mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
			})
			go func() { _ = http.Serve(listener, mux) }()
		}
	}
	if err := os.WriteFile(ready, []byte(address), 0600); err != nil {
		t.Fatalf("fixture ready: %v", err)
	}
	if servesHTTP {
		signals := make(chan os.Signal, 1)
		signal.Notify(signals, syscall.SIGTERM)
		defer signal.Stop(signals)
		sig := <-signals
		if err := os.WriteFile(filepath.Join(dir, "signal"), []byte(sig.String()), 0600); err != nil {
			t.Fatalf("fixture signal log: %v", err)
		}
		return
	}
	select {}
}

type proxyFixture struct {
	pid        uint32
	port       uint16
	exited     chan struct{}
	signalPath string
}

func startProxyFixture(t *testing.T, mode string) *proxyFixture {
	t.Helper()
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestProxyCleanupFixture$")
	cmd.Env = append(os.Environ(),
		"PI_SWITCH_TEST_PROXY_FIXTURE="+mode,
		"PI_SWITCH_TEST_PROXY_FIXTURE_DIR="+dir,
	)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start fixture: %v", err)
	}
	fixture := &proxyFixture{
		pid:        uint32(cmd.Process.Pid),
		exited:     make(chan struct{}),
		signalPath: filepath.Join(dir, "signal"),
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
		// SIGCONT first: a fixture left SIGSTOPped still dies to SIGKILL, but
		// continuing it keeps the teardown free of state the test forgot to undo.
		_ = cmd.Process.Signal(syscall.SIGCONT)
		_ = cmd.Process.Kill()
		<-fixture.exited
	})

	ready := filepath.Join(dir, "ready")
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(ready)
		if err == nil {
			if mode == "hold" {
				return fixture
			}
			_, portText, err := net.SplitHostPort(strings.TrimSpace(string(data)))
			if err != nil {
				t.Fatalf("fixture address %q: %v", data, err)
			}
			port, err := strconv.Atoi(portText)
			if err != nil {
				t.Fatalf("fixture port %q: %v", portText, err)
			}
			fixture.port = uint16(port)
			return fixture
		}
		select {
		case <-fixture.exited:
			t.Fatal("fixture exited before becoming ready")
		case <-time.After(10 * time.Millisecond):
		}
	}
	t.Fatal("fixture did not become ready")
	return nil
}

func fixtureInfo(t *testing.T, fixture *proxyFixture) DaemonInfo {
	t.Helper()
	identity := processIdentity(fixture.pid)
	if identity.Executable == "" || identity.StartToken == "" {
		t.Fatalf("fixture PID %d has no readable identity: %+v", fixture.pid, identity)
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

func assertFixtureAlive(t *testing.T, fixture *proxyFixture) {
	t.Helper()
	select {
	case <-fixture.exited:
		t.Fatalf("fixture PID %d exited; it was not supposed to be touched", fixture.pid)
	case <-time.After(100 * time.Millisecond):
	}
}

func pidFileExists(t *testing.T) bool {
	t.Helper()
	_, err := os.Stat(pidPath(Proxy))
	return err == nil
}

// Scenario 1: the PID is gone. Only here is deleting the file and saying so honest.
func TestStaleCleanupDeadPIDIsReportedAndRemoved(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PI_SWITCH_CONFIG_DIR", dir)

	fixture := startProxyFixture(t, "hold")
	if err := syscall.Kill(int(fixture.pid), syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	<-fixture.exited
	info := DaemonInfo{Pid: fixture.pid, Host: "127.0.0.1", Port: freePort(t), StartedAt: 1}
	if err := writePidFile(Proxy, info); err != nil {
		t.Fatal(err)
	}

	status, err := Status(Proxy)
	if err != nil {
		t.Fatal(err)
	}
	if status.Running {
		t.Fatalf("a dead PID was reported as running: %+v", status)
	}
	if !strings.Contains(status.Message, "not alive") {
		t.Fatalf("dead PID message does not say it is gone: %q", status.Message)
	}
	if pidFileExists(t) {
		t.Fatal("dead PID state was not cleaned up")
	}

	if err := writePidFile(Proxy, info); err != nil {
		t.Fatal(err)
	}
	stopped, err := Stop(Proxy)
	if err != nil {
		t.Fatal(err)
	}
	if stopped.Running || !strings.Contains(stopped.Message, "not alive") {
		t.Fatalf("Stop on a dead PID = %+v", stopped)
	}
	if pidFileExists(t) {
		t.Fatal("Stop left dead PID state behind")
	}
}

// Scenario 2: PID exists, identity matches, port does not answer (SIGSTOP).
// This is the VM report. Status must not delete the only handle to a live
// process, and Stop must terminate that verified process (TERM is pending while
// the process is stopped, so the escalation to KILL is what actually ends it).
func TestStaleCleanupFrozenManagedProxyIsReportedAndStopped(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PI_SWITCH_CONFIG_DIR", dir)

	fixture := startProxyFixture(t, "listen")
	info := fixtureInfo(t, fixture)
	if err := writePidFile(Proxy, info); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(int(fixture.pid), syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(int(fixture.pid), syscall.SIGCONT) })

	status, err := Status(Proxy)
	if err != nil {
		t.Fatal(err)
	}
	if !status.Running {
		t.Fatalf("Status reported a frozen but live managed process as stopped: %q", status.Message)
	}
	if !strings.Contains(status.Message, "not responding") {
		t.Fatalf("Status message does not name the silent port: %q", status.Message)
	}
	if strings.Contains(strings.ToLower(status.Message), "cleaned") {
		t.Fatalf("Status claims cleanup while PID %d is alive: %q", fixture.pid, status.Message)
	}
	if !pidFileExists(t) {
		t.Fatalf("pid file was deleted while managed PID %d was still alive", fixture.pid)
	}
	assertFixtureAlive(t, fixture)

	// Start is the other half of the same defect: it must not delete the state of
	// a live daemon it cannot reach and then spawn a second instance beside it.
	if _, startErr := Start(Proxy, info.Host, info.Port); startErr == nil {
		t.Fatal("Start accepted a second instance while the managed proxy was alive but unresponsive")
	} else if !strings.Contains(startErr.Error(), "state kept") {
		t.Fatalf("Start refusal does not say the state was kept: %v", startErr)
	}
	if !pidFileExists(t) {
		t.Fatal("refused Start deleted the pid file of a live managed process")
	}
	assertFixtureAlive(t, fixture)

	stopped, err := Stop(Proxy)
	if err != nil {
		t.Fatalf("Stop on a frozen managed proxy: %v", err)
	}
	if stopped.Running {
		t.Fatalf("Stop reported running after terminating PID %d: %+v", fixture.pid, stopped)
	}
	if !strings.Contains(strings.ToLower(stopped.Message), "killed") {
		t.Fatalf("frozen proxy stop message does not say how it ended: %q", stopped.Message)
	}
	select {
	case <-fixture.exited:
	case <-time.After(5 * time.Second):
		t.Fatalf("Stop reported %q but PID %d is still alive", stopped.Message, fixture.pid)
	}
	if pidFileExists(t) {
		t.Fatal("pid file remains after a confirmed stop")
	}
}

// Scenario 3: PID exists, identity matches, health answers. Status must report
// running, and Stop must use the graceful signal and wait for the exit.
func TestStaleCleanupHealthyManagedProxyStopsWithSIGTERM(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PI_SWITCH_CONFIG_DIR", dir)

	fixture := startProxyFixture(t, "serve")
	info := fixtureInfo(t, fixture)
	if err := writePidFile(Proxy, info); err != nil {
		t.Fatal(err)
	}

	status, err := Status(Proxy)
	if err != nil {
		t.Fatal(err)
	}
	if !status.Running || !strings.Contains(status.Message, "is running") {
		t.Fatalf("healthy managed proxy status = %+v", status)
	}
	if !pidFileExists(t) {
		t.Fatal("healthy status removed the pid file")
	}

	stopped, err := Stop(Proxy)
	if err != nil {
		t.Fatalf("Stop on a healthy managed proxy: %v", err)
	}
	if stopped.Running {
		t.Fatalf("Stop reported running after stopping PID %d: %+v", fixture.pid, stopped)
	}
	if !strings.Contains(stopped.Message, "stopped") || strings.Contains(stopped.Message, "force killed") {
		t.Fatalf("graceful stop message = %q", stopped.Message)
	}
	select {
	case <-fixture.exited:
	case <-time.After(5 * time.Second):
		t.Fatalf("Stop returned but PID %d is still alive", fixture.pid)
	}
	data, err := os.ReadFile(fixture.signalPath)
	if err != nil {
		t.Fatalf("fixture recorded no stop signal: %v", err)
	}
	if got, want := string(data), syscall.SIGTERM.String(); got != want {
		t.Fatalf("stop signal = %q, want %q", got, want)
	}
	if pidFileExists(t) {
		t.Fatal("pid file remains after a confirmed stop")
	}
}

// Scenario 4: the pid file points at a live process that is not ours. Neither
// Status nor Stop may signal it; the stale state is all that may be removed.
func TestStaleCleanupUnrelatedPIDIsNeverSignalled(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PI_SWITCH_CONFIG_DIR", dir)

	fixture := startProxyFixture(t, "listen")
	info := fixtureInfo(t, fixture)
	info.StartToken += "-not-this-process"
	if err := writePidFile(Proxy, info); err != nil {
		t.Fatal(err)
	}

	status, err := Status(Proxy)
	if err == nil {
		t.Fatalf("Status accepted an unrelated PID: %+v", status)
	}
	if status.Running || !strings.Contains(strings.ToLower(status.Message), "identity") {
		t.Fatalf("unrelated PID status = %+v", status)
	}
	assertFixtureAlive(t, fixture)
	if !pidFileExists(t) {
		t.Fatal("Status removed the pid file of a live unrelated PID")
	}

	if err := writePidFile(Proxy, info); err != nil {
		t.Fatal(err)
	}
	if _, err := Stop(Proxy); err == nil || !strings.Contains(strings.ToLower(err.Error()), "identity") {
		t.Fatalf("Stop on an unrelated PID = %v, want an identity refusal", err)
	}
	if !pidFileExists(t) {
		t.Fatal("Stop removed the pid file of an unrelated PID; state must be kept for inspection")
	}
	assertFixtureAlive(t, fixture)
}

// Scenario 5: the managed process is alive, but the port belongs to somebody
// else. Status must keep the handle to our process and name the intruder; Stop
// may terminate only our process and must say the port is still taken.
func TestStaleCleanupUnmanagedListenerIsDistinguished(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PI_SWITCH_CONFIG_DIR", dir)

	fixture := startProxyFixture(t, "hold")
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	_, portText, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}
	info := fixtureInfo(t, fixture)
	info.Port = uint16(port)
	if err := writePidFile(Proxy, info); err != nil {
		t.Fatal(err)
	}
	unmanaged := strconv.Itoa(os.Getpid())

	status, err := Status(Proxy)
	if err != nil {
		t.Fatal(err)
	}
	if !status.Running {
		t.Fatalf("Status hid a live managed process: %+v", status)
	}
	if !strings.Contains(status.Message, "unmanaged PID "+unmanaged) {
		t.Fatalf("Status does not identify the unmanaged listener %s: %q", unmanaged, status.Message)
	}
	if strings.Contains(strings.ToLower(status.Message), "cleaned") {
		t.Fatalf("Status reported cleanup while state is still valid: %q", status.Message)
	}
	if !pidFileExists(t) {
		t.Fatal("status dropped the pid file of a live managed process")
	}
	assertFixtureAlive(t, fixture)

	stopped, err := Stop(Proxy)
	if err != nil {
		t.Fatalf("Stop with an unmanaged listener present: %v", err)
	}
	if stopped.Running {
		t.Fatalf("Stop reported running: %+v", stopped)
	}
	select {
	case <-fixture.exited:
	case <-time.After(5 * time.Second):
		t.Fatalf("managed PID %d survived Stop", fixture.pid)
	}
	// The listener belongs to this test process and must still work.
	probe, err := net.DialTimeout("tcp", listener.Addr().String(), time.Second)
	if err != nil {
		t.Fatalf("unrelated listener was disturbed: %v", err)
	}
	_ = probe.Close()
	if !strings.Contains(stopped.Message, "unmanaged PID "+unmanaged) {
		t.Fatalf("Stop does not report that the port stayed taken: %q", stopped.Message)
	}
}
