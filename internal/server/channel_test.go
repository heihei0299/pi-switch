package server

import (
	"fmt"
	"testing"

	"github.com/heihei0299/pi-switch/internal/config"
)

// Unit tests for the dormant channel-selection policy in retry.go: channels
// order by weight, an explicit weight 0 is excluded, and the per-round
// distinct-profile budget still behaves as the retained policy describes.
// The live proxy path takes a single candidate and never consults these.

func TestOrderChannels_Unit(t *testing.T) {
	u := func(w uint32) *uint32 { return &w }
	w0, w1, w10 := uint32(0), uint32(1), uint32(10)
	prof := config.ProviderProfile{Upstreams: []config.Upstream{
		{BaseURL: "http://a", Weight: u(w1)},
		{BaseURL: "http://b"},
		{BaseURL: "http://c", Weight: u(w10)},
		{BaseURL: "http://d", Weight: u(w0)},
	}}
	got := orderedChannels(&prof)
	want := []int{2, 0, 1}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("orderedChannels = %v want %v (weight desc, nil=1, 0 excluded, stable)", got, want)
	}
}

// RED b3: weight-0 channels never take part, including cooldown bookkeeping.
func TestCooldownKeys_SkipExcludedChannels(t *testing.T) {
	prof := config.ProviderProfile{Upstreams: []config.Upstream{
		{BaseURL: "http://keep", APIKey: "k"},
		{BaseURL: "http://drop", APIKey: "k", Weight: &[]uint32{0}[0]},
	}}
	cfg := config.PiSwitchConfig{Profiles: map[string]config.ProviderProfile{"p": prof}}
	keys := candidateCooldownKeys([]string{"p"}, &cfg)
	if len(keys) != 1 || keys[0] != cooldownKey("p", "http://keep") {
		t.Fatalf("cooldown keys = %v, want only the kept channel", keys)
	}
}

// RED admit: cooling-skipped profiles must not consume the round budget.
func TestAdmitForRound_Unit(t *testing.T) {
	tried := map[int]map[string]bool{}
	att := func(name string, round int) attempt { return attempt{ref: channelRef{name: name}, round: round} }
	if !admitForRound(tried, att("a", 0), 1) {
		t.Fatal("first profile admits")
	}
	if admitForRound(tried, att("b", 0), 1) {
		t.Fatal("second profile blocked by cap")
	}
	if !admitForRound(tried, att("a", 0), 1) {
		t.Fatal("same profile re-admits (channels share the budget)")
	}
	if !admitForRound(tried, att("b", 1), 1) {
		t.Fatal("budget resets each round")
	}
	if !admitForRound(tried, att("a", 0), 0) {
		t.Fatal("cap 0 means unlimited")
	}
}
