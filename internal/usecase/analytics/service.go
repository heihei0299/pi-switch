package analytics

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/heihei0299/pi-switch/internal/domain/conversation"
)

// Window is an inclusive/exclusive epoch-millisecond range.
type Window struct {
	From int64
	To   int64
}

type Order uint8

const (
	OldestFirst Order = iota
	NewestFirst
)

type Repository interface {
	ForEachFact(context.Context, *Window, Order, func(RequestFact) error) error
	PageFacts(context.Context, *Window, int, int) ([]RequestFact, error)
}

// AggregationFact contains only the fields needed while folding stats and
// conversation aggregates. Value fields avoid per-row pointer allocations on
// the hot analytics path while their Known flags preserve SQL nullability.
type AggregationFact struct {
	TS                string
	TSKnown           bool
	Provider          string
	Model             string
	Success           bool
	SuccessKnown      bool
	PromptTokens      int64
	PromptTokensKnown bool
	CompletionTokens  int64
	CompletionKnown   bool
	CachedTokens      int64
	CachedKnown       bool
	ReasoningTokens   int64
	ReasoningKnown    bool
	Cost              float64
	CostKnown         bool
	ConversationID    string
	ConversationName  string
	LatencyMs         int64
	LatencyKnown      bool
}

// AggregationRepository is an optional optimized read path. Repositories that
// do not implement it use the nullable RequestFact path without changing
// results.
type AggregationRepository interface {
	ForEachAggregationFact(context.Context, *Window, Order, func(AggregationFact) error) error
}

// AggregationScope names the fields a caller folds. Repositories may use it
// to project away columns the fold never reads; the full scope is the
// compatibility path for repositories that do not implement the scoped port.
type AggregationScope uint8

const (
	AggregationFull AggregationScope = iota
	AggregationUsageOnly
	AggregationSummaryOnly
)

// ScopedAggregationRepository is an optional projection-aware read path.
type ScopedAggregationRepository interface {
	ForEachAggregationFactScope(context.Context, *Window, Order, AggregationScope, func(AggregationFact) error) error
}

// AllTimeSummaryRepository folds the unwindowed summary without streaming one
// row per request. ok false requests the generic row-fold fallback.
type AllTimeSummaryRepository interface {
	SummaryAllTime(context.Context) (summary Summary, ok bool, err error)
}

type Service struct {
	repository Repository
	Source     conversation.Source
	candidates []conversation.Candidate
}

func NewService(repository Repository, source conversation.Source, candidates []conversation.Candidate) Service {
	return Service{repository: repository, Source: source, candidates: candidates}
}

// Summary is the compact aggregate behind the TUI status line: successful
// requests and their token/cost totals. It is deliberately smaller than
// StatsResponse — the TUI shows numbers, not per-provider attribution.
type Summary struct {
	Requests         int      `json:"requests"`
	PromptTokens     int64    `json:"promptTokens"`
	CompletionTokens int64    `json:"completionTokens"`
	CachedTokens     int64    `json:"cachedTokens"`
	Cost             *float64 `json:"cost"`
}

// Summary aggregates successful requests in window (nil means all time). It uses
// the same countable() rule as Stats: only requests with both prompt and
// completion usage contribute tokens/cost, so a partial usage fact is never
// summed into a total. Requests counts every successful row.
func (s Service) Summary(window *Window) (Summary, error) {
	return s.SummaryContext(context.Background(), window)
}

func (s Service) SummaryContext(ctx context.Context, window *Window) (Summary, error) {
	if window == nil {
		if repository, ok := s.repository.(AllTimeSummaryRepository); ok {
			if summary, handled, err := repository.SummaryAllTime(ctx); err != nil || handled {
				return summary, err
			}
		}
	}
	var out Summary
	err := s.forEachAggregationFactScope(ctx, window, OldestFirst, AggregationSummaryOnly, func(fact AggregationFact) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !fact.SuccessKnown || !fact.Success {
			return nil
		}
		out.Requests++
		if fact.countable() {
			out.PromptTokens += fact.PromptTokens
			out.CompletionTokens += fact.CompletionTokens
			if fact.CachedKnown {
				out.CachedTokens += fact.CachedTokens
			}
			if fact.CostKnown {
				out.Cost = addCost(out.Cost, fact.Cost)
			}
		}
		return nil
	})
	if err != nil {
		return Summary{}, err
	}
	return out, nil
}

