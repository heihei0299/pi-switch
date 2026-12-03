package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// seedCLIConfig writes a config file at the isolated PI_SWITCH_CONFIG path so
// `config show` and `provider list` read a known document instead of defaults.
func seedCLIConfig(t *testing.T, body string) string {
	t.Helper()
	path := os.Getenv("PI_SWITCH_CONFIG")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

const redactionFixture = `{
  "version": 2,
  "current": "alpha",
  "profiles": {
    "alpha": {
      "api": "openai-chat",
      "baseUrl": "http://127.0.0.1:9/v1",
      "apiKey": "sk-alpha-profile-0001",
      "headers": {
        "Authorization": "Bearer sk-alpha-header-0002",
        "X-API-Key": "sk-alpha-header-0003"
      },
      "upstreams": [
        {
          "name": "main",
          "api": "openai-chat",
          "baseUrl": "http://127.0.0.1:9/v1",
          "apiKey": "sk-alpha-upstream-0004",
          "models": [{"id": "gpt-4o-mini", "contextWindow": 128000, "maxTokens": 16384}]
        }
      ]
    },
    "zeta": {
      "api": "openai-chat",
      "baseUrl": "http://127.0.0.1:9/v1",
      "apiKey": "sk-zeta-profile-0006"
    }
  },
  "settings": {
    "writeMode": "gateway",
    "conversationSource": "sessionScan",
    "proxy": {
      "host": "127.0.0.1",
      "port": 43112,
      "circuitBreaker": {"enabled": true, "failureThreshold": 3, "cooldownSeconds": 60}
    },
    "web": {"host": "127.0.0.1", "port": 43110}
  }
}`

// O-02: `config show` must print the document (profiles + settings) instead of
// the path, and every credential must be replaced before it reaches stdout.
func TestHandleConfigCLI_ShowRedactsSecrets(t *testing.T) {
	isolateCLI(t)
	cfgPath := seedCLIConfig(t, redactionFixture)

	code, out, errOut := runCLIStreams(t, func() int { return handleConfigCLI([]string{"show"}) })
	if code != 0 {
		t.Fatalf("config show exit = %d (stdout=%q stderr=%q)", code, out, errOut)
	}
	if errOut != "" {
		t.Fatalf("config show wrote to stderr: %q", errOut)
	}
	if strings.TrimSpace(out) == cfgPath {
		t.Fatalf("config show printed the path instead of the document: %q", out)
	}

	var doc map[string]any
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("config show stdout is not JSON: %v (%q)", err, out)
	}
	profiles, ok := doc["profiles"].(map[string]any)
	if !ok || len(profiles) == 0 {
		t.Fatalf("config show output has no profiles object: %q", out)
	}
	if _, ok := profiles["alpha"]; !ok {
		t.Fatalf("config show output is missing profile alpha: %q", out)
	}
	if _, ok := doc["settings"].(map[string]any); !ok {
		t.Fatalf("config show output has no settings object: %q", out)
	}

	for name, raw := range profiles {
		profile := raw.(map[string]any)
		if profile["apiKey"] != "***" {
			t.Fatalf("profile %q apiKey = %v, want redacted", name, profile["apiKey"])
		}
		headers, _ := profile["headers"].(map[string]any)
		for header, value := range headers {
			if value != "***" {
				t.Fatalf("profile %q header %q = %v, want redacted", name, header, value)
			}
		}
		upstreams, _ := profile["upstreams"].([]any)
		for i, rawUpstream := range upstreams {
			upstream := rawUpstream.(map[string]any)
			if upstream["apiKey"] != "***" {
				t.Fatalf("profile %q upstream %d apiKey = %v, want redacted", name, i, upstream["apiKey"])
			}
		}
	}

	for _, leaked := range []string{
		"sk-alpha-profile-0001",
		"sk-alpha-header-0002",
		"sk-alpha-header-0003",
		"sk-alpha-upstream-0004",
		"sk-zeta-profile-0006",
	} {
		if strings.Contains(out, leaked) {
			t.Fatalf("config show leaked credential %q: %q", leaked, out)
		}
	}

	// maxTokens is a numeric limit, not a credential; the suffix rule behind
	// redaction must leave it intact.
	alpha := profiles["alpha"].(map[string]any)
	model := alpha["upstreams"].([]any)[0].(map[string]any)["models"].([]any)[0].(map[string]any)
	if _, ok := model["maxTokens"].(float64); !ok {
		t.Fatalf("config show mangled maxTokens: %v", model["maxTokens"])
	}
}

