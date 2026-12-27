package sqlanalytics

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/heihei0299/pi-switch/internal/usecase/analytics"
)

const timestampEpochMillisSQL = "(CAST(strftime('%s', ts) AS INTEGER) * 1000 + CASE WHEN instr(ts, '.') = 0 THEN 0 WHEN substr(ts, instr(ts, '.') + 3, 1) GLOB '[0-9]' THEN CAST(substr(ts, instr(ts, '.') + 1, 3) AS INTEGER) WHEN substr(ts, instr(ts, '.') + 2, 1) GLOB '[0-9]' THEN CAST(substr(ts, instr(ts, '.') + 1, 2) AS INTEGER) * 10 ELSE CAST(substr(ts, instr(ts, '.') + 1, 1) AS INTEGER) * 100 END)"

const requestFactsColumns = "id,ts,provider,model,success,prompt_tokens,completion_tokens,cached_tokens,reasoning_tokens,cost,conversation_id,conversation_name,latency_ms,status,error,upstream_url"
const aggregationFactsColumns = "ts,provider,model,success,prompt_tokens,completion_tokens,cached_tokens,reasoning_tokens,cost,conversation_id,conversation_name,latency_ms"
const aggregationUsageColumns = "provider,model,success,prompt_tokens,completion_tokens,cached_tokens,reasoning_tokens,cost,latency_ms"
const aggregationSummaryColumns = "success,prompt_tokens,completion_tokens,cached_tokens,cost"

type Repository struct {
	DB *sql.DB
}

func New(db *sql.DB) Repository { return Repository{DB: db} }

func (r Repository) ForEachFact(ctx context.Context, window *analytics.Window, order analytics.Order, visit func(analytics.RequestFact) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.DB == nil {
		return fmt.Errorf("stats database is nil")
	}
	query := "SELECT " + requestFactsColumns + " FROM requests"
	args := []any{}
	if window != nil {
		query += ` WHERE ` + timestampEpochMillisSQL + ` >= ? AND ` + timestampEpochMillisSQL + ` < ?`
		args = append(args, window.From, window.To)
	}
	direction := "DESC"
	if order == analytics.OldestFirst {
		direction = "ASC"
	}
	query += ` ORDER BY id ` + direction
	rows, err := r.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	var scan requestFactScan
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return err
		}
		fact, err := scan.scan(rows)
		if err != nil {
			return err
		}
		if err := visit(fact); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (r Repository) ForEachAggregationFact(ctx context.Context, window *analytics.Window, order analytics.Order, visit func(analytics.AggregationFact) error) error {
	return r.ForEachAggregationFactScope(ctx, window, order, analytics.AggregationFull, visit)
}

func (r Repository) ForEachAggregationFactScope(ctx context.Context, window *analytics.Window, order analytics.Order, scope analytics.AggregationScope, visit func(analytics.AggregationFact) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.DB == nil {
		return fmt.Errorf("stats database is nil")
	}
	columns := aggregationFactsColumns
	switch scope {
	case analytics.AggregationUsageOnly:
		columns = aggregationUsageColumns
	case analytics.AggregationSummaryOnly:
		columns = aggregationSummaryColumns
	}
	query := "SELECT " + columns + " FROM requests"
	args := []any{}
	if window != nil {
		query += ` WHERE ` + timestampEpochMillisSQL + ` >= ? AND ` + timestampEpochMillisSQL + ` < ?`
		args = append(args, window.From, window.To)
	}
	direction := "DESC"
	if order == analytics.OldestFirst {
		direction = "ASC"
	}
	query += ` ORDER BY id ` + direction
	rows, err := r.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	switch scope {
	case analytics.AggregationUsageOnly:
		var scan usageAggregationFactScan
		for rows.Next() {
			if err := ctx.Err(); err != nil {
				return err
			}
			fact, err := scan.scan(rows)
			if err != nil {
				return err
			}
			if err := visit(fact); err != nil {
				return err
			}
		}
		return rows.Err()
	case analytics.AggregationSummaryOnly:
		var scan summaryAggregationFactScan
		for rows.Next() {
			if err := ctx.Err(); err != nil {
				return err
			}
			fact, err := scan.scan(rows)
			if err != nil {
				return err
			}
			if err := visit(fact); err != nil {
				return err
			}
		}
		return rows.Err()
	default:
		var scan aggregationFactScan
		for rows.Next() {
			if err := ctx.Err(); err != nil {
				return err
			}
			fact, err := scan.scan(rows)
			if err != nil {
				return err
			}
			if err := visit(fact); err != nil {
				return err
			}
		}
		return rows.Err()
	}
}

func (r Repository) PageFacts(ctx context.Context, window *analytics.Window, page, limit int) ([]analytics.RequestFact, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if r.DB == nil {
		return nil, fmt.Errorf("stats database is nil")
	}
	if page < 0 {
		page = 0
	}
	if limit <= 0 {
		limit = 50
	}
	query := "SELECT " + requestFactsColumns + " FROM requests"
	args := []any{}
	if window != nil {
		query += ` WHERE ` + timestampEpochMillisSQL + ` >= ? AND ` + timestampEpochMillisSQL + ` < ?`
		args = append(args, window.From, window.To)
	}
	if page > int(^uint(0)>>1)/limit {
		return []analytics.RequestFact{}, nil
	}
	query += ` ORDER BY id DESC LIMIT ? OFFSET ?`
	args = append(args, limit, page*limit)
	rows, err := r.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	facts := []analytics.RequestFact{}
	var scan requestFactScan
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		fact, err := scan.scan(rows)
		if err != nil {
			return nil, err
		}
		facts = append(facts, fact)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return facts, nil
}

