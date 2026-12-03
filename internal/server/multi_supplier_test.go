package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// helper to write config with multiple suppliers, each with upstreams array
func writeMultiConfig(t *testing.T, dir string, cfgJSON string) string {
	t.Helper()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(cfgJSON), 0644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

func newRecordingUpstream(t *testing.T, handler func(w http.ResponseWriter, r *http.Request)) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(handler))
}

// --- UpstreamAggregation + ModelRoutingAndGatewayPublish ---

func TestMultiSupplier_UpstreamAggregationAndModelRoutingAndGatewayPublish(t *testing.T) {
	dir := t.TempDir()
	writeCatalogCache(t, dir)
	dbPath := filepath.Join(dir, "requests.db")
	modelsPath := filepath.Join(dir, "models.json")

	var capAHeaders http.Header
	var capAKey string
	var capABody string
	mockA := newRecordingUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := ioReadAll(r.Body)
		capABody = string(b)
		capAHeaders = r.Header.Clone()
		capAKey = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"id": "chatcmpl-a", "object": "chat.completion", "model": "gpt-4o-mini",
			"choices": []interface{}{map[string]interface{}{"message": map[string]interface{}{"role": "assistant", "content": "a"}}},
			"usage":   map[string]interface{}{"prompt_tokens": 10, "completion_tokens": 5},
		})
	})
	defer mockA.Close()

	var capBBody string
	mockB := newRecordingUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := ioReadAll(r.Body)
		capBBody = string(b)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"id": "chatcmpl-b", "object": "chat.completion", "model": "claude-3",
			"choices": []interface{}{map[string]interface{}{"message": map[string]interface{}{"role": "assistant", "content": "b"}}},
			"usage":   map[string]interface{}{"prompt_tokens": 20, "completion_tokens": 10},
		})
	})
	defer mockB.Close()

	// Supplier A has upstreams[0] as mockA with custom header; Supplier B has mockB
	cfgJSON := fmt.Sprintf(`{
		"version":2,
		"current":"supplier-a",
		"profiles":{
			"supplier-a":{
				"api":"openai-completions","responsesMode":"auto",
				"baseUrl":"https://backup.invalid/v1","apiKey":"sk-backup",
				"headers":{"X-Top":"top-should-be-ignored"},
				"upstreams":[{"baseUrl":%q,"apiKey":"sk-a","headers":{"X-Custom":"foo"},"weight":10,"name":"primary",
					"models":[{"id":"gpt-4o-mini","contextWindow":128000,"maxTokens":16384,"cost":{"input":0.15,"output":0.6,"cacheRead":0.075}}],"exposedModels":["gpt-4o-mini"]}],
				"models":[{"id":"gpt-4o-mini","contextWindow":128000,"maxTokens":16384,"cost":{"input":0.15,"output":0.6,"cacheRead":0.075}}],
				"exposedModels":["gpt-4o-mini"]
			},
			"supplier-b":{
				"api":"openai-completions","responsesMode":"auto",
				"baseUrl":%q,"apiKey":"sk-b",
				"upstreams":[{"name":"main","api":"openai-completions","baseUrl":%q,"apiKey":"sk-b",
					"models":[{"id":"claude-3","contextWindow":128000,"maxTokens":16384}],"exposedModels":["claude-3"]}],
				"models":[{"id":"claude-3","contextWindow":128000,"maxTokens":16384}],
				"exposedModels":["claude-3"]
			}
		},
		"settings":{"providerPrefix":"pi-switch","writeMode":"gateway","gatewayApi":"openai-completions","proxy":{"host":"127.0.0.1","port":43112},"web":{"host":"127.0.0.1","port":43110},"conversationSource":"sessionScan"}
	}`, mockA.URL, mockB.URL, mockB.URL)

	cfgPath := writeMultiConfig(t, dir, cfgJSON)
	t.Setenv("PI_SWITCH_CONFIG", cfgPath)
	t.Setenv("PI_SWITCH_DB", dbPath)
	t.Setenv("PI_SWITCH_MODELS", modelsPath)
	_ = os.Remove(modelsPath)
	sessDir := filepath.Join(dir, "sessions")
	if err := os.MkdirAll(sessDir, 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", sessDir)
	t.Setenv("PI_AGENT_SESSIONS", sessDir)

	proxyRouter := NewProxyRouter()
	mgmtRouter := NewMgmtRouter()

	// ---- UpstreamAggregation: gpt-4o-mini must go to mockA with sk-a and X-Custom foo, not backup ----
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o-mini","messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	proxyRouter.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("gpt-4o-mini route code = %d, body=%s", w.Code, w.Body.String())
	}
	if capAKey != "Bearer sk-a" {
		t.Fatalf("upstream A Authorization = %q, want Bearer sk-a (upstreams[0] must be used)", capAKey)
	}
	if capAHeaders.Get("X-Custom") != "foo" {
		t.Fatalf("X-Custom = %q, want foo from upstreams[0].headers", capAHeaders.Get("X-Custom"))
	}
	if !strings.Contains(capABody, `"gpt-4o-mini"`) {
		t.Fatalf("body not forwarded correctly: %s", capABody)
	}
	_ = capBBody

	// ---- ModelRouting: claude-3 must go to mockB ----
	req2 := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"claude-3","messages":[{"role":"user","content":"hi"}]}`))
	req2.Header.Set("Content-Type", "application/json")
	w2 := httptest.NewRecorder()
	proxyRouter.ServeHTTP(w2, req2)
	if w2.Code != 200 {
		t.Fatalf("claude-3 route code = %d, body=%s", w2.Code, w2.Body.String())
	}
	if !strings.Contains(capBBody, `"claude-3"`) {
		t.Fatalf("mockB body = %s, want claude-3", capBBody)
	}

	// ---- GatewayPublish: before publish file should not contain providerPrefix ----
	if _, err := os.ReadFile(modelsPath); err == nil {
		t.Fatalf("models.json should not exist before publish")
	}

	// Explicit PUT /api/gateway/publish
	pubReq := httptest.NewRequest("PUT", "/api/gateway/publish", strings.NewReader(``))
	pubReq.Header.Set("Content-Type", "application/json")
	pubW := httptest.NewRecorder()
	mgmtRouter.ServeHTTP(pubW, pubReq)
	if pubW.Code != 200 {
		t.Fatalf("publish code = %d, body=%s", pubW.Code, pubW.Body.String())
	}
	b, err := os.ReadFile(modelsPath)
	if err != nil {
		t.Fatalf("models.json not written after publish: %v", err)
	}
	var mj map[string]interface{}
	if err := json.Unmarshal(b, &mj); err != nil {
		t.Fatalf("models.json invalid json: %v", err)
	}
	providers, ok := mj["providers"].(map[string]interface{})
	if !ok {
		t.Fatalf("providers missing: %v", mj)
	}
	gw, ok := providers["pi-switch-chat"].(map[string]interface{})
	if !ok {
		t.Fatalf("providers[pi-switch-chat] missing: %v", providers)
	}
	models, ok := gw["models"].([]interface{})
	if !ok {
		t.Fatalf("gateway models missing: %v", gw)
	}
	// Published ids are bare; both suppliers' models must be present.
	foundA, foundB := false, false
	for _, m := range models {
		mm := m.(map[string]interface{})
		if mm["id"] == "gpt-4o-mini" {
			foundA = true
		}
		if mm["id"] == "claude-3" {
			foundB = true
		}
	}
	if !foundA || !foundB {
		t.Fatalf("gateway models ids wrong: foundA=%v foundB=%v models=%v", foundA, foundB, models)
	}
	if gw["api"] != "openai-completions" {
		t.Fatalf("gateway api = %v, want openai-completions", gw["api"])
	}

	// ---- Not auto-written: modifying config without publish should not change models.json ----
	bBefore := string(b)
	cfgJSON2 := strings.Replace(cfgJSON, `"exposedModels":["gpt-4o-mini"]`, `"exposedModels":["gpt-4o-mini","gpt-4o"]`, 1)
	_ = os.WriteFile(cfgPath, []byte(cfgJSON2), 0644)
	b2, _ := os.ReadFile(modelsPath)
	if string(b2) != bBefore {
		t.Fatalf("models.json changed without publish: before vs after diff")
	}
}

// --- ConversationSource Modes ---

func TestMultiSupplier_ConversationSourceModes(t *testing.T) {
	// Helper to create a mock upstream that always succeeds
	makeUpstream := func() *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"id": "chatcmpl-x", "object": "chat.completion", "model": "gpt-4o-mini",
				"choices": []interface{}{map[string]interface{}{"message": map[string]interface{}{"role": "assistant", "content": "ok"}}},
				"usage":   map[string]interface{}{"prompt_tokens": 100, "completion_tokens": 50, "prompt_tokens_details": map[string]interface{}{"cached_tokens": 10}},
			})
		}))
	}

	// Create a session file helper
	writeSessionFile := func(dir string, id, title, model string, ts time.Time, promptHint uint64) {
		fpath := filepath.Join(dir, id+".jsonl")
		header := map[string]interface{}{
			"type": "session", "id": id, "cwd": "/tmp/proj", "timestamp": ts.Format(time.RFC3339),
		}
		b1, _ := json.Marshal(header)
		// second line: message with model and usage hint
		msg := map[string]interface{}{
			"type": "message", "timestamp": ts.Format(time.RFC3339),
			"message": map[string]interface{}{
				"role": "assistant", "model": model,
				"usage": map[string]interface{}{"input": float64(promptHint)},
			},
			"modelId": model,
		}
		b2, _ := json.Marshal(msg)
		info := map[string]interface{}{
			"type": "session_info", "name": title,
		}
		b3, _ := json.Marshal(info)
		content := string(b1) + "\n" + string(b2) + "\n" + string(b3) + "\n"
		_ = os.WriteFile(fpath, []byte(content), 0644)
	}

	t.Run("proxy_only_header", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "requests.db")
		sessDir := filepath.Join(dir, "sessions")
		_ = os.MkdirAll(sessDir, 0755)
		now := time.Now()
		// session that would match if scan were enabled
		writeSessionFile(sessDir, "sess-proxy-should-be-ignored", "Ignored Session", "gpt-4o-mini", now, 100)

		mock := makeUpstream()
		defer mock.Close()
		cfgJSON := fmt.Sprintf(`{
			"version":2,"current":"supplier-a",
			"profiles":{"supplier-a":{"api":"openai-completions","responsesMode":"auto","baseUrl":%q,"apiKey":"sk-a",
				"upstreams":[{"name":"main","api":"openai-completions","baseUrl":%q,"apiKey":"sk-a","models":[{"id":"gpt-4o-mini","contextWindow":128000,"maxTokens":16384}],"exposedModels":["gpt-4o-mini"]}],
				"models":[{"id":"gpt-4o-mini","contextWindow":128000,"maxTokens":16384}]}},
			"settings":{"providerPrefix":"pi-switch","writeMode":"gateway","gatewayApi":"openai-completions","proxy":{"host":"127.0.0.1","port":43112},"web":{"host":"127.0.0.1","port":43110},"conversationSource":"proxy"}
		}`, mock.URL, mock.URL)
		cfgPath := writeMultiConfig(t, dir, cfgJSON)
		t.Setenv("PI_SWITCH_CONFIG", cfgPath)
		t.Setenv("PI_SWITCH_DB", dbPath)
		t.Setenv("PI_CODING_AGENT_SESSION_DIR", sessDir)
		t.Setenv("PI_AGENT_SESSIONS", sessDir)

		proxyRouter := NewProxyRouter()
		mgmtRouter := NewMgmtRouter()

		// request without header => unlabeled even though session file exists (proxy mode ignores scan)
		req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o-mini","messages":[{"role":"user","content":"hi"}]}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		proxyRouter.ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatalf("proxy mode no-header code %d body=%s", w.Code, w.Body.String())
		}
		// check stats row is unlabeled
		reqS := httptest.NewRequest("GET", "/api/stats", nil)
		wS := httptest.NewRecorder()
		mgmtRouter.ServeHTTP(wS, reqS)
		var resp map[string]interface{}
		_ = json.Unmarshal(wS.Body.Bytes(), &resp)
		rows := resp["rows"].([]interface{})
		if len(rows) == 0 {
			t.Fatal("no rows")
		}
		first := rows[0].(map[string]interface{})
		if first["conversation_id"] != "unlabeled" {
			t.Fatalf("proxy mode without header should be unlabeled, got %v (session should be ignored)", first["conversation_id"])
		}

		// request with header => uses header
		req2 := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o-mini","messages":[{"role":"user","content":"hi"}]}`))
		req2.Header.Set("Content-Type", "application/json")
		req2.Header.Set("x-conversation-id", "hdr-conv-123")
		w2 := httptest.NewRecorder()
		proxyRouter.ServeHTTP(w2, req2)
		if w2.Code != 200 {
			t.Fatalf("proxy header code %d body=%s", w2.Code, w2.Body.String())
		}
		// groupBy conversation should show hdr-conv-123
		reqG := httptest.NewRequest("GET", "/api/stats?groupBy=conversation", nil)
		wG := httptest.NewRecorder()
		mgmtRouter.ServeHTTP(wG, reqG)
		var gResp map[string]interface{}
		_ = json.Unmarshal(wG.Body.Bytes(), &gResp)
		byConv, _ := gResp["byConversation"].([]interface{})
		if byConv == nil {
			byConv, _ = gResp["conversations"].([]interface{})
		}
		found := false
		for _, c := range byConv {
			if c.(map[string]interface{})["conversationId"] == "hdr-conv-123" {
				found = true
			}
		}
		if !found {
			t.Fatalf("proxy groupBy should contain hdr-conv-123, got %v", byConv)
		}
	})

	t.Run("off_always_unlabeled", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "requests.db")
		sessDir := filepath.Join(dir, "sessions")
		_ = os.MkdirAll(sessDir, 0755)
		now := time.Now()
		writeSessionFile(sessDir, "sess-off-ignored", "Off Ignored", "gpt-4o-mini", now, 100)

		mock := makeUpstream()
		defer mock.Close()
		cfgJSON := fmt.Sprintf(`{
			"version":2,"current":"supplier-a",
			"profiles":{"supplier-a":{"api":"openai-completions","responsesMode":"auto","baseUrl":%q,"apiKey":"sk-a",
				"upstreams":[{"name":"main","api":"openai-completions","baseUrl":%q,"apiKey":"sk-a","models":[{"id":"gpt-4o-mini","contextWindow":128000,"maxTokens":16384}],"exposedModels":["gpt-4o-mini"]}],
				"models":[{"id":"gpt-4o-mini","contextWindow":128000,"maxTokens":16384}]}},
			"settings":{"providerPrefix":"pi-switch","writeMode":"gateway","gatewayApi":"openai-completions","proxy":{"host":"127.0.0.1","port":43112},"web":{"host":"127.0.0.1","port":43110},"conversationSource":"off"}
		}`, mock.URL, mock.URL)
		cfgPath := writeMultiConfig(t, dir, cfgJSON)
		t.Setenv("PI_SWITCH_CONFIG", cfgPath)
		t.Setenv("PI_SWITCH_DB", dbPath)
		t.Setenv("PI_CODING_AGENT_SESSION_DIR", sessDir)
		t.Setenv("PI_AGENT_SESSIONS", sessDir)

		proxyRouter := NewProxyRouter()
		mgmtRouter := NewMgmtRouter()

		// even with header, should be unlabeled
		req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o-mini","messages":[{"role":"user","content":"hi"}]}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-conversation-id", "should-be-ignored")
		w := httptest.NewRecorder()
		proxyRouter.ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatalf("off header code %d body=%s", w.Code, w.Body.String())
		}
		reqS := httptest.NewRequest("GET", "/api/stats", nil)
		wS := httptest.NewRecorder()
		mgmtRouter.ServeHTTP(wS, reqS)
		var resp map[string]interface{}
		_ = json.Unmarshal(wS.Body.Bytes(), &resp)
		rows := resp["rows"].([]interface{})
		first := rows[0].(map[string]interface{})
		if first["conversation_id"] != "unlabeled" {
			t.Fatalf("off mode should always be unlabeled even with header, got %v", first["conversation_id"])
		}
		// groupBy conversation should be empty per spec for off
		reqG := httptest.NewRequest("GET", "/api/stats?groupBy=conversation", nil)
		wG := httptest.NewRecorder()
		mgmtRouter.ServeHTTP(wG, reqG)
		var gResp map[string]interface{}
		_ = json.Unmarshal(wG.Body.Bytes(), &gResp)
		byConv, _ := gResp["byConversation"].([]interface{})
		if byConv == nil {
			byConv, _ = gResp["conversations"].([]interface{})
		}
		if byConv == nil {
			byConv, _ = gResp["conversations"].([]interface{})
		}
		if len(byConv) != 0 {
			t.Fatalf("off groupBy should be empty, got %v", byConv)
		}
	})

	t.Run("sessionScan_virtual_attribution", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "requests.db")
		sessDir := filepath.Join(dir, "sessions")
		_ = os.MkdirAll(sessDir, 0755)
		now := time.Now()
		// create session with matching model and prompt hint
		writeSessionFile(sessDir, "sess-scan-123", "Virtual Session Title", "gpt-4o-mini", now, 100)

		mock := makeUpstream()
		defer mock.Close()
		cfgJSON := fmt.Sprintf(`{
			"version":2,"current":"supplier-a",
			"profiles":{"supplier-a":{"api":"openai-completions","responsesMode":"auto","baseUrl":%q,"apiKey":"sk-a",
				"upstreams":[{"name":"main","api":"openai-completions","baseUrl":%q,"apiKey":"sk-a","models":[{"id":"gpt-4o-mini","contextWindow":128000,"maxTokens":16384}],"exposedModels":["gpt-4o-mini"]}],
				"models":[{"id":"gpt-4o-mini","contextWindow":128000,"maxTokens":16384}]}},
			"settings":{"providerPrefix":"pi-switch","writeMode":"gateway","gatewayApi":"openai-completions","proxy":{"host":"127.0.0.1","port":43112},"web":{"host":"127.0.0.1","port":43110},"conversationSource":"sessionScan"}
		}`, mock.URL, mock.URL)
		cfgPath := writeMultiConfig(t, dir, cfgJSON)
		t.Setenv("PI_SWITCH_CONFIG", cfgPath)
		t.Setenv("PI_SWITCH_DB", dbPath)
		t.Setenv("PI_CODING_AGENT_SESSION_DIR", sessDir)
		t.Setenv("PI_AGENT_SESSIONS", sessDir)

		proxyRouter := NewProxyRouter()
		mgmtRouter := NewMgmtRouter()

		// request WITHOUT header should be auto-attributed via sessionScan (model+time±2s)
		req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o-mini","messages":[{"role":"user","content":"hi"}]}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		proxyRouter.ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatalf("sessionScan code %d body=%s", w.Code, w.Body.String())
		}
		// Give a tiny sleep to ensure DB timestamp within window? Already within.
		reqS := httptest.NewRequest("GET", "/api/stats", nil)
		wS := httptest.NewRecorder()
		mgmtRouter.ServeHTTP(wS, reqS)
		var resp map[string]interface{}
		_ = json.Unmarshal(wS.Body.Bytes(), &resp)
		rows := resp["rows"].([]interface{})
		if len(rows) == 0 {
			t.Fatal("no rows")
		}
		first := rows[0].(map[string]interface{})
		if first["conversation_id"] != "sess-scan-123" {
			t.Fatalf("sessionScan should attribute to sess-scan-123, got %v (check model+time window)", first["conversation_id"])
		}
		// also test groupBy aggregation
		reqG := httptest.NewRequest("GET", "/api/stats?groupBy=conversation", nil)
		wG := httptest.NewRecorder()
		mgmtRouter.ServeHTTP(wG, reqG)
		var gResp map[string]interface{}
		_ = json.Unmarshal(wG.Body.Bytes(), &gResp)
		byConv, _ := gResp["byConversation"].([]interface{})
		if byConv == nil {
			byConv, _ = gResp["conversations"].([]interface{})
		}
		if byConv == nil {
			byConv, _ = gResp["conversations"].([]interface{})
		}
		found := false
		for _, c := range byConv {
			m := c.(map[string]interface{})
			if m["conversationId"] == "sess-scan-123" {
				found = true
				if m["inputTokens"] == nil || m["outputTokens"] == nil {
					t.Fatalf("aggregation missing tokens %v", m)
				}
			}
		}
		if !found {
			t.Fatalf("groupBy missing sess-scan-123, got %v", byConv)
		}

		// header should still take precedence over scan
		req2 := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o-mini","messages":[{"role":"user","content":"hi"}]}`))
		req2.Header.Set("Content-Type", "application/json")
		req2.Header.Set("x-conversation-id", "hdr-takes-precedence")
		w2 := httptest.NewRecorder()
		proxyRouter.ServeHTTP(w2, req2)
		if w2.Code != 200 {
			t.Fatalf("header precedence code %d", w2.Code)
		}
		reqS2 := httptest.NewRequest("GET", "/api/stats", nil)
		wS2 := httptest.NewRecorder()
		mgmtRouter.ServeHTTP(wS2, reqS2)
		var resp2 map[string]interface{}
		_ = json.Unmarshal(wS2.Body.Bytes(), &resp2)
		rows2 := resp2["rows"].([]interface{})
		// newest row is hdr-takes-precedence
		foundHdr := false
		for _, r := range rows2 {
			if r.(map[string]interface{})["conversation_id"] == "hdr-takes-precedence" {
				foundHdr = true
			}
		}
		if !foundHdr {
			t.Fatalf("header precedence not stored, rows=%v", rows2)
		}
	})
}
