package scan

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScanPreservesSessionFieldSemantics(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", dir)

	longPrompt := strings.Repeat("界", 65)
	fixtures := map[string]string{
		"a.jsonl": strings.Join([]string{
			`{"type":"session","id":"a","timestamp":"2026-01-01T00:00:00Z","cwd":"/tmp/folder"}`,
			`{"type":"message","timestamp":"2026-01-01T00:00:01Z","modelId":"top-model","message":{"role":"user","content":"ignored","model":"inner-model","usage":{"input":7}}}`,
			`{"type":"model_change","modelId":"changed"}`,
			`{"type":"mess\u0061ge","timestamp":"2026-01-01T00:00:05Z","message":{"role":"user","content":[{"type":"text","text":"  hello\u0001"},{"type":"image"},{"type":"text","text":"world"}],"usage":{"input":"bad","prompt_tokens":9}}}`,
		}, "\n") + "\n",
		"b.jsonl": strings.Join([]string{
			`{"type":"session","id":"b","cwd":"/tmp/b"}`,
			`{"type":"message","timestamp":"2026-01-01T00:00:01Z","message":{"role":"user","content":"  one two  ","model":""}}`,
			`{"type":"session_info","name":"  named\u0007\r\n  "}`,
			`{bad json`,
		}, "\n") + "\n",
		"c.jsonl": `{"type":"session","id":"c","timestamp":"2025-12-31T23:59:59Z","cwd":"/tmp/c"}` + "\n",
		"d.jsonl": strings.Join([]string{
			`{"type":"session","id":"d","cwd":"/tmp/d"}`,
			`{"type":"session_info","name":"Custom"}`,
			`{"type":"message","timestamp":"2026-01-01T00:00:02Z","modelId":123,"message":{"role":"user","content":"` + longPrompt + `","model":"fallback","usage":{"input":0}}}`,
		}, "\n") + "\n",
	}
	for name, contents := range fixtures {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}

	got := Scan()
	type wantSession struct {
		title, lastActive, model string
		promptTokens             *uint64
	}
	zero := uint64(0)
	nine := uint64(9)
	want := map[string]wantSession{
		"a": {"hello  world", "2026-01-01T00:00:05Z", "changed", &nine},
		"b": {"named\u0007", "2026-01-01T00:00:01Z", "", nil},
		"c": {"c", "2025-12-31T23:59:59Z", "", nil},
		"d": {"Custom", "2026-01-01T00:00:02Z", "fallback", &zero},
	}
	if len(got) != len(want) {
		t.Fatalf("Scan() returned %d sessions, want %d: %#v", len(got), len(want), got)
	}
	for id, expected := range want {
		session, ok := got[id]
		if !ok {
			t.Fatalf("Scan() missing session %q", id)
		}
		if session.Title != expected.title {
			t.Errorf("session %q title = %q, want %q", id, session.Title, expected.title)
		}
		if session.LastActiveAt == nil || *session.LastActiveAt != expected.lastActive {
			t.Errorf("session %q lastActive = %v, want %q", id, session.LastActiveAt, expected.lastActive)
		}
		if expected.model == "" {
			if session.Model != nil {
				t.Errorf("session %q model = %q, want nil", id, *session.Model)
			}
		} else if session.Model == nil || *session.Model != expected.model {
			t.Errorf("session %q model = %v, want %q", id, session.Model, expected.model)
		}
		if expected.promptTokens == nil {
			if session.PromptTokensHint != nil {
				t.Errorf("session %q prompt hint = %d, want nil", id, *session.PromptTokensHint)
			}
		} else if session.PromptTokensHint == nil || *session.PromptTokensHint != *expected.promptTokens {
			t.Errorf("session %q prompt hint = %v, want %d", id, session.PromptTokensHint, *expected.promptTokens)
		}
	}
}

