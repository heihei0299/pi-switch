package server

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestDecodeInferenceRequestBodyPreservesMapSemantics(t *testing.T) {
	tests := []struct {
		name string
		raw  []byte
		want map[string]interface{}
	}{
		{
			name: "duplicate fields keep the last value",
			raw:  []byte(`{"model":"first","model":"second","stream":true}`),
			want: map[string]interface{}{"model": "second", "stream": true},
		},
		{
			name: "invalid UTF-8 is replaced",
			raw:  []byte("{\"model\":\"a\xffb\"}"),
			want: map[string]interface{}{"model": "a\ufffdb"},
		},
		{
			name: "escaped names decode normally",
			raw:  []byte(`{"mod\u0065l":"m","nested":{"value":12.5}}`),
			want: map[string]interface{}{"model": "m", "nested": map[string]interface{}{"value": 12.5}},
		},
		{
			name: "duplicate nested fields keep the last value",
			raw:  []byte(`{"nested":{"value":1,"value":2}}`),
			want: map[string]interface{}{"nested": map[string]interface{}{"value": float64(2)}},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := decodeInferenceRequestBody(test.raw)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("decoded body = %#v, want %#v", got, test.want)
			}
		})
	}
}

func TestDecodeInferenceRequestBodyRejectsMalformedJSON(t *testing.T) {
	_, err := decodeInferenceRequestBody([]byte(`{"model":`))
	if err == nil {
		t.Fatal("malformed request body decoded without an error")
	}
}

func BenchmarkDecodeInferenceRequestBody(b *testing.B) {
	messages := make([]interface{}, 64)
	content := strings.Repeat("request context ", 128)
	for i := range messages {
		messages[i] = map[string]interface{}{
			"role": "user",
			"content": []interface{}{
				map[string]interface{}{"type": "text", "text": fmt.Sprintf("%d %s", i, content)},
			},
		}
	}
	raw, err := json.Marshal(map[string]interface{}{
		"model": "gpt-test", "stream": true, "messages": messages,
		"tools": []interface{}{map[string]interface{}{"type": "function", "function": map[string]interface{}{"name": "read", "parameters": map[string]interface{}{"type": "object"}}}},
	}, jsontext.AllowDuplicateNames(true))
	if err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(len(raw)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		body, err := decodeInferenceRequestBody(raw)
		if err != nil || body["model"] != "gpt-test" {
			b.Fatal(err)
		}
	}
}
