package requestlog

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	requestlog "github.com/heihei0299/pi-switch/internal/usecase/requestlog"
)

const sqliteInsertSQL = `INSERT INTO requests(ts,provider,model,success,prompt_tokens,completion_tokens,cached_tokens,reasoning_tokens,cost,conversation_id,conversation_name,latency_ms,status,error,upstream_url) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,NULLIF(?,''),NULLIF(?,''))`

type SQLite struct {
	DB      *sql.DB
	prepare *sqliteStatements
}

type sqliteStatements struct {
	mu     sync.Mutex
	insert *sql.Stmt
}

func NewSQLite(db *sql.DB) SQLite { return SQLite{DB: db, prepare: &sqliteStatements{}} }

func (s *sqliteStatements) insertStatement(ctx context.Context, db *sql.DB) (*sql.Stmt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.insert != nil {
		return s.insert, nil
	}
	statement, err := db.PrepareContext(ctx, sqliteInsertSQL)
	if err != nil {
		return nil, err
	}
	s.insert = statement
	return statement, nil
}

func (s SQLite) Insert(ctx context.Context, record requestlog.Record) error {
	if s.DB == nil {
		return fmt.Errorf("request log database unavailable")
	}
	prompt, completion, cached, reasoning := record.Usage.NullableTokens()
	var cost any
	if record.Cost != nil {
		cost = *record.Cost
	}
	var err error
	if s.prepare != nil {
		var statement *sql.Stmt
		statement, err = s.prepare.insertStatement(ctx, s.DB)
		if err == nil {
			_, err = statement.ExecContext(ctx, record.TS, record.Provider, record.Model, boolInt(record.Success), prompt, completion, cached, reasoning, cost, record.ConversationID, record.ConversationName, record.LatencyMs, record.Status, record.Error, record.UpstreamURL)
		}
	} else {
		_, err = s.DB.ExecContext(ctx, sqliteInsertSQL, record.TS, record.Provider, record.Model, boolInt(record.Success), prompt, completion, cached, reasoning, cost, record.ConversationID, record.ConversationName, record.LatencyMs, record.Status, record.Error, record.UpstreamURL)
	}
	if err != nil {
		return fmt.Errorf("request log insert: %w", err)
	}
	return nil
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

type LegacyFile struct {
	Path string
}

func NewLegacyFile(path string) LegacyFile { return LegacyFile{Path: path} }

func (f LegacyFile) Append(ctx context.Context, record requestlog.Record) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	payload, err := json.Marshal(legacyEntry(record))
	if err != nil {
		return err
	}
	file, err := os.OpenFile(f.Path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil && os.IsNotExist(err) {
		if mkdirErr := os.MkdirAll(filepath.Dir(f.Path), 0755); mkdirErr != nil {
			return mkdirErr
		}
		file, err = os.OpenFile(f.Path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	}
	if err != nil {
		return err
	}
	if _, err := file.Write(append(payload, '\n')); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

type legacyRecord struct {
	TS               string   `json:"ts"`
	Provider         string   `json:"provider"`
	Model            string   `json:"model"`
	OK               bool     `json:"ok"`
	Status           int      `json:"status"`
	Error            *string  `json:"error"`
	UpstreamURL      string   `json:"upstreamUrl"`
	PromptTokens     *int64   `json:"promptTokens"`
	CompletionTokens *int64   `json:"completionTokens"`
	CachedTokens     *int64   `json:"cachedTokens"`
	ReasoningTokens  *int64   `json:"reasoningTokens"`
	CostTotal        *float64 `json:"costTotal,omitempty"`
	ConversationID   *string  `json:"conversationId"`
	ConversationName *string  `json:"conversationName"`
}

func legacyEntry(record requestlog.Record) legacyRecord {
	prompt, completion, cached, reasoning := record.Usage.NullableTokens()
	return legacyRecord{
		TS: record.TS, Provider: record.Provider, Model: record.Model, OK: record.Success, Status: record.Status,
		Error: stringPointer(record.Error), UpstreamURL: record.UpstreamURL,
		PromptTokens: prompt, CompletionTokens: completion, CachedTokens: cached, ReasoningTokens: reasoning,
		CostTotal: record.Cost, ConversationID: legacyConversationID(record.ConversationID),
		ConversationName: stringPointer(record.ConversationName),
	}
}

func stringPointer(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func legacyConversationID(value string) *string {
	if value == "" || value == "unlabeled" {
		return nil
	}
	return &value
}

type UnavailableDatabase struct{ Err error }

func (d UnavailableDatabase) Insert(context.Context, requestlog.Record) error {
	if d.Err != nil {
		return d.Err
	}
	return fmt.Errorf("request log database unavailable")
}