// RequestFact keeps database nullability until the DTO boundary. In
// particular, missing token facts are not silently converted to zero.
type RequestFact struct {
	ID               int64
	TS               *string
	Provider         *string
	Model            *string
	Success          *bool
	Status           *int64
	Error            *string
	UpstreamURL      *string
	PromptTokens     *int64
	CompletionTokens *int64
	CachedTokens     *int64
	ReasoningTokens  *int64
	Cost             *float64
	ConversationID   *string
	ConversationName *string
	LatencyMs        *int64
}

func aggregationFact(f RequestFact) AggregationFact {
	out := AggregationFact{}
	if f.TS != nil {
		out.TS, out.TSKnown = *f.TS, true
	}
	if f.Provider != nil {
		out.Provider = *f.Provider
	}
	if f.Model != nil {
		out.Model = *f.Model
	}
	if f.Success != nil {
		out.Success, out.SuccessKnown = *f.Success, true
	}
	if f.PromptTokens != nil {
		out.PromptTokens, out.PromptTokensKnown = *f.PromptTokens, true
	}
	if f.CompletionTokens != nil {
		out.CompletionTokens, out.CompletionKnown = *f.CompletionTokens, true
	}
	if f.CachedTokens != nil {
		out.CachedTokens, out.CachedKnown = *f.CachedTokens, true
	}
	if f.ReasoningTokens != nil {
		out.ReasoningTokens, out.ReasoningKnown = *f.ReasoningTokens, true
	}
	if f.Cost != nil {
		out.Cost, out.CostKnown = *f.Cost, true
	}
	if f.ConversationID != nil {
		out.ConversationID = *f.ConversationID
	}
	if f.ConversationName != nil {
		out.ConversationName = *f.ConversationName
	}
	if f.LatencyMs != nil {
		out.LatencyMs, out.LatencyKnown = *f.LatencyMs, true
	}
	return out
}

func (f AggregationFact) countable() bool {
	return f.SuccessKnown && f.Success && f.PromptTokensKnown && f.CompletionKnown
}

type ProviderStat struct {
	cacheInput   int64
	Total        int      `json:"total"`
	OK           int      `json:"ok"`
	Failed       int      `json:"failed"`
	PromptTokens int64    `json:"promptTokens"`
	OutputTokens int64    `json:"outputTokens"`
	CachedTokens int64    `json:"cachedTokens"`
	Reasoning    int64    `json:"reasoningTokens"`
	Cost         *float64 `json:"cost"`
	CacheRate    string   `json:"cacheRate"`
}

type ModelStat struct {
	cacheInput   int64
	Total        int      `json:"total"`
	OK           int      `json:"ok"`
	PromptTokens int64    `json:"promptTokens"`
	OutputTokens int64    `json:"outputTokens"`
	CachedTokens int64    `json:"cachedTokens"`
	Reasoning    int64    `json:"reasoningTokens"`
	Cost         *float64 `json:"cost"`
	CacheRate    string   `json:"cacheRate"`
}

type ConversationSummary struct {
	ConversationID string   `json:"conversationId"`
	Name           *string  `json:"name"`
	Requests       int      `json:"requests"`
	InputTokens    int64    `json:"inputTokens"`
	OutputTokens   int64    `json:"outputTokens"`
	CachedTokens   int64    `json:"cachedTokens"`
	Reasoning      int64    `json:"reasoningTokens"`
	CacheRate      string   `json:"cacheRate"`
	LastActive     *string  `json:"lastActive"`
	Cost           *float64 `json:"cost"`
}

type RequestDTO struct {
	TS               *string  `json:"ts"`
	Provider         *string  `json:"provider"`
	Model            *string  `json:"model"`
	OK               *bool    `json:"ok"`
	Status           *int64   `json:"status"`
	Error            *string  `json:"error"`
	UpstreamURL      *string  `json:"upstream_url"`
	PromptTokens     *int64   `json:"promptTokens"`
	CompletionTokens *int64   `json:"completionTokens"`
	CachedTokens     *int64   `json:"cachedTokens"`
	ReasoningTokens  *int64   `json:"reasoningTokens"`
	TotalTokens      *int64   `json:"totalTokens"`
	CacheRate        string   `json:"cacheRate"`
	Cost             *float64 `json:"cost"`
	CostTotal        *float64 `json:"costTotal,omitempty"`
	ConversationID   *string  `json:"conversationId"`
	ConversationName *string  `json:"conversationName"`

	PromptTokensSnake     *int64  `json:"prompt_tokens"`
	CompletionTokensSnake *int64  `json:"completion_tokens"`
	CachedTokensSnake     *int64  `json:"cached_tokens"`
	ReasoningTokensSnake  *int64  `json:"reasoning_tokens"`
	ConversationIDS       *string `json:"conversation_id"`
	ConversationNameS     *string `json:"conversation_name"`
	Success               *bool   `json:"success"`
}

