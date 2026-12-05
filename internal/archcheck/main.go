package main

import (
	"flag"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

type moduleTarget struct {
	root    string
	module  string
	display string
}

type violation struct {
	File       string
	Line       int
	ImportPath string
	Reason     string
}

func (v violation) String() string {
	return fmt.Sprintf("%s:%d: import %q: %s", v.File, v.Line, v.ImportPath, v.Reason)
}

func main() {
	rulesFlag := flag.Bool("rules", false, "print the enforced layer rules and exit")
	flag.Parse()
	root, err := os.Getwd()
	if err != nil {
		fatal(err)
	}
	module, err := modulePath(root)
	if err != nil {
		fatal(err)
	}
	if *rulesFlag {
		printRules(module)
		return
	}
	stdlib, err := standardPackages(root)
	if err != nil {
		fatal(err)
	}
	targets, err := moduleTargets(root, module)
	if err != nil {
		fatal(err)
	}
	violations, err := checkModules(targets, stdlib)
	if err != nil {
		fatal(err)
	}
	if len(violations) != 0 {
		for _, item := range violations {
			fmt.Fprintln(os.Stderr, item)
		}
		os.Exit(1)
	}
	fmt.Printf("architecture dependencies: clean (%d modules)\n", len(targets))
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(2)
}

func modulePath(root string) (string, error) {
	data, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != "module" {
			continue
		}
		module := fields[1]
		if strings.HasPrefix(module, `"`) {
			module, err = strconv.Unquote(module)
		}
		if err != nil || module == "" {
			return "", fmt.Errorf("invalid module directive in %s/go.mod", root)
		}
		return module, nil
	}
	return "", fmt.Errorf("module directive not found in %s/go.mod", root)
}

func moduleTargets(root, module string) ([]moduleTarget, error) {
	targets := []moduleTarget{{root: root, module: module, display: "."}}
	desktopRoot := filepath.Join(root, "desktop")
	if _, err := os.Stat(filepath.Join(desktopRoot, "go.mod")); err == nil {
		desktopModule, err := modulePath(desktopRoot)
		if err != nil {
			return nil, err
		}
		targets = append(targets, moduleTarget{root: desktopRoot, module: desktopModule, display: "desktop"})
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	return targets, nil
}

func checkModules(targets []moduleTarget, stdlib map[string]bool) ([]violation, error) {
	var violations []violation
	for _, target := range targets {
		moduleViolations, err := check(target.root, target.module, stdlib)
		if err != nil {
			return nil, err
		}
		for _, item := range moduleViolations {
			if target.display != "." {
				item.File = filepath.ToSlash(filepath.Join(target.display, item.File))
			}
			violations = append(violations, item)
		}
	}
	sort.Slice(violations, func(i, j int) bool {
		if violations[i].File != violations[j].File {
			return violations[i].File < violations[j].File
		}
		if violations[i].Line != violations[j].Line {
			return violations[i].Line < violations[j].Line
		}
		return violations[i].ImportPath < violations[j].ImportPath
	})
	return violations, nil
}

func standardPackages(root string) (map[string]bool, error) {
	cmd := exec.Command("go", "list", "std")
	cmd.Dir = root
	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("list standard library packages: %w", err)
	}
	packages := make(map[string]bool)
	for _, name := range strings.Fields(string(output)) {
		packages[name] = true
	}
	return packages, nil
}

