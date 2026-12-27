package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"sync"
)

type cachedConfigEntry struct {
	data []byte
	cfg  PiSwitchConfig
}

const maxCachedConfigPaths = 8

var parsedConfigCache struct {
	sync.Mutex
	entries map[string]cachedConfigEntry
}

// loadConfigAtPathCached preserves per-request reload semantics: the file is
// read every time, and only unchanged bytes reuse the parsed configuration.
// Clone callers receive a deep copy so a local mutation cannot poison the
// cache. Read-only callers must only inspect the returned value.
func loadConfigAtPathCached(path string, clone bool) (PiSwitchConfig, string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return DefaultConfig(), "default (no file)", nil
		}
		return PiSwitchConfig{}, "", fmt.Errorf("read config %s: %w", path, err)
	}

	parsedConfigCache.Lock()
	if entry, ok := parsedConfigCache.entries[path]; ok && bytes.Equal(entry.data, data) {
		cfg := entry.cfg
		parsedConfigCache.Unlock()
		if clone {
			cfg = cloneConfig(cfg)
		}
		return cfg, path, nil
	}
	cfg, err := ParseConfig(data)
	if err != nil {
		parsedConfigCache.Unlock()
		return PiSwitchConfig{}, "", fmt.Errorf("parse config %s: %w", path, err)
	}
	if parsedConfigCache.entries == nil {
		parsedConfigCache.entries = make(map[string]cachedConfigEntry)
	}
	if _, exists := parsedConfigCache.entries[path]; !exists && len(parsedConfigCache.entries) >= maxCachedConfigPaths {
		parsedConfigCache.entries = make(map[string]cachedConfigEntry)
	}
	parsedConfigCache.entries[path] = cachedConfigEntry{data: data, cfg: cfg}
	parsedConfigCache.Unlock()
	if clone {
		cfg = cloneConfig(cfg)
	}
	return cfg, path, nil
}

func cloneConfig(cfg PiSwitchConfig) PiSwitchConfig {
	out := cfg
	out.Current = clonePointer(cfg.Current)
	if cfg.Profiles != nil {
		out.Profiles = make(map[string]ProviderProfile, len(cfg.Profiles))
		for name, profile := range cfg.Profiles {
			out.Profiles[name] = cloneProfile(profile)
		}
	}
	out.Settings = cloneSettings(cfg.Settings)
	return out
}

func cloneSettings(in Settings) Settings {
	out := in
	out.Proxy.UserAgent = clonePointer(in.Proxy.UserAgent)
	out.Proxy.RequestRetry = clonePointer(in.Proxy.RequestRetry)
	out.Proxy.MaxRetryInterval = clonePointer(in.Proxy.MaxRetryInterval)
	out.Proxy.DisableCooling = clonePointer(in.Proxy.DisableCooling)
	out.Proxy.TransientErrorCooldownSeconds = clonePointer(in.Proxy.TransientErrorCooldownSeconds)
	out.Proxy.RequestScopedErrors = cloneRequestScopedErrors(in.Proxy.RequestScopedErrors)
	return out
}

func cloneProfile(in ProviderProfile) ProviderProfile {
	out := in
	if in.Upstreams != nil {
		out.Upstreams = make([]Upstream, len(in.Upstreams))
		for i := range in.Upstreams {
			out.Upstreams[i] = cloneUpstream(in.Upstreams[i])
		}
	}
	out.Headers = cloneStringMap(in.Headers)
	out.ModelMap = cloneJSONMap(in.ModelMap)
	out.UserAgent = clonePointer(in.UserAgent)
	out.Preset = clonePointer(in.Preset)
	out.ModelsDevProvider = clonePointer(in.ModelsDevProvider)
	out.Proxy = clonePointer(in.Proxy)
	out.RequestRetry = clonePointer(in.RequestRetry)
	out.DisableCooling = clonePointer(in.DisableCooling)
	out.RequestScopedErrors = cloneRequestScopedErrors(in.RequestScopedErrors)
	return out
}

func cloneUpstream(in Upstream) Upstream {
	out := in
	out.Headers = cloneStringMap(in.Headers)
	out.Weight = clonePointer(in.Weight)
	out.Name = clonePointer(in.Name)
	out.RequestRetry = clonePointer(in.RequestRetry)
	out.DisableCooling = clonePointer(in.DisableCooling)
	if in.Models != nil {
		out.Models = make([]ModelEntry, len(in.Models))
		for i := range in.Models {
			out.Models[i] = cloneModelEntry(in.Models[i])
		}
	}
	out.ExposedModels = cloneStrings(in.ExposedModels)
	return out
}

func cloneModelEntry(in ModelEntry) ModelEntry {
	out := in
	out.Name = clonePointer(in.Name)
	out.Cost = clonePointer(in.Cost)
	out.Input = cloneStrings(in.Input)
	out.Reasoning = clonePointer(in.Reasoning)
	return out
}

func cloneRequestScopedErrors(in []RequestScopedError) []RequestScopedError {
	if in == nil {
		return nil
	}
	out := make([]RequestScopedError, len(in))
	for i := range in {
		out[i] = in[i]
		out[i].Match = cloneStrings(in[i].Match)
	}
	return out
}

func cloneStrings(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func cloneStringMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

func cloneJSONMap(in map[string]interface{}) map[string]interface{} {
	if in == nil {
		return nil
	}
	out := make(map[string]interface{}, len(in))
	for key, value := range in {
		out[key] = cloneJSONValue(value)
	}
	return out
}

func cloneJSONValue(value interface{}) interface{} {
	switch value := value.(type) {
	case map[string]interface{}:
		return cloneJSONMap(value)
	case []interface{}:
		out := make([]interface{}, len(value))
		for i := range value {
			out[i] = cloneJSONValue(value[i])
		}
		return out
	case []string:
		return cloneStrings(value)
	case map[string]string:
		return cloneStringMap(value)
	default:
		return value
	}
}

func clonePointer[T any](value *T) *T {
	if value == nil {
		return nil
	}
	cloned := *value
	return &cloned
}