type aggregationFactScan struct {
	ts, provider, model, conversationID, conversationName   sql.NullString
	success, prompt, completion, cached, reasoning, latency sql.NullInt64
	cost                                                    sql.NullFloat64
}

type usageAggregationFactScan struct {
	provider, model                                sql.NullString
	success, prompt, completion, cached, reasoning sql.NullInt64
	cost                                           sql.NullFloat64
	latency                                        sql.NullInt64
}

func (s *usageAggregationFactScan) scan(rows *sql.Rows) (analytics.AggregationFact, error) {
	if err := rows.Scan(&s.provider, &s.model, &s.success, &s.prompt, &s.completion, &s.cached, &s.reasoning, &s.cost, &s.latency); err != nil {
		return analytics.AggregationFact{}, err
	}
	return analytics.AggregationFact{
		Provider: s.provider.String, Model: s.model.String,
		Success: s.success.Int64 == 1, SuccessKnown: s.success.Valid,
		PromptTokens: s.prompt.Int64, PromptTokensKnown: s.prompt.Valid,
		CompletionTokens: s.completion.Int64, CompletionKnown: s.completion.Valid,
		CachedTokens: s.cached.Int64, CachedKnown: s.cached.Valid,
		ReasoningTokens: s.reasoning.Int64, ReasoningKnown: s.reasoning.Valid,
		Cost: s.cost.Float64, CostKnown: s.cost.Valid,
		LatencyMs: s.latency.Int64, LatencyKnown: s.latency.Valid,
	}, nil
}

type summaryAggregationFactScan struct {
	success, prompt, completion, cached sql.NullInt64
	cost                                sql.NullFloat64
}

func (s *summaryAggregationFactScan) scan(rows *sql.Rows) (analytics.AggregationFact, error) {
	if err := rows.Scan(&s.success, &s.prompt, &s.completion, &s.cached, &s.cost); err != nil {
		return analytics.AggregationFact{}, err
	}
	return analytics.AggregationFact{
		Success: s.success.Int64 == 1, SuccessKnown: s.success.Valid,
		PromptTokens: s.prompt.Int64, PromptTokensKnown: s.prompt.Valid,
		CompletionTokens: s.completion.Int64, CompletionKnown: s.completion.Valid,
		CachedTokens: s.cached.Int64, CachedKnown: s.cached.Valid,
		Cost: s.cost.Float64, CostKnown: s.cost.Valid,
	}, nil
}

func (s *aggregationFactScan) scan(rows *sql.Rows) (analytics.AggregationFact, error) {
	if err := rows.Scan(&s.ts, &s.provider, &s.model, &s.success, &s.prompt, &s.completion, &s.cached, &s.reasoning, &s.cost, &s.conversationID, &s.conversationName, &s.latency); err != nil {
		return analytics.AggregationFact{}, err
	}
	return analytics.AggregationFact{
		TS: s.ts.String, TSKnown: s.ts.Valid,
		Provider: s.provider.String, Model: s.model.String,
		Success: s.success.Int64 == 1, SuccessKnown: s.success.Valid,
		PromptTokens: s.prompt.Int64, PromptTokensKnown: s.prompt.Valid,
		CompletionTokens: s.completion.Int64, CompletionKnown: s.completion.Valid,
		CachedTokens: s.cached.Int64, CachedKnown: s.cached.Valid,
		ReasoningTokens: s.reasoning.Int64, ReasoningKnown: s.reasoning.Valid,
		Cost: s.cost.Float64, CostKnown: s.cost.Valid,
		ConversationID: s.conversationID.String, ConversationName: s.conversationName.String,
		LatencyMs: s.latency.Int64, LatencyKnown: s.latency.Valid,
	}, nil
}

type requestFactScan struct {
	id                                                         int64
	ts, provider, model, convID, convName, errMsg, upstreamURL sql.NullString
	success, prompt, completion, cached, reasoning, latency    sql.NullInt64
	status                                                     sql.NullInt64
	cost                                                       sql.NullFloat64
}

func (s *requestFactScan) scan(rows *sql.Rows) (analytics.RequestFact, error) {
	if err := rows.Scan(&s.id, &s.ts, &s.provider, &s.model, &s.success, &s.prompt, &s.completion, &s.cached, &s.reasoning, &s.cost, &s.convID, &s.convName, &s.latency, &s.status, &s.errMsg, &s.upstreamURL); err != nil {
		return analytics.RequestFact{}, err
	}
	return analytics.RequestFact{
		ID: s.id, TS: nullableString(s.ts), Provider: nullableString(s.provider), Model: nullableString(s.model),
		Success: nullableBool(s.success), Status: nullableInt(s.status), Error: nullableString(s.errMsg), UpstreamURL: nullableString(s.upstreamURL),
		PromptTokens: nullableInt(s.prompt), CompletionTokens: nullableInt(s.completion), CachedTokens: nullableInt(s.cached),
		ReasoningTokens: nullableInt(s.reasoning), Cost: nullableFloat(s.cost), ConversationID: nullableString(s.convID),
		ConversationName: nullableString(s.convName), LatencyMs: nullableInt(s.latency),
	}, nil
}

func nullableString(value sql.NullString) *string {
	if !value.Valid {
		return nil
	}
	result := value.String
	return &result
}

func nullableInt(value sql.NullInt64) *int64 {
	if !value.Valid {
		return nil
	}
	result := value.Int64
	return &result
}

func nullableFloat(value sql.NullFloat64) *float64 {
	if !value.Valid {
		return nil
	}
	result := value.Float64
	return &result
}

func nullableBool(value sql.NullInt64) *bool {
	if !value.Valid {
		return nil
	}
	valueBool := value.Int64 == 1
	return &valueBool
}
