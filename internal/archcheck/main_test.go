package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCheckArchitectureDependencies(t *testing.T) {
	const module = "github.com/heihei0299/pi-switch"
	stdlib := map[string]bool{"context": true, "fmt": true, "net/http": true, "os": true}

	tests := []struct {
		name          string
		files         map[string]string
		wantViolation string
	}{
		{
			name: "allowed dependency directions",
			files: map[string]string{
				"internal/domain/provider/provider.go":            "package provider\nimport \"fmt\"\n",
				"internal/usecase/providers/service.go":           "package providers\nimport (\"context\"; \"github.com/heihei0299/pi-switch/internal/domain/provider\")\n",
				"internal/adapters/inbound/httpmgmt/handler.go":   "package httpmgmt\nimport (\"net/http\"; \"github.com/gin-gonic/gin\"; \"github.com/heihei0299/pi-switch/internal/usecase/providers\")\n",
				"internal/adapters/outbound/fileconfig/config.go": "package fileconfig\nimport (\"os\"; \"github.com/heihei0299/pi-switch/internal/usecase/providers\")\n",
				"internal/bootstrap/wire.go":                      "package bootstrap\nimport \"github.com/heihei0299/pi-switch/internal/adapters/inbound/httpmgmt\"\n",
			},
		},
		{
			name: "domain rejects third-party imports",
			files: map[string]string{
				"internal/domain/provider/provider.go": "package provider\nimport \"github.com/gin-gonic/gin\"\n",
			},
			wantViolation: "github.com/gin-gonic/gin",
		},
		{
			name: "usecase rejects third-party imports",
			files: map[string]string{
				"internal/usecase/providers/service.go": "package providers\nimport \"github.com/gin-gonic/gin\"\n",
			},
			wantViolation: "github.com/gin-gonic/gin",
		},
		{
			name: "domain rejects legacy infrastructure package",
			files: map[string]string{
				"internal/domain/provider/provider.go": "package provider\nimport \"github.com/heihei0299/pi-switch/internal/store\"\n",
			},
			wantViolation: module + "/internal/store",
		},
		{
			name: "usecase rejects legacy infrastructure package",
			files: map[string]string{
				"internal/usecase/providers/service.go": "package providers\nimport \"github.com/heihei0299/pi-switch/internal/config\"\n",
			},
			wantViolation: module + "/internal/config",
		},
		{
			name: "usecase rejects adapters",
			files: map[string]string{
				"internal/usecase/providers/service.go": "package providers\nimport \"github.com/heihei0299/pi-switch/internal/adapters/outbound/fileconfig\"\n",
			},
			wantViolation: module + "/internal/adapters/outbound/fileconfig",
		},
		{
			name: "gateway usecase rejects legacy catalog package",
			files: map[string]string{
				"internal/usecase/gateway/service.go": "package gateway\nimport \"github.com/heihei0299/pi-switch/internal/catalog\"\n",
			},
			wantViolation: module + "/internal/catalog",
		},
		{
			name: "inbound http adapter rejects outbound",
			files: map[string]string{
				"internal/adapters/inbound/httpinfer/handler.go": "package httpinfer\nimport \"github.com/heihei0299/pi-switch/internal/adapters/outbound/fileconfig\"\n",
			},
			wantViolation: module + "/internal/adapters/outbound/fileconfig",
		},
		{
			name: "outbound rejects inbound",
			files: map[string]string{
				"internal/adapters/outbound/fileconfig/config.go": "package fileconfig\nimport \"github.com/heihei0299/pi-switch/internal/adapters/inbound/httpmgmt\"\n",
			},
			wantViolation: module + "/internal/adapters/inbound/httpmgmt",
		},
		{
			name: "filegateway adapter rejects legacy gateway package",
			files: map[string]string{
				"internal/adapters/outbound/filegateway/store.go": "package filegateway\nimport \"github.com/heihei0299/pi-switch/internal/gateway\"\n",
			},
			wantViolation: module + "/internal/gateway",
		},
		{
			name: "fileconfig adapter rejects legacy config dependency",
			files: map[string]string{
				"internal/adapters/outbound/fileconfig/store.go": "package fileconfig\nimport \"github.com/heihei0299/pi-switch/internal/config\"\n",
			},
			wantViolation: module + "/internal/config",
		},
		{
			name: "shared validator adapter may bridge current profile rules",
			files: map[string]string{
				"internal/adapters/outbound/profilevalidation/validator.go": "package profilevalidation\nimport \"github.com/heihei0299/pi-switch/internal/profile\"\n",
			},
		},
		{
			name: "unscoped outbound cannot bypass config adapter",
			files: map[string]string{
				"internal/adapters/outbound/other/store.go": "package other\nimport \"github.com/heihei0299/pi-switch/internal/config\"\n",
			},
			wantViolation: module + "/internal/config",
		},
		{
			name: "adapters stay under inbound or outbound",
			files: map[string]string{
				"internal/adapters/adapter.go": "package adapters\n",
			},
			wantViolation: "<package>",
		},
		{
			name: "root bootstrap rejects desktop module",
			files: map[string]string{
				"internal/bootstrap/wire.go": "package bootstrap\nimport \"github.com/heihei0299/pi-switch/desktop\"\n",
			},
			wantViolation: module + "/desktop",
		},
		{
			name: "root command rejects desktop module",
			files: map[string]string{
				"cmd/pi-switch/main.go": "package main\nimport \"github.com/heihei0299/pi-switch/desktop\"\n",
			},
			wantViolation: module + "/desktop",
		},
		{
			name: "root web package rejects desktop module",
			files: map[string]string{
				"webui/embed.go": "package webui\nimport \"github.com/heihei0299/pi-switch/desktop\"\n",
			},
			wantViolation: module + "/desktop",
		},
		{
			name: "root-level production file rejects desktop module",
			files: map[string]string{
				"main.go": "package main\nimport \"github.com/heihei0299/pi-switch/desktop\"\n",
			},
			wantViolation: module + "/desktop",
		},
		{
			name: "test-only imports do not become production violations",
			files: map[string]string{
				"internal/usecase/providers/service_test.go": "package providers\nimport \"github.com/heihei0299/pi-switch/internal/adapters/outbound/fileconfig\"\n",
			},
		},
		{
			name: "requestlog usecase allows its domain and own ports",
			files: map[string]string{
				"internal/usecase/requestlog/service.go": "package requestlog\nimport (\"context\"; \"github.com/heihei0299/pi-switch/internal/domain/usage\")\nvar _ = context.Background\nvar _ usage.UsageSummary\n",
			},
		},
		{
			name: "requestlog usecase rejects database sql",
			files: map[string]string{
				"internal/usecase/requestlog/service.go": "package requestlog\nimport \"database/sql\"\nvar _ *sql.DB\n",
			},
			wantViolation: "database/sql",
		},
		{
			name: "requestlog usecase rejects legacy store",
			files: map[string]string{
				"internal/usecase/requestlog/service.go": "package requestlog\nimport \"github.com/heihei0299/pi-switch/internal/store\"\nvar _ = store.DBPath\n",
			},
			wantViolation: module + "/internal/store",
		},
		{
			name: "requestlog usecase rejects legacy config",
			files: map[string]string{
				"internal/usecase/requestlog/service.go": "package requestlog\nimport \"github.com/heihei0299/pi-switch/internal/config\"\nvar _ = config.ResolvePath\n",
			},
			wantViolation: module + "/internal/config",
		},
		{
			name: "requestlog usecase rejects server",
			files: map[string]string{
				"internal/usecase/requestlog/service.go": "package requestlog\nimport \"github.com/heihei0299/pi-switch/internal/server\"\nvar _ = server.NewProxyRouter\n",
			},
			wantViolation: module + "/internal/server",
		},
		{
			name: "requestlog outbound adapter may use sqlite and requestlog port",
			files: map[string]string{
				"internal/adapters/outbound/requestlog/adapter.go": "package requestlog\nimport (\"database/sql\"; \"github.com/heihei0299/pi-switch/internal/usecase/requestlog\")\nvar _ *sql.DB\nvar _ requestlog.Record\n",
			},
		},
		{
			name: "requestlog outbound adapter rejects inbound",
			files: map[string]string{
				"internal/adapters/outbound/requestlog/adapter.go": "package requestlog\nimport \"github.com/heihei0299/pi-switch/internal/adapters/inbound/httpinfer\"\nvar _ = httpinfer.WriteResponse\n",
			},
			wantViolation: module + "/internal/adapters/inbound/httpinfer",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			for path, source := range tt.files {
				fullPath := filepath.Join(root, filepath.FromSlash(path))
				if err := os.MkdirAll(filepath.Dir(fullPath), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(fullPath, []byte(source), 0600); err != nil {
					t.Fatal(err)
				}
			}

			violations, err := check(root, module, stdlib)
			if err != nil {
				t.Fatal(err)
			}
			if tt.wantViolation == "" {
				if len(violations) != 0 {
					t.Fatalf("clean dependency graph reported violations: %+v", violations)
				}
				return
			}
			for _, violation := range violations {
				if violation.ImportPath == tt.wantViolation {
					return
				}
			}
			t.Fatalf("missing violation for %s; got %+v", tt.wantViolation, violations)
		})
	}
}

