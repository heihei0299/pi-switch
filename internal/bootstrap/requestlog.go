package bootstrap

import (
	"database/sql"
	"path/filepath"
	"sync"

	requestlogadapter "github.com/heihei0299/pi-switch/internal/adapters/outbound/requestlog"
	"github.com/heihei0299/pi-switch/internal/config"
	"github.com/heihei0299/pi-switch/internal/store"
	requestlogusecase "github.com/heihei0299/pi-switch/internal/usecase/requestlog"
)

type requestLogServiceCache struct {
	mu         sync.RWMutex
	db         *sql.DB
	legacyPath string
	service    requestlogusecase.Service
}

var requestLogServices requestLogServiceCache

func NewRequestLogService() requestlogusecase.Service {
	db, err := store.GetDB()
	legacyPath := filepath.Join(filepath.Dir(config.ResolvePath()), "requests.log")
	if err == nil {
		requestLogServices.mu.RLock()
		if requestLogServices.db == db && requestLogServices.legacyPath == legacyPath {
			service := requestLogServices.service
			requestLogServices.mu.RUnlock()
			return service
		}
		requestLogServices.mu.RUnlock()
	}
	var database requestlogusecase.Database = requestlogadapter.UnavailableDatabase{Err: err}
	if err == nil {
		database = requestlogadapter.NewSQLite(db)
	}
	legacy := requestlogadapter.NewLegacyFile(legacyPath)
	service := requestlogusecase.New(database, legacy)
	if err == nil {
		requestLogServices.mu.Lock()
		if requestLogServices.db != db || requestLogServices.legacyPath != legacyPath {
			requestLogServices.db = db
			requestLogServices.legacyPath = legacyPath
			requestLogServices.service = service
		} else {
			service = requestLogServices.service
		}
		requestLogServices.mu.Unlock()
	}
	return service
}
