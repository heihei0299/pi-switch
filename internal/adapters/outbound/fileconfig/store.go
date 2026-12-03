package fileconfig

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	domainconfig "github.com/heihei0299/pi-switch/internal/domain/config"
	"github.com/heihei0299/pi-switch/internal/domain/revision"
	"github.com/heihei0299/pi-switch/internal/usecase/providers"
)

var ErrConfigWriteLockBusy = errors.New("config write lock busy")

// ErrConfigRevisionConflict reports that the file changed since the revision the
// caller compared against; restore never overwrites a newer configuration.
var ErrConfigRevisionConflict = errors.New("config changed since it was read")

const configWriteLockWait = 5 * time.Second

// configReadFile is the filesystem boundary for config bytes. Restore depends on
// reading back what it wrote, and that read can fail after the write landed, so
// tests replace this reader through SwapConfigReadFileForTest. Production never
// assigns it.
var configReadFile = os.ReadFile

// SwapConfigReadFileForTest installs fn as the config reader and returns a
// function that restores the previous reader.
func SwapConfigReadFileForTest(fn func(string) ([]byte, error)) (restore func()) {
	previous := configReadFile
	configReadFile = fn
	return func() { configReadFile = previous }
}

type Store struct {
	path     string
	defaults func() domainconfig.PiSwitchConfig
}

func New(path string, defaults func() domainconfig.PiSwitchConfig) *Store {
	return &Store{path: path, defaults: defaults}
}

func (s *Store) Load() (domainconfig.PiSwitchConfig, string, error) {
	return loadConfigAtPath(s.path, s.defaults)
}

func (s *Store) Save(cfg domainconfig.PiSwitchConfig) error {
	return withWriteLock(context.Background(), s.path, func() error {
		return saveAtPathUnlocked(cfg, s.path)
	})
}

func (s *Store) UpdateConfig(ctx context.Context, backup bool, mutate func(*domainconfig.PiSwitchConfig) error) error {
	if mutate == nil {
		return errors.New("config mutation callback is nil")
	}
	return withWriteLock(ctx, s.path, func() error {
		cfg, _, err := loadConfigAtPath(s.path, s.defaults)
		if err != nil {
			return err
		}
		if err := mutate(&cfg); err != nil {
			return err
		}
		if backup {
			if _, err := CreateConfigBackup(s.path); err != nil {
				return err
			}
		}
		return saveAtPathUnlocked(cfg, s.path)
	})
}

