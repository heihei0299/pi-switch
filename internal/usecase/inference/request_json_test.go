package inference

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestMarshalOutboundBodyPreservesJSONValues(t *testing.T) {
	body := map[string]interface{}{
		"model":  "m",
		"stream": true,
		"count":  1.5,
		"nil":    nil,
		"text":   "<tag>&\u2028",
		"messages": []interface{}{
			map[string]interface{}{"role": "user", "content": "hello"},
		},
	}
	encoded, err := marshalOutboundBody(body)
	if err != nil {
		t.Fatal(err)
	}
	var decoded interface{}
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("marshal produced invalid JSON: %v", err)
	}
	want := map[string]interface{}{
		"model":  "m",
		"stream": true,
		"count":  1.5,
		"nil":    nil,
		"text":   "<tag>&\u2028",
		"messages": []interface{}{
			map[string]interface{}{"role": "user", "content": "hello"},
		},
	}
	if !reflect.DeepEqual(decoded, want) {
		t.Fatalf("decoded body = %#v, want %#v", decoded, want)
	}
}

func BenchmarkMarshalOutboundBody(b *testing.B) {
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
	body := map[string]interface{}{
		"model": "gpt-test", "stream": true, "messages": messages,
		"tools": []interface{}{
			map[string]interface{}{"type": "function", "function": map[string]interface{}{"name": "read", "parameters": map[string]interface{}{"type": "object"}}},
		},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := marshalOutboundBody(body); err != nil {
			b.Fatal(err)
		}
	}
}
