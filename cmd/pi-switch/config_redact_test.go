package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// Reviewer's bypass cases: header names that end in -key but not -apikey,
// credentials embedded in baseUrl (userinfo and query), and a PEM private key
// value under a name no keyword rule matches (the reviewer used
// "user:<password>@host" and "?key=...&token=...").
const (
	redactURLPassword     = "urlpass-2b5d7d4a"
	redactQueryKey        = "querykey-4d2a8e71"
	redactQueryToken      = "querytok-7f8j3d02"
	redactSubscriptionKey = "subscription-6e2b70c5"
	redactSecretKeyHeader = "secretkey-1k1g8893"
	redactBearerHeader    = "Bearer bearer-5f8c21ea"
	redactCookieHeader    = "session=cookie-2b7e94f6"
	redactUpstreamKey     = "subscription-upstream-9a4c03"
	redactTopAPIKey       = "sk-top-3d6b81"
	redactUpstreamAPIKey  = "sk-up-77c2ad"
	// Escaped newlines stay literal so the fixture is valid JSON; the loader
	// turns them into real newlines and the marshaled output escapes them again.
	// The body is a placeholder, not a usable key. The marker is assembled from
	// fragments so no credential-shaped token sits in this file.
	redactPEMPrivateKey = "-----BEGIN RSA PRIVATE " + "KEY-----\\n" +
		"MIIEowIBAAKCAQEAu0J0fakeREDACTME0000\\n" +
		"-----END RSA PRIVATE " + "KEY-----\\n"
)

const redactBypassFixture = `{
  "version": 2,
  "current": "bypass",
  "profiles": {
    "bypass": {
      "api": "openai-chat",
      "baseUrl": "https://user:%s@gateway.example.test/v1?key=%s&token=%s&model=gpt-4o-mini",
      "apiKey": "%s",
      "headers": {
        "Ocp-Apim-Subscription-Key": "%s",
        "X-Secret-Key": "%s",
        "Authorization": "%s",
        "Cookie": "%s",
        "X-Client-PEM": "%s",
        "Accept": "application/json"
      },
      "upstreams": [
        {
          "name": "main",
          "api": "openai-chat",
          "baseUrl": "http://127.0.0.1:9/v1",
          "apiKey": "%s",
          "headers": {"Ocp-Apim-Subscription-Key": "%s"},
          "models": [{"id": "gpt-4o-mini", "contextWindow": 128000, "maxTokens": 16384}]
        }
      ]
    }
  },
  "settings": {
    "writeMode": "gateway",
    "conversationSource": "sessionScan",
    "proxy": {"host": "127.0.0.1", "port": 43112},
    "web": {"host": "127.0.0.1", "port": 43110}
  }
}`

// P1 redaction bypass: `config show` used to print every value whose key name
// did not end in a fixed credential suffix, so vendor headers, baseUrl
// userinfo/query parameters and PEM private keys reached stdout verbatim.
func TestHandleConfigCLI_ShowRedactsBypassShapes(t *testing.T) {
	isolateCLI(t)
	seedCLIConfig(t, fmt.Sprintf(redactBypassFixture,
		redactURLPassword,
		redactQueryKey,
		redactQueryToken,
		redactTopAPIKey,
		redactSubscriptionKey,
		redactSecretKeyHeader,
		redactBearerHeader,
		redactCookieHeader,
		redactPEMPrivateKey,
		redactUpstreamAPIKey,
		redactUpstreamKey,
	))

	code, out, errOut := runCLIStreams(t, func() int { return handleConfigCLI([]string{"show"}) })
	if code != 0 {
		t.Fatalf("config show exit = %d (stdout=%q stderr=%q)", code, out, errOut)
	}
	if errOut != "" {
		t.Fatalf("config show wrote to stderr: %q", errOut)
	}

	// Report every leak in one run so the failing test enumerates all bypasses.
	leaks := []struct {
		name    string
		literal string
	}{
		{"baseUrl userinfo password", redactURLPassword},
		{"baseUrl query key", redactQueryKey},
		{"baseUrl query token", redactQueryToken},
		{"Ocp-Apim-Subscription-Key header", redactSubscriptionKey},
		{"X-Secret-Key header", redactSecretKeyHeader},
		{"Authorization header", redactBearerHeader},
		{"Cookie header", redactCookieHeader},
		{"PEM private key body", "MIIEowIBAAKCAQEAu0J0fakeREDACTME0000"},
		{"profile apiKey", redactTopAPIKey},
		{"upstream apiKey", redactUpstreamAPIKey},
		{"upstream subscription header", redactUpstreamKey},
	}
	for _, leak := range leaks {
		if strings.Contains(out, leak.literal) {
			t.Errorf("config show leaked %s: %q", leak.name, leak.literal)
		}
	}
	if got := strings.Count(out, "***"); got < 10 {
		t.Errorf("config show printed %d redaction markers, want at least 10: %q", got, out)
	}

	var doc map[string]any
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("config show stdout is not JSON: %v (%q)", err, out)
	}
	profile := doc["profiles"].(map[string]any)["bypass"].(map[string]any)

	// The host and non-credential query parameters survive, so the document
	// still says which gateway it describes.
	wantBaseURL := "https://***:***@gateway.example.test/v1?key=***&token=***&model=gpt-4o-mini"
	if got := profile["baseUrl"]; got != wantBaseURL {
		t.Errorf("baseUrl = %v, want %q", got, wantBaseURL)
	}

	headers := profile["headers"].(map[string]any)
	for _, name := range []string{"Ocp-Apim-Subscription-Key", "X-Secret-Key", "Authorization", "Cookie", "X-Client-PEM"} {
		if got := headers[name]; got != "***" {
			t.Errorf("headers[%s] = %v, want ***", name, got)
		}
	}
	if got := headers["Accept"]; got != "application/json" {
		t.Errorf("headers[Accept] = %v, want it untouched", got)
	}
	if got := profile["apiKey"]; got != "***" {
		t.Errorf("profile apiKey = %v, want ***", got)
	}

	upstream := profile["upstreams"].([]any)[0].(map[string]any)
	if got := upstream["apiKey"]; got != "***" {
		t.Errorf("upstream apiKey = %v, want ***", got)
	}
	if got := upstream["headers"].(map[string]any)["Ocp-Apim-Subscription-Key"]; got != "***" {
		t.Errorf("upstream subscription header = %v, want ***", got)
	}

	// Numeric limits must stay numbers: the looser key-name rules must not
	// swallow model metadata.
	model := upstream["models"].([]any)[0].(map[string]any)
	if got, ok := model["maxTokens"].(float64); !ok || got != 16384 {
		t.Errorf("maxTokens = %v (%T), want 16384 as a number", model["maxTokens"], model["maxTokens"])
	}
	if got, ok := model["contextWindow"].(float64); !ok || got != 128000 {
		t.Errorf("contextWindow = %v (%T), want 128000 as a number", model["contextWindow"], model["contextWindow"])
	}
}