func TestScanTruncatesUserPromptAndNameByRunes(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", dir)
	prompt := strings.Repeat("界", 61) + "tail"
	name := strings.Repeat("名", 61) + "tail"
	contents := `{"type":"session","id":"runes","cwd":"/tmp/runes"}` + "\n" +
		`{"type":"message","message":{"role":"user","content":"` + prompt + `"}}` + "\n" +
		`{"type":"session_info","name":"` + name + `"}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "runes.jsonl"), []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	got := Scan()["runes"]
	wantPromptPrefix := strings.Repeat("界", 60)
	if got.Title != strings.Repeat("名", 60) {
		t.Fatalf("title = %q, want truncated session name", got.Title)
	}

	contents = `{"type":"session","id":"prompt","cwd":"/tmp/prompt"}` + "\n" +
		`{"type":"message","message":{"role":"user","content":"` + prompt + `"}}` + "\n"
	if err := os.Remove(filepath.Join(dir, "runes.jsonl")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "prompt.jsonl"), []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	got = Scan()["prompt"]
	if got.Title != wantPromptPrefix {
		t.Fatalf("title = %q, want %q", got.Title, wantPromptPrefix)
	}
}

func TestScanKeepsStructuredJSONFieldSemantics(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", dir)
	fixtures := map[string]string{
		"e1.jsonl": strings.Join([]string{
			`{"type":"session","id":"e1","timestamp":"2026-01-01T00:00:00Z","cwd":"/tmp/folder"}`,
			`{"TYPE":"message","timestamp":"2026-01-01T00:00:05Z","MODELID":"case-model","ignored":{"a":[true,null,{}]}}`,
			`{"type":"session_info","name":"first","NAME":"second"}`,
			`{"type":"message","timestamp":"2026-01-01T00:00:06Z","message":{"mod\u0065l":"inner-model","role":"user","content":[{"type":"text","text":" hello\u0001 "}],"usage":{"INPUT":3,"input":7,"prompt_tokens":9}}}`,
			`{"TYPE":"model_change","MODELID":"final-model"}`,
		}, "\n") + "\n",
		"e2.jsonl": strings.Join([]string{
			`{"type":"session","id":"e2","cwd":"/tmp/e2"}`,
			`{"type":"message","timestamp":"2026-01-01T00:00:01Z","message":{"ROLE":"user","CONTENT":[{"type":"text","text":" nested prompt "},{"type":"image","source":{"type":"base64","data":"x"}}],"usage":{"prompt_tokens":4,"PROMPT_TOKENS":2e1}}}`,
			`{"type":"message","timestamp":"2026-01-01T00:00:02Z","modelId":"skip-lead-zero","ignored":01}`,
			`{"type":"message","timestamp":"2026-01-01T00:00:03Z","modelId":"skip-trailing-comma","ignored":[1,]}`,
			`{"type":"message","timestamp":"2026-01-01T00:00:04Z","modelId":"skip-escape","ignored":"\q"}`,
			`{"type":"message","timestamp":"2026-01-01T00:00:05Z","modelId":"skip-tail"} trailing`,
			`{"TYPE":"model_change","modelId":"second","ignored":[-12.5e+2,true,false,null,{"x":[]}]}`,
		}, "\n") + "\n",
		"header-case.jsonl": `{"Type":"session","id":"header-case","cwd":"/tmp/ignored"}` + "\n",
	}
	for name, contents := range fixtures {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}

	got := Scan()
	if len(got) != 2 {
		t.Fatalf("Scan() returned %d sessions, want 2: %#v", len(got), got)
	}
	seven, twenty := uint64(7), uint64(20)
	want := map[string]struct {
		title        string
		lastActive   string
		model        string
		promptTokens uint64
	}{
		"e1": {"second", "2026-01-01T00:00:06Z", "final-model", seven},
		"e2": {"nested prompt", "2026-01-01T00:00:01Z", "second", twenty},
	}
	for id, expected := range want {
		session, ok := got[id]
		if !ok {
			t.Fatalf("Scan() missing %q: %#v", id, got)
		}
		if session.Title != expected.title {
			t.Errorf("session %q title = %q, want %q", id, session.Title, expected.title)
		}
		if session.LastActiveAt == nil || *session.LastActiveAt != expected.lastActive {
			t.Errorf("session %q lastActive = %v, want %q", id, session.LastActiveAt, expected.lastActive)
		}
		if session.Model == nil || *session.Model != expected.model {
			t.Errorf("session %q model = %v, want %q", id, session.Model, expected.model)
		}
		if session.PromptTokensHint == nil || *session.PromptTokensHint != expected.promptTokens {
			t.Errorf("session %q prompt tokens = %v, want %d", id, session.PromptTokensHint, expected.promptTokens)
		}
	}
}
