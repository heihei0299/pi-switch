package scan

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPiSessionLastActiveTimeUsesParsedSnapshotAndFallsBack(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session.jsonl")
	ts := "2026-09-10T12:00:01.123456789Z"
	body := `{"type":"session","id":"s1","cwd":"/tmp/project","timestamp":"2026-09-10T12:00:00Z"}` + "\n" +
		`{"type":"message","timestamp":"` + ts + `","modelId":"m"}` + "\n"
	if err := os.WriteFile(path, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
	session := parseFile(path)
	if session == nil {
		t.Fatal("session did not parse")
	}
	want, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := session.LastActiveTime(); !ok || !got.Equal(want) {
		t.Fatalf("parsed LastActiveTime = %v, %t; want %v", got, ok, want)
	}

	fallbackText := "2026-09-10T12:00:01Z"
	fallback := PiSession{LastActiveAt: &fallbackText}
	if got, ok := fallback.LastActiveTime(); !ok || got.Format(time.RFC3339) != fallbackText {
		t.Fatalf("fallback LastActiveTime = %v, %t; want %s", got, ok, fallbackText)
	}
	invalidText := "not-a-time"
	invalid := PiSession{LastActiveAt: &invalidText}
	if _, ok := invalid.LastActiveTime(); ok {
		t.Fatal("invalid LastActiveAt was reported as parsed")
	}
}

func TestScanComparesDecodedTimestampStrings(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "escaped-times.jsonl")
	body := `{"type":"session","id":"s1","cwd":"/tmp/project","timestamp":"2026-09-10T12:00:00Z"}` + "\n" +
		`{"type":"message","timestamp":"2026-09-10T12:00:0\u0032Z","message":{"model":"first"}}` + "\n" +
		`{"type":"message","timestamp":"2026-09-10T12:00:01Z","message":{"model":"first"}}` + "\n" +
		`{"type":"message","timestamp":"2026-09-10T12:00:0\u0033Z","message":{"model":"first"}}` + "\n"
	if err := os.WriteFile(path, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
	session := parseFile(path)
	if session == nil {
		t.Fatal("session did not parse")
	}
	const want = "2026-09-10T12:00:03Z"
	if session.LastActiveAt == nil || *session.LastActiveAt != want {
		t.Fatalf("last active = %v, want %s", session.LastActiveAt, want)
	}
	if session.Model == nil || *session.Model != "first" {
		t.Fatalf("model = %v, want first", session.Model)
	}
}

func TestScanCachedVersionAdvancesWhenSessionDirectoryChanges(t *testing.T) {
	writeSession := func(dir, id string) {
		t.Helper()
		body := `{"type":"session","id":"` + id + `","cwd":"/tmp/project","timestamp":"2026-09-10T12:00:00Z"}` + "\n"
		if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	firstDir, secondDir := t.TempDir(), t.TempDir()
	writeSession(firstDir, "first")
	writeSession(secondDir, "second")

	t.Setenv("PI_CODING_AGENT_SESSION_DIR", firstDir)
	firstVersion := ScanCachedVersion()
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", secondDir)
	secondVersion := ScanCachedVersion()
	if secondVersion <= firstVersion {
		t.Fatalf("directory change kept snapshot generation %d", firstVersion)
	}
}
