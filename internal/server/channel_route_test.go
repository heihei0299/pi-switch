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
	// post returns the real HTTP status and the decoded JSON body. Assertions
	// below read only that wire contract; they never name a Go error type or a
	// private field of PrepareRequest.
	post := func(model string) (int, map[string]interface{}) {
		w := httptest.NewRecorder()
		req, _ := http.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":`+jsonString(model)+`,"messages":[]}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		var body map[string]interface{}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("POST model %q returned a non-JSON body: %v (%s)", model, err, w.Body.String())
		}
		return w.Code, body
	}

	if code, body := post("b1"); code != 200 {
		t.Fatalf("bare b1 route code = %d, want 200, body=%v", code, body)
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
		t.Fatalf("bare m1 route code = %d, want 200, body=%v", code, body)
	}
	if len(gotA) != 1 || gotA[0] != "m1" {
		t.Fatalf("main upstream got %v, want [m1]", gotA)
	}
	if len(authA) != 1 || authA[0] != "Bearer ka" {
		t.Fatalf("main upstream auth = %v, want [Bearer ka]", authA)
	}

	// An unexposed bare id answers the inference error envelope at the HTTP
	// seam: 502 with error.type no_route (the wire field the contract defines,
	// not the Go type that produced it), and no upstream is reached.
	code, body := post("ghost")
	t.Logf("wire: POST /v1/chat/completions model=ghost -> %d %v", code, body)
	if code != http.StatusBadGateway {
		t.Fatalf("unexposed bare id code = %d, want 502 (body %v)", code, body)
	}
	errObj, ok := body["error"].(map[string]interface{})
	if !ok {
		t.Fatalf("unexposed bare id body = %v, want an error object", body)
	}
	if errObj["type"] != "no_route" {
		t.Fatalf("error.type = %v, want no_route", errObj["type"])
	}
	if message, _ := errObj["message"].(string); !strings.Contains(message, "ghost") {
		t.Fatalf("error.message = %q, want it to name the unanswered model", message)
	}
	if len(gotA) != 1 || len(gotB) != 1 {
		t.Fatalf("unexposed id must not reach upstreams: main=%v bk=%v", gotA, gotB)
	}

	// A provider/channel-prefixed id is refused at the proxy boundary: the API
	// takes bare ids only, so "sup/main/m1" is a 400 invalid_request_error and
	// never reaches the main channel that does expose m1.
	code, body = post("sup/main/m1")
	t.Logf("wire: POST /v1/chat/completions model=sup/main/m1 -> %d %v", code, body)
	if code != http.StatusBadRequest {
		t.Fatalf("prefixed id code = %d, want 400 (body %v)", code, body)
	}
	errObj, ok = body["error"].(map[string]interface{})
	if !ok {
		t.Fatalf("prefixed id body = %v, want an error object", body)
	}
	if errObj["type"] != "invalid_request_error" {
		t.Fatalf("prefixed id error.type = %v, want invalid_request_error", errObj["type"])
	}
	if message, _ := errObj["message"].(string); !strings.Contains(message, `must not contain "/"`) {
		t.Fatalf("prefixed id error.message = %q, want the bare-id rule", message)
	}
	if len(gotA) != 1 || len(gotB) != 1 {
		t.Fatalf("prefixed id must not reach upstreams: main=%v bk=%v", gotA, gotB)
	}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
