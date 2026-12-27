package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestGetDBReopensExternallyClosedHandle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "requests.db")
	t.Setenv("PI_SWITCH_DB", path)
	first, err := ResetForTest(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := first.Exec(`INSERT INTO requests(ts) VALUES('2026-09-10T12:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	second, err := GetDB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(Close)
	if err := second.Ping(); err != nil {
		t.Fatalf("GetDB did not reopen a closed handle: %v", err)
	}
}

func TestOpenEnablesWALForFileDatabase(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "requests.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var mode string
	if err := db.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if mode != "wal" {
		t.Fatalf("journal_mode = %q, want wal", mode)
	}
}

func TestOpenAppliesConnectionPragmasToEveryPooledConnection(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "requests.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	const connections = 3
	db.SetMaxOpenConns(connections)
	db.SetMaxIdleConns(connections)
	held := make([]*sql.Conn, 0, connections)
	for i := 0; i < connections; i++ {
		conn, err := db.Conn(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, conn)
		var timeout int
		if err := conn.QueryRowContext(context.Background(), `PRAGMA busy_timeout`).Scan(&timeout); err != nil {
			t.Fatal(err)
		}
		if timeout != 5000 {
			t.Errorf("connection %d busy_timeout = %d, want 5000", i, timeout)
		}
		var mode string
		if err := conn.QueryRowContext(context.Background(), `PRAGMA journal_mode`).Scan(&mode); err != nil {
			t.Fatal(err)
		}
		if mode != "wal" {
			t.Errorf("connection %d journal_mode = %q, want wal", i, mode)
		}
	}
	for _, conn := range held {
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
