package bootstrap

import (
	"github.com/heihei0299/pi-switch/internal/adapters/outbound/filegateway"
	"github.com/heihei0299/pi-switch/internal/config"
	domainconfig "github.com/heihei0299/pi-switch/internal/domain/config"
)

func LoadConfig(path string) (domainconfig.PiSwitchConfig, string, error) {
	return config.LoadConfigAtPath(path)
}

// LoadConfigReadOnly is for verified read-only request paths. Its result must
// not be mutated or retained as mutable state.
func LoadConfigReadOnly(path string) (domainconfig.PiSwitchConfig, string, error) {
	return config.LoadConfigAtPathReadOnly(path)
}

func GatewayModelsPath() string { return filegateway.ModelsPath() }
