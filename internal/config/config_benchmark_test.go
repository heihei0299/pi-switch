package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func benchmarkConfigJSON(b *testing.B) []byte {
	b.Helper()
	cfg := DefaultConfig()
	cfg.Current = new(string)
	*cfg.Current = "provider-00"
	cfg.Profiles = map[string]ProviderProfile{}
	for i := 0; i < 40; i++ {
		name := "provider-" + string(rune('a'+i/26)) + string(rune('a'+i%26))
		profile := ProviderProfile{API: "openai-completions", BaseURL: "https://api.example.com/v1", APIKey: "secret"}
		models := make([]ModelEntry, 20)
		for j := range models {
			models[j] = ModelEntry{ID: "model-" + string(rune('a'+j%26))}
		}
		upstreamName := "main"
		profile.Upstreams = []Upstream{{
			Name: &upstreamName, API: "openai-completions", BaseURL: "https://api.example.com/v1",
			APIKey: "secret", Models: models, ExposedModels: []string{"model-a", "model-b", "model-c"},
		}}
		cfg.Profiles[name] = profile
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		b.Fatal(err)
	}
	return data
}

func BenchmarkParseConfig(b *testing.B) {
	data := benchmarkConfigJSON(b)
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ParseConfig(data); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkLoadConfigAtPath(b *testing.B) {
	dir := b.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, benchmarkConfigJSON(b), 0600); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := LoadConfigAtPath(path); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkLoadConfigAtPathReadOnly(b *testing.B) {
	dir := b.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, benchmarkConfigJSON(b), 0600); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := LoadConfigAtPathReadOnly(path); err != nil {
			b.Fatal(err)
		}
	}
}