type ConversationRequestDTO struct {
	TS               *string  `json:"ts"`
	Provider         *string  `json:"provider"`
	Model            *string  `json:"model"`
	OK               *bool    `json:"ok"`
	Status           *int64   `json:"status"`
	Error            *string  `json:"error"`
	UpstreamURL      *string  `json:"upstream_url"`
	PromptTokens     *int64   `json:"promptTokens"`
	CompletionTokens *int64   `json:"completionTokens"`
	CachedTokens     *int64   `json:"cachedTokens"`
	ReasoningTokens  *int64   `json:"reasoningTokens"`
	TotalTokens      *int64   `json:"totalTokens"`
	CacheRate        string   `json:"cacheRate"`
	Cost             *float64 `json:"cost"`
	ConversationID   *string  `json:"conversationId"`
	ConversationName *string  `json:"conversationName"`
}

type StatsResponse struct {
	TotalRequests       int                     `json:"totalRequests"`
	OKRequests          int                     `json:"okRequests"`
	FailedRequests      int                     `json:"failedRequests"`
	SuccessRate         string                  `json:"successRate"`
	AvgLatencyMs        int64                   `json:"avgLatencyMs"`
	ByProvider          map[string]ProviderStat `json:"byProvider"`
	ByModel             map[string]ModelStat    `json:"byModel"`
	TotalTokens         map[string]int64        `json:"totalTokens"`
	CacheHitRate        string                  `json:"cacheHitRate"`
	TotalCost           *float64                `json:"totalCost"`
	CostUnknown         int64                   `json:"costUnknown"`
	ByConversation      []ConversationSummary   `json:"byConversation"`
	RecentRequests      []RequestDTO            `json:"recentRequests"`
	RecentRequestTotal  int                     `json:"recentRequestTotal"`
	Rows                []RequestDTO            `json:"rows"`
	RecentRequestTotalS int                     `json:"recent_request_total"`
}

// ExportRequests writes the complete raw request history in chronological order.
// Its JSON aliases and CSV columns preserve the existing logs export contract.
func (s Service) ExportRequests(w io.Writer, format string) error {
	return s.ExportRequestsContext(context.Background(), w, format)
}

