package inference

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/heihei0299/pi-switch/internal/domain/protocol"
	"github.com/heihei0299/pi-switch/internal/domain/provider"
)

func BenchmarkProcessNonStreamResponse(b *testing.B) {
	plan, err := protocol.PlanRequest("chat", protocol.OpenAIResponses, "auto")
	if err != nil {
		b.Fatal(err)
	}
	content := strings.Repeat("converted response context ", 128)
	output := make([]interface{}, 128)
	for i := range output {
		output[i] = map[string]interface{}{
			"type": "message", "role": "assistant",
			"content": []interface{}{
				map[string]interface{}{"type": "output_text", "text": content},
			},
		}
	}
	raw, err := json.Marshal(map[string]interface{}{
		"id": "resp_bench", "object": "response", "status": "completed", "model": "gpt-4o-mini",
		"output": output,
		"usage":  map[string]interface{}{"input_tokens": 100, "output_tokens": 200},
	})
	if err != nil {
		b.Fatal(err)
	}
	prepared := PreparedRequest{
		Model: "gpt-4o-mini", ProtocolPlan: plan,
		ModelEntry: &provider.ModelEntry{Cost: &provider.ModelCost{Input: 3, Output: 15}},
	}
	b.SetBytes(int64(len(raw)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := processNonStreamResponse(prepared, raw); err != nil {
			b.Fatal(err)
		}
	}
}
