package config

import (
	"reflect"
	"testing"

	"github.com/heihei0299/pi-switch/internal/usecase/inference"
)

// legacyFlatConfig 是 v1 形状：profile 顶层 models/exposedModels，没有 upstreams。
// 旧 JS 运行时（legacy/src/core.js:140-159）把 exposedModels 为空当作「暴露全部 models」，
// 非空时只暴露其中的 id。
func legacyFlatConfig(t *testing.T) string {
	t.Helper()
	return `{"version":1,"current":"legacy","profiles":{"legacy":{
		"api":"openai-completions","responsesMode":"auto",
		"baseUrl":"https://legacy.example/v1","apiKey":"sk-legacy",
		"models":[
			{"id":"gpt-4o","contextWindow":128000,"maxTokens":16384},
			{"id":"gpt-4o-mini","contextWindow":128000,"maxTokens":16384}],
		"exposedModels":["gpt-4o"]}}}`
}

func TestParseConfigMigratesLegacyFlatProfile(t *testing.T) {
	cfg, err := ParseConfig([]byte(legacyFlatConfig(t)))
	if err != nil {
		t.Fatalf("parse legacy flat config: %v", err)
	}
	prof := cfg.Profiles["legacy"]
	if len(prof.Upstreams) != 1 {
		t.Fatalf("flat profile upstreams = %d, want 1 materialized channel", len(prof.Upstreams))
	}
	if got := prof.ChannelName(0); got != "main" {
		t.Fatalf("materialized channel name = %q, want main", got)
	}
	models, exposed := prof.ChannelView("main")
	if len(models) != 2 || models[0].ID != "gpt-4o" || models[1].ID != "gpt-4o-mini" {
		t.Fatalf("materialized models = %+v, want the flat pool", models)
	}
	if !reflect.DeepEqual(exposed, []string{"gpt-4o"}) {
		t.Fatalf("materialized exposed = %v, want [gpt-4o]", exposed)
	}

	got := inference.ResolveRoute(cfg, "gpt-4o")
	if !reflect.DeepEqual(got.Candidates, []string{"legacy"}) || got.Channel != "main" || got.Model != "gpt-4o" || got.Ambiguous {
		t.Fatalf("legacy flat route = %+v, want legacy/main", got)
	}
	if unexposed := inference.ResolveRoute(cfg, "gpt-4o-mini"); len(unexposed.Candidates) != 0 || unexposed.Ambiguous {
		t.Fatalf("unexposed flat model route = %+v, want no route", unexposed)
	}
}

// 迁移只补 flat 形状：已经写了 upstreams 的 profile 保持原样，顶层残留的 models
// 不得再合成一个 main 渠道（否则同一个模型会被计入两次）。
func TestParseConfigLeavesChannelProfilesAlone(t *testing.T) {
	raw := `{"version":2,"profiles":{"sup":{
		"api":"openai-completions","responsesMode":"auto",
		"baseUrl":"https://up.example/v1","apiKey":"k",
		"models":[{"id":"stale-model"}],"exposedModels":["stale-model"],
		"upstreams":[{"name":"chat","api":"openai-completions",
			"baseUrl":"https://up.example/v1","apiKey":"k",
			"models":[{"id":"gpt-4o"}],"exposedModels":["gpt-4o"]}]}}}`
	cfg, err := ParseConfig([]byte(raw))
	if err != nil {
		t.Fatalf("parse channel config: %v", err)
	}
	prof := cfg.Profiles["sup"]
	if len(prof.Upstreams) != 1 || prof.ChannelName(0) != "chat" {
		t.Fatalf("upstreams = %+v, want the single declared chat channel", prof.Upstreams)
	}
	if _, exposed := prof.ChannelView("chat"); !reflect.DeepEqual(exposed, []string{"gpt-4o"}) {
		t.Fatalf("chat exposed = %v, want [gpt-4o]", exposed)
	}
	if got := inference.ResolveRoute(cfg, "gpt-4o"); !reflect.DeepEqual(got.Candidates, []string{"sup"}) || got.Channel != "chat" || got.Ambiguous {
		t.Fatalf("channel route = %+v, want sup/chat", got)
	}
	if stale := inference.ResolveRoute(cfg, "stale-model"); len(stale.Candidates) != 0 || stale.Ambiguous {
		t.Fatalf("stale flat model route = %+v, want no route", stale)
	}
}

// 两个 flat profile 暴露同一个模型，迁移后仍必须 Ambiguous，而不是让后一个覆盖前一个。
func TestParseConfigFlatProfilesRemainAmbiguous(t *testing.T) {
	raw := `{"version":1,"profiles":{
		"a":{"api":"openai-completions","baseUrl":"https://a.example/v1","apiKey":"ka",
			"models":[{"id":"shared"}]},
		"b":{"api":"openai-completions","baseUrl":"https://b.example/v1","apiKey":"kb",
			"models":[{"id":"shared"}]}}}`
	cfg, err := ParseConfig([]byte(raw))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	got := inference.ResolveRoute(cfg, "shared")
	if len(got.Candidates) != 0 || !got.Ambiguous || got.Model != "shared" {
		t.Fatalf("route = %+v, want ambiguous with no candidates", got)
	}
}

// exposedModels 为空/缺失时，旧运行时会暴露全部 models；迁移必须保留这个语义。
func TestParseConfigFlatProfileWithoutExposureExposesAll(t *testing.T) {
	raw := `{"version":1,"profiles":{"legacy":{"api":"openai-completions",
		"baseUrl":"https://legacy.example/v1","apiKey":"k",
		"models":[{"id":"m1"},{"id":"m2"}]}}}`
	cfg, err := ParseConfig([]byte(raw))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if _, exposed := cfg.Profiles["legacy"].ChannelView("main"); !reflect.DeepEqual(exposed, []string{"m1", "m2"}) {
		t.Fatalf("exposed = %v, want the whole pool [m1 m2]", exposed)
	}
	for _, model := range []string{"m1", "m2"} {
		if got := inference.ResolveRoute(cfg, model); !reflect.DeepEqual(got.Candidates, []string{"legacy"}) || got.Channel != "main" {
			t.Fatalf("route %q = %+v, want legacy/main", model, got)
		}
	}
}