func (s Service) ExportRequestsContext(ctx context.Context, w io.Writer, format string) error {
	if w == nil {
		return fmt.Errorf("stats export writer is nil")
	}
	if format != "json" && format != "csv" {
		return fmt.Errorf("unsupported stats export format %q", format)
	}
	if format == "json" {
		started := false
		err := s.forEachFact(ctx, nil, OldestFirst, func(fact RequestFact) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			request := map[string]any{
				"ts": exportValue(fact.TS), "provider": exportValue(fact.Provider), "model": exportValue(fact.Model),
				"success": exportValue(fact.Success), "ok": exportValue(fact.Success),
				"prompt_tokens": exportValue(fact.PromptTokens), "completion_tokens": exportValue(fact.CompletionTokens),
				"cached_tokens": exportValue(fact.CachedTokens), "reasoning_tokens": exportValue(fact.ReasoningTokens),
				"cachedTokens": exportValue(fact.CachedTokens), "reasoningTokens": exportValue(fact.ReasoningTokens),
				"promptTokens": exportValue(fact.PromptTokens), "completionTokens": exportValue(fact.CompletionTokens),
				"cost": exportValue(fact.Cost), "costTotal": exportValue(fact.Cost),
				"conversation_id": exportValue(fact.ConversationID), "conversationId": exportValue(fact.ConversationID),
				"conversation_name": exportValue(fact.ConversationName), "conversationName": exportValue(fact.ConversationName),
				"latency_ms": exportValue(fact.LatencyMs), "status": exportValue(fact.Status), "error": exportValue(fact.Error),
				"upstream_url": exportValue(fact.UpstreamURL), "upstreamUrl": exportValue(fact.UpstreamURL),
			}
			if fact.TS != nil {
				request["timestamp"] = *fact.TS
			}
			encoded, err := json.Marshal(request)
			if err != nil {
				return err
			}
			if !started {
				if _, err := io.WriteString(w, "["); err != nil {
					return err
				}
				started = true
			} else if _, err := io.WriteString(w, ","); err != nil {
				return err
			}
			if _, err := w.Write(encoded); err != nil {
				return err
			}
			return nil
		})
		if err != nil {
			return err
		}
		if !started {
			_, err = io.WriteString(w, "[]\n")
			return err
		}
		_, err = io.WriteString(w, "]\n")
		return err
	}

	csvWriter := csv.NewWriter(w)
	headerWritten := false
	header := []string{"timestamp", "ok", "provider", "model", "status", "latency_ms", "error", "retry", "skipped", "converted", "upstream_url", "promptTokens", "completionTokens", "cachedTokens", "reasoningTokens", "conversationId", "conversationName", "costTotal", "cost", "cached_tokens", "reasoning_tokens"}
	err := s.forEachFact(ctx, nil, OldestFirst, func(fact RequestFact) error {
		if !headerWritten {
			if err := csvWriter.Write(header); err != nil {
				return err
			}
			headerWritten = true
		}
		cost := ""
		if fact.Cost != nil {
			cost = strconv.FormatFloat(*fact.Cost, 'f', -1, 64)
		}
		return csvWriter.Write([]string{
			exportField(fact.TS), exportField(fact.Success), exportField(fact.Provider), exportField(fact.Model),
			exportField(fact.Status), exportField(fact.LatencyMs), exportField(fact.Error), "", "", "",
			exportField(fact.UpstreamURL), exportField(fact.PromptTokens), exportField(fact.CompletionTokens),
			exportField(fact.CachedTokens), exportField(fact.ReasoningTokens), exportField(fact.ConversationID),
			exportField(fact.ConversationName), cost, cost, exportField(fact.CachedTokens), exportField(fact.ReasoningTokens),
		})
	})
	if err == nil && !headerWritten {
		if writeErr := csvWriter.Write(header); writeErr != nil {
			return writeErr
		}
	}
	csvWriter.Flush()
	if err != nil {
		return err
	}
	return csvWriter.Error()
}

func exportValue[T any](value *T) any {
	if value == nil {
		return nil
	}
	return *value
}

func exportField[T any](value *T) string {
	if value == nil {
		return ""
	}
	return fmt.Sprint(*value)
}

func (s Service) Stats(window *Window, page, limit int) (StatsResponse, error) {
	return s.StatsContext(context.Background(), window, page, limit)
}

