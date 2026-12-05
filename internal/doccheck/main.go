// Command doccheck enforces the parts of the agent-facing text corpus that can
// be decided by a machine: referenced paths, vocabulary, file budgets, duplicate
// copies, skill metadata and the local issue tracker schema.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// injectedRoots are the files the harness puts in front of an agent on every
// turn. They share one small budget: anything that can be read on demand does
// not belong here.
var injectedRoots = []string{
	"AGENTS.md",
	".claude/CLAUDE.md",
}

// instructionRoots are policy files read on demand. Every repo path they name
// must exist and they may not carry volatile state, but they do not consume the
// injected budget.
var instructionRoots = []string{
	"doc/agents",
	".opencode/CONTEXT.md",
	".pi/CONTEXT.md",
	".commandcode/taste/taste.md",
}

// CorpusRoots are scanned for duplicate copies of the same text.
var corpusRoots = []string{
	".agents/skills",
	"doc/agents",
	"doc/adr",
	".opencode/docs/agents",
	".pi",
	".opencode",
}

const (
	// InstructionBudget is the total injected-text budget. It is small on
	// purpose: anything larger belongs in a file the agent opens on demand.
	InstructionBudget = 2048
	// MaxLineLength keeps a single instruction line readable in one glance.
	MaxLineLength = 240
)

// TriageLabels is the vocabulary the tracker and every skill must agree on.
var TriageLabels = []string{
	"needs-triage",
	"needs-info",
	"ready-for-agent",
	"ready-for-human",
	"wontfix",
}

type violation struct {
	File   string
	Line   int
	Rule   string
	Detail string
}

func (v violation) String() string {
	return fmt.Sprintf("%s:%d: [%s] %s", v.File, v.Line, v.Rule, v.Detail)
}

type options struct {
	root      string
	inventory bool
}

func main() {
	inventory := flag.Bool("inventory", false, "print the agent-text inventory as TSV instead of checking")
	labels := flag.Bool("labels", false, "print the canonical triage labels")
	flag.Parse()

	if *labels {
		for _, label := range TriageLabels {
			fmt.Println(label)
		}
		return
	}

	root, err := os.Getwd()
	if err != nil {
		fatal(err)
	}
	if *inventory {
		rows, err := inventoryRows(root)
		if err != nil {
			fatal(err)
		}
		for _, row := range rows {
			fmt.Println(row)
		}
		return
	}

	violations, err := check(root)
	if err != nil {
		fatal(err)
	}
	if len(violations) != 0 {
		for _, item := range violations {
			fmt.Fprintln(os.Stderr, item)
		}
		fmt.Fprintf(os.Stderr, "agent text: %d violation(s)\n", len(violations))
		os.Exit(1)
	}
	fmt.Println("agent text: clean")
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(2)
}

func check(root string) ([]violation, error) {
	var out []violation
	out = append(out, checkInstructions(root)...)
	out = append(out, checkDuplicates(root)...)
	out = append(out, checkSkills(root)...)
	out = append(out, checkTracker(root)...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].File != out[j].File {
			return out[i].File < out[j].File
		}
		return out[i].Line < out[j].Line
	})
	return out, nil
}

// ---- instruction rules -----------------------------------------------------

var (
	repoPathPattern = regexp.MustCompile("`([A-Za-z0-9_.@/-]+)`")
	hexPattern      = regexp.MustCompile(`\b[0-9a-f]{7,64}\b`)
	volatileWords   = []string{"PID ", "PID：", "核验日期", "SHA256", "/home/", "10.10.10."}
	docSuffixes     = []string{".md", ".go", ".json", ".yaml", ".yml", ".sh", ".mjs", ".js", ".kdl"}
)

// pathRef decides whether a backticked token names a repository file. Commands,
// flags, identifiers and file-name patterns are not path references.
func pathRef(token string) bool {
	if token == "" || strings.HasPrefix(token, "/") || strings.HasPrefix(token, "--") {
		return false
	}
	if strings.ContainsAny(token, "<>*{} ") {
		return false
	}
	if token != strings.ToLower(token) {
		return false
	}
	if strings.Contains(token, "/") {
		return true
	}
	for _, suffix := range docSuffixes {
		if strings.HasSuffix(token, suffix) {
			return true
		}
	}
	return false
}

// basenames indexes every markdown file in the repository by file name, so a
// bare `GLOSSARY.md` reference is checked without guessing its directory.
func basenames(root string) map[string]bool {
	index := map[string]bool{}
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == "node_modules" || d.Name() == "archive" || d.Name() == "tmp" {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(path, ".md") {
			index[d.Name()] = true
		}
		return nil
	})
	return index
}

