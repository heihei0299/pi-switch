package analytics

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/heihei0299/pi-switch/internal/domain/conversation"
)

type factMemory []RequestFact

func (rows factMemory) ForEachFact(ctx context.Context, window *Window, order Order, visit func(RequestFact) error) error {
	for _, row := range rows.selected(window, order) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := visit(row); err != nil {
			return err
		}
	}
	return nil
}

func (rows factMemory) PageFacts(ctx context.Context, window *Window, page, limit int) ([]RequestFact, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if page < 0 {
		page = 0
	}
	if limit <= 0 {
		limit = 50
	}
	selected := rows.selected(window, NewestFirst)
	return pageItems(selected, page, limit), nil
}

func (rows factMemory) selected(window *Window, order Order) []RequestFact {
	selected := make([]RequestFact, 0, len(rows))
	for _, row := range rows {
		if window != nil {
			if row.TS == nil {
				continue
			}
			timestamp, err := parseTimestamp(*row.TS)
			if err != nil || timestamp.UnixMilli() < window.From || timestamp.UnixMilli() >= window.To {
				continue
			}
		}
		selected = append(selected, row)
	}
	sort.SliceStable(selected, func(i, j int) bool {
		if order == OldestFirst {
			return selected[i].ID < selected[j].ID
		}
		return selected[i].ID > selected[j].ID
	})
	return selected
}

type countedFactRepository struct {
	rows      factMemory
	forEach   int
	pageFacts int
}

type scopedFactRepository struct {
	rows   factMemory
	scopes []AggregationScope
}

type allTimeSummaryMemory struct {
	factMemory
	allTimeCalls int
}

func (r *allTimeSummaryMemory) SummaryAllTime(ctx context.Context) (Summary, bool, error) {
	if err := ctx.Err(); err != nil {
		return Summary{}, false, err
	}
	r.allTimeCalls++
	return Summary{Requests: 7, PromptTokens: 8, CompletionTokens: 9, CachedTokens: 10}, true, nil
}

func (r *scopedFactRepository) ForEachFact(ctx context.Context, window *Window, order Order, visit func(RequestFact) error) error {
	return r.rows.ForEachFact(ctx, window, order, visit)
}

func (r *scopedFactRepository) PageFacts(ctx context.Context, window *Window, page, limit int) ([]RequestFact, error) {
	return r.rows.PageFacts(ctx, window, page, limit)
}

func (r *scopedFactRepository) ForEachAggregationFactScope(ctx context.Context, window *Window, order Order, scope AggregationScope, visit func(AggregationFact) error) error {
	r.scopes = append(r.scopes, scope)
	return r.rows.forEachAggregation(ctx, window, order, visit)
}

func (r factMemory) forEachAggregation(ctx context.Context, window *Window, order Order, visit func(AggregationFact) error) error {
	return r.ForEachFact(ctx, window, order, func(fact RequestFact) error {
		return visit(aggregationFact(fact))
	})
}

func (r *countedFactRepository) ForEachFact(ctx context.Context, window *Window, order Order, visit func(RequestFact) error) error {
	r.forEach++
	return r.rows.ForEachFact(ctx, window, order, visit)
}

func (r *countedFactRepository) PageFacts(ctx context.Context, window *Window, page, limit int) ([]RequestFact, error) {
	r.pageFacts++
	return r.rows.PageFacts(ctx, window, page, limit)
}

func ptr[T any](value T) *T { return &value }

