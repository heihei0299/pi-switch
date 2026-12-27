package server

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/heihei0299/pi-switch/internal/scan"
)

func BenchmarkConversationIDFrom(b *testing.B) {
	dir := b.TempDir()
	b.Setenv("PI_CODING_AGENT_SESSION_DIR", dir)
	base := time.Now().UTC()
	for i := 0; i < 1000; i++ {
		path := filepath.Join(dir, fmt.Sprintf("session-%04d.jsonl", i))
		body := fmt.Sprintf(
			"{\"type\":\"session\",\"id\":\"session-%04d\",\"cwd\":\"/tmp/project\",\"timestamp\":%q}\n"+
				"{\"type\":\"message\",\"timestamp\":%q,\"modelId\":\"m\"}\n",
			i, base.Add(-time.Duration(i)*time.Millisecond).Format(time.RFC3339Nano),
			base.Add(-time.Duration(i)*time.Millisecond).Format(time.RFC3339Nano),
		)
		if err := os.WriteFile(path, []byte(body), 0644); err != nil {
			b.Fatal(err)
		}
	}
	scan.ScanCached()
	headers := http.Header{}
	body := map[string]interface{}{"model": "m"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		id, _ := conversationIDFrom(headers, body, "sessionScan")
		if id == "" {
			b.Fatalf("conversation attribution id is empty")
		}
	}
}