func (s *Store) Replace(ctx context.Context, prepare func([]byte) (domainconfig.PiSwitchConfig, error)) error {
	if prepare == nil {
		return errors.New("config replacement callback is nil")
	}
	return withWriteLock(ctx, s.path, func() error {
		current, err := os.ReadFile(s.path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		replacement, err := prepare(current)
		if err != nil {
			return err
		}
		return saveAtPathUnlocked(replacement, s.path)
	})
}

// Restore writes data as the config file verbatim. A backup is the exact byte
// sequence it captured, so restoring it must not re-serialize: the revision of
// the restored file is the revision of the backup it came from.
func (s *Store) Restore(data []byte, expected string, validate func([]byte) error) error {
	if validate == nil {
		return errors.New("restored config validator is nil")
	}
	return withWriteLock(context.Background(), s.path, func() error {
		return restoreAtPathUnlocked(s.path, data, expected, validate)
	})
}

func restoreAtPathUnlocked(path string, data []byte, expected string, validate func([]byte) error) error {
	current, err := configReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if ConfigRevision(current) != expected {
		return ErrConfigRevisionConflict
	}
	if err := validate(data); err != nil {
		return err
	}
	if _, err := CreateConfigBackup(path); err != nil {
		return err
	}
	if err := writeFileAtomic(path, data); err != nil {
		return err
	}
	written, err := configReadFile(path)
	if err != nil {
		// The write landed but nothing can confirm what it left behind, so the
		// pre-restore bytes go back rather than staying replaced.
		if rollbackErr := restoreBytesAtPath(path, current); rollbackErr != nil {
			return fmt.Errorf("read restored config %s: %w (rollback: %v)", path, err, rollbackErr)
		}
		return fmt.Errorf("read restored config %s: %w", path, err)
	}
	// Parse the bytes that actually landed, not just the ones handed in, so a
	// short or intercepted write never becomes the live config.
	if err := validate(written); err != nil {
		if rollbackErr := restoreBytesAtPath(path, current); rollbackErr != nil {
			return fmt.Errorf("validate restored config %s: %w (rollback: %v)", path, err, rollbackErr)
		}
		return fmt.Errorf("validate restored config %s: %w", path, err)
	}
	return nil
}

func restoreBytesAtPath(path string, data []byte) error {
	if data == nil {
		return os.Remove(path)
	}
	return writeFileAtomic(path, data)
}

// Update implements the provider storage port with the same config transaction.
func (s *Store) Update(ctx context.Context, backup bool, mutate func(*providers.State) error) error {
	return s.UpdateConfig(ctx, backup, func(cfg *domainconfig.PiSwitchConfig) error {
		state := stateFromConfig(*cfg)
		if err := mutate(&state); err != nil {
			return err
		}
		applyState(cfg, state)
		return nil
	})
}

func loadConfigAtPath(path string, defaults func() domainconfig.PiSwitchConfig) (domainconfig.PiSwitchConfig, string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if defaults == nil {
				return domainconfig.PiSwitchConfig{}, "", errors.New("config defaults are unavailable")
			}
			return defaults(), "default (no file)", nil
		}
		return domainconfig.PiSwitchConfig{}, "", fmt.Errorf("read config %s: %w", path, err)
	}
	if defaults == nil {
		return domainconfig.PiSwitchConfig{}, "", errors.New("config defaults are unavailable")
	}
	cfg, err := domainconfig.ParseConfig(data, defaults())
	if err != nil {
		return domainconfig.PiSwitchConfig{}, "", fmt.Errorf("parse config %s: %w", path, err)
	}
	return cfg, path, nil
}

func saveAtPathUnlocked(cfg domainconfig.PiSwitchConfig, path string) error {
	cfg = domainconfig.MigratedForSave(cfg)
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, append(data, '\n'))
}

func writeFileAtomic(path string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-")
	if err != nil {
		return err
	}
	tmp := file.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()
	if err := file.Chmod(0600); err != nil {
		_ = file.Close()
		return err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func withWriteLock(ctx context.Context, path string, fn func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	file, err := os.OpenFile(path+".lock", os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return err
	}
	defer file.Close()
	deadline := time.Now().Add(configWriteLockWait)
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		locked, err := tryConfigWriteLock(file)
		if err != nil {
			return err
		}
		if locked {
			defer unlockConfigWriteLock(file)
			if err := ctx.Err(); err != nil {
				return err
			}
			return fn()
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%w: %s", ErrConfigWriteLockBusy, path)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func stateFromConfig(cfg domainconfig.PiSwitchConfig) providers.State {
	state := providers.State{Profiles: make(map[string]providers.StoredProfile, len(cfg.Profiles))}
	if cfg.Current != nil {
		current := *cfg.Current
		state.Current = &current
	}
	for name, prof := range cfg.Profiles {
		state.Profiles[name] = providers.StoredProfile{Profile: prof, Revision: revision.Of(prof)}
	}
	return state
}

func applyState(cfg *domainconfig.PiSwitchConfig, state providers.State) {
	profiles := make(map[string]domainconfig.ProviderProfile, len(state.Profiles))
	for name, stored := range state.Profiles {
		profiles[name] = stored.Profile
	}
	cfg.Profiles = profiles
	cfg.Current = nil
	if state.Current != nil {
		current := *state.Current
		cfg.Current = &current
	}
}
