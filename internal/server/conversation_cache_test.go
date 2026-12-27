package server

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeAttributionSession(t *testing.T, dir, id string) {
	t.Helper()
	ts := time.Now().UTC().Format(time.RFC3339Nano)
	body := `{"type":"session","id":"` + id + `","cwd":"/tmp/` + id + `","timestamp":"` + ts + `"}` + "\n" +
		`{"type":"message","timestamp":"` + ts + `","modelId":"m"}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestConversationIDFromRebuildsMatcherWhenSessionDirectoryChanges(t *testing.T) {
	firstDir, secondDir := t.TempDir(), t.TempDir()
	writeAttributionSession(t, firstDir, "first-session")
	writeAttributionSession(t, secondDir, "second-session")

	t.Setenv("PI_CODING_AGENT_SESSION_DIR", firstDir)
	if got, _ := conversationIDFrom(http.Header{}, map[string]interface{}{"model": "m"}, "sessionScan"); got != "first-session" {
		t.Fatalf("first conversation id = %q, want first-session", got)
	}

	t.Setenv("PI_CODING_AGENT_SESSION_DIR", secondDir)
	if got, _ := conversationIDFrom(http.Header{}, map[string]interface{}{"model": "m"}, "sessionScan"); got != "second-session" {
		t.Fatalf("second conversation id = %q, want second-session", got)
	}
}
