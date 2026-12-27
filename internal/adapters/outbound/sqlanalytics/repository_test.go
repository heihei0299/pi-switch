package sqlanalytics

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/heihei0299/pi-switch/internal/store"
	"github.com/heihei0299/pi-switch/internal/usecase/analytics"
)

func openRepositoryDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "requests.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func insertRepositoryFact(t *testing.T, db *sql.DB, ts, model string, success any, prompt any) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO requests(ts,model,success,prompt_tokens) VALUES(?,?,?,?)`, ts, model, success, prompt); err != nil {
		t.Fatal(err)
	}
}

func TestRepositoryForEachUsesMillisecondRightOpenWindowAndPreservesNulls(t *testing.T) {
	db := openRepositoryDB(t)
	center := time.Date(2026, 9, 10, 12, 0, 0, 0, time.UTC)
	inside := center.Add(250 * time.Millisecond)
	insertRepositoryFact(t, db, inside.Format(time.RFC3339Nano), "inside", 1, 10)
	insertRepositoryFact(t, db, center.Add(500*time.Millisecond).Format(time.RFC3339Nano), "edge", 1, nil)

	var got []analytics.RequestFact
	err := New(db).ForEachFact(context.Background(), &analytics.Window{From: center.UnixMilli(), To: center.Add(500 * time.Millisecond).UnixMilli()}, analytics.OldestFirst, func(fact analytics.RequestFact) error {
		got = append(got, fact)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Model == nil || *got[0].Model != "inside" || got[0].PromptTokens == nil || *got[0].PromptTokens != 10 {
		t.Fatalf("window facts = %+v", got)
	}
	if got[0].CompletionTokens != nil || got[0].Cost != nil || got[0].ConversationID != nil {
		t.Fatalf("unknown facts became known: %+v", got[0])
	}
}

func TestRepositoryForEachAggregationFactPreservesNulls(t *testing.T) {
	db := openRepositoryDB(t)
	if _, err := db.Exec(`INSERT INTO requests(ts,provider,model,success,prompt_tokens,cached_tokens,cost,conversation_id,latency_ms) VALUES(?,?,?,?,?,?,?,?,?)`,
		"2026-09-10T12:00:00Z", "supplier", "model", 1, 10, 0, 0.25, "conversation", 12); err != nil {
		t.Fatal(err)
	}

	var got []analytics.AggregationFact
	err := New(db).ForEachAggregationFact(context.Background(), nil, analytics.NewestFirst, func(fact analytics.AggregationFact) error {
		got = append(got, fact)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("facts = %+v", got)
	}
	fact := got[0]
	if !fact.TSKnown || fact.TS != "2026-09-10T12:00:00Z" || fact.Provider != "supplier" || fact.Model != "model" || !fact.SuccessKnown || !fact.Success {
		t.Fatalf("known aggregation fields = %+v", fact)
	}
	if !fact.PromptTokensKnown || fact.PromptTokens != 10 || !fact.CachedKnown || fact.CachedTokens != 0 || !fact.CostKnown || fact.Cost != 0.25 || !fact.LatencyKnown || fact.LatencyMs != 12 {
		t.Fatalf("numeric aggregation fields = %+v", fact)
	}
	if fact.CompletionKnown || fact.CompletionTokens != 0 || fact.ReasoningKnown || fact.ReasoningTokens != 0 {
		t.Fatalf("nullable token fields = %+v", fact)
	}
	if fact.ConversationID != "conversation" || fact.ConversationName != "" {
		t.Fatalf("conversation fields = %+v", fact)
	}
}

func TestRepositoryPageFactsIsNewestFirstAndStableByID(t *testing.T) {
	db := openRepositoryDB(t)
	insertRepositoryFact(t, db, "2026-09-10T12:00:00Z", "first", 1, 1)
	insertRepositoryFact(t, db, "2026-09-10T12:01:00Z", "second", 1, 2)

	first, err := New(db).PageFacts(context.Background(), nil, 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	second, err := New(db).PageFacts(context.Background(), nil, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 1 || len(second) != 1 || first[0].Model == nil || *first[0].Model != "second" || second[0].Model == nil || *second[0].Model != "first" {
		t.Fatalf("pages = %+v / %+v", first, second)
	}
}

func TestRepositoryPageFactsExtremeValues(t *testing.T) {
	db := openRepositoryDB(t)
	insertRepositoryFact(t, db, "2026-09-10T12:00:00Z", "only", 1, 1)
	maxInt := int(^uint(0) >> 1)
	for _, tc := range []struct {
		name        string
		page, limit int
		wantRows    int
	}{
		{name: "page beyond total", page: 1, limit: 50, wantRows: 0},
		{name: "maximum page", page: maxInt, limit: 1, wantRows: 0},
		{name: "maximum limit", page: 0, limit: maxInt, wantRows: 1},
		{name: "maximum page and limit", page: maxInt, limit: maxInt, wantRows: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := New(db).PageFacts(context.Background(), nil, tc.page, tc.limit)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != tc.wantRows {
				t.Fatalf("rows=%d, want %d", len(got), tc.wantRows)
			}
		})
	}
}

func TestRepositorySummaryAllTimePreservesNullableAndOrderedFacts(t *testing.T) {
	db := openRepositoryDB(t)
	rows := []struct {
		success    any
		prompt     any
		completion any
		cached     any
		cost       any
	}{
		{1, 10, 5, 2, 0.25},
		{1, 20, nil, 4, 9.0},
		{0, 99, 99, 99, 99.0},
		{nil, 11, 11, 11, 11.0},
		{1, 0, 0, nil, nil},
		{1, 1, 1, 1, 10000000000000000.0},
		{1, 2, 2, 2, -10000000000000000.0},
		{1, 3, 3, 3, 1.0},
	}
	for _, row := range rows {
		if _, err := db.Exec(`INSERT INTO requests(success,prompt_tokens,completion_tokens,cached_tokens,cost) VALUES(?,?,?,?,?)`,
			row.success, row.prompt, row.completion, row.cached, row.cost); err != nil {
			t.Fatal(err)
		}
	}
	got, ok, err := New(db).SummaryAllTime(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatal("summary did not use the SQL aggregation")
	}
	if got.Requests != 6 || got.PromptTokens != 16 || got.CompletionTokens != 11 || got.CachedTokens != 8 {
		t.Fatalf("summary counters = %+v", got)
	}
	if got.Cost == nil || *got.Cost != 1 {
		t.Fatalf("ordered cost = %v, want 1", got.Cost)
	}

	emptyDB := openRepositoryDB(t)
	if _, err := emptyDB.Exec(`INSERT INTO requests(success,prompt_tokens,completion_tokens,cost) VALUES(1,4,5,NULL)`); err != nil {
		t.Fatal(err)
	}
	noCost, ok, err := New(emptyDB).SummaryAllTime(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatal("summary did not use the SQL aggregation")
	}
	if noCost.Requests != 1 || noCost.PromptTokens != 4 || noCost.CompletionTokens != 5 || noCost.Cost != nil {
		t.Fatalf("summary without cost = %+v", noCost)
	}
}

func TestRepositorySummaryAllTimeChecksContextAndDatabase(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	db := openRepositoryDB(t)
	if _, _, err := New(db).SummaryAllTime(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled summary error = %v", err)
	}
	if _, _, err := (Repository{}).SummaryAllTime(context.Background()); err == nil || err.Error() != "stats database is nil" {
		t.Fatalf("nil database error = %v", err)
	}
}

func TestRepositorySummaryAllTimeFallsBackForIncompatibleStorage(t *testing.T) {
	for _, tc := range []struct {
		name   string
		column string
		value  any
	}{
		{name: "text cost", column: "cost", value: "not-a-number"},
		{name: "fractional prompt", column: "prompt_tokens", value: 1.5},
		{name: "blob completion", column: "completion_tokens", value: []byte{1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := openRepositoryDB(t)
			if _, err := db.Exec(`INSERT INTO requests(success,prompt_tokens,completion_tokens,cached_tokens,cost) VALUES(1,1,1,1,1)`); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(`UPDATE requests SET `+tc.column+`=?`, tc.value); err != nil {
				t.Fatal(err)
			}
			_, ok, err := New(db).SummaryAllTime(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if ok {
				t.Fatal("incompatible storage was reported as handled")
			}
		})
	}
}

func TestRepositoryWindowQueryUsesTimestampIndex(t *testing.T) {
	db := openRepositoryDB(t)
	query := "SELECT " + requestFactsColumns + " FROM requests WHERE " + timestampEpochMillisSQL + " >= ? AND " + timestampEpochMillisSQL + " < ? ORDER BY id DESC"
	rows, err := db.Query("EXPLAIN QUERY PLAN "+query, int64(0), int64(1))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(detail, "idx_requests_ts_epoch_ms") {
			return
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	t.Fatal("timestamp window query plan did not use idx_requests_ts_epoch_ms")
}

func TestRepositoryQueriesStopOnCancellation(t *testing.T) {
	db := openRepositoryDB(t)
	insertRepositoryFact(t, db, "2026-09-10T12:00:00Z", "cancelled", 1, 1)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := New(db).ForEachFact(ctx, nil, analytics.NewestFirst, func(analytics.RequestFact) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("ForEachFact error = %v, want context.Canceled", err)
	}
	if _, err := New(db).PageFacts(ctx, nil, 0, 1); !errors.Is(err, context.Canceled) {
		t.Fatalf("PageFacts error = %v, want context.Canceled", err)
	}
}

func TestRepositoryScopedAggregationProjectsTheFoldedFacts(t *testing.T) {
	db := openRepositoryDB(t)
	if _, err := db.Exec(`INSERT INTO requests(ts,provider,model,success,prompt_tokens,completion_tokens,cached_tokens,reasoning_tokens,cost,conversation_id,conversation_name,latency_ms) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		"2026-09-10T12:00:00Z", "supplier", "model", 1, 10, 5, 2, 1, 0.25, "conversation", "named", 12); err != nil {
		t.Fatal(err)
	}
	var full []analytics.AggregationFact
	if err := New(db).ForEachAggregationFact(context.Background(), nil, analytics.NewestFirst, func(fact analytics.AggregationFact) error {
		full = append(full, fact)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		scope analytics.AggregationScope
		match func(analytics.AggregationFact) bool
	}{
		{"usage", analytics.AggregationUsageOnly, func(f analytics.AggregationFact) bool {
			return f.Provider == "supplier" && f.Model == "model" && f.SuccessKnown && f.Success &&
				f.PromptTokensKnown && f.PromptTokens == 10 && f.CompletionKnown && f.CompletionTokens == 5 &&
				f.CachedKnown && f.CachedTokens == 2 && f.ReasoningKnown && f.ReasoningTokens == 1 &&
				f.CostKnown && f.Cost == 0.25 && f.LatencyKnown && f.LatencyMs == 12
		}},
		{"summary", analytics.AggregationSummaryOnly, func(f analytics.AggregationFact) bool {
			return f.SuccessKnown && f.Success && f.PromptTokensKnown && f.PromptTokens == 10 &&
				f.CompletionKnown && f.CompletionTokens == 5 && f.CachedKnown && f.CachedTokens == 2 &&
				f.CostKnown && f.Cost == 0.25
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []analytics.AggregationFact
			if err := New(db).ForEachAggregationFactScope(context.Background(), nil, analytics.NewestFirst, tc.scope, func(fact analytics.AggregationFact) error {
				got = append(got, fact)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if len(got) != 1 || !tc.match(got[0]) {
				t.Fatalf("scoped facts = %+v", got)
			}
		})
	}
}
