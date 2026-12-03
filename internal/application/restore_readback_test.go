package application

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/heihei0299/pi-switch/internal/adapters/outbound/fileconfig"
)

func backupBytesByName(t *testing.T, path, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(path+".backups", name))
	if err != nil {
		t.Fatalf("read backup %s: %v", name, err)
	}
	return data
}

// TestRestoreConfigBackupRollsBackWhenTheWrittenConfigCannotBeReadBack pins the
// window between the write landing and the read-back: restore must put the
// original bytes back instead of leaving an unverified configuration live.
func TestRestoreConfigBackupRollsBackWhenTheWrittenConfigCannotBeReadBack(t *testing.T) {
	path, cfg, _ := restoreFixture(t)
	name, err := CreateConfigBackup(path)
	if err != nil {
		t.Fatal(err)
	}
	backup := backupBytesByName(t, path, name)
	edited := markConfig(t, path, cfg)
	expected := mustConfigFileRevision(t, path)

	restore := fileconfig.SwapConfigReadFileForTest(func(name string) ([]byte, error) {
		data, err := os.ReadFile(name)
		if err != nil {
			return nil, err
		}
		if bytes.Equal(data, backup) {
			return nil, errors.New("injected read-back failure")
		}
		return data, nil
	})
	defer restore()

	err = RestoreConfigBackup(path, name, expected)
	if err == nil {
		t.Fatal("restore reported success although the written config could not be read back")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, edited) {
		t.Fatalf("failed read-back left %d bytes, want the %d original bytes", len(after), len(edited))
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("config mode after rollback = %o, want 600", info.Mode().Perm())
	}
}

// TestRestoreConfigBackupKeepsBackupBytesWithTheReadSeamInstalled guards the
// normal path: with a pass-through reader, restore still writes the backup
// verbatim and the revision becomes the backup's own hash.
func TestRestoreConfigBackupKeepsBackupBytesWithTheReadSeamInstalled(t *testing.T) {
	path, cfg, _ := restoreFixture(t)
	name, err := CreateConfigBackup(path)
	if err != nil {
		t.Fatal(err)
	}
	backup := backupBytesByName(t, path, name)
	markConfig(t, path, cfg)

	restore := fileconfig.SwapConfigReadFileForTest(os.ReadFile)
	defer restore()

	if err := RestoreConfigBackup(path, name, mustConfigFileRevision(t, path)); err != nil {
		t.Fatal(err)
	}
	restored, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(restored, backup) {
		t.Fatalf("restored config is not byte-identical to the backup: %d vs %d bytes", len(restored), len(backup))
	}
	if bytes.Contains(restored, []byte("marker")) {
		t.Fatal("restore kept the modified marker profile")
	}
	sum := sha256.Sum256(backup)
	if revision := mustConfigFileRevision(t, path); revision != hex.EncodeToString(sum[:]) {
		t.Fatalf("restored revision = %s, want backup content hash %s", revision, hex.EncodeToString(sum[:]))
	}
}

// TestRestoreConfigBackupRejectsStaleRevisionWithTheReadSeamInstalled guards the
// concurrency check: a stale expected revision is refused and nothing is written.
func TestRestoreConfigBackupRejectsStaleRevisionWithTheReadSeamInstalled(t *testing.T) {
	path, cfg, _ := restoreFixture(t)
	name, err := CreateConfigBackup(path)
	if err != nil {
		t.Fatal(err)
	}
	edited := markConfig(t, path, cfg)

	restore := fileconfig.SwapConfigReadFileForTest(os.ReadFile)
	defer restore()

	err = RestoreConfigBackup(path, name, "stale")
	if !errors.Is(err, ErrManagementConflict) {
		t.Fatalf("stale restore error = %v, want conflict", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, edited) {
		t.Fatal("rejected restore changed the config")
	}
	sum := sha256.Sum256(backupBytesByName(t, path, name))
	if revision := mustConfigFileRevision(t, path); revision == hex.EncodeToString(sum[:]) {
		t.Fatal("rejected restore moved the config to the backup revision")
	}
}
