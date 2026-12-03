package fileconfig_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/heihei0299/pi-switch/internal/adapters/outbound/fileconfig"
	"github.com/heihei0299/pi-switch/internal/config"
)

func parseOnly(raw []byte) error {
	_, err := config.ParseConfig(raw)
	return err
}

func TestStoreRestoreWritesFileBytesVerbatim(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	original := []byte(`{"profiles":{}}`)
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	// A backup need not be canonical JSON: whatever bytes it holds come back.
	backup := []byte(`{"profiles":{},"settings":{"proxy":{"host":"127.0.0.1","port":49093}}}`)
	store := fileconfig.New(path, config.DefaultConfig)
	if err := store.Restore(backup, fileconfig.ConfigRevision(original), parseOnly); err != nil {
		t.Fatal(err)
	}
	restored, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(restored, backup) {
		t.Fatalf("restored bytes = %q, want %q", restored, backup)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("restored mode = %o, want 600", info.Mode().Perm())
	}
	revision, err := fileconfig.ConfigFileRevision(path)
	if err != nil {
		t.Fatal(err)
	}
	if revision != fileconfig.ConfigRevision(backup) {
		t.Fatalf("restored revision = %s, want backup hash %s", revision, fileconfig.ConfigRevision(backup))
	}
	if err := store.Restore(backup, fileconfig.ConfigRevision(original), parseOnly); !errors.Is(err, fileconfig.ErrConfigRevisionConflict) {
		t.Fatalf("stale restore error = %v, want revision conflict", err)
	}
}

func TestStoreRestoreRollsBackWhenPostWriteValidationFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	original := []byte(`{"profiles":{}}`)
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	err := fileconfig.New(path, config.DefaultConfig).Restore([]byte(`{"profiles":{}}`+"\n"), fileconfig.ConfigRevision(original), func([]byte) error {
		calls++
		if calls > 1 {
			return errors.New("post-write validation failed")
		}
		return nil
	})
	if err == nil {
		t.Fatal("post-write validation failure was ignored")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, original) {
		t.Fatal("failed post-write validation did not keep the original bytes")
	}
}
