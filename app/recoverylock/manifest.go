package recoverylock

import (
	_ "embed"
	"fmt"

	"github.com/terra-money/core/v2/app/recoverylock/core"
)

//go:embed listed.txt
var listedFile []byte

//go:embed params.json
var paramsFile []byte

//go:embed listed-pisco-1.txt
var piscoListedFile []byte

//go:embed params-pisco-1.json
var piscoParamsFile []byte

// MustConfig loads the embedded manifest for the requested chain.
// It panics on invalid production data. Other chains use no lock configuration.
func MustConfig(chainID string, blocked map[string]bool) *core.Config {
	switch chainID {
	case ChainID:
		return mustConfig(chainID, listedFile, paramsFile, blocked)
	case piscoChainID:
		return mustConfig(chainID, piscoListedFile, piscoParamsFile, blocked)
	default:
		return nil
	}
}

func mustConfig(chainID string, list, parameters []byte, blocked map[string]bool) *core.Config {
	cfg, err := parseManifest(chainID, list, parameters, blocked)
	if err != nil {
		panic(fmt.Errorf("recovery lock manifest for chain %q: %w", chainID, err))
	}
	return cfg
}