func check(root, module string, stdlib map[string]bool) ([]violation, error) {
	var violations []violation
	fset := token.NewFileSet()
	projectDirs := []string{"cmd", "internal", "legacy", "webui"}
	for _, relDir := range projectDirs {
		dir := filepath.Join(root, relDir)
		if _, err := os.Stat(dir); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return nil, err
		}
		err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() {
				if path != dir && strings.HasPrefix(entry.Name(), ".") {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			relSlash := filepath.ToSlash(rel)
			if strings.HasPrefix(relSlash, "internal/adapters/") &&
				!strings.HasPrefix(relSlash, "internal/adapters/inbound/") &&
				!strings.HasPrefix(relSlash, "internal/adapters/outbound/") {
				violations = append(violations, violation{rel, 1, "<package>", "adapters code must live under inbound or outbound"})
			}
			file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
			if err != nil {
				return err
			}
			for _, spec := range file.Imports {
				importPath, err := strconv.Unquote(spec.Path.Value)
				if err != nil {
					return err
				}
				position := fset.Position(spec.Pos())
				if under(importPath, module+"/desktop") {
					violations = append(violations, violation{rel, position.Line, importPath, "root module must not import the separate desktop module"})
					continue
				}
				if reason := forbiddenImport(filepath.ToSlash(rel), importPath, module, stdlib); reason != "" {
					violations = append(violations, violation{rel, position.Line, importPath, reason})
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}

	// Root-level Go files belong to the root module too; desktop is deliberately
	// excluded because it has its own go.mod and composes the shared root module.
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		path := filepath.Join(root, entry.Name())
		file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			return nil, err
		}
		for _, spec := range file.Imports {
			importPath, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return nil, err
			}
			if under(importPath, module+"/desktop") {
				position := fset.Position(spec.Pos())
				violations = append(violations, violation{entry.Name(), position.Line, importPath, "root module must not import the separate desktop module"})
			}
		}
	}

	sort.Slice(violations, func(i, j int) bool {
		if violations[i].File != violations[j].File {
			return violations[i].File < violations[j].File
		}
		if violations[i].Line != violations[j].Line {
			return violations[i].Line < violations[j].Line
		}
		return violations[i].ImportPath < violations[j].ImportPath
	})
	return violations, nil
}

// layerRule is the single source of truth for a layer's import rules. The
// checker and `go run ./internal/archcheck -rules` both read this table, so the
// documented contract cannot drift from the enforced one.
type layerRule struct {
	Name string
	// Path is the directory prefix the rule covers.
	Path string
	// Forbidden are import prefixes the layer may never name, matched by
	// prefix on package boundaries.
	Forbidden []string
	// ForbiddenExact are import paths that are banned without matching their
	// subpackages (`net` is banned, `net/url` is not).
	ForbiddenExact []string
	// Allowed are module-internal prefixes the layer may import.
	Allowed []string
	// AllowNonInternal permits packages outside this module (third-party and
	// standard library) except those in Forbidden.
	AllowNonInternal bool
	// AllowOtherInternal permits any module-internal package not forbidden.
	AllowOtherInternal bool
	// ForbiddenInternal are module-internal prefixes the layer may never name.
	ForbiddenInternal []string
	// NonInternal marks the layer as "not part of the layer graph" (composition
	// roots), which has no import restrictions.
	NonInternal bool
	// Reason is reported when a forbidden import is found; %s is the layer name.
	Reason string
}

// fileRule narrows a layer rule to one package directory.
type fileRule struct {
	Dir       string
	Forbidden []string
	Reason    string
}

var layerRules = []layerRule{
	{
		Name:           "domain",
		Path:           "internal/domain",
		Forbidden:      []string{"os", "net/http", "net/rpc", "database/sql", "syscall", "unsafe", "plugin"},
		ForbiddenExact: []string{"net"},
		Allowed:        []string{"internal/domain"},
		Reason:         "%s must not depend on infrastructure packages",
	},
	{
		Name:           "usecase",
		Path:           "internal/usecase",
		Forbidden:      []string{"os", "net/http", "net/rpc", "database/sql", "syscall", "unsafe", "plugin"},
		ForbiddenExact: []string{"net"},
		Allowed:        []string{"internal/domain", "internal/usecase"},
		Reason:         "%s must not depend on infrastructure packages",
	},
	{
		Name:             "inbound",
		Path:             "internal/adapters/inbound",
		Allowed:          []string{"internal/domain", "internal/usecase", "internal/adapters/inbound"},
		AllowNonInternal: true,
		Reason:           "%s may not depend on this package",
	},
	{
		Name:             "outbound",
		Path:             "internal/adapters/outbound",
		Allowed:          []string{"internal/domain", "internal/usecase", "internal/adapters/outbound"},
		AllowNonInternal: true,
		Reason:           "%s may not depend on this package",
	},
	{
		Name:               "application",
		Path:               "internal/application",
		AllowOtherInternal: true,
		ForbiddenInternal:  []string{"internal/server", "internal/tui", "internal/adapters/inbound"},
		Reason:             "application must not depend on inbound entry points",
	},
	{
		Name:        "bootstrap",
		Path:        "internal/bootstrap",
		NonInternal: true,
	},
}