func checkInstructions(root string) []violation {
	var out []violation
	injected := 0
	markdown := basenames(root)
	roots := append(append([]string{}, instructionRoots...), injectedRoots...)
	for _, rel := range roots {
		path := filepath.Join(root, rel)
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		files := []string{path}
		if info.IsDir() {
			files = nil
			_ = filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
				if err == nil && !d.IsDir() && strings.HasSuffix(p, ".md") {
					files = append(files, p)
				}
				return nil
			})
		}
		for _, file := range files {
			data, err := os.ReadFile(file)
			if err != nil {
				continue
			}
			if contains(injectedRoots, rel) {
				injected += len(data)
			}
			display, _ := filepath.Rel(root, file)
			for i, line := range strings.Split(string(data), "\n") {
				lineNo := i + 1
				if len(line) > MaxLineLength {
					out = append(out, violation{display, lineNo, "line-length",
						fmt.Sprintf("line is %d bytes, cap is %d", len(line), MaxLineLength)})
				}
				for _, word := range volatileWords {
					if strings.Contains(line, word) {
						out = append(out, violation{display, lineNo, "volatile",
							fmt.Sprintf("instruction text carries %q; move environment state to a doc read on demand", word)})
					}
				}
				if hexPattern.MatchString(line) && !strings.HasPrefix(display, "doc/adr") {
					out = append(out, violation{display, lineNo, "volatile",
						"instruction text carries a commit or digest literal"})
				}
				for _, match := range repoPathPattern.FindAllStringSubmatch(line, -1) {
					token := match[1]
					if !pathRef(token) {
						continue
					}
					if !strings.Contains(token, "/") {
						if !markdown[token] {
							out = append(out, violation{display, lineNo, "dangling-path",
								fmt.Sprintf("references %q which no markdown file provides", token)})
						}
						continue
					}
					if _, err := os.Stat(filepath.Join(root, token)); err != nil {
						out = append(out, violation{display, lineNo, "dangling-path",
							fmt.Sprintf("references %q which does not exist", token)})
					}
				}
			}
		}
	}
	if injected > InstructionBudget {
		out = append(out, violation{"AGENTS.md", 0, "budget",
			fmt.Sprintf("injected text totals %d bytes, cap is %d", injected, InstructionBudget)})
	}
	return out
}

// ---- duplicate rule --------------------------------------------------------

func checkDuplicates(root string) []violation {
	seen := map[string]string{}
	var out []violation
	for _, rel := range corpusRoots {
		base := filepath.Join(root, rel)
		_ = filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".md") {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return nil
			}
			sum := sha256.Sum256(data)
			key := hex.EncodeToString(sum[:])
			display, _ := filepath.Rel(root, path)
			if first, ok := seen[key]; ok {
				out = append(out, violation{display, 0, "duplicate",
					fmt.Sprintf("identical to %s; keep one copy", first)})
				return nil
			}
			seen[key] = display
			return nil
		})
	}
	return out
}

// ---- skill rules -----------------------------------------------------------

var frontmatterName = regexp.MustCompile(`(?m)^name:\s*(\S+)\s*$`)
var frontmatterDesc = regexp.MustCompile(`(?m)^description:\s*(.+)$`)
var skillPathRef = regexp.MustCompile("`([A-Za-z0-9_.-]+/[A-Za-z0-9_./-]+)`")

func checkSkills(root string) []violation {
	var out []violation
	base := filepath.Join(root, ".agents/skills")
	entries, err := os.ReadDir(base)
	if err != nil {
		return nil
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := entry.Name()
		file := filepath.Join(base, dir, "SKILL.md")
		data, err := os.ReadFile(file)
		if err != nil {
			out = append(out, violation{filepath.Join(".agents/skills", dir), 0, "skill", "missing SKILL.md"})
			continue
		}
		display, _ := filepath.Rel(root, file)
		text := string(data)
		if !strings.HasPrefix(text, "---\n") {
			out = append(out, violation{display, 1, "skill", "missing frontmatter"})
			continue
		}
		name := frontmatterName.FindStringSubmatch(text)
		if name == nil || name[1] != dir {
			out = append(out, violation{display, 1, "skill",
				fmt.Sprintf("frontmatter name %v must equal directory %q", name, dir)})
		}
		desc := frontmatterDesc.FindStringSubmatch(text)
		if desc == nil || len(desc[1]) < 20 || len(desc[1]) > 600 {
			out = append(out, violation{display, 1, "skill", "description must be 20-600 bytes"})
		}
		for i, line := range strings.Split(text, "\n") {
			for _, match := range skillPathRef.FindAllStringSubmatch(line, -1) {
				token := match[1]
				if strings.HasPrefix(token, "http") || strings.Contains(token, "<") {
					continue
				}
				// Skills are templates for target repositories; example trees
				// (`src/`, `tests/`, `./lessons/`) describe the target project,
				// not this one.
				if targetProjectPath(token) {
					continue
				}
				candidates := []string{
					filepath.Join(root, token),
					filepath.Join(base, dir, token),
				}
				found := false
				for _, candidate := range candidates {
					if _, err := os.Stat(candidate); err == nil {
						found = true
						break
					}
				}
				if !found {
					out = append(out, violation{display, i + 1, "dangling-path",
						fmt.Sprintf("references %q which does not exist", token)})
				}
			}
		}
	}
	return out
}