func (s Service) StatsContext(ctx context.Context, window *Window, page, limit int) (StatsResponse, error) {
	matcher := s.matcher()
	if page < 0 {
		page = 0
	}
	if limit <= 0 {
		limit = 50
	}
	var response StatsResponse
	response.ByProvider = map[string]ProviderStat{}
	response.ByModel = map[string]ModelStat{}
	response.ByConversation = []ConversationSummary{}
	response.RecentRequests = []RequestDTO{}
	response.Rows = []RequestDTO{}
	var totalLatency, latencyCount int64
	var totalInput, totalOutput, totalCached, totalReasoning, cacheInput int64
	var totalCost *float64
	var conversations map[string]*conversationAggregate
	if s.Source != conversation.SourceOff {
		conversations = map[string]*conversationAggregate{}
	}
	activeProvider := ""
	var providerStat ProviderStat
	providerActive := false
	activeModel := ""
	var modelStat ModelStat
	modelActive := false
	factIndex := 0

	scope := AggregationFull
	if s.Source == conversation.SourceOff {
		scope = AggregationUsageOnly
	}
	err := s.forEachAggregationFactScope(ctx, window, NewestFirst, scope, func(fact AggregationFact) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		response.TotalRequests++
		if fact.SuccessKnown && fact.Success {
			response.OKRequests++
		}
		if fact.LatencyKnown {
			totalLatency += fact.LatencyMs
			latencyCount++
		}
		if fact.SuccessKnown && fact.Success && !fact.CostKnown {
			response.CostUnknown++
		}
		countable := fact.countable()
		if countable {
			totalInput += fact.PromptTokens
			totalOutput += fact.CompletionTokens
			if fact.CachedKnown {
				totalCached += fact.CachedTokens
				cacheInput += fact.PromptTokens
			}
			if fact.ReasoningKnown {
				totalReasoning += fact.ReasoningTokens
			}
			if fact.CostKnown {
				totalCost = addCost(totalCost, fact.Cost)
			}
		}

		provider := valueOr(fact.Provider, "unknown")
		if !providerActive || provider != activeProvider {
			if providerActive {
				response.ByProvider[activeProvider] = providerStat
			}
			providerStat = response.ByProvider[provider]
			activeProvider = provider
			providerActive = true
		}
		providerStat.Total++
		if fact.SuccessKnown && fact.Success {
			providerStat.OK++
		} else {
			providerStat.Failed++
		}
		if countable {
			providerStat.PromptTokens += fact.PromptTokens
			providerStat.OutputTokens += fact.CompletionTokens
			if fact.CachedKnown {
				providerStat.CachedTokens += fact.CachedTokens
				providerStat.cacheInput += fact.PromptTokens
			}
			if fact.ReasoningKnown {
				providerStat.Reasoning += fact.ReasoningTokens
			}
			if fact.CostKnown {
				providerStat.Cost = addCost(providerStat.Cost, fact.Cost)
			}
		}

		model := valueOr(fact.Model, "unknown")
		if !modelActive || model != activeModel {
			if modelActive {
				response.ByModel[activeModel] = modelStat
			}
			modelStat = response.ByModel[model]
			activeModel = model
			modelActive = true
		}
		modelStat.Total++
		if fact.SuccessKnown && fact.Success {
			modelStat.OK++
		}
		if countable {
			modelStat.PromptTokens += fact.PromptTokens
			modelStat.OutputTokens += fact.CompletionTokens
			if fact.CachedKnown {
				modelStat.CachedTokens += fact.CachedTokens
				modelStat.cacheInput += fact.PromptTokens
			}
			if fact.ReasoningKnown {
				modelStat.Reasoning += fact.ReasoningTokens
			}
			if fact.CostKnown {
				modelStat.Cost = addCost(modelStat.Cost, fact.Cost)
			}
		}

		var result conversation.MatchResult
		if s.Source != conversation.SourceOff {
			result = s.matchAggregation(matcher, fact)
			aggregateConversation(conversations, fact, result, countable)
		}
		factIndex++
		return nil
	})
	if err != nil {
		return StatsResponse{}, err
	}
	if providerActive {
		response.ByProvider[activeProvider] = providerStat
	}
	if modelActive {
		response.ByModel[activeModel] = modelStat
	}
	if err := ctx.Err(); err != nil {
		return StatsResponse{}, err
	}
	recentFacts, err := s.pageFacts(ctx, window, page, limit)
	if err != nil {
		return StatsResponse{}, err
	}
	for _, fact := range recentFacts {
		var result conversation.MatchResult
		if s.Source != conversation.SourceOff {
			result = s.match(matcher, fact)
		}
		response.RecentRequests = append(response.RecentRequests, requestDTO(fact, result, s.Source))
	}

	for provider, value := range response.ByProvider {
		value.CacheRate = cacheRate(value.cacheInput, value.CachedTokens)
		response.ByProvider[provider] = value
	}
	for model, value := range response.ByModel {
		value.CacheRate = cacheRate(value.cacheInput, value.CachedTokens)
		response.ByModel[model] = value
	}
	if conversations != nil {
		response.ByConversation = conversationSummaries(conversations)
	}
	response.RecentRequestTotal = factIndex
	response.RecentRequestTotalS = factIndex
	response.Rows = response.RecentRequests
	if latencyCount > 0 {
		response.AvgLatencyMs = totalLatency / latencyCount
	}
	response.FailedRequests = response.TotalRequests - response.OKRequests
	response.SuccessRate = "0%"
	if response.TotalRequests > 0 {
		response.SuccessRate = fmt.Sprintf("%.1f%%", float64(response.OKRequests)/float64(response.TotalRequests)*100)
	}
	response.TotalTokens = map[string]int64{
		"input": totalInput, "output": totalOutput, "total": totalInput + totalOutput,
		"cached": totalCached, "reasoning": totalReasoning,
	}
	response.CacheHitRate = cacheRate(cacheInput, totalCached)
	response.TotalCost = totalCost
	return response, nil
}

