package scan

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func BenchmarkParseSessionFile(b *testing.B) {
	dir := b.TempDir()
	path := filepath.Join(dir, "session.jsonl")
	var buf bytes.Buffer
	buf.WriteString(`{"type":"session","version":3,"id":"bench","timestamp":"2026-01-01T00:00:00Z","cwd":"/tmp/bench-project"}` + "\n")
	content := bytes.Repeat([]byte("x"), 512)
	for i := 0; i < 2000; i++ {
		fmt.Fprintf(&buf, `{"type":"message","id":"entry%d","parentId":"entry%d","timestamp":"2026-01-01T%02d:%02d:%02dZ","message":{"role":"assistant","content":[{"type":"text","text":"%s"}],"model":"bench-model","usage":{"input":41,"output":9,"cacheRead":12}}}`+"\n",
			i, i-1, (i/3600)%24, (i/60)%60, i%60, content)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0600); err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(buf.Len()))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if session := parseFile(path); session == nil {
			b.Fatal("parseFile returned nil")
		}
	}
}