// targetProjectPath reports whether a token is an example path inside a target
// project rather than a claim about this repository.
func targetProjectPath(token string) bool {
	examples := []string{"src/", "lib/", "tests/", "test/", "app/", "apps/", "packages/", "./", ".husky/", ".github/"}
	for _, prefix := range examples {
		if strings.HasPrefix(token, prefix) {
			return true
		}
	}
	return false
}

// ---- tracker rules ---------------------------------------------------------

var issueName = regexp.MustCompile(`^(\d{2})-[a-z0-9][a-z0-9-]*\.md$`)
var statusLine = regexp.MustCompile(`(?m)^Status:\s*(\S+)\s*$`)
var blockedLine = regexp.MustCompile(`(?m)^Blocked by:\s*(.+)$`)

func checkTracker(root string) []violation {
	var out []violation
	base := filepath.Join(root, ".scratch")
	_ = filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			if err == nil && d.IsDir() {
				if strings.Contains(path, string(filepath.Separator)+"candidate-") {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if !strings.HasSuffix(path, ".md") {
			return nil
		}
		display, _ := filepath.Rel(root, path)
		if strings.Contains(display, "candidate-") || strings.Contains(display, "realtest-") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		text := string(data)
		inIssues := strings.Contains(display, "issues"+string(filepath.Separator))
		if inIssues {
			nameMatch := issueName.FindStringSubmatch(filepath.Base(path))
			if nameMatch == nil {
				out = append(out, violation{display, 0, "tracker", "issue file name must be NN-slug.md"})
			}
		}
		status := statusLine.FindStringSubmatch(text)
		if status == nil {
			if inIssues {
				out = append(out, violation{display, 0, "tracker", "issue file has no Status: line"})
			}
			return nil
		}
		label := status[1]
		if !contains(TriageLabels, label) && !contains([]string{"accepted", "proposed", "superseded", "in-progress", "done"}, label) {
			out = append(out, violation{display, 0, "tracker",
				fmt.Sprintf("Status %q is not a triage label (see doccheck -labels)", label)})
		}
		if blocked := blockedLine.FindStringSubmatch(text); blocked != nil && inIssues {
			for _, token := range strings.Split(blocked[1], ",") {
				num := strings.TrimSpace(token)
				if num == "" {
					continue
				}
				if _, err := strconv.Atoi(num); err != nil {
					out = append(out, violation{display, 0, "tracker",
						fmt.Sprintf("Blocked by %q is not an issue number", num)})
				}
			}
		}
		return nil
	})
	return out
}

func contains(set []string, want string) bool {
	for _, item := range set {
		if item == want {
			return true
		}
	}
	return false
}

// ---- inventory -------------------------------------------------------------

func inventoryRows(root string) ([]string, error) {
	type row struct {
		path string
		size int
		hash string
	}
	var rows []row
	roots := append(append([]string{}, injectedRoots...), instructionRoots...)
	roots = append(roots, corpusRoots...)
	roots = append(roots, "README.md", "README_ZH.md", "desktop/README.md", "desktop/.agents/skills")
	seen := map[string]bool{}
	for _, rel := range roots {
		base := filepath.Join(root, rel)
		info, err := os.Stat(base)
		if err != nil {
			continue
		}
		files := []string{base}
		if info.IsDir() {
			files = nil
			_ = filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					files = append(files, path)
				}
				return nil
			})
		}
		for _, file := range files {
			display, _ := filepath.Rel(root, file)
			if seen[display] {
				continue
			}
			seen[display] = true
			data, err := os.ReadFile(file)
			if err != nil {
				continue
			}
			sum := sha256.Sum256(data)
			rows = append(rows, row{display, len(data), hex.EncodeToString(sum[:8])})
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].size != rows[j].size {
			return rows[i].size > rows[j].size
		}
		return rows[i].path < rows[j].path
	})
	out := make([]string, 0, len(rows)+1)
	out = append(out, "bytes\tsha8\tpath")
	for _, r := range rows {
		out = append(out, fmt.Sprintf("%d\t%s\t%s", r.size, r.hash, r.path))
	}
	return out, nil
}
