package application

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/heihei0299/pi-switch/internal/config"
)

// restoreFixture stores the config as an older client would: compact JSON with no
// trailing newline, which re-serialization cannot reproduce byte for byte.
func restoreFixture(t *testing.T) (string, config.PiSwitchConfig, []byte) {
	t.Helper()
	path, cfg := managementFixture(t)
	compact, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.HasSuffix(compact, []byte("\n")) {
		t.Fatal("fixture bytes must not end with a newline")
	}
	if err := os.WriteFile(path, compact, 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := config.LoadConfigAtPath(path); err != nil {
		t.Fatalf("fixture is not readable config: %v", err)
	}
	return path, cfg, compact
}

func markConfig(t *testing.T, path string, cfg config.PiSwitchConfig) []byte {
	t.Helper()
	modified := cfg
	modified.Profiles = map[string]config.ProviderProfile{
		"marker": {
			API:     "openai-completions",
			BaseURL: "https://marker.example.test",
			APIKey:  "fake-marker-key",
		},
	}
	if err := config.SaveAtPath(modified, path); err != nil {
		t.Fatal(err)
	}
	edited, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(edited, []byte("marker")) {
		t.Fatal("fixture did not write the marker profile")
	}
	return edited
}

func TestRestoreConfigBackupWritesBackupBytesVerbatim(t *testing.T) {
	path, cfg, compact := restoreFixture(t)
	name, err := CreateConfigBackup(path)
	if err != nil {
		t.Fatal(err)
	}
	backupBytes, err := os.ReadFile(filepath.Join(path+".backups", name))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(backupBytes, compact) {
		t.Fatalf("backup is not the pre-write bytes: %d vs %d bytes", len(backupBytes), len(compact))
	}
	edited := markConfig(t, path, cfg)

	if err := RestoreConfigBackup(path, name, mustConfigFileRevision(t, path)); err != nil {
		t.Fatal(err)
	}

	restored, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(restored, backupBytes) {
		t.Fatalf("restored config is not byte-identical to the backup: %d vs %d bytes", len(restored), len(backupBytes))
	}
	if bytes.Equal(restored, edited) {
		t.Fatal("fixture restore was a no-op")
	}
	if bytes.Contains(restored, []byte("marker")) {
		t.Fatal("restore kept the modified marker profile")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("restored config mode = %o, want 600", info.Mode().Perm())
	}
	sum := sha256.Sum256(backupBytes)
	if revision := mustConfigFileRevision(t, path); revision != hex.EncodeToString(sum[:]) {
		t.Fatalf("restored revision = %s, want backup content hash %s", revision, hex.EncodeToString(sum[:]))
	}
	loaded, _, err := config.LoadConfigAtPath(path)
	if err != nil {
		t.Fatal(err)
	}
	if Revision(loaded) != Revision(cfg) {
		t.Fatal("restore changed the data contract")
	}
}

func TestRestoreConfigBackupRejectsStaleRevisionWithoutWriting(t *testing.T) {
	path, cfg, _ := restoreFixture(t)
	name, err := CreateConfigBackup(path)
	if err != nil {
		t.Fatal(err)
	}
	edited := markConfig(t, path, cfg)

	if err := RestoreConfigBackup(path, name, "stale"); !errors.Is(err, ErrManagementConflict) {
		t.Fatalf("stale restore error = %v, want conflict", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, edited) {
		t.Fatal("rejected restore changed the config")
	}
	backups, err := ListConfigBackups(path)
	if err != nil || len(backups) != 1 {
		t.Fatalf("rejected restore wrote backups: %v, %v", backups, err)
	}
}

func TestRestoreConfigBackupRejectsCorruptBackupWithoutWriting(t *testing.T) {
	path, cfg, _ := restoreFixture(t)
	name, err := CreateConfigBackup(path)
	if err != nil {
		t.Fatal(err)
	}
	edited := markConfig(t, path, cfg)
	if err := os.WriteFile(filepath.Join(path+".backups", name), []byte(`{"profiles":{`), 0600); err != nil {
		t.Fatal(err)
	}

	err = RestoreConfigBackup(path, name, mustConfigFileRevision(t, path))
	var validation *ManagementValidationError
	if !errors.As(err, &validation) {
		t.Fatalf("corrupt backup error = %v, want a validation error", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, edited) {
		t.Fatal("corrupt backup changed the config")
	}
	backups, err := ListConfigBackups(path)
	if err != nil || len(backups) != 1 {
		t.Fatalf("corrupt backup wrote backups: %v, %v", backups, err)
	}
}
