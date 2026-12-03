package main

import (
	"os"
	"strings"
	"testing"
)

// `proxy start --help` used to be swallowed by the flag loop, which then started
// a foreground proxy on the default address. Help must print usage, exit 0 and
// open no listener; -h and the flag-only form (`proxy --help`) reach the same
// branch, as does a help flag after other flags.
func TestHandleProxy_HelpPrintsUsageAndStartsNothing(t *testing.T) {
	isolateCLI(t)

	for _, args := range [][]string{
		{"start", "--help"},
		{"start", "-h"},
		{"--help"},
		{"-h"},
		{"help"},
		{"--daemon", "--help"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			code, out, _ := runCLIStreams(t, func() int { return handleProxy(args) })

			if code != 0 {
				t.Fatalf("proxy %v exit = %d, want 0 (stdout=%q)", args, code, out)
			}
			if !strings.Contains(out, "Usage: pi-switch proxy") {
				t.Fatalf("proxy %v stdout = %q, want the proxy usage", args, out)
			}
			if !strings.Contains(out, "--host") || !strings.Contains(out, "--port") {
				t.Fatalf("proxy %v usage does not list the bind flags: %q", args, out)
			}
			if strings.Contains(out, "listening on") {
				t.Fatalf("proxy %v started a listener: %q", args, out)
			}
		})
	}
}

// An unrecognised argument must fail instead of being dropped: the old loop
// ignored it and started the proxy, so a typo looked like a successful start on
// whatever address the defaults gave.
func TestHandleProxy_RejectsUnknownArguments(t *testing.T) {
	isolateCLI(t)

	for _, args := range [][]string{
		{"start", "--foo"},
		{"--foo"},
		{"start", "extra"},
		{"start", "--host"},
		{"--host"},
		{"start", "--port"},
		{"start", "--port", "not-a-number"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			code, out, errOut := runCLIStreams(t, func() int { return handleProxy(args) })

			if code == 0 {
				t.Fatalf("proxy %v exit = 0, want non-zero (stdout=%q)", args, out)
			}
			if strings.TrimSpace(errOut) == "" {
				t.Fatalf("proxy %v failed without saying why on stderr", args)
			}
			if strings.Contains(out, "listening on") {
				t.Fatalf("proxy %v started a listener despite the bad arguments: %q", args, out)
			}
		})
	}
}

// `proxy start` used to hardcode 127.0.0.1:43112 and ignore settings.proxy, so a
// configured port only took effect when it was passed again on the command line.
// The isolated PI_SWITCH_CONFIG carries a port no default would produce.
func TestProxyBindDefaults_UseConfiguredHostAndPort(t *testing.T) {
	isolateCLI(t)

	// No config file: the documented fallback.
	host, port, daemon, err := resolveProxyBind(nil)
	if err != nil {
		t.Fatal(err)
	}
	if host != "127.0.0.1" || port != 43112 || daemon {
		t.Fatalf("bind with no config = %s:%d daemon=%v, want 127.0.0.1:43112 daemon=false", host, port, daemon)
	}

	seedCLIConfig(t, `{"version":2,"profiles":{},"settings":{"proxy":{"host":"0.0.0.0","port":49099}}}`)

	host, port, daemon, err = resolveProxyBind(nil)
	if err != nil {
		t.Fatal(err)
	}
	if host != "0.0.0.0" || port != 49099 || daemon {
		t.Fatalf("bind from config = %s:%d daemon=%v, want 0.0.0.0:49099 daemon=false", host, port, daemon)
	}

	// --daemon takes the same address, so the managed child binds the configured
	// port rather than the hardcoded one.
	host, port, daemon, err = resolveProxyBind([]string{"--daemon"})
	if err != nil {
		t.Fatal(err)
	}
	if host != "0.0.0.0" || port != 49099 || !daemon {
		t.Fatalf("daemon bind from config = %s:%d daemon=%v, want 0.0.0.0:49099 daemon=true", host, port, daemon)
	}

	// An explicit flag wins over the value it replaces and leaves the other one.
	host, port, _, err = resolveProxyBind([]string{"--port", "43120"})
	if err != nil {
		t.Fatal(err)
	}
	if host != "0.0.0.0" || port != 43120 {
		t.Fatalf("bind with --port = %s:%d, want the configured host and 43120", host, port)
	}
	host, port, _, err = resolveProxyBind([]string{"--host", "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	if host != "127.0.0.1" || port != 49099 {
		t.Fatalf("bind with --host = %s:%d, want 127.0.0.1 and the configured port", host, port)
	}

	// Zero fields fall back instead of binding port 0 or an empty host.
	seedCLIConfig(t, `{"version":2,"profiles":{},"settings":{"proxy":{"host":"","port":0}}}`)
	host, port, _, err = resolveProxyBind(nil)
	if err != nil {
		t.Fatal(err)
	}
	if host != "127.0.0.1" || port != 43112 {
		t.Fatalf("bind with zero config fields = %s:%d, want 127.0.0.1:43112", host, port)
	}
}

// A configured port outside the valid range is refused rather than silently
// replaced by the fallback: which port a proxy listens on must not differ from
// the one the config names without saying so.
func TestProxyBindDefaults_RefuseAnUnusableConfiguredPort(t *testing.T) {
	isolateCLI(t)
	seedCLIConfig(t, `{"version":2,"profiles":{},"settings":{"proxy":{"port":70000}}}`)

	if _, _, _, err := resolveProxyBind(nil); err == nil {
		t.Fatal("configured port 70000 was accepted")
	}
}

// A corrupt config must not decide that the proxy cannot start, but the fallback
// it uses must be announced instead of silently relocating the listener.
func TestProxyBindDefaults_AnnounceFallbackForUnreadableConfig(t *testing.T) {
	isolateCLI(t)
	if err := os.WriteFile(os.Getenv("PI_SWITCH_CONFIG"), []byte("{not json"), 0644); err != nil {
		t.Fatal(err)
	}

	var (
		host    string
		portNum int
		bindErr error
	)
	code, _, errOut := runCLIStreams(t, func() int {
		host, portNum, _, bindErr = resolveProxyBind(nil)
		return 0
	})

	if code != 0 || bindErr != nil {
		t.Fatalf("resolveProxyBind on a corrupt config = code %d, err %v; want the fallback", code, bindErr)
	}
	if host != "127.0.0.1" || portNum != 43112 {
		t.Fatalf("fallback bind = %s:%d, want 127.0.0.1:43112", host, portNum)
	}
	if !strings.Contains(errOut, "unreadable") {
		t.Fatalf("the fallback was silent: stderr = %q", errOut)
	}
}
