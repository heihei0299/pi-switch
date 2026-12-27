package proxy

import (
	"net/http"
	"testing"

	"github.com/heihei0299/pi-switch/internal/domain/provider"
)

func BenchmarkBuildOutboundRequest(b *testing.B) {
	profileUserAgent := "profile-agent"
	globalUserAgent := "global-agent"
	plan := OutboundRequestPlan{
		Upstream: provider.Upstream{
			BaseURL: "https://opencode.ai/zen/go/v1",
			APIKey:  "secret-key",
			Headers: map[string]string{
				"X-Channel": "channel", "X-Shared": "channel-value",
			},
		},
		Path: "/v1/responses",
		ProfileHeaders: map[string]string{
			"X-Profile": "profile", "X-Shared": "profile-value",
		},
		IncomingHeaders: http.Header{
			"X-Session-Affinity": []string{"session-1"},
			"X-Opencode-Client":  []string{"pi"},
		},
		ProfileUserAgent: &profileUserAgent,
		GlobalUserAgent:  &globalUserAgent,
		ContentType:      "application/json",
		Accept:           "text/event-stream",
	}
	body := []byte(`{"model":"m","messages":[{"role":"user","content":"hello"}]}`)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		requestPlan := plan
		requestPlan.Body = body
		outbound, err := BuildOutboundRequest(requestPlan)
		if err != nil {
			b.Fatal(err)
		}
		if outbound.Request.URL.Path != "/zen/go/v1/responses" {
			b.Fatalf("path = %q", outbound.Request.URL.Path)
		}
	}
}