// O-02: `config path` keeps its single-line contract, and an absent config is a
// failure for `show`, not a silent print of the built-in defaults.
func TestHandleConfigCLI_PathPrintsOnlyPath(t *testing.T) {
	isolateCLI(t)
	cfgPath := seedCLIConfig(t, redactionFixture)

	code, out, errOut := runCLIStreams(t, func() int { return handleConfigCLI([]string{"path"}) })
	if code != 0 {
		t.Fatalf("config path exit = %d (stderr=%q)", code, errOut)
	}
	if errOut != "" {
		t.Fatalf("config path wrote to stderr: %q", errOut)
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 1 || lines[0] != cfgPath {
		t.Fatalf("config path stdout = %q, want exactly %q", out, cfgPath)
	}
}

func TestHandleConfigCLI_ShowMissingConfigFails(t *testing.T) {
	isolateCLI(t)
	cfgPath := os.Getenv("PI_SWITCH_CONFIG")

	code, out, errOut := runCLIStreams(t, func() int { return handleConfigCLI([]string{"show"}) })

	if code == 0 {
		t.Fatalf("config show exit = 0 without a config file (stdout=%q)", out)
	}
	if strings.TrimSpace(out) != "" {
		t.Fatalf("config show printed a document for a missing file: %q", out)
	}
	if !strings.Contains(errOut, "config show") || !strings.Contains(errOut, "does not exist") {
		t.Fatalf("config show stderr = %q, want a missing-file reason", errOut)
	}
	if !strings.Contains(errOut, cfgPath) {
		t.Fatalf("config show stderr = %q, want it to name %q", errOut, cfgPath)
	}
}

const listOrderFixture = `{
  "version": 2,
  "current": "Beta",
  "profiles": {
    "zeta": {"api": "openai-chat", "baseUrl": "http://127.0.0.1:9/v1", "apiKey": "k"},
    "Beta": {"api": "openai-chat", "baseUrl": "http://127.0.0.1:9/v1", "apiKey": "k"},
    "10-num": {"api": "openai-chat", "baseUrl": "http://127.0.0.1:9/v1", "apiKey": "k"},
    "alpha": {"api": "openai-chat", "baseUrl": "http://127.0.0.1:9/v1", "apiKey": "k"}
  },
  "settings": {
    "writeMode": "gateway",
    "conversationSource": "sessionScan",
    "proxy": {"host": "127.0.0.1", "port": 43112},
    "web": {"host": "127.0.0.1", "port": 43110}
  }
}`

// O-03: the map iteration order used to leak into stdout; the list must be
// sorted by profile name and keep the `*` mark on the current profile.
func TestHandleProvider_ListSortedWithCurrentMark(t *testing.T) {
	isolateCLI(t)
	seedCLIConfig(t, listOrderFixture)

	want := strings.Join([]string{
		"  10-num",
		"* Beta",
		"  alpha",
		"  zeta",
		"",
	}, "\n")

	// A single run could pass by luck on a small map, so repeat and require the
	// same bytes every time.
	for i := 0; i < 10; i++ {
		code, out, errOut := runCLIStreams(t, func() int { return handleProvider([]string{"list"}) })
		if code != 0 {
			t.Fatalf("provider list exit = %d (stderr=%q)", code, errOut)
		}
		if out != want {
			t.Fatalf("provider list stdout = %q, want %q", out, want)
		}
		if strings.Count(out, "*") != 1 {
			t.Fatalf("provider list marked %d profiles, want exactly the current one: %q", strings.Count(out, "*"), out)
		}
	}
}