var fileRules = []fileRule{
	{
		Dir:       "internal/usecase/requestlog",
		Forbidden: []string{"database/sql", "internal/store", "internal/config", "internal/server"},
		Reason:    "requestlog usecase must not depend on concrete persistence or HTTP packages",
	},
}

// exceptionRules are the import paths a layer may name although the table would
// otherwise forbid them.
var exceptionRules = []struct {
	Dir        string
	ImportPath string
}{
	{"internal/adapters/outbound/profilevalidation", "internal/profile"},
}

func layerFor(file string) (layerRule, bool) {
	rel := filepath.ToSlash(file)
	for _, rule := range layerRules {
		if strings.HasPrefix(rel, rule.Path+"/") {
			return rule, true
		}
	}
	return layerRule{}, false
}

func forbiddenImport(file, importPath, module string, stdlib map[string]bool) string {
	rule, ok := layerFor(file)
	if !ok || rule.NonInternal {
		return ""
	}

	for _, banned := range rule.Forbidden {
		if under(importPath, banned) {
			return fmt.Sprintf(rule.Reason, rule.Name)
		}
	}
	for _, banned := range rule.ForbiddenExact {
		if importPath == banned {
			return fmt.Sprintf(rule.Reason, rule.Name)
		}
	}

	if rule.AllowOtherInternal {
		for _, banned := range rule.ForbiddenInternal {
			if under(importPath, module+"/"+banned) {
				return fmt.Sprintf(rule.Reason, rule.Name)
			}
		}
		return ""
	}

	for _, sub := range fileRules {
		if !strings.HasPrefix(filepath.ToSlash(file), sub.Dir) {
			continue
		}
		for _, banned := range sub.Forbidden {
			if under(importPath, banned) || under(importPath, module+"/"+banned) {
				return sub.Reason
			}
		}
	}

	allowed := stdlib[importPath]
	for _, prefix := range rule.Allowed {
		if under(importPath, module+"/"+prefix) {
			allowed = true
			break
		}
	}
	if !allowed && rule.AllowNonInternal && !under(importPath, module+"/internal") {
		allowed = true
	}
	if !allowed {
		for _, exception := range exceptionRules {
			if strings.HasPrefix(filepath.ToSlash(file), exception.Dir) &&
				under(importPath, module+"/"+exception.ImportPath) {
				allowed = true
				break
			}
		}
	}
	if allowed {
		return ""
	}
	return fmt.Sprintf(rule.Reason, rule.Name)
}

// printRules renders the enforced contract. Documentation points here instead of
// restating the rules in prose.
func printRules(module string) {
	fmt.Printf("layer rules for %s (enforced by `go run ./internal/archcheck`)\n\n", module)
	for _, rule := range layerRules {
		fmt.Printf("%s:\n", rule.Name)
		if rule.NonInternal {
			fmt.Printf("  no import restrictions (composition root)\n\n")
			continue
		}
		if len(rule.Forbidden) != 0 {
			fmt.Printf("  never import: %s\n", strings.Join(rule.Forbidden, ", "))
		}
		if len(rule.ForbiddenExact) != 0 {
			fmt.Printf("  never import (exact): %s\n", strings.Join(rule.ForbiddenExact, ", "))
		}
		if len(rule.ForbiddenInternal) != 0 {
			fmt.Printf("  never import: %s\n", strings.Join(rule.ForbiddenInternal, ", "))
		}
		if len(rule.Allowed) != 0 {
			fmt.Printf("  may import: %s\n", strings.Join(rule.Allowed, ", "))
		}
		if rule.AllowNonInternal {
			fmt.Printf("  may import: any package outside %s/internal\n", module)
		}
		if rule.AllowOtherInternal {
			fmt.Printf("  may import: any other package\n")
		}
	}
	for _, sub := range fileRules {
		fmt.Printf("%s:\n  never import: %s\n", sub.Dir, strings.Join(sub.Forbidden, ", "))
	}
	for _, exception := range exceptionRules {
		fmt.Printf("exception: %s may import %s\n", exception.Dir, exception.ImportPath)
	}
}

func under(importPath, prefix string) bool {
	return importPath == prefix || strings.HasPrefix(importPath, prefix+"/")
}
