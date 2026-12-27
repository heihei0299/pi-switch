package requestlog

import (
	"encoding/json"
	"testing"

	"github.com/heihei0299/pi-switch/internal/domain/usage"
	usecaserequestlog "github.com/heihei0299/pi-switch/internal/usecase/requestlog"
)

func BenchmarkLegacyRecordJSON(b *testing.B) {
	cost := 0.0123
	record := usecaserequestlog.Record{
		TS: "2026-09-10T12:00:00Z", Provider: "provider", Model: "model", Success: true,
		Usage: &usage.UsageSummary{
			PromptTokens: 100, CompletionTokens: 20, CachedTokens: 10, ReasoningTokens: 2,
			PromptTokensKnown: true, CompletionTokensKnown: true, CachedTokensKnown: true, ReasoningTokensKnown: true,
		},
		Cost: &cost, ConversationID: "session", ConversationName: "name",
		LatencyMs: 123, Status: 200, UpstreamURL: "https://upstream.example/v1",
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := json.Marshal(legacyEntry(record)); err != nil {
			b.Fatal(err)
		}
	}
}
