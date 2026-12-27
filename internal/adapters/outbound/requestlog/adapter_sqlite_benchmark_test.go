package requestlog

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/heihei0299/pi-switch/internal/store"
	usecaserequestlog "github.com/heihei0299/pi-switch/internal/usecase/requestlog"
)

func BenchmarkSQLiteInsert(b *testing.B) {
	db, err := store.Open(filepath.Join(b.TempDir(), "requests.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	adapter := NewSQLite(db)
	record := usecaserequestlog.Record{TS: "2026-09-10T12:00:00Z", Provider: "provider", Model: "model", Success: true, Status: 200, LatencyMs: 10}
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := adapter.Insert(ctx, record); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkLegacyAppend(b *testing.B) {
	adapter := NewLegacyFile(filepath.Join(b.TempDir(), "requests.log"))
	record := usecaserequestlog.Record{TS: "2026-09-10T12:00:00Z", Provider: "provider", Model: "model", Success: true, Status: 200, LatencyMs: 10}
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := adapter.Append(ctx, record); err != nil {
			b.Fatal(err)
		}
	}
}
