package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
)

// O-05: a provider whose api is openai-responses that receives a Chat
// Completions request is routed to the upstream's POST /v1/responses. The VM
// matrix recorded this as a fixture gap, not a proxy defect: the fake upstream
// declared only /v1/chat/completions, so the correctly routed request came back
// 404 (tmp/vmtest/cli/out/47-proxy-chat-200.body). The fixture below declares
// only /v1/responses and answers 404 for every other path, so a regression that
// sends chat to /v1/chat/completions fails with that same 404 instead of a
// silent 200.

type responsesFixtureCall struct {
	Method string
	Path   string
	Body   map[string]interface{}
}

type responsesFixture struct {
	server *httptest.Server
	mu     sync.Mutex
	calls  []responsesFixtureCall
}

func newResponsesFixture(t *testing.T) *responsesFixture {
	t.Helper()
	f := &responsesFixture{}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]interface{}
		_ = json.Unmarshal(raw, &body)
		f.mu.Lock()
		f.calls = append(f.calls, responsesFixtureCall{Method: r.Method, Path: r.URL.Path, Body: body})
		f.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost && r.URL.Path == "/v1/responses" {
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"id":     "resp_fixture_1",
				"object": "response",
				"status": "completed",
				"model":  "gpt-4o-mini",
				"output": []interface{}{map[string]interface{}{
					"type":   "message",
					"role":   "assistant",
					"status": "completed",
					"content": []interface{}{map[string]interface{}{
						"type": "output_text",
						"text": "from the responses fixture",
					}},
				}},
				"usage": map[string]interface{}{"input_tokens": 7, "output_tokens": 3, "total_tokens": 10},
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"error": "not found", "path": r.URL.Path})
	}))
	t.Cleanup(f.server.Close)
	return f
}

func (f *responsesFixture) snapshot() []responsesFixtureCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]responsesFixtureCall(nil), f.calls...)
}

// writeResponsesProfileConfig declares one provider with api openai-responses,
// which is the configuration the VM CLI matrix created with `--api
// openai-responses`.
func writeResponsesProfileConfig(t *testing.T, cfgPath, upstreamURL string) {
	t.Helper()
	cfg := fmt.Sprintf(`{
		"version":2,
		"current":"sup",
		"profiles":{"sup":{
			"api":"openai-responses",
			"responsesMode":"auto",
			"baseUrl":%q,
			"apiKey":"sk-test",
			"upstreams":[{"name":"main","api":"openai-responses","baseUrl":%q,"apiKey":"sk-test",
				"models":[{"id":"gpt-4o-mini","contextWindow":128000,"maxTokens":16384}],
				"exposedModels":["gpt-4o-mini"]}]
		}},
		"settings":{"providerPrefix":"pi-switch","conversationSource":"off"}
	}`, upstreamURL, upstreamURL)
	if err := os.WriteFile(cfgPath, []byte(cfg), 0644); err != nil {
		t.Fatalf("write config: %v", err)
	}
}

func TestOpenAIResponsesProvider_ChatRequestReachesResponsesUpstream(t *testing.T) {
	cfgPath := isolateConfig(t)
	fixture := newResponsesFixture(t)
	writeResponsesProfileConfig(t, cfgPath, fixture.server.URL)

	r := NewProxyRouterWithAuth(MgmtAuthOptions{BindHost: "127.0.0.1"})
	w := postInference(r, "/v1/chat/completions",
		`{"model":"gpt-4o-mini","messages":[{"role":"user","content":"hello from a chat client"}],"max_tokens":64}`, nil)

	if w.Code != http.StatusOK {
		t.Fatalf("POST /v1/chat/completions = %d, want 200 (%s)", w.Code, w.Body.String())
	}

	// Downstream keeps the Chat Completions contract: the Responses body the
	// fixture returned is translated back, so a client sees choices/message. A
	// raw Responses body would have no "choices" and fail here.
	var downstream map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &downstream); err != nil {
		t.Fatalf("decode downstream body: %v (%s)", err, w.Body.String())
	}
	if downstream["object"] != "chat.completion" {
		t.Fatalf("downstream object = %v, want chat.completion (%s)", downstream["object"], w.Body.String())
	}
	choices, _ := downstream["choices"].([]interface{})
	if len(choices) != 1 {
		t.Fatalf("downstream choices = %s, want one choice", w.Body.String())
	}
	choice, _ := choices[0].(map[string]interface{})
	message, _ := choice["message"].(map[string]interface{})
	if message["content"] != "from the responses fixture" {
		t.Fatalf("downstream message.content = %v, want the fixture's output_text (%s)", message["content"], w.Body.String())
	}

	// The upstream must have seen exactly one call, on /v1/responses.
	calls := fixture.snapshot()
	if len(calls) != 1 {
		t.Fatalf("upstream calls = %d, want 1: %+v", len(calls), calls)
	}
	call := calls[0]
	if call.Method != http.MethodPost || call.Path != "/v1/responses" {
		t.Fatalf("upstream call = %s %s, want POST /v1/responses", call.Method, call.Path)
	}
	t.Logf("upstream body: %v", call.Body)

	// The forwarded body is the chat->responses translation, not the client's
	// raw Chat JSON. Assert what the test can actually prove: the client's model
	// and message content reach the upstream in the Responses shape.
	if call.Body["model"] != "gpt-4o-mini" {
		t.Fatalf("upstream model = %v, want gpt-4o-mini", call.Body["model"])
	}
	if _, rawChat := call.Body["messages"]; rawChat {
		t.Fatalf("upstream body still carries the Chat \"messages\" array; the routed body must be Responses-shaped: %v", call.Body)
	}
	input, _ := call.Body["input"].([]interface{})
	if len(input) == 0 {
		t.Fatalf("upstream body has no Responses \"input\": %v", call.Body)
	}
	encodedInput, _ := json.Marshal(input)
	if !strings.Contains(string(encodedInput), "hello from a chat client") {
		t.Fatalf("upstream input lost the client message: %s", encodedInput)
	}
	// max_tokens is carried across as the Responses field of the same meaning.
	if call.Body["max_output_tokens"] != float64(64) {
		t.Fatalf("upstream max_output_tokens = %v, want 64", call.Body["max_output_tokens"])
	}
}
