package recoverylock

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	authcodec "github.com/cosmos/cosmos-sdk/codec/address"

	"github.com/terra-money/core/v2/app/recoverylock/core"
)

// AccountPrefix is the address prefix used by the manifests.
const AccountPrefix = "terra"

const (
	pendingTiming   = "SET_BEFORE_TAG"
	recoveryAddress = "terra1g2x3rw8gdh0kdr8e8y4ekpa9ss5z70j8sjwlmh"
	firstFeePayer   = "terra1mhwea2pnk7td6pt44fwl2r8vx4nhm2dc84acem"
	secondFeePayer  = "terra1m0rl5rjq8djmzm9heqzhwlxd8l7aj4v32yvc0p"
)

type manifest struct {
	ChainID          string          `json:"chain_id"`
	RecoveryAddress  string          `json:"recovery_address"`
	FeePayers        []string        `json:"fee_payers"`
	ActivationHeight json.RawMessage `json:"activation_height"`
	ExpiryTime       json.RawMessage `json:"expiry_time"`
	ListSHA256       string          `json:"list_sha256"`
	ListCount        int             `json:"list_count"`
	ExitCodes        []exitCode      `json:"exit_codes"`
	TestValues       bool            `json:"test_values"`
}

type exitCode struct {
	Checksum string `json:"checksum"`
	Kind     string `json:"kind"`
}

var manifestKeys = []string{
	"chain_id", "recovery_address", "fee_payers", "activation_height", "expiry_time",
	"list_sha256", "list_count", "exit_codes", "test_values",
}

var exitCodeKeys = []string{"checksum", "kind"}

func checkKeys(value any, keys []string) error {
	obj, ok := value.(map[string]any)
	if !ok {
		return fmt.Errorf("expected a JSON object")
	}
	if len(obj) != len(keys) {
		return fmt.Errorf("expected exactly %d keys", len(keys))
	}
	for _, key := range slices.Sorted(maps.Keys(obj)) {
		if !slices.Contains(keys, key) || obj[key] == nil {
			return fmt.Errorf("unexpected key or null value for %q", key)
		}
	}
	return nil
}

func parseManifest(chainID string, list, parameters []byte, blocked map[string]bool) (*core.Config, error) {
	doc, err := core.StrictJSON(parameters)
	if err != nil {
		return nil, err
	}
	if err := checkKeys(doc, manifestKeys); err != nil {
		return nil, err
	}
	if entries, ok := doc.(map[string]any)["exit_codes"].([]any); ok {
		for _, entry := range entries {
			if err := checkKeys(entry, exitCodeKeys); err != nil {
				return nil, err
			}
		}
	}
	var p manifest
	if err := json.Unmarshal(parameters, &p); err != nil {
		return nil, err
	}
	if p.ChainID != chainID {
		return nil, fmt.Errorf("chain_id must be %q", chainID)
	}
	if p.TestValues {
		return nil, fmt.Errorf("test_values must be false")
	}
	expectedRecovery := recoveryAddress
	expectedPayers := []string{firstFeePayer, secondFeePayer}
	if chainID == piscoChainID {
		expectedRecovery = "terra1z308dff2zwldwdurkjgqnx8jm0x4346px9ur4z"
		expectedPayers = []string{"terra1z23gvlaps2hfef07vsszjwfnq3w480aslywqk9", "terra1elg9d4eshwk8u02zrmzvgnnug0rqujzaf048wm"}
	}
	if p.RecoveryAddress != expectedRecovery || !slices.Equal(p.FeePayers, expectedPayers) {
		return nil, fmt.Errorf("unexpected recovery address or fee payers")
	}
	digest := sha256.Sum256(list)
	if p.ListSHA256 != hex.EncodeToString(digest[:]) {
		return nil, fmt.Errorf("list_sha256 does not match listed.txt")
	}
	lines := strings.Split(strings.TrimSuffix(string(list), "\n"), "\n")
	if p.ListCount != len(lines) {
		return nil, fmt.Errorf("list_count does not match listed.txt")
	}
	ac := authcodec.NewBech32Codec(AccountPrefix)
	decode := func(s string) ([]byte, error) {
		b, err := ac.StringToBytes(s)
		if err != nil {
			return nil, err
		}
		canonical, err := ac.BytesToString(b)
		if err != nil {
			return nil, err
		}
		if canonical != s || blocked[s] {
			return nil, fmt.Errorf("noncanonical or reserved address")
		}
		return b, nil
	}
	wallets := make([][]byte, 0, len(lines))
	seen := make(map[string]bool, len(lines))
	for i, line := range lines {
		wallet, err := decode(line)
		if err != nil {
			return nil, fmt.Errorf("listed.txt line %d: %w", i+1, err)
		}
		if seen[line] {
			return nil, fmt.Errorf("duplicate wallet at listed.txt line %d", i+1)
		}
		seen[line] = true
		wallets = append(wallets, wallet)
	}
	recovery, err := decode(p.RecoveryAddress)
	if err != nil {
		return nil, err
	}
	payers := make([][]byte, 0, len(p.FeePayers))
	for _, payer := range p.FeePayers {
		b, err := decode(payer)
		if err != nil {
			return nil, err
		}
		payers = append(payers, b)
	}
	for _, timing := range []struct {
		key string
		raw json.RawMessage
	}{
		{"activation_height", p.ActivationHeight},
		{"expiry_time", p.ExpiryTime},
	} {
		if string(timing.raw) == `"`+pendingTiming+`"` {
			return nil, fmt.Errorf("%s must be set before tagging", timing.key)
		}
	}
	var height, expiry int64
	if err := json.Unmarshal(p.ActivationHeight, &height); err != nil {
		return nil, fmt.Errorf("activation_height: %w", err)
	}
	if err := json.Unmarshal(p.ExpiryTime, &expiry); err != nil {
		return nil, fmt.Errorf("expiry_time: %w", err)
	}
	if chainID == ChainID && len(p.ExitCodes) == 0 {
		return nil, fmt.Errorf("verified contract exit codes are required")
	}
	cfg, err := core.NewConfig(wallets, recovery, payers, height, expiry)
	if err != nil {
		return nil, err
	}
	for _, code := range p.ExitCodes {
		sum, err := hex.DecodeString(code.Checksum)
		if err != nil || hex.EncodeToString(sum) != code.Checksum {
			return nil, fmt.Errorf("invalid contract exit checksum")
		}
		if _, ok := exitKinds[code.Kind]; !ok && code.Kind != cw20Kind {
			return nil, fmt.Errorf("unknown contract exit kind %q", code.Kind)
		}
		if err := cfg.AddExitCode(sum, code.Kind); err != nil {
			return nil, err
		}
	}
	return cfg, nil
}
