package config

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

const cacheTestConfig = `{
  "version": 2,
  "current": "provider",
  "profiles": {
    "provider": {
      "api": "openai-completions",
      "baseUrl": "https://example.test/v1",
      "apiKey": "secret",
      "headers": {"X-Test": "original"},
      "upstreams": [{
        "name": "main",
        "api": "openai-completions",
        "baseUrl": "https://example.test/v1",
        "apiKey": "secret",
        "models": [{"id": "model-a"}],
        "exposedModels": ["model-a"]
      }]
    }
  },
  "settings": {}
}`

func TestLoadConfigAtPathCacheInvalidatesOnBytesAndReturnsClones(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(cacheTestConfig), 0600); err != nil {
		t.Fatal(err)
	}
	first, source, err := LoadConfigAtPath(path)
	if err != nil {
		t.Fatal(err)
	}
	if source != path {
		t.Fatalf("source = %q, want %q", source, path)
	}
	first.Profiles["provider"].Headers["X-Test"] = "mutated"
	first.Profiles["provider"].Upstreams[0].Models[0].ID = "mutated"
	*first.Current = "mutated"
	first.Settings.Proxy.RequestScopedErrors = append(first.Settings.Proxy.RequestScopedErrors, RequestScopedError{Status: 500})

	second, _, err := LoadConfigAtPath(path)
	if err != nil {
		t.Fatal(err)
	}
	if second.Profiles["provider"].Headers["X-Test"] != "original" ||
		second.Profiles["provider"].Upstreams[0].Models[0].ID != "model-a" ||
		second.Current == nil || *second.Current != "provider" ||
		len(second.Settings.Proxy.RequestScopedErrors) != 0 {
		t.Fatalf("cache returned a mutated config: %+v", second)
	}

	updated := `{"version":2,"profiles":{},"settings":{"writeMode":"exclusive"}}`
	if err := os.WriteFile(path, []byte(updated), 0600); err != nil {
		t.Fatal(err)
	}
	third, _, err := LoadConfigAtPath(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(third.Profiles) != 0 || third.Settings.WriteMode != "exclusive" {
		t.Fatalf("changed config bytes did not invalidate the cache: %+v", third)
	}
}

func TestLoadConfigAtPathMissingFileThenCreation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing", "config.json")
	defaults, source, err := LoadConfigAtPath(path)
	if err != nil {
		t.Fatal(err)
	}
	if source != "default (no file)" || defaults.Profiles["test-provider"].API == "" {
		t.Fatalf("missing config defaults = %q, %+v", source, defaults)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(cacheTestConfig), 0600); err != nil {
		t.Fatal(err)
	}
	created, source, err := LoadConfigAtPath(path)
	if err != nil {
		t.Fatal(err)
	}
	if source != path || created.Profiles["provider"].API == "" {
		t.Fatalf("created config = %q, %+v", source, created)
	}
}

func TestLoadConfigAtPathConcurrentCallersReceiveIndependentConfigs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(cacheTestConfig), 0600); err != nil {
		t.Fatal(err)
	}
	const workers = 16
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cfg, _, err := LoadConfigAtPath(path)
			if err != nil {
				errs <- err
				return
			}
			cfg.Profiles["provider"].Headers["X-Test"] = "worker"
			cfg.Profiles["provider"].Upstreams[0].Models[0].ID = "worker"
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	final, _, err := LoadConfigAtPath(path)
	if err != nil {
		t.Fatal(err)
	}
	if final.Profiles["provider"].Headers["X-Test"] != "original" ||
		final.Profiles["provider"].Upstreams[0].Models[0].ID != "model-a" {
		t.Fatalf("concurrent caller mutated cached config: %+v", final)
	}
}

func TestLoadConfigAtPathReadOnlyTracksFileBytes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(cacheTestConfig), 0600); err != nil {
		t.Fatal(err)
	}
	first, source, err := LoadConfigAtPathReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	if source != path || first.Profiles["provider"].Headers["X-Test"] != "original" {
		t.Fatalf("read-only load = %q, %+v", source, first)
	}

	updated := `{"version":2,"profiles":{},"settings":{"writeMode":"exclusive"}}`
	if err := os.WriteFile(path, []byte(updated), 0600); err != nil {
		t.Fatal(err)
	}
	second, _, err := LoadConfigAtPathReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Profiles) != 0 || second.Settings.WriteMode != "exclusive" {
		t.Fatalf("changed config bytes did not invalidate read-only cache: %+v", second)
	}
}
