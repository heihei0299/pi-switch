package inference

import (
	"encoding/json"
	"reflect"
	"testing"

	configdomain "github.com/heihei0299/pi-switch/internal/domain/config"
	"github.com/heihei0299/pi-switch/internal/domain/protocol"
	"github.com/heihei0299/pi-switch/internal/domain/provider"
)

func TestCloneRequestBodyMatchesJSONRoundTrip(t *testing.T) {
	cases := []map[string]interface{}{
		{
			"text": "hello", "bool": true, "none": nil, "zero": float64(0),
			"int": 7, "int64": int64(8), "uint": uint(9), "float32": float32(1.5),
			"number": json.Number("12.5"),
			"nested": map[string]interface{}{"list": []interface{}{1, "two", map[string]interface{}{"three": 3}}},
			"empty":  []interface{}{},
		},
		{"bytes": []byte("raw")},
		{"invalid_utf8": string([]byte{0xff, 0xfe})},
		{"typed_slice": []string{"a", "b"}},
	}
	for index, body := range cases {
		want := cloneRequestBodyJSON(body)
		got := cloneRequestBody(body)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("case %d: clone = %#v, want JSON round trip %#v", index, got, want)
		}
	}
}

func TestCloneRequestBodyIsolation(t *testing.T) {
	original := map[string]interface{}{
		"messages": []interface{}{
			map[string]interface{}{"content": []interface{}{map[string]interface{}{"text": "original"}}},
		},
	}
	cloned := cloneRequestBody(original)
	cloned["model"] = "changed"
	clonedMessages := cloned["messages"].([]interface{})
	clonedMessage := clonedMessages[0].(map[string]interface{})
	clonedContent := clonedMessage["content"].([]interface{})
	clonedPart := clonedContent[0].(map[string]interface{})
	clonedPart["text"] = "changed"

	if _, ok := original["model"]; ok {
		t.Fatal("top-level clone mutation reached the original")
	}
	originalMessages := original["messages"].([]interface{})
	originalMessage := originalMessages[0].(map[string]interface{})
	originalContent := originalMessage["content"].([]interface{})
	originalPart := originalContent[0].(map[string]interface{})
	if originalPart["text"] != "original" {
		t.Fatalf("nested clone mutation reached the original: %#v", original)
	}
}

func TestPrepareRequestAndRetryPreserveCallerPayload(t *testing.T) {
	main := "main"
	cfg := configdomain.PiSwitchConfig{Profiles: map[string]provider.Profile{
		"supplier": {Upstreams: []provider.Upstream{{
			Name: &main, API: protocol.OpenAIChat, BaseURL: "https://upstream.example/v1",
			Models:        []provider.ModelEntry{{ID: "gpt-test", ContextWindow: 128000, MaxTokens: 16384}},
			ExposedModels: []string{"gpt-test"},
		}}},
	}}
	body := map[string]interface{}{
		"model": "gpt-test",
		"input": []interface{}{map[string]interface{}{
			"role": "user",
			"content": []interface{}{
				map[string]interface{}{"type": "input_text", "text": "hello"},
			},
		}},
		"max_output_tokens": float64(999999),
	}
	original := cloneRequestBody(body)
	prepared, err := PrepareRequest(cfg, "gpt-test", "responses", body, 100, true)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(body, original) {
		t.Fatalf("PrepareRequest mutated caller body:\n got=%#v\nwant=%#v", body, original)
	}
	initialPrepared := cloneRequestBody(prepared.Body)
	retry, err := prepared.MinTokenRetryBody()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(body, original) {
		t.Fatalf("MinTokenRetryBody mutated caller body:\n got=%#v\nwant=%#v", body, original)
	}
	if !reflect.DeepEqual(prepared.Body, initialPrepared) {
		t.Fatalf("MinTokenRetryBody mutated prepared body:\n got=%#v\nwant=%#v", prepared.Body, initialPrepared)
	}
	if retry["max_tokens"] != float64(16) || retry["max_output_tokens"] != float64(16) {
		t.Fatalf("retry token limits = %#v", retry)
	}
}
