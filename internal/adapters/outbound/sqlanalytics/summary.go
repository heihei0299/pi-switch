package sqlanalytics

import (
	"context"
	"database/sql/driver"
	"encoding/binary"
	"fmt"
	"math"

	"modernc.org/sqlite"

	"github.com/heihei0299/pi-switch/internal/usecase/analytics"
)

const (
	summaryAggregateName = "pi_switch_all_time_summary"
	summaryEncodedSize   = 5*8 + 1
	summaryHasCost       = 1 << 0
	summaryIncompatible  = 1 << 1
)

func init() {
	sqlite.MustRegisterFunction(summaryAggregateName, &sqlite.FunctionImpl{
		NArgs:         4,
		Deterministic: true,
		MakeAggregate: func(sqlite.FunctionContext) (sqlite.AggregateFunction, error) {
			return &summaryAggregate{}, nil
		},
	})
}

type summaryAggregate struct {
	requests                                     int64
	promptTokens, completionTokens, cachedTokens int64
	cost                                         float64
	hasCost, incompatible                        bool
}

// Step folds one successful request in table order. It mirrors the canonical
// row scan: nullable integer columns reject non-integers, while cost accepts
// integer and real storage. An incompatible value makes the caller fall back
// instead of silently coercing storage that the row scan would reject.
func (a *summaryAggregate) Step(_ *sqlite.FunctionContext, args []driver.Value) error {
	if len(args) != 4 {
		return fmt.Errorf("summary aggregate expects 4 arguments, got %d", len(args))
	}
	a.requests++
	prompt, promptOK := args[0].(int64)
	completion, completionOK := args[1].(int64)
	if args[0] != nil && !promptOK {
		a.incompatible = true
	}
	if args[1] != nil && !completionOK {
		a.incompatible = true
	}
	var cached int64
	var cachedKnown bool
	switch value := args[2].(type) {
	case nil:
	case int64:
		cached, cachedKnown = value, true
	default:
		a.incompatible = true
	}
	var cost float64
	var costKnown bool
	switch value := args[3].(type) {
	case nil:
	case int64:
		cost, costKnown = float64(value), true
	case float64:
		cost, costKnown = value, true
	default:
		a.incompatible = true
	}
	if promptOK && completionOK {
		a.promptTokens += prompt
		a.completionTokens += completion
		if cachedKnown {
			a.cachedTokens += cached
		}
		if costKnown {
			a.cost += cost
			a.hasCost = true
		}
	}
	return nil
}

func (a *summaryAggregate) WindowInverse(*sqlite.FunctionContext, []driver.Value) error {
	return nil
}

func (a *summaryAggregate) WindowValue(*sqlite.FunctionContext) (driver.Value, error) {
	encoded := make([]byte, summaryEncodedSize)
	binary.LittleEndian.PutUint64(encoded[0:8], uint64(a.requests))
	binary.LittleEndian.PutUint64(encoded[8:16], uint64(a.promptTokens))
	binary.LittleEndian.PutUint64(encoded[16:24], uint64(a.completionTokens))
	binary.LittleEndian.PutUint64(encoded[24:32], uint64(a.cachedTokens))
	binary.LittleEndian.PutUint64(encoded[32:40], math.Float64bits(a.cost))
	var flags byte
	if a.hasCost {
		flags |= summaryHasCost
	}
	if a.incompatible {
		flags |= summaryIncompatible
	}
	encoded[40] = flags
	return encoded, nil
}

func (a *summaryAggregate) Final(*sqlite.FunctionContext) {}

const summaryAllTimeSQL = `SELECT pi_switch_all_time_summary(prompt_tokens, completion_tokens, cached_tokens, cost)
FROM requests NOT INDEXED WHERE success = 1`

// SummaryAllTime aggregates successful requests without materializing a row
// per request in Go. The aggregate visits rows in table order, preserving the
// canonical left-to-right floating-point cost sum. incompatible reports that
// storage cannot be represented by the row scan, so ok is false and the caller
// uses its row-fold fallback.
func (r Repository) SummaryAllTime(ctx context.Context) (summary analytics.Summary, ok bool, err error) {
	if err := ctx.Err(); err != nil {
		return analytics.Summary{}, false, err
	}
	if r.DB == nil {
		return analytics.Summary{}, false, fmt.Errorf("stats database is nil")
	}
	var encoded []byte
	err = r.DB.QueryRowContext(ctx, summaryAllTimeSQL).Scan(&encoded)
	if err != nil {
		if ctx.Err() != nil {
			return analytics.Summary{}, false, ctx.Err()
		}
		return analytics.Summary{}, false, nil
	}
	if len(encoded) != summaryEncodedSize {
		return analytics.Summary{}, false, fmt.Errorf("summary aggregate returned %d bytes", len(encoded))
	}
	flags := encoded[40]
	if flags&summaryIncompatible != 0 {
		return analytics.Summary{}, false, nil
	}
	summary.Requests = int(int64(binary.LittleEndian.Uint64(encoded[0:8])))
	summary.PromptTokens = int64(binary.LittleEndian.Uint64(encoded[8:16]))
	summary.CompletionTokens = int64(binary.LittleEndian.Uint64(encoded[16:24]))
	summary.CachedTokens = int64(binary.LittleEndian.Uint64(encoded[24:32]))
	if flags&summaryHasCost != 0 {
		cost := math.Float64frombits(binary.LittleEndian.Uint64(encoded[32:40]))
		summary.Cost = &cost
	}
	return summary, true, nil
}
