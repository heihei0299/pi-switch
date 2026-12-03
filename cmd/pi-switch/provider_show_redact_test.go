package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// B1: `provider show <name>` used to marshal the profile straight to stdout, so
// every credential in it was readable. The seam is the command's stdout.
const (
	providerShowSubscriptionKey = "subkey-4f7c2a9d"
	providerShowProfileAPIKey   = "apikey-profile-b1e28c"
)

// seedProviderShowConfig writes a config with one profile named "leaky" and
// returns nothing: the CLI reads it through PI_SWITCH_CONFIG like production.
func seedProviderShowConfig(t *testing.T, profile map[string]any) {
	t.Helper()
	doc := map[string]any{
		"version": 2,
		"current": "leaky",
		"profiles": map[string]any{
			"leaky": profile,
		},
		"settings": map[string]any{
			"writeMode":          "gateway",
			"conversationSource": "sessionScan",
			"proxy":              map[string]any{"host": "127.0.0.1", "port": 43112},
			"web":                map[string]any{"host": "127.0.0.1", "port": 43110},
		},
	}
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(os.Getenv("PI_SWITCH_CONFIG"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func runProviderShow(t *testing.T) (int, string, string) {
	t.Helper()
	return runCLIStreams(t, func() int { return handleProvider([]string{"show", "leaky"}) })
}

func decodeProviderShow(t *testing.T, out string) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("provider show stdout is not JSON: %v (%q)", err, out)
	}
	return doc
}

// Slice 1: a vendor header that ends in -key but not -apikey must be masked,
// and the profile apiKey with it, while the profile stays readable.
func TestProviderShow_RedactsSubscriptionKeyHeader(t *testing.T) {
	isolateCLI(t)
	seedProviderShowConfig(t, map[string]any{
		"api":     "openai-chat",
		"baseUrl": "http://127.0.0.1:9/v1",
		"apiKey":  providerShowProfileAPIKey,
		"headers": map[string]any{
			"Ocp-Apim-Subscription-Key": providerShowSubscriptionKey,
			"Accept":                    "application/json",
		},
		"upstreams": []any{map[string]any{
			"name":    "main",
			"api":     "openai-chat",
			"baseUrl": "http://127.0.0.1:9/v1",
			"apiKey":  "apikey-upstream-91dc7a",
			"headers": map[string]any{
				"Ocp-Apim-Subscription-Key": "subkey-upstream-3ba6e1",
			},
			"models": []any{map[string]any{"id": "gpt-4o-mini", "contextWindow": 128000, "maxTokens": 16384}},
		}},
	})

	code, out, errOut := runProviderShow(t)
	if code != 0 {
		t.Fatalf("provider show exit = %d (stdout=%q stderr=%q)", code, out, errOut)
	}

	for _, literal := range []string{providerShowSubscriptionKey, "subkey-upstream-3ba6e1", providerShowProfileAPIKey, "apikey-upstream-91dc7a"} {
		if strings.Contains(out, literal) {
			t.Errorf("provider show printed a credential: %q", literal)
		}
	}

	doc := decodeProviderShow(t, out)
	if got := doc["api"]; got != "openai-chat" {
		t.Errorf("api = %v, want openai-chat (structure must stay readable)", got)
	}
	if got := doc["baseUrl"]; got != "http://127.0.0.1:9/v1" {
		t.Errorf("baseUrl = %v, want the plain URL", got)
	}
	headers := doc["headers"].(map[string]any)
	if got := headers["Ocp-Apim-Subscription-Key"]; got != "***" {
		t.Errorf("headers[Ocp-Apim-Subscription-Key] = %v, want ***", got)
	}
	if got := headers["Accept"]; got != "application/json" {
		t.Errorf("headers[Accept] = %v, want it untouched", got)
	}
	if got := doc["apiKey"]; got != "***" {
		t.Errorf("apiKey = %v, want ***", got)
	}
	upstream := doc["upstreams"].([]any)[0].(map[string]any)
	if got := upstream["headers"].(map[string]any)["Ocp-Apim-Subscription-Key"]; got != "***" {
		t.Errorf("upstream subscription header = %v, want ***", got)
	}
	if got := upstream["apiKey"]; got != "***" {
		t.Errorf("upstream apiKey = %v, want ***", got)
	}
}

// Slice 2: the standard auth headers are credentials too, and a header that is
// not credential-shaped must survive.
func TestProviderShow_RedactsAuthorizationAndCookie(t *testing.T) {
	isolateCLI(t)
	seedProviderShowConfig(t, map[string]any{
		"api":     "openai-chat",
		"baseUrl": "http://127.0.0.1:9/v1",
		"headers": map[string]any{
			"Authorization": "Bearer btvzru-qxwjov-2yq4xk",
			"Cookie":        "session=agqzbd-tforkc-7c5wn6",
			"Accept":        "application/json",
		},
		"upstreams": []any{map[string]any{
			"name":    "main",
			"api":     "openai-chat",
			"baseUrl": "http://127.0.0.1:9/v1",
			"headers": map[string]any{"Cookie": "session=upstream-cookie-0d2f8b"},
		}},
	})

	code, out, errOut := runProviderShow(t)
	if code != 0 {
		t.Fatalf("provider show exit = %d (stdout=%q stderr=%q)", code, out, errOut)
	}
	for _, literal := range []string{"btvzru-qxwjov-2yq4xk", "agqzbd-tforkc-7c5wn6", "session=upstream-cookie-0d2f8b"} {
		if strings.Contains(out, literal) {
			t.Errorf("provider show printed a credential: %q", literal)
		}
	}

	doc := decodeProviderShow(t, out)
	headers := doc["headers"].(map[string]any)
	if got := headers["Authorization"]; got != "***" {
		t.Errorf("headers[Authorization] = %v, want ***", got)
	}
	if got := headers["Cookie"]; got != "***" {
		t.Errorf("headers[Cookie] = %v, want ***", got)
	}
	if got := headers["Accept"]; got != "application/json" {
		t.Errorf("headers[Accept] = %v, want it untouched", got)
	}
	upstream := doc["upstreams"].([]any)[0].(map[string]any)
	if got := upstream["headers"].(map[string]any)["Cookie"]; got != "***" {
		t.Errorf("upstream Cookie = %v, want ***", got)
	}
}

// Slice 3: credentials embedded in baseUrl (userinfo, query key/token) must be
// masked without hiding the host or the non-credential parameters.
func TestProviderShow_RedactsBaseURLCredentials(t *testing.T) {
	const (
		urlPassword      = "cgkqdc-vfzrjh-9x2nbm"
		queryKey         = "xlwqbf-mtfaox-4v8c1r"
		queryToken       = "ebqnvo-jgsscy-6k3d7p"
		upstreamPassword = "hbkxrz-wqvnjt-1m6psa"
		upstreamToken    = "up-token-f8a2c4"
	)
	isolateCLI(t)
	seedProviderShowConfig(t, map[string]any{
		"api":     "openai-chat",
		"baseUrl": "https://user:" + urlPassword + "@gw.example.test/v1?key=" + queryKey + "&token=" + queryToken + "&model=gpt-4o-mini",
		"apiKey":  "sk-tnq-5d2k8w",
		"upstreams": []any{map[string]any{
			"name":    "main",
			"api":     "openai-chat",
			"baseUrl": "https://upuser:" + upstreamPassword + "@up.example.test/v1?token=" + upstreamToken,
			"models":  []any{map[string]any{"id": "gpt-4o-mini", "contextWindow": 128000, "maxTokens": 16384}},
		}},
	})

	code, out, errOut := runProviderShow(t)
	if code != 0 {
		t.Fatalf("provider show exit = %d (stdout=%q stderr=%q)", code, out, errOut)
	}
	for _, literal := range []string{urlPassword, queryKey, queryToken, upstreamPassword, upstreamToken} {
		if strings.Contains(out, literal) {
			t.Errorf("provider show printed a credential: %q", literal)
		}
	}

	doc := decodeProviderShow(t, out)
	const wantBaseURL = "https://***:***@gw.example.test/v1?key=***&token=***&model=gpt-4o-mini"
	if got := doc["baseUrl"]; got != wantBaseURL {
		t.Errorf("baseUrl = %v, want %q", got, wantBaseURL)
	}
	const wantUpstreamBaseURL = "https://***:***@up.example.test/v1?token=***"
	upstream := doc["upstreams"].([]any)[0].(map[string]any)
	if got := upstream["baseUrl"]; got != wantUpstreamBaseURL {
		t.Errorf("upstream baseUrl = %v, want %q", got, wantUpstreamBaseURL)
	}
	if got := upstream["models"].([]any)[0].(map[string]any)["maxTokens"]; got != float64(16384) {
		t.Errorf("maxTokens = %v, want the numeric limit", got)
	}
}

// fakePEMPrivateKey builds a PEM block from fragments so the fixture never
// contains a usable key and no credential-shaped token sits in this file.
func fakePEMPrivateKey(body string) string {
	return "-----BEGIN RSA PRIVATE " + "KEY-----\n" + body + "\n-----END RSA PRIVATE " + "KEY-----\n"
}

// Slice 4: a PEM private key is a credential whatever header name carries it,
// so the value shape decides, not the key name.
func TestProviderShow_RedactsPEMPrivateKey(t *testing.T) {
	const pemBody = "MIIEowIBAAKCAQEAu0J0fakeREDACTME0000"
	isolateCLI(t)
	seedProviderShowConfig(t, map[string]any{
		"api":     "openai-chat",
		"baseUrl": "http://127.0.0.1:9/v1",
		"headers": map[string]any{
			"X-Client-PEM": fakePEMPrivateKey(pemBody),
			"Accept":       "application/json",
		},
		"upstreams": []any{map[string]any{
			"name":    "main",
			"api":     "openai-chat",
			"baseUrl": "http://127.0.0.1:9/v1",
			"models":  []any{map[string]any{"id": "gpt-4o-mini", "contextWindow": 128000, "maxTokens": 16384}},
		}},
	})

	code, out, errOut := runProviderShow(t)
	if code != 0 {
		t.Fatalf("provider show exit = %d (stdout=%q stderr=%q)", code, out, errOut)
	}
	for _, literal := range []string{pemBody, "-----BEGIN RSA PRIVATE KEY-----"} {
		if strings.Contains(out, literal) {
			t.Errorf("provider show printed private key material: %q", literal)
		}
	}

	doc := decodeProviderShow(t, out)
	headers := doc["headers"].(map[string]any)
	if got := headers["X-Client-PEM"]; got != "***" {
		t.Errorf("headers[X-Client-PEM] = %v, want ***", got)
	}
	if got := headers["Accept"]; got != "application/json" {
		t.Errorf("headers[Accept] = %v, want it untouched", got)
	}
	model := doc["upstreams"].([]any)[0].(map[string]any)["models"].([]any)[0].(map[string]any)
	if got := model["contextWindow"]; got != float64(128000) {
		t.Errorf("contextWindow = %v, want the numeric limit", got)
	}
}