func TestCheckArchitectureDependenciesScansDesktopModule(t *testing.T) {
	const rootModule = "github.com/heihei0299/pi-switch"
	const desktopModule = rootModule + "/desktop"
	stdlib := map[string]bool{"context": true, "fmt": true, "net/url": true}

	tests := []struct {
		name          string
		files         map[string]string
		wantViolation string
	}{
		{
			name: "desktop domain and usecase allow their layers",
			files: map[string]string{
				"desktop/internal/domain/value.go":    "package value\nimport \"net/url\"\ntype T = url.URL\n",
				"desktop/internal/usecase/service.go": "package usecase\nimport (\"context\"; \"github.com/heihei0299/pi-switch/desktop/internal/domain/value\")\nvar _ = context.Background\nvar _ value.T\n",
			},
		},
		{
			name: "desktop domain rejects infrastructure",
			files: map[string]string{
				"desktop/internal/domain/value.go": "package value\nimport \"github.com/heihei0299/pi-switch/internal/store\"\n",
			},
			wantViolation: rootModule + "/internal/store",
		},
		{
			name: "desktop usecase rejects infrastructure",
			files: map[string]string{
				"desktop/internal/usecase/service.go": "package usecase\nimport \"github.com/heihei0299/pi-switch/internal/adapters/outbound/fileconfig\"\n",
			},
			wantViolation: rootModule + "/internal/adapters/outbound/fileconfig",
		},
		{
			name: "desktop composition root may use shared infrastructure",
			files: map[string]string{
				"desktop/main.go": "package main\nimport \"github.com/heihei0299/pi-switch/internal/bootstrap\"\n",
			},
		},
		{
			name: "desktop test-only imports do not become production violations",
			files: map[string]string{
				"desktop/internal/usecase/service_test.go": "package usecase\nimport \"github.com/heihei0299/pi-switch/internal/store\"\n",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			for path, source := range tt.files {
				fullPath := filepath.Join(root, filepath.FromSlash(path))
				if err := os.MkdirAll(filepath.Dir(fullPath), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(fullPath, []byte(source), 0600); err != nil {
					t.Fatal(err)
				}
			}

			violations, err := checkModules([]moduleTarget{
				{root: root, module: rootModule, display: "."},
				{root: filepath.Join(root, "desktop"), module: desktopModule, display: "desktop"},
			}, stdlib)
			if err != nil {
				t.Fatal(err)
			}
			if tt.wantViolation == "" {
				if len(violations) != 0 {
					t.Fatalf("clean dependency graph reported violations: %+v", violations)
				}
				return
			}
			for _, violation := range violations {
				if violation.ImportPath == tt.wantViolation {
					return
				}
			}
			t.Fatalf("missing violation for %s; got %+v", tt.wantViolation, violations)
		})
	}
}

func TestCheckArchitectureDependenciesAcceptsLegacyTree(t *testing.T) {
	stdlib, err := standardPackages("../..")
	if err != nil {
		t.Fatal(err)
	}
	violations, err := check("../..", "github.com/heihei0299/pi-switch", stdlib)
	if err != nil {
		t.Fatal(err)
	}
	if len(violations) != 0 {
		t.Fatalf("legacy tree reported violations: %+v", violations)
	}
}

func TestCoreRejectsInfrastructureImports(t *testing.T) {
	const module = "github.com/heihei0299/pi-switch"
	for _, file := range []string{"internal/domain/example/rules.go", "internal/usecase/providers/service.go"} {
		for _, dependency := range []string{"os", "os/exec", "net", "net/http", "net/http/httputil", "net/rpc", "database/sql", "database/sql/driver", "syscall", "unsafe", "plugin"} {
			if reason := forbiddenImport(file, dependency, module, map[string]bool{dependency: true}); reason == "" {
				t.Errorf("accepted infrastructure dependency %s -> %s", file, dependency)
			}
		}
		for _, dependency := range []string{"context", "io", "net/url", "net/textproto"} {
			if reason := forbiddenImport(file, dependency, module, map[string]bool{dependency: true}); reason != "" {
				t.Errorf("rejected pure dependency %s: %s", dependency, reason)
			}
		}
	}
}

func TestApplicationRejectsInboundDependencies(t *testing.T) {
	const module = "github.com/heihei0299/pi-switch"
	for _, dependency := range []string{"internal/server", "internal/tui", "internal/adapters/inbound/httpinfer"} {
		if reason := forbiddenImport("internal/application/management.go", module+"/"+dependency, module, nil); reason == "" {
			t.Errorf("application accepted inbound dependency %s", dependency)
		}
	}
}

// The rule table is what `-rules` prints, so every entry must actually be
// enforced. This test fails when a documented rule is not a real one.
func TestRuleTableMatchesEnforcement(t *testing.T) {
	const module = "example.com/mod"
	stdlib := map[string]bool{"fmt": true}
	for _, rule := range layerRules {
		if rule.NonInternal {
			continue
		}
		file := rule.Path + "/x.go"
		for _, banned := range rule.Forbidden {
			if reason := forbiddenImport(file, banned, module, stdlib); reason == "" {
				t.Errorf("%s: Forbidden %q is not enforced", rule.Name, banned)
			}
		}
		for _, banned := range rule.ForbiddenExact {
			if reason := forbiddenImport(file, banned, module, stdlib); reason == "" {
				t.Errorf("%s: ForbiddenExact %q is not enforced", rule.Name, banned)
			}
		}
		for _, banned := range rule.ForbiddenInternal {
			if reason := forbiddenImport(file, module+"/"+banned, module, stdlib); reason == "" {
				t.Errorf("%s: ForbiddenInternal %q is not enforced", rule.Name, banned)
			}
		}
	}
	for _, sub := range fileRules {
		file := sub.Dir + "/x.go"
		for _, banned := range sub.Forbidden {
			if reason := forbiddenImport(file, banned, module, stdlib); reason == "" {
				if reason = forbiddenImport(file, module+"/"+banned, module, stdlib); reason == "" {
					t.Errorf("%s: file rule %q is not enforced", sub.Dir, banned)
				}
			}
		}
	}
}