// StatsAndConversations reuses Stats' conversation aggregation when both views
// request the same window; distinct windows remain independent reads.
func (s Service) StatsAndConversations(statsWindow, conversationWindow *Window, requestPage, conversationPage, limit int) (StatsResponse, []ConversationSummary, int, error) {
	return s.StatsAndConversationsContext(context.Background(), statsWindow, conversationWindow, requestPage, conversationPage, limit)
}

func (s Service) StatsAndConversationsContext(ctx context.Context, statsWindow, conversationWindow *Window, requestPage, conversationPage, limit int) (StatsResponse, []ConversationSummary, int, error) {
	stats, err := s.StatsContext(ctx, statsWindow, requestPage, limit)
	if err != nil {
		return StatsResponse{}, nil, 0, err
	}
	if sameWindow(statsWindow, conversationWindow) {
		return stats, pageItems(stats.ByConversation, conversationPage, limit), len(stats.ByConversation), nil
	}
	conversations, total, err := s.ConversationsContext(ctx, conversationWindow, conversationPage, limit)
	if err != nil {
		return StatsResponse{}, nil, 0, err
	}
	return stats, conversations, total, nil
}

func sameWindow(left, right *Window) bool {
	if left == nil || right == nil {
		return left == right
	}
	return *left == *right
}

func (s Service) Conversations(window *Window, page, limit int) ([]ConversationSummary, int, error) {
	return s.ConversationsContext(context.Background(), window, page, limit)
}

