package requestlog

import (
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	"github.com/heihei0299/pi-switch/internal/domain/usage"
	"github.com/heihei0299/pi-switch/internal/store"
	usecaserequestlog "github.com/heihei0299/pi-switch/internal/usecase/requestlog"
)

func TestLegacyEntryKeepsLegacyFieldShape(t *testing.T) {
	knownUsage := &usage.UsageSummary{
		PromptTokens: 100, CompletionTokens: 20, CachedTokens: 10, ReasoningTokens: 2,
		PromptTokensKnown: true, CompletionTokensKnown: true, CachedTokensKnown: true, ReasoningTokensKnown: true,
	}
	partialUsage := &usage.UsageSummary{PromptTokensKnown: true}
	cost := 0.5
	for index, tc := range []struct {
		record usecaserequestlog.Record
		want   map[string]interface{}
	}{
		{
			record: usecaserequestlog.Record{
				TS: "2026-09-10T12:00:00Z", Provider: "p", Model: "m", Success: true, Status: 200,
				Usage: knownUsage, Cost: &cost, ConversationID: "conv", ConversationName: "name",
				Error: "boom", UpstreamURL: "https://upstream.example/v1",
			},
			want: map[string]interface{}{
				"ts": "2026-09-10T12:00:00Z", "provider": "p", "model": "m", "ok": true, "status": float64(200),
				"error": "boom", "upstreamUrl": "https://upstream.example/v1",
				"promptTokens": float64(100), "completionTokens": float64(20), "cachedTokens": float64(10), "reasoningTokens": float64(2),
				"costTotal": 0.5, "conversationId": "conv", "conversationName": "name",
			},
		},
		{
			record: usecaserequestlog.Record{
				TS: "2026-09-10T12:00:00Z", Provider: "p", Model: "m", Success: false, Status: 500,
				Usage: partialUsage, ConversationID: "unlabeled",
			},
			want: map[string]interface{}{
				"ts": "2026-09-10T12:00:00Z", "provider": "p", "model": "m", "ok": false, "status": float64(500),
				"error": nil, "upstreamUrl": "",
				"promptTokens": float64(0), "completionTokens": nil, "cachedTokens": nil, "reasoningTokens": nil,
				"conversationId": nil, "conversationName": nil,
			},
		},
	} {
		encoded, err := json.Marshal(legacyEntry(tc.record))
		if err != nil {
			t.Fatalf("case %d marshal: %v", index, err)
		}
		var got map[string]interface{}
		if err := json.Unmarshal(encoded, &got); err != nil {
			t.Fatalf("case %d unmarshal: %v", index, err)
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("case %d legacy entry = %#v, want %#v", index, got, tc.want)
		}
	}
}

func TestSQLiteInsertReusesPreparedStatementAndPreservesValues(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "requests.db"))
	if err != nil {
		t.Fatal(err)
	}
	adapter := NewSQLite(db)
	record := usecaserequestlog.Record{
		TS: "2026-09-10T12:00:00Z", Provider: "provider", Model: "model", Success: true,
		Status: 200, LatencyMs: 10, ConversationID: "conversation", ConversationName: "name",
		UpstreamURL: "https://upstream.example/v1", Error: "boom",
	}
	for i := 0; i < 2; i++ {
		if err := adapter.Insert(context.Background(), record); err != nil {
			t.Fatalf("insert %d: %v", i, err)
		}
	}
	literal := SQLite{DB: db}
	if err := literal.Insert(context.Background(), record); err != nil {
		t.Fatalf("literal adapter insert: %v", err)
	}
	var count int
	var provider, model, conversationID, upstreamURL string
	var status, latency int
	if err := db.QueryRow(`SELECT count(*), max(provider), max(model), max(status), max(latency_ms), max(conversation_id), max(upstream_url) FROM requests`).Scan(&count, &provider, &model, &status, &latency, &conversationID, &upstreamURL); err != nil {
		t.Fatal(err)
	}
	if count != 3 || provider != record.Provider || model != record.Model || status != record.Status || latency != int(record.LatencyMs) || conversationID != record.ConversationID || upstreamURL != record.UpstreamURL {
		t.Fatalf("inserted row = count %d provider %q model %q status %d latency %d conversation %q upstream %q", count, provider, model, status, latency, conversationID, upstreamURL)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := adapter.Insert(context.Background(), record); err == nil {
		t.Fatal("insert after database close succeeded")
	}
}

func TestSQLiteInsertConcurrentCallsSharePreparedStatement(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "requests.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	adapter := NewSQLite(db)
	const goroutines = 4
	const perGoroutine = 5
	errs := make(chan error, goroutines)
	var wg sync.WaitGroup
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < perGoroutine; j++ {
				err := adapter.Insert(context.Background(), usecaserequestlog.Record{
					TS: "2026-09-10T12:00:00Z", Provider: "provider", Model: "model", Success: true, Status: 200,
				})
				if err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent insert: %v", err)
	}
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM requests`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if want := goroutines * perGoroutine; count != want {
		t.Fatalf("inserted rows = %d, want %d", count, want)
	}
}
