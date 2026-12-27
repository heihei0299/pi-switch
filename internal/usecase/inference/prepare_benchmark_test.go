package inference

import (
	"fmt"
	"strings"
	"testing"

	configdomain "github.com/heihei0299/pi-switch/internal/domain/config"
	"github.com/heihei0299/pi-switch/internal/domain/protocol"
	"github.com/heihei0299/pi-switch/internal/domain/provider"
)

func BenchmarkCloneRequestBody(b *testing.B) {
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
		if cloned := cloneRequestBody(body); len(cloned) == 0 {
			b.Fatal("empty clone")
		}
	}
}

func BenchmarkPrepareRequest(b *testing.B) {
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
	main := "main"
	cfg := configdomain.PiSwitchConfig{Profiles: map[string]provider.Profile{
		"supplier": {Upstreams: []provider.Upstream{{
			Name: &main, API: protocol.OpenAIChat, BaseURL: "https://upstream.example/v1",
			Models:        []provider.ModelEntry{{ID: "gpt-test", ContextWindow: 128000, MaxTokens: 16384}},
			ExposedModels: []string{"gpt-test"},
		}}},
	}}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		prepared, err := PrepareRequest(cfg, "gpt-test", "chat", body, 280000, true)
		if err != nil {
			b.Fatal(err)
		}
		if prepared.Body["stream"] != true || prepared.Body["model"] != "gpt-test" {
			b.Fatalf("prepared body = %#v", prepared.Body)
		}
	}
}
