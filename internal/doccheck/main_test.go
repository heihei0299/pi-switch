package main

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

type fixture struct {
	path    string
	content string
}

func buildRepo(t *testing.T, files []fixture) string {
	t.Helper()
	root := t.TempDir()
	for _, f := range files {
		path := filepath.Join(root, f.path)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(f.content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func rulesOf(violations []violation) []string {
	seen := map[string]bool{}
	var rules []string
	for _, v := range violations {
		if !seen[v.Rule] {
			seen[v.Rule] = true
			rules = append(rules, v.Rule)
		}
	}
	sort.Strings(rules)
	return rules
}

func TestCleanCorpusHasNoViolations(t *testing.T) {
	root := buildRepo(t, []fixture{
		{"AGENTS.md", "Run `npm test` before `git push`.\n"},
		{"doc/agents/issue-tracker.md", "Issues live in `.scratch/`.\n"},
		{".scratch/sample/spec.md", "Status: needs-triage\n"},
	})
	violations, err := check(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(violations) != 0 {
		t.Fatalf("clean corpus reported %v", violations)
	}
}

func TestDanglingPathInInstructionText(t *testing.T) {
	root := buildRepo(t, []fixture{
		{"AGENTS.md", "Read `doc/agents/issue-tracker.md` and `doc/agents/missing.md`.\n"},
		{"doc/agents/issue-tracker.md", "ok\n"},
	})
	violations, err := check(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := rulesOf(violations); len(got) != 1 || got[0] != "dangling-path" {
		t.Fatalf("rules = %v, want [dangling-path]", got)
	}
	if !strings.Contains(violations[0].Detail, "missing.md") {
		t.Fatalf("detail = %q", violations[0].Detail)
	}
}

func TestVolatileStateRejectedFromInstructionText(t *testing.T) {
	cases := map[string]string{
		"digest":     "build 5041101b406a82b006512adb6948e69c06924b5b is running\n",
		"pid":        "the process PID 7508 listens on 43112\n",
		"date":       "核验日期：2026-10-11\n",
		"abs-path":   "config lives in /home/example/sandbox/config.json\n",
		"private-ip": "connect to 10.10.10.244 over ssh\n",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			root := buildRepo(t, []fixture{{"AGENTS.md", body}})
			violations, err := check(root)
			if err != nil {
				t.Fatal(err)
			}
			if got := rulesOf(violations); len(got) != 1 || got[0] != "volatile" {
				t.Fatalf("rules = %v, want [volatile] for %q", got, body)
			}
		})
	}
}

func TestInstructionBudgetIsEnforced(t *testing.T) {
	root := buildRepo(t, []fixture{
		{"AGENTS.md", strings.Repeat("- filler instruction line\n", InstructionBudget/10)},
	})
	violations, err := check(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := rulesOf(violations); len(got) != 1 || got[0] != "budget" {
		t.Fatalf("rules = %v, want [budget]", got)
	}
}

func TestDuplicateCorpusCopiesAreRejected(t *testing.T) {
	root := buildRepo(t, []fixture{
		{".agents/skills/one/SKILL.md", skillDoc("one")},
		{".pi/CONTEXT.md", "# glossary\n"},
		{".opencode/CONTEXT.md", "# glossary\n"},
	})
	violations, err := check(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := rulesOf(violations); len(got) != 1 || got[0] != "duplicate" {
		t.Fatalf("rules = %v, want [duplicate]", got)
	}
}

func skillDoc(name string) string {
	return "---\nname: " + name + "\ndescription: A sufficiently long description for the checker to accept.\n---\n\n# Body\n"
}

func TestSkillFrontmatterMustMatchDirectory(t *testing.T) {
	root := buildRepo(t, []fixture{
		{".agents/skills/alpha/SKILL.md", "---\nname: beta\ndescription: A sufficiently long description for the checker.\n---\n"},
	})
	violations, err := check(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := rulesOf(violations); len(got) != 1 || got[0] != "skill" {
		t.Fatalf("rules = %v, want [skill]", got)
	}
}

func TestSkillReferencedPathMustExist(t *testing.T) {
	root := buildRepo(t, []fixture{
		{".agents/skills/alpha/SKILL.md", "---\nname: alpha\ndescription: A sufficiently long description for the checker.\n---\nSee `references/absent.md`.\n"},
	})
	violations, err := check(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := rulesOf(violations); len(got) != 1 || got[0] != "dangling-path" {
		t.Fatalf("rules = %v, want [dangling-path]", got)
	}
}

func TestTrackerRejectsUnknownStatus(t *testing.T) {
	root := buildRepo(t, []fixture{
		{".scratch/feature/issues/01-work.md", "Status: in-review\n"},
	})
	violations, err := check(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := rulesOf(violations); len(got) != 1 || got[0] != "tracker" {
		t.Fatalf("rules = %v, want [tracker]", got)
	}
}

func TestTrackerAcceptsCanonicalLabels(t *testing.T) {
	for _, label := range TriageLabels {
		root := buildRepo(t, []fixture{
			{".scratch/feature/issues/01-work.md", "Status: " + label + "\n"},
		})
		violations, err := check(root)
		if err != nil {
			t.Fatal(err)
		}
		if len(violations) != 0 {
			t.Fatalf("label %q rejected: %v", label, violations)
		}
	}
}

func TestTrackerRequiresBlockedByNumber(t *testing.T) {
	root := buildRepo(t, []fixture{
		{".scratch/feature/issues/02-work.md", "Status: ready-for-agent\nBlocked by: 01, later\n"},
		{".scratch/feature/issues/01-first.md", "Status: ready-for-agent\n"},
	})
	violations, err := check(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := rulesOf(violations); len(got) != 1 || got[0] != "tracker" {
		t.Fatalf("rules = %v, want [tracker]", got)
	}
}

func TestInventoryIsSortedBySize(t *testing.T) {
	root := buildRepo(t, []fixture{
		{"AGENTS.md", strings.Repeat("x", 40)},
		{"README.md", strings.Repeat("y", 10)},
	})
	rows, err := inventoryRows(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 || !strings.HasPrefix(rows[0], "bytes\tsha8\tpath") {
		t.Fatalf("rows = %v", rows)
	}
	if !strings.HasPrefix(rows[1], "40\t") || !strings.HasPrefix(rows[2], "10\t") {
		t.Fatalf("rows not ordered by size: %v", rows)
	}
}
