package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// S9b: a bare model id routes to the channel that exposes it, carrying that
// channel's credentials, and the upstream receives the bare model name. A bare
// id that no channel exposes is 502 no_route and reaches no upstream.

func TestProxyRoute_ChannelPinnedByBareModel(t *testing.T) {
	dir := t.TempDir()
	var gotA, gotB, authA, authB []string
	record := func(got, auth *[]string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			var body map[string]interface{}
			_ = json.NewDecoder(r.Body).Decode(&body)
			*got = append(*got, body["model"].(string))
			*auth = append(*auth, r.Header.Get("Authorization"))
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"c","object":"chat.completion","model":"m1","choices":[{"message":{"role":"assistant","content":"ok"}}]}`))
		}
	}
	mockA := httptest.NewServer(record(&gotA, &authA))
	defer mockA.Close()
	mockB := httptest.NewServer(record(&gotB, &authB))
	defer mockB.Close()
	cfgJSON := `{"version":2,"current":"sup","profiles":{
		"sup":{"api":"openai-completions","responsesMode":"auto","baseUrl":"http://x","apiKey":"k","models":[],"upstreams":[
			{"name":"main","baseUrl":"` + mockA.URL + `","apiKey":"ka","models":[{"id":"m1","contextWindow":100,"maxTokens":10}],"exposedModels":["m1"]},
			{"name":"bk","baseUrl":"` + mockB.URL + `","apiKey":"kb","models":[{"id":"b1","contextWindow":200,"maxTokens":20}],"exposedModels":["b1"]}]}},
		"settings":{"providerPrefix":"pi-switch","conversationSource":"off"}}`
	writeChannelConfig(t, dir, cfgJSON)
	sessDir := filepath.Join(dir, "sessions")
	if err := os.MkdirAll(sessDir, 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", sessDir)
	t.Setenv("PI_AGENT_SESSIONS", sessDir)

	r := NewProxyRouter()
	post := func(model string) (int, string) {
		w := httptest.NewRecorder()
		req, _ := http.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":`+jsonString(model)+`,"messages":[]}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}

	if code, body := post("b1"); code != 200 {
		t.Fatalf("bare b1 route code = %d, want 200, body=%s", code, body)
	}
	if len(gotB) != 1 || gotB[0] != "b1" {
		t.Fatalf("bk upstream got %v, want [b1]", gotB)
	}
	if len(authB) != 1 || authB[0] != "Bearer kb" {
		t.Fatalf("bk upstream auth = %v, want [Bearer kb]", authB)
	}
	if len(gotA) != 0 {
		t.Fatalf("main upstream got %v, want untouched", gotA)
	}

	if code, body := post("m1"); code != 200 {
		t.Fatalf("bare m1 route code = %d, want 200, body=%s", code, body)
	}
	if len(gotA) != 1 || gotA[0] != "m1" {
		t.Fatalf("main upstream got %v, want [m1]", gotA)
	}
	if len(authA) != 1 || authA[0] != "Bearer ka" {
		t.Fatalf("main upstream auth = %v, want [Bearer ka]", authA)
	}

	// A bare id no channel exposes is not routed anywhere.
	if code, body := post("ghost"); code != 502 || !strings.Contains(body, "no_route") {
		t.Fatalf("unexposed bare id = %d %s, want 502 no_route", code, body)
	}
	if len(gotA) != 1 || len(gotB) != 1 {
		t.Fatalf("unexposed id must not reach upstreams: main=%v bk=%v", gotA, gotB)
	}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