func (s Service) ConversationsContext(ctx context.Context, window *Window, page, limit int) ([]ConversationSummary, int, error) {
	if s.Source == conversation.SourceOff {
		return []ConversationSummary{}, 0, nil
	}
	groups := map[string]*conversationAggregate{}
	matcher := s.matcher()
	err := s.forEachAggregationFact(ctx, window, NewestFirst, func(fact AggregationFact) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		aggregateConversation(groups, fact, s.matchAggregation(matcher, fact), fact.countable())
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	list := conversationSummaries(groups)
	return pageItems(list, page, limit), len(list), nil
}

func (s Service) ConversationRequests(id string, page, limit int) ([]ConversationRequestDTO, int, error) {
	return s.ConversationRequestsContext(context.Background(), id, page, limit)
}

func (s Service) ConversationRequestsContext(ctx context.Context, id string, page, limit int) ([]ConversationRequestDTO, int, error) {
	matcher := s.matcher()
	if page < 0 {
		page = 0
	}
	if limit <= 0 {
		limit = 50
	}
	matched := []ConversationRequestDTO{}
	total := 0
	err := s.forEachFact(ctx, nil, NewestFirst, func(fact RequestFact) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if s.match(matcher, fact).ID != id {
			return nil
		}
		if total/limit == page {
			matched = append(matched, detailRequestDTO(fact, id))
		}
		total++
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	return matched, total, nil
}

func (s Service) pageFacts(ctx context.Context, window *Window, page, limit int) ([]RequestFact, error) {
	if s.repository == nil {
		return nil, fmt.Errorf("stats database is nil")
	}
	return s.repository.PageFacts(ctx, window, page, limit)
}

func (s Service) forEachFact(ctx context.Context, window *Window, order Order, visit func(RequestFact) error) error {
	if s.repository == nil {
		return fmt.Errorf("stats database is nil")
	}
	return s.repository.ForEachFact(ctx, window, order, visit)
}

func (s Service) forEachAggregationFact(ctx context.Context, window *Window, order Order, visit func(AggregationFact) error) error {
	return s.forEachAggregationFactScope(ctx, window, order, AggregationFull, visit)
}

func (s Service) forEachAggregationFactScope(ctx context.Context, window *Window, order Order, scope AggregationScope, visit func(AggregationFact) error) error {
	if s.repository == nil {
		return fmt.Errorf("stats database is nil")
	}
	if repository, ok := s.repository.(ScopedAggregationRepository); ok {
		return repository.ForEachAggregationFactScope(ctx, window, order, scope, visit)
	}
	if repository, ok := s.repository.(AggregationRepository); ok {
		return repository.ForEachAggregationFact(ctx, window, order, visit)
	}
	return s.repository.ForEachFact(ctx, window, order, func(fact RequestFact) error {
		return visit(aggregationFact(fact))
	})
}

func (f RequestFact) countable() bool {
	return f.Success != nil && *f.Success && f.PromptTokens != nil && f.CompletionTokens != nil
}

func valueOr(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}

func (s Service) matcher() *conversation.Matcher {
	if s.Source != conversation.SourceSessionScan {
		return nil
	}
	return conversation.NewMatcher(s.candidates)
}

func (s Service) match(matcher *conversation.Matcher, fact RequestFact) conversation.MatchResult {
	explicitID := valueString(fact.ConversationID)
	model := valueString(fact.Model)
	var timestamp time.Time
	if s.Source == conversation.SourceSessionScan && needsSessionMatch(explicitID, model) && fact.TS != nil {
		timestamp, _ = parseTimestamp(*fact.TS)
	}
	var promptTokens uint64
	promptKnown := false
	if fact.PromptTokens != nil && *fact.PromptTokens >= 0 {
		promptTokens, promptKnown = uint64(*fact.PromptTokens), true
	}
	input := conversation.MatchInput{
		ExplicitID:   explicitID,
		ExplicitName: valueString(fact.ConversationName),
		Provider:     valueString(fact.Provider),
		Model:        model,
		Timestamp:    timestamp, PromptTokensValue: promptTokens, PromptTokensKnown: promptKnown,
	}
	if matcher == nil {
		return conversation.Match(s.Source, input, nil)
	}
	return matcher.Match(s.Source, input)
}

func (s Service) matchAggregation(matcher *conversation.Matcher, fact AggregationFact) conversation.MatchResult {
	var timestamp time.Time
	if s.Source == conversation.SourceSessionScan && needsSessionMatch(fact.ConversationID, fact.Model) && fact.TSKnown {
		timestamp, _ = parseTimestamp(fact.TS)
	}
	var promptTokens uint64
	promptKnown := false
	if fact.PromptTokensKnown && fact.PromptTokens >= 0 {
		promptTokens, promptKnown = uint64(fact.PromptTokens), true
	}
	input := conversation.MatchInput{
		ExplicitID:   fact.ConversationID,
		ExplicitName: fact.ConversationName,
		Provider:     fact.Provider,
		Model:        fact.Model,
		Timestamp:    timestamp, PromptTokensValue: promptTokens, PromptTokensKnown: promptKnown,
	}
	if matcher == nil {
		return conversation.Match(s.Source, input, nil)
	}
	return matcher.Match(s.Source, input)
}

func needsSessionMatch(explicitID, model string) bool {
	explicitID = strings.TrimSpace(explicitID)
	return (explicitID == "" || explicitID == conversation.UnlabeledID) && strings.TrimSpace(model) != ""
}

type conversationAggregate struct {
	CacheInput int64
	ID         string
	Name       *string
	Requests   int
	Input      int64
	Output     int64
	Cached     int64
	Reasoning  int64
	Cost       *float64
	Last       *string
}

func aggregateConversation(groups map[string]*conversationAggregate, fact AggregationFact, result conversation.MatchResult, countable bool) {
	if groups == nil {
		return
	}
	group := groups[result.ID]
	if group == nil {
		group = &conversationAggregate{ID: result.ID}
		groups[result.ID] = group
	}
	group.Requests++
	if result.Name != "" {
		name := result.Name
		group.Name = &name
	} else if group.Name == nil && fact.ConversationName != "" {
		name := fact.ConversationName
		group.Name = &name
	}
	if fact.TSKnown && (group.Last == nil || fact.TS > *group.Last) {
		last := fact.TS
		group.Last = &last
	}
	if !countable {
		return
	}
	group.Input += fact.PromptTokens
	group.Output += fact.CompletionTokens
	if fact.CachedKnown {
		group.Cached += fact.CachedTokens
		group.CacheInput += fact.PromptTokens
	}
	if fact.ReasoningKnown {
		group.Reasoning += fact.ReasoningTokens
	}
	if fact.CostKnown {
		group.Cost = addCost(group.Cost, fact.Cost)
	}
}

func conversationSummaries(groups map[string]*conversationAggregate) []ConversationSummary {
	list := make([]ConversationSummary, 0, len(groups))
	for _, group := range groups {
		list = append(list, ConversationSummary{
			ConversationID: group.ID, Name: group.Name, Requests: group.Requests,
			InputTokens: group.Input, OutputTokens: group.Output, CachedTokens: group.Cached,
			Reasoning: group.Reasoning, CacheRate: cacheRate(group.CacheInput, group.Cached), LastActive: group.Last, Cost: group.Cost,
		})
	}
	sort.SliceStable(list, func(i, j int) bool {
		left, right := stringValue(list[i].LastActive), stringValue(list[j].LastActive)
		if left != right {
			return left > right
		}
		return list[i].ConversationID < list[j].ConversationID
	})
	return list
}

func requestDTO(fact RequestFact, result conversation.MatchResult, source conversation.Source) RequestDTO {
	dto := RequestDTO{
		TS: fact.TS, Provider: fact.Provider, Model: fact.Model, Status: fact.Status, Error: fact.Error, UpstreamURL: fact.UpstreamURL, CacheRate: "-",
		Cost: fact.Cost, CostTotal: fact.Cost,
	}
	if fact.Success != nil {
		ok := *fact.Success
		dto.OK = &ok
		dto.Success = &ok
	}
	dto.PromptTokens, dto.PromptTokensSnake = fact.PromptTokens, fact.PromptTokens
	dto.CompletionTokens, dto.CompletionTokensSnake = fact.CompletionTokens, fact.CompletionTokens
	dto.CachedTokens, dto.CachedTokensSnake = fact.CachedTokens, fact.CachedTokens
	dto.ReasoningTokens, dto.ReasoningTokensSnake = fact.ReasoningTokens, fact.ReasoningTokens
	if fact.PromptTokens != nil && fact.CompletionTokens != nil {
		total := *fact.PromptTokens + *fact.CompletionTokens
		dto.TotalTokens = &total
	}
	if fact.countable() && fact.CachedTokens != nil {
		dto.CacheRate = cacheRate(*fact.PromptTokens, *fact.CachedTokens)
	}
	if source != conversation.SourceOff {
		id := result.ID
		dto.ConversationID = &id
		dto.ConversationIDS = &id
		if result.Name != "" {
			name := result.Name
			dto.ConversationName = &name
			dto.ConversationNameS = &name
		}
	} else if fact.ConversationID != nil {
		dto.ConversationID = fact.ConversationID
		dto.ConversationIDS = fact.ConversationID
	}
	if fact.ConversationName != nil && *fact.ConversationName != "" && (source == conversation.SourceOff || dto.ConversationName == nil) {
		dto.ConversationName = fact.ConversationName
		dto.ConversationNameS = fact.ConversationName
	}
	return dto
}

func detailRequestDTO(fact RequestFact, id string) ConversationRequestDTO {
	dto := ConversationRequestDTO{
		TS: fact.TS, Provider: fact.Provider, Model: fact.Model, Status: fact.Status, Error: fact.Error, UpstreamURL: fact.UpstreamURL, CacheRate: "-",
		ConversationID: stringPtr(id), ConversationName: fact.ConversationName, Cost: fact.Cost,
	}
	if fact.Success != nil {
		ok := *fact.Success
		dto.OK = &ok
	}
	dto.PromptTokens, dto.CompletionTokens = fact.PromptTokens, fact.CompletionTokens
	dto.CachedTokens, dto.ReasoningTokens = fact.CachedTokens, fact.ReasoningTokens
	if fact.PromptTokens != nil && fact.CompletionTokens != nil {
		total := *fact.PromptTokens + *fact.CompletionTokens
		dto.TotalTokens = &total
	}
	if fact.countable() && fact.CachedTokens != nil {
		dto.CacheRate = cacheRate(*fact.PromptTokens, *fact.CachedTokens)
	}
	return dto
}

func pageItems[T any](items []T, page, limit int) []T {
	if page < 0 {
		page = 0
	}
	if limit <= 0 {
		limit = 50
	}
	if items == nil {
		return []T{}
	}
	if page > len(items)/limit {
		return []T{}
	}
	start := page * limit
	end := len(items)
	if limit <= len(items)-start {
		end = start + limit
	}
	return items[start:end]
}

func cacheRate(input, cached int64) string {
	if input == 0 {
		return "-"
	}
	if cached == 0 {
		return "0.0%"
	}
	return fmt.Sprintf("%.1f%%", float64(cached)/float64(input)*100)
}

func addCost(current *float64, value float64) *float64 {
	if current == nil {
		result := value
		return &result
	}
	*current += value
	return current
}

func parseTimestamp(value string) (time.Time, error) {
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05Z07:00"} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed, nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid timestamp %q", value)
}

func valueString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func stringPtr(value string) *string {
	return &value
}

func stringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