func TestStatsServiceUsesWindowAndPreservesNullableFacts(t *testing.T) {
	center := time.Date(2026, 9, 10, 12, 0, 0, 0, time.UTC)
	rows := factMemory{
		{ID: 1, TS: ptr(center.Format(time.RFC3339)), Provider: ptr("p"), Model: ptr("m"), Success: ptr(true), PromptTokens: ptr(int64(10)), CompletionTokens: ptr(int64(5)), CachedTokens: ptr(int64(2)), Cost: ptr(0.25), ConversationID: ptr("c1"), ConversationName: ptr("named"), LatencyMs: ptr(int64(12))},
		{ID: 2, TS: ptr(center.Add(-48 * time.Hour).Format(time.RFC3339)), Provider: ptr("old"), Model: ptr("old-model"), Success: ptr(true), PromptTokens: ptr(int64(99)), CompletionTokens: ptr(int64(1)), CachedTokens: ptr(int64(0)), Cost: ptr(9.0), ConversationID: ptr("old"), LatencyMs: ptr(int64(99))},
		{ID: 3, TS: ptr(center.Add(time.Minute).Format(time.RFC3339)), Provider: ptr("failed"), Model: ptr("m"), Success: ptr(false), CompletionTokens: ptr(int64(3)), Cost: ptr(3.0), ConversationID: ptr("c2")},
	}
	service := NewService(rows, conversation.SourceProxy, nil)
	response, err := service.Stats(&Window{From: center.Add(-time.Hour).UnixMilli(), To: center.Add(time.Hour).UnixMilli()}, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	if response.TotalRequests != 2 || response.OKRequests != 1 || response.FailedRequests != 1 {
		t.Fatalf("unexpected totals: %+v", response)
	}
	if response.TotalCost == nil || *response.TotalCost != 0.25 || response.CostUnknown != 0 {
		t.Fatalf("unexpected cost aggregation: total=%v unknown=%d", response.TotalCost, response.CostUnknown)
	}
	if len(response.RecentRequests) != 2 || response.RecentRequests[0].PromptTokens != nil {
		t.Fatalf("nullable request facts were fabricated: %+v", response.RecentRequests)
	}
	if len(response.ByConversation) != 2 || response.ByConversation[0].ConversationID != "c2" {
		t.Fatalf("unexpected conversations: %+v", response.ByConversation)
	}
}

func TestStatsAggregationKeepsInterleavedProviderAndModelTotals(t *testing.T) {
	rows := factMemory{
		{ID: 1, Provider: ptr("alpha"), Model: ptr("x"), Success: ptr(true), PromptTokens: ptr(int64(10)), CompletionTokens: ptr(int64(1)), CachedTokens: ptr(int64(2)), Cost: ptr(0.25)},
		{ID: 2, Provider: ptr("beta"), Model: ptr("y"), Success: ptr(true), PromptTokens: ptr(int64(20)), CompletionTokens: ptr(int64(2)), CachedTokens: ptr(int64(4)), Cost: ptr(0.5)},
		{ID: 3, Provider: ptr("alpha"), Model: ptr("y"), Success: ptr(true), PromptTokens: ptr(int64(30)), CompletionTokens: ptr(int64(3)), CachedTokens: ptr(int64(6)), Cost: ptr(0.75)},
		{ID: 4, Provider: ptr("beta"), Model: ptr("x"), Success: ptr(false), PromptTokens: ptr(int64(40)), CompletionTokens: ptr(int64(4)), CachedTokens: ptr(int64(8)), Cost: ptr(1.0)},
	}
	service := NewService(rows, conversation.SourceOff, nil)
	got, err := service.Stats(nil, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	if got.TotalRequests != 4 || got.OKRequests != 3 || got.FailedRequests != 1 ||
		got.TotalTokens["input"] != 60 || got.TotalTokens["output"] != 6 || got.TotalTokens["cached"] != 12 ||
		got.TotalCost == nil || *got.TotalCost != 1.5 {
		t.Fatalf("total stats = %+v", got)
	}
	alpha := got.ByProvider["alpha"]
	if alpha.Total != 2 || alpha.OK != 2 || alpha.Failed != 0 || alpha.PromptTokens != 40 || alpha.OutputTokens != 4 || alpha.CachedTokens != 8 || alpha.Cost == nil || *alpha.Cost != 1.0 {
		t.Errorf("alpha stats = %+v", alpha)
	}
	beta := got.ByProvider["beta"]
	if beta.Total != 2 || beta.OK != 1 || beta.Failed != 1 || beta.PromptTokens != 20 || beta.OutputTokens != 2 || beta.CachedTokens != 4 || beta.Cost == nil || *beta.Cost != 0.5 {
		t.Errorf("beta stats = %+v", beta)
	}
	x := got.ByModel["x"]
	if x.Total != 2 || x.OK != 1 || x.PromptTokens != 10 || x.OutputTokens != 1 || x.CachedTokens != 2 || x.Cost == nil || *x.Cost != 0.25 {
		t.Errorf("model x stats = %+v", x)
	}
	y := got.ByModel["y"]
	if y.Total != 2 || y.OK != 2 || y.PromptTokens != 50 || y.OutputTokens != 5 || y.CachedTokens != 10 || y.Cost == nil || *y.Cost != 1.25 {
		t.Errorf("model y stats = %+v", y)
	}
}

func TestStatsServiceSharesConversationAttributionAcrossEndpoints(t *testing.T) {
	service := NewService(factMemory{{ID: 1, TS: ptr("2026-09-10T12:00:00Z"), Provider: ptr("p"), Model: ptr("m"), Success: ptr(true), PromptTokens: ptr(int64(10)), CompletionTokens: ptr(int64(5))}}, conversation.SourceProxy, nil)
	conversations, total, err := service.Conversations(nil, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(conversations) != 1 || conversations[0].ConversationID != conversation.UnlabeledID {
		t.Fatalf("unexpected conversation endpoint: total=%d values=%+v", total, conversations)
	}
	requests, requestTotal, err := service.ConversationRequests(conversation.UnlabeledID, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	if requestTotal != 1 || len(requests) != 1 || requests[0].ConversationID == nil || *requests[0].ConversationID != conversation.UnlabeledID {
		t.Fatalf("conversation detail did not use same matcher: total=%d values=%+v", requestTotal, requests)
	}
}

func TestStatsAndConversationsReusesAggregationForSameWindow(t *testing.T) {
	base := time.Date(2026, 9, 10, 12, 0, 0, 0, time.UTC)
	repository := &countedFactRepository{rows: factMemory{
		{ID: 1, TS: ptr(base.Format(time.RFC3339)), Success: ptr(true), PromptTokens: ptr(int64(1)), CompletionTokens: ptr(int64(1)), ConversationID: ptr("c1")},
		{ID: 2, TS: ptr(base.Add(time.Minute).Format(time.RFC3339)), Success: ptr(true), PromptTokens: ptr(int64(1)), CompletionTokens: ptr(int64(1)), ConversationID: ptr("c2")},
	}}
	service := NewService(repository, conversation.SourceProxy, nil)
	window := &Window{From: base.UnixMilli(), To: base.Add(time.Hour).UnixMilli()}
	stats, conversations, total, err := service.StatsAndConversations(window, window, 0, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if stats.TotalRequests != 2 || repository.forEach != 1 || repository.pageFacts != 1 {
		t.Fatalf("same-window reads = stats %d, fact scans %d, page reads %d", stats.TotalRequests, repository.forEach, repository.pageFacts)
	}
	if total != 2 || len(conversations) != 1 || conversations[0].ConversationID != "c1" {
		t.Fatalf("conversation page = total %d, values %+v", total, conversations)
	}
}

func TestStatsAndConversationsScansDistinctWindowsSeparately(t *testing.T) {
	base := time.Date(2026, 9, 10, 12, 0, 0, 0, time.UTC)
	repository := &countedFactRepository{rows: factMemory{
		{ID: 1, TS: ptr(base.Format(time.RFC3339)), Success: ptr(true), PromptTokens: ptr(int64(1)), CompletionTokens: ptr(int64(1)), ConversationID: ptr("stats")},
		{ID: 2, TS: ptr(base.Add(24 * time.Hour).Format(time.RFC3339)), Success: ptr(true), PromptTokens: ptr(int64(1)), CompletionTokens: ptr(int64(1)), ConversationID: ptr("conversations")},
	}}
	service := NewService(repository, conversation.SourceProxy, nil)
	statsWindow := &Window{From: base.UnixMilli(), To: base.Add(time.Hour).UnixMilli()}
	conversationWindow := &Window{From: base.Add(24 * time.Hour).UnixMilli(), To: base.Add(25 * time.Hour).UnixMilli()}
	stats, conversations, total, err := service.StatsAndConversations(statsWindow, conversationWindow, 0, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if stats.TotalRequests != 1 || repository.forEach != 2 || repository.pageFacts != 1 {
		t.Fatalf("different-window reads = stats %d, fact scans %d, page reads %d", stats.TotalRequests, repository.forEach, repository.pageFacts)
	}
	if total != 1 || len(conversations) != 1 || conversations[0].ConversationID != "conversations" {
		t.Fatalf("conversation page = total %d, values %+v", total, conversations)
	}
}

func TestStatsServicePaginationIsDeterministic(t *testing.T) {
	base := time.Date(2026, 9, 10, 12, 0, 0, 0, time.UTC)
	service := NewService(factMemory{
		{ID: 1, TS: ptr(base.Add(2 * time.Minute).Format(time.RFC3339)), Success: ptr(true)},
		{ID: 2, TS: ptr(base.Add(time.Minute).Format(time.RFC3339)), Success: ptr(true)},
	}, conversation.SourceProxy, nil)
	first, err := service.Stats(nil, 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	second, err := service.Stats(nil, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.RecentRequests) != 1 || len(second.RecentRequests) != 1 || first.RecentRequests[0].TS == nil || second.RecentRequests[0].TS == nil {
		t.Fatalf("unexpected pages: first=%+v second=%+v", first.RecentRequests, second.RecentRequests)
	}
	if *first.RecentRequests[0].TS != base.Add(time.Minute).Format(time.RFC3339) || *second.RecentRequests[0].TS != base.Add(2*time.Minute).Format(time.RFC3339) {
		t.Fatalf("pages are not deterministic by request id: first=%s second=%s", *first.RecentRequests[0].TS, *second.RecentRequests[0].TS)
	}
}

func TestPaginationExtremeValues(t *testing.T) {
	maxInt := int(^uint(0) >> 1)
	rows := factMemory{
		{ID: 1, TS: ptr("2026-09-10T12:00:00Z"), Success: ptr(true), ConversationID: ptr("c")},
		{ID: 2, TS: ptr("2026-09-10T12:01:00Z"), Success: ptr(true), ConversationID: ptr("c")},
		{ID: 3, TS: ptr("2026-09-10T12:02:00Z"), Success: ptr(true), ConversationID: ptr("c")},
	}
	service := NewService(rows, conversation.SourceProxy, nil)

	t.Run("stats normal page and ordering", func(t *testing.T) {
		got, err := service.Stats(nil, 0, 50)
		if err != nil {
			t.Fatal(err)
		}
		if got.TotalRequests != 3 || len(got.RecentRequests) != 3 {
			t.Fatalf("total=%d rows=%d", got.TotalRequests, len(got.RecentRequests))
		}
		for i, want := range []string{"2026-09-10T12:02:00Z", "2026-09-10T12:01:00Z", "2026-09-10T12:00:00Z"} {
			if got.RecentRequests[i].TS == nil || *got.RecentRequests[i].TS != want {
				t.Fatalf("row %d = %+v, want ts %s", i, got.RecentRequests[i], want)
			}
		}
	})

	for _, tc := range []struct {
		name        string
		page, limit int
		wantRows    int
	}{
		{name: "page beyond result total", page: 1, limit: 50, wantRows: 0},
		{name: "maximum page", page: maxInt, limit: 50, wantRows: 0},
		{name: "maximum limit", page: 0, limit: maxInt, wantRows: 3},
		{name: "maximum page and limit", page: maxInt, limit: maxInt, wantRows: 0},
		{name: "negative page", page: -1, limit: 50, wantRows: 3},
		{name: "zero limit defaults", page: 0, limit: 0, wantRows: 3},
		{name: "negative limit defaults", page: 0, limit: -1, wantRows: 3},
	} {
		t.Run("stats/"+tc.name, func(t *testing.T) {
			got, err := service.Stats(nil, tc.page, tc.limit)
			if err != nil {
				t.Fatal(err)
			}
			if got.TotalRequests != 3 || len(got.RecentRequests) != tc.wantRows {
				t.Fatalf("total=%d rows=%d, want total=3 rows=%d", got.TotalRequests, len(got.RecentRequests), tc.wantRows)
			}
		})
	}

	t.Run("nil and empty data", func(t *testing.T) {
		empty := NewService(factMemory(nil), conversation.SourceProxy, nil)
		got, err := empty.Stats(nil, maxInt, maxInt)
		if err != nil {
			t.Fatal(err)
		}
		if got.TotalRequests != 0 || len(got.RecentRequests) != 0 {
			t.Fatalf("stats=%+v", got)
		}
		conversations, total, err := empty.Conversations(nil, maxInt, maxInt)
		if err != nil {
			t.Fatal(err)
		}
		if total != 0 || len(conversations) != 0 {
			t.Fatalf("conversations total=%d rows=%d", total, len(conversations))
		}
		requests, total, err := empty.ConversationRequests("c", maxInt, maxInt)
		if err != nil {
			t.Fatal(err)
		}
		if total != 0 || len(requests) != 0 {
			t.Fatalf("requests total=%d rows=%d", total, len(requests))
		}
	})

	t.Run("conversations and conversation requests", func(t *testing.T) {
		conversations, total, err := service.Conversations(nil, 0, 50)
		if err != nil {
			t.Fatal(err)
		}
		if total != 1 || len(conversations) != 1 || conversations[0].ConversationID != "c" {
			t.Fatalf("conversations total=%d rows=%+v", total, conversations)
		}
		conversations, total, err = service.Conversations(nil, maxInt, maxInt)
		if err != nil {
			t.Fatal(err)
		}
		if total != 1 || len(conversations) != 0 {
			t.Fatalf("extreme conversations total=%d rows=%+v", total, conversations)
		}

		requests, total, err := service.ConversationRequests("c", 0, 50)
		if err != nil {
			t.Fatal(err)
		}
		if total != 3 || len(requests) != 3 || requests[0].TS == nil || *requests[0].TS != "2026-09-10T12:02:00Z" {
			t.Fatalf("requests total=%d rows=%+v", total, requests)
		}
		requests, total, err = service.ConversationRequests("c", maxInt, maxInt)
		if err != nil {
			t.Fatal(err)
		}
		if total != 3 || len(requests) != 0 {
			t.Fatalf("extreme requests total=%d rows=%+v", total, requests)
		}
	})
}

func TestSummaryAggregatesSuccessfulRequests(t *testing.T) {
	center := time.Date(2026, 9, 10, 12, 0, 0, 0, time.UTC)
	service := NewService(factMemory{
		{ID: 1, TS: ptr(center.Format(time.RFC3339)), Success: ptr(true), PromptTokens: ptr(int64(10)), CompletionTokens: ptr(int64(5)), CachedTokens: ptr(int64(2)), Cost: ptr(0.25)},
		{ID: 2, TS: ptr(center.Add(time.Minute).Format(time.RFC3339)), Success: ptr(true)},
		{ID: 3, TS: ptr(center.Add(2 * time.Minute).Format(time.RFC3339)), Success: ptr(false), PromptTokens: ptr(int64(99)), CompletionTokens: ptr(int64(99)), CachedTokens: ptr(int64(99)), Cost: ptr(9.0)},
		{ID: 4, TS: ptr(center.Add(3 * time.Minute).Format(time.RFC3339)), Success: ptr(true), PromptTokens: ptr(int64(50)), Cost: ptr(5.0)},
		{ID: 5, TS: ptr(center.Add(-48 * time.Hour).Format(time.RFC3339)), Success: ptr(true), PromptTokens: ptr(int64(7)), CompletionTokens: ptr(int64(3)), CachedTokens: ptr(int64(1)), Cost: ptr(1.0)},
	}, conversation.SourceOff, nil)
	all, err := service.Summary(nil)
	if err != nil {
		t.Fatal(err)
	}
	if all.Requests != 4 || all.PromptTokens != 17 || all.CompletionTokens != 8 || all.CachedTokens != 3 || all.Cost == nil || *all.Cost != 1.25 {
		t.Fatalf("all-time summary = %+v", all)
	}
	windowed, err := service.Summary(&Window{From: center.Add(-time.Hour).UnixMilli(), To: center.Add(time.Hour).UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	if windowed.Requests != 3 || windowed.PromptTokens != 10 || windowed.Cost == nil || *windowed.Cost != 0.25 {
		t.Fatalf("windowed summary = %+v", windowed)
	}
}

func TestSummaryUsesAllTimeRepositoryOnlyWithoutWindow(t *testing.T) {
	center := time.Date(2026, 9, 10, 12, 0, 0, 0, time.UTC)
	repository := &allTimeSummaryMemory{factMemory: factMemory{
		{ID: 1, TS: ptr(center.Format(time.RFC3339)), Success: ptr(true), PromptTokens: ptr(int64(10)), CompletionTokens: ptr(int64(5))},
	}}
	service := NewService(repository, conversation.SourceOff, nil)
	all, err := service.Summary(nil)
	if err != nil {
		t.Fatal(err)
	}
	if all.Requests != 7 || all.PromptTokens != 8 || all.CompletionTokens != 9 || all.CachedTokens != 10 || repository.allTimeCalls != 1 {
		t.Fatalf("all-time summary = %+v, calls = %d", all, repository.allTimeCalls)
	}
	windowed, err := service.Summary(&Window{From: center.Add(-time.Hour).UnixMilli(), To: center.Add(time.Hour).UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	if windowed.Requests != 1 || windowed.PromptTokens != 10 || repository.allTimeCalls != 1 {
		t.Fatalf("windowed summary = %+v, all-time calls = %d", windowed, repository.allTimeCalls)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := service.SummaryContext(ctx, nil); !errors.Is(err, context.Canceled) || repository.allTimeCalls != 1 {
		t.Fatalf("cancelled summary error = %v, calls = %d", err, repository.allTimeCalls)
	}
}

func TestExportRequestsPreservesAliasesUnknownsAndOrder(t *testing.T) {
	service := NewService(factMemory{
		{ID: 1, TS: ptr("2026-09-10T12:00:00Z"), Provider: ptr("supplier"), Model: ptr("known"), Success: ptr(true), PromptTokens: ptr(int64(10)), CompletionTokens: ptr(int64(5)), CachedTokens: ptr(int64(2)), Cost: ptr(0.25), LatencyMs: ptr(int64(12))},
		{ID: 2, TS: ptr("2026-09-10T12:01:00Z"), Provider: ptr("supplier"), Model: ptr("unknown"), Success: ptr(false), Status: ptr(int64(502)), Error: ptr("upstream failed"), UpstreamURL: ptr("https://supplier.example/v1")},
	}, conversation.SourceSessionScan, []conversation.Candidate{{ID: "session", Model: "known", LastActiveAt: time.Date(2026, 9, 10, 12, 0, 0, 0, time.UTC)}})

	var jsonOutput bytes.Buffer
	if err := service.ExportRequests(&jsonOutput, "json"); err != nil {
		t.Fatal(err)
	}
	var requests []map[string]any
	if err := json.Unmarshal(jsonOutput.Bytes(), &requests); err != nil {
		t.Fatalf("exported JSON %q: %v", jsonOutput.String(), err)
	}
	if len(requests) != 2 || requests[0]["model"] != "known" || requests[1]["model"] != "unknown" {
		t.Fatalf("exported requests/order = %+v", requests)
	}
	if requests[0]["ts"] != "2026-09-10T12:00:00Z" || requests[0]["timestamp"] != requests[0]["ts"] || requests[0]["costTotal"] != 0.25 || requests[0]["cost"] != requests[0]["costTotal"] {
		t.Fatalf("JSON export does not preserve timestamp/cost aliases: %+v", requests[0])
	}
	if requests[0]["conversationId"] != nil {
		t.Fatalf("JSON export inferred a session attribution: %+v", requests[0])
	}
	if requests[1]["prompt_tokens"] != nil || requests[1]["cachedTokens"] != nil || requests[1]["cost"] != nil || requests[1]["ok"] != false || requests[1]["status"] != float64(502) || requests[1]["error"] != "upstream failed" || requests[1]["upstreamUrl"] != "https://supplier.example/v1" {
		t.Fatalf("JSON export fabricated unknowns or dropped failure aliases: %+v", requests[1])
	}

	var csvOutput bytes.Buffer
	if err := service.ExportRequests(&csvOutput, "csv"); err != nil {
		t.Fatal(err)
	}
	records, err := csv.NewReader(strings.NewReader(csvOutput.String())).ReadAll()
	if err != nil || len(records) != 3 {
		t.Fatalf("exported CSV records=%v, err=%v", records, err)
	}
	wantHeader := "timestamp,ok,provider,model,status,latency_ms,error,retry,skipped,converted,upstream_url,promptTokens,completionTokens,cachedTokens,reasoningTokens,conversationId,conversationName,costTotal,cost,cached_tokens,reasoning_tokens"
	if strings.Join(records[0], ",") != wantHeader {
		t.Fatalf("CSV header = %q, want %q", strings.Join(records[0], ","), wantHeader)
	}
	if records[1][3] != "known" || records[2][3] != "unknown" || records[2][11] != "" || records[2][18] != "" || records[2][4] != "502" || records[2][6] != "upstream failed" {
		t.Fatalf("CSV order/nullability/failure facts = %v", records)
	}
	if err := service.ExportRequests(&bytes.Buffer{}, "xml"); err == nil {
		t.Fatal("unsupported export format was accepted")
	}
}

func TestExportRequestsJSONStreamsRowsWithoutLargeWrites(t *testing.T) {
	const rows = 10_000
	facts := make(factMemory, rows)
	for i := range facts {
		facts[i] = RequestFact{ID: int64(i + 1), TS: ptr("2026-09-10T12:00:00Z"), Provider: ptr("supplier"), Model: ptr("model"), Success: ptr(true)}
	}
	service := NewService(facts, conversation.SourceOff, nil)
	writer := &maxWriteSizeWriter{max: 2048}
	if err := service.ExportRequestsContext(context.Background(), writer, "json"); err != nil {
		t.Fatal(err)
	}
	if writer.writes < rows {
		t.Fatalf("stream writes = %d, want at least one write per row", writer.writes)
	}
	if writer.maxSeen > writer.max {
		t.Fatalf("largest stream write = %d, want <= %d", writer.maxSeen, writer.max)
	}
}

func TestExportRequestsContextStopsWhenWriterCancelsRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	writer := cancelOnFirstWrite{cancel: cancel}
	service := NewService(factMemory{
		{ID: 1, TS: ptr("2026-09-10T12:00:00Z"), Success: ptr(true)},
		{ID: 2, TS: ptr("2026-09-10T12:01:00Z"), Success: ptr(true)},
	}, conversation.SourceOff, nil)
	if err := service.ExportRequestsContext(ctx, &writer, "json"); !errors.Is(err, context.Canceled) {
		t.Fatalf("export error = %v, want context.Canceled", err)
	}
}

type maxWriteSizeWriter struct {
	max     int
	maxSeen int
	writes  int
}

func (w *maxWriteSizeWriter) Write(p []byte) (int, error) {
	w.writes++
	if len(p) > w.maxSeen {
		w.maxSeen = len(p)
	}
	if len(p) > w.max {
		return 0, fmt.Errorf("write size %d exceeds %d", len(p), w.max)
	}
	return len(p), nil
}

type cancelOnFirstWrite struct {
	cancel context.CancelFunc
	once   bool
}

func (w *cancelOnFirstWrite) Write(p []byte) (int, error) {
	if !w.once {
		w.once = true
		w.cancel()
	}
	return len(p), nil
}

func TestServiceReturnsRepositoryErrors(t *testing.T) {
	service := NewService(failingRepository{err: fmt.Errorf("read failed")}, conversation.SourceOff, nil)
	if _, err := service.Summary(nil); err == nil || err.Error() != "read failed" {
		t.Fatalf("repository error = %v", err)
	}
}

type failingRepository struct{ err error }

func (r failingRepository) ForEachFact(context.Context, *Window, Order, func(RequestFact) error) error {
	return r.err
}
func (r failingRepository) PageFacts(context.Context, *Window, int, int) ([]RequestFact, error) {
	return nil, r.err
}

func TestContextQueriesMatchLegacyResults(t *testing.T) {
	rows := factMemory{
		{ID: 1, TS: ptr("2026-09-10T12:00:00Z"), Provider: ptr("p"), Model: ptr("m"), Success: ptr(true), PromptTokens: ptr(int64(10)), CompletionTokens: ptr(int64(5)), CachedTokens: ptr(int64(2)), Cost: ptr(0.25), ConversationID: ptr("c")},
		{ID: 2, TS: ptr("2026-09-10T12:01:00Z"), Provider: ptr("p"), Model: ptr("m"), Success: ptr(false), Status: ptr(int64(502))},
	}
	service := NewService(rows, conversation.SourceProxy, nil)
	legacy, err := service.Stats(nil, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	withContext, err := service.StatsContext(context.Background(), nil, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(legacy, withContext) {
		t.Fatalf("context stats changed result:\nlegacy=%+v\ncontext=%+v", legacy, withContext)
	}
}

func TestContextQueryStopsOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	service := NewService(factMemory{{ID: 1, Success: ptr(true)}}, conversation.SourceOff, nil)
	if _, err := service.StatsContext(ctx, nil, 0, 50); !errors.Is(err, context.Canceled) {
		t.Fatalf("StatsContext error = %v, want context.Canceled", err)
	}
	if _, err := service.SummaryContext(ctx, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("SummaryContext error = %v, want context.Canceled", err)
	}
}

func TestServiceSelectsTheNarrowestAggregationScope(t *testing.T) {
	rows := factMemory{{ID: 1, TS: ptr("2026-09-10T12:00:00Z"), Provider: ptr("p"), Model: ptr("m"), Success: ptr(true), PromptTokens: ptr(int64(10)), CompletionTokens: ptr(int64(5)), Cost: ptr(0.25)}}
	for _, tc := range []struct {
		name   string
		source conversation.Source
		run    func(Service) error
		want   AggregationScope
	}{
		{"summary", conversation.SourceSessionScan, func(s Service) error { _, err := s.Summary(nil); return err }, AggregationSummaryOnly},
		{"stats source off", conversation.SourceOff, func(s Service) error { _, err := s.Stats(nil, 0, 50); return err }, AggregationUsageOnly},
		{"stats source scan", conversation.SourceSessionScan, func(s Service) error { _, err := s.Stats(nil, 0, 50); return err }, AggregationFull},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repository := &scopedFactRepository{rows: rows}
			if err := tc.run(NewService(repository, tc.source, nil)); err != nil {
				t.Fatal(err)
			}
			if len(repository.scopes) == 0 || repository.scopes[0] != tc.want {
				t.Fatalf("aggregation scopes = %v, want first %v", repository.scopes, tc.want)
			}
		})
	}
}
