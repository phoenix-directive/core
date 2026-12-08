package recoverylock

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	wasmkeeper "github.com/CosmWasm/wasmd/x/wasm/keeper"
	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"

	"cosmossdk.io/math"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/terra-money/core/v2/app/recoverylock/core"
)

// WasmReader is the part of the wasm keeper the contract exit rule needs.
type WasmReader interface {
	GetContractInfo(ctx context.Context, contractAddress sdk.AccAddress) *wasmtypes.ContractInfo
	GetCodeInfo(ctx context.Context, codeID uint64) *wasmtypes.CodeInfo
}

// LazyWasm reads the wasm keeper, which is constructed after the lock.
type LazyWasm struct {
	Keeper *wasmkeeper.Keeper
}

func (w *LazyWasm) GetContractInfo(ctx context.Context, contractAddress sdk.AccAddress) *wasmtypes.ContractInfo {
	return w.Keeper.GetContractInfo(ctx, contractAddress)
}

func (w *LazyWasm) GetCodeInfo(ctx context.Context, codeID uint64) *wasmtypes.CodeInfo {
	return w.Keeper.GetCodeInfo(ctx, codeID)
}

// cw20Kind is the kind of CW20 token codes, whose exits core.CheckCW20Exit
// checks.
const cw20Kind = "cw20"

// exitField says what an exit message field may hold. Fields not listed
// for a message are refused; a listed field may be absent unless the
// contract itself requires it.
type exitField int

const (
	exitSigner      exitField = iota + 1 // absent, null, or the signer
	exitRecovery                         // the recovery address
	exitAddress                          // any account or contract address
	exitString                           // a non-empty string
	exitStrings                          // an array of non-empty strings
	exitUint                             // a positive integer in a decimal string, at most 128 bits
	exitNumber                           // a JSON integer from 0 to 2^64-1
	exitAbsent                           // absent or null
	exitCW20Asset                        // one CW20 address and a positive amount
	exitNativeAsset                      // one native denom and a positive amount
	exitCollaterals                      // a non-empty list of [CW20 address, positive amount] pairs
)

// required reports whether a field of this kind must be present: the
// fields that say where a token goes or which position is released.
func (f exitField) required() bool {
	switch f {
	case exitRecovery, exitCW20Asset, exitNativeAsset, exitCollaterals:
		return true
	}
	return false
}

// Limits on the size of free-form exit fields.
const (
	maxExitString  = 256
	maxExitStrings = 64
)

// exitKinds lists, per contract kind, the exit and claim messages a listed
// wallet may send to a contract whose code checksum is in exit_codes, and
// the fields each message may carry. Other fields and other messages are
// refused. Every listed message pays the sender (the listed wallet) or
// moves a token or position to the recovery address in the field marked
// exitRecovery; the code ids of each kind are listed in README.md.
var exitKinds = map[string]map[string]map[string]exitField{
	// Eris ve3 asset staking: unstake returns the staked CW20 asset to the
	// sender, or to the recipient field, which may only be the sender;
	// claim_rewards pays the accrued rewards to the sender.
	"ve3-asset-staking": {
		"unstake":       {"asset": exitCW20Asset, "recipient": exitSigner},
		"claim_rewards": {},
	},
	// Eris ve3 asset gauge: claim_rebase pays the accrued rebase to the
	// sender, or to the recipient field, which may only be the sender.
	"ve3-asset-gauge": {
		"claim_rebase": {"recipient": exitSigner},
	},
	// Eris ve3 voting escrow, a CW721 collection of lock positions:
	// transfer_nft moves a whole lock to the recovery address; withdraw of
	// an expired lock burns it and pays the escrowed asset to the sender.
	"ve3-voting-escrow": {
		"transfer_nft": {"recipient": exitRecovery, "token_id": exitString},
		"withdraw":     {"token_id": exitString},
		"revoke":       {"spender": exitAddress, "token_id": exitString},
		"revoke_all":   {"operator": exitAddress},
	},
	// Eris vote-escrow ampROAR: withdraw of an expired lock pays the
	// escrowed amount to the sender.
	"eris-voting-escrow": {
		"withdraw": {},
	},
	// Astroport generator: withdraw returns the sender's staked LP tokens
	// and pays the pending rewards to the sender; claim_rewards pays the
	// pending rewards of the listed LP tokens to the sender.
	"astroport-generator": {
		"withdraw":      {"lp_token": exitString, "amount": exitUint},
		"claim_rewards": {"lp_tokens": exitStrings},
	},
	// Astroport incentives: the same two messages as the generator.
	"astroport-incentives": {
		"withdraw":      {"lp_token": exitString, "amount": exitUint},
		"claim_rewards": {"lp_tokens": exitStrings},
	},
	// Astroport yASTRO, a CW20 whose balance is staked ASTRO: transfer to
	// the recovery address; unstake starts the unbonding of the sender's
	// balance; withdraw pays the matured unbondings to the sender; claim
	// pays the rewards to the sender, or to the recipient field, which may
	// only be the sender.
	"astroport-yastro": {
		"transfer":           {"recipient": exitRecovery, "amount": exitUint},
		"decrease_allowance": {"spender": exitAddress, "amount": exitUint, "expires": exitAbsent},
		"unstake":            {"amount": exitUint},
		"withdraw":           {},
		"claim":              {"recipient": exitSigner},
	},
	// DAO DAO rewards distributor: claim pays the sender's rewards of a
	// distribution to the sender.
	"dao-rewards-distributor": {
		"claim": {"id": exitNumber},
	},
	// DAO DAO CW721 staking: unstake returns the sender's staked tokens to
	// the sender, or creates a claim; claim_nfts returns the claimed tokens
	// to the sender.
	"dao-voting-cw721-staked": {
		"unstake":    {"token_ids": exitStrings},
		"claim_nfts": {},
	},
	// White Whale incentive: the snapshot moves nothing; claim pays the
	// rewards to the sender; close_position starts unbonding of the
	// sender's own position; withdraw returns it to the sender.
	"white-whale-incentive": {
		"take_global_weight_snapshot": {},
		"claim":                       {},
		"close_position":              {"unbonding_duration": exitNumber},
		"withdraw":                    {},
	},
	// White Whale fee distributor: claim pays the bonding rewards to the
	// sender.
	"white-whale-fee-distributor": {
		"claim": {},
	},
	// White Whale lair: unbond starts unbonding of the sender's own bond;
	// withdraw pays the matured unbondings of a denom to the sender.
	"white-whale-lair": {
		"unbond":   {"asset": exitNativeAsset},
		"withdraw": {"denom": exitString},
	},
	// Terra Enterprise funds distributor: claim_rewards pays the user,
	// which the contract requires to be the sender.
	"enterprise-funds-distributor": {
		"claim_rewards": {"user": exitSigner, "native_denoms": exitStrings, "cw20_assets": exitStrings},
	},
	// Terra Enterprise token staking membership: unstake starts the
	// unlocking of the sender's stake; claim pays the unlocked tokens to
	// the user, which may only be the sender.
	"enterprise-token-staking": {
		"unstake": {"amount": exitUint},
		"claim":   {"user": exitSigner},
	},
	// CAPA overseer: unlock_collateral unlocks the sender's own collateral
	// within its borrow limit; no tokens move.
	"capa-overseer": {
		"unlock_collateral": {"collaterals": exitCollaterals},
	},
	// CAPA custody: withdraw_collateral pays the sender's unlocked
	// collateral to the sender.
	"capa-custody": {
		"withdraw_collateral": {"amount": exitUint},
	},
	// CAPA crystal rewards: claim pays the sender's earmarked rewards to
	// the sender.
	"capa-crystal-rewards": {
		"claim": {},
	},
	// CW721 collections: a token goes to the recovery address; approvals
	// and operators the wallet granted can be removed.
	"cw721": {
		"transfer_nft": {"recipient": exitRecovery, "token_id": exitString},
		"revoke":       {"spender": exitAddress, "token_id": exitString},
		"revoke_all":   {"operator": exitAddress},
	},
}

// contractKind returns the kind registered in exit_codes for the code the
// contract runs now.
func (l *Lock) contractKind(ctx sdk.Context, c *core.Config, contract string) (string, bool) {
	if l.wasm == nil {
		return "", false
	}
	addr, err := l.AddrBytes(contract)
	if err != nil {
		return "", false
	}
	info := l.wasm.GetContractInfo(ctx, addr)
	if info == nil {
		return "", false
	}
	code := l.wasm.GetCodeInfo(ctx, info.CodeID)
	if code == nil {
		return "", false
	}
	return c.ExitKind(code.CodeHash)
}

// checkPositionExit checks a contract execute message of a listed signer
// against the exit messages of the contract kind. The JSON is parsed
// strictly (duplicate keys at any level and trailing data are refused); the
// message must have exactly one top-level key holding an object.
func (l *Lock) checkPositionExit(c *core.Config, kind string, msg, signer []byte) error {
	msgs := exitKinds[kind]
	v, err := core.StrictJSON(msg)
	if err != nil {
		return lockedf("contract message: %v", err)
	}
	top, ok := v.(map[string]any)
	if !ok || len(top) != 1 {
		return lockedf("contract message must be an object with exactly one key")
	}
	for _, key := range slices.Sorted(maps.Keys(top)) {
		fields, ok := msgs[key]
		if !ok {
			return lockedf("contract message %q is not an exit message of a %s contract (only %s)", key, kind, exitNames(msgs))
		}
		body, ok := top[key].(map[string]any)
		if !ok {
			return lockedf("contract message %q must hold an object", key)
		}
		for _, name := range slices.Sorted(maps.Keys(fields)) {
			if _, present := body[name]; !present && fields[name].required() {
				return lockedf("contract message %q field %s is required", key, name)
			}
		}
		for _, name := range slices.Sorted(maps.Keys(body)) {
			kindOf, ok := fields[name]
			if !ok {
				return lockedf("contract message %q field %s is not allowed", key, name)
			}
			if err := l.checkExitField(c, kindOf, body[name], signer); err != nil {
				return lockedf("contract message %q field %s %v", key, name, err)
			}
		}
	}
	return nil
}

// checkExitField checks one field value against its kind.
func (l *Lock) checkExitField(c *core.Config, kind exitField, val any, signer []byte) error {
	switch kind {
	case exitSigner:
		if val == nil {
			return nil
		}
		if _, ok := val.(string); !ok {
			return fmt.Errorf("must be an address")
		}
		addr, ok := l.exitAddr(val)
		if !ok || !bytes.Equal(addr, signer) {
			return fmt.Errorf("may only be the wallet")
		}
	case exitRecovery:
		addr, ok := l.exitAddr(val)
		if !ok || !c.IsRecovery(addr) {
			return fmt.Errorf("must be the recovery address")
		}
	case exitAddress:
		if _, ok := l.exitAddr(val); !ok {
			return fmt.Errorf("must be an address")
		}
	case exitString:
		if !exitText(val) {
			return fmt.Errorf("must be a non-empty string")
		}
	case exitStrings:
		list, ok := val.([]any)
		if !ok || len(list) > maxExitStrings {
			return fmt.Errorf("must be a list of at most %d strings", maxExitStrings)
		}
		for _, item := range list {
			if !exitText(item) {
				return fmt.Errorf("must be a list of non-empty strings")
			}
		}
	case exitUint:
		if !exitAmount(val) {
			return fmt.Errorf("must be a positive integer string")
		}
	case exitNumber:
		n, ok := val.(json.Number)
		if !ok {
			return fmt.Errorf("must be an integer")
		}
		if _, err := strconv.ParseUint(n.String(), 10, 64); err != nil {
			return fmt.Errorf("must be an integer")
		}
	case exitAbsent:
		if val != nil {
			return fmt.Errorf("must be absent")
		}
	case exitCW20Asset:
		if !l.validCW20Asset(val) {
			return fmt.Errorf("requires a CW20 asset and positive amount")
		}
	case exitNativeAsset:
		if !validNativeAsset(val) {
			return fmt.Errorf("requires a native asset and positive amount")
		}
	case exitCollaterals:
		list, ok := val.([]any)
		if !ok || len(list) == 0 || len(list) > maxExitStrings {
			return fmt.Errorf("must be a list of 1 to %d collaterals", maxExitStrings)
		}
		for _, item := range list {
			pair, ok := item.([]any)
			if !ok || len(pair) != 2 {
				return fmt.Errorf("must be a list of [token, amount] pairs")
			}
			if _, ok := l.exitAddr(pair[0]); !ok || !exitAmount(pair[1]) {
				return fmt.Errorf("must be a list of [token, amount] pairs")
			}
		}
	default:
		return fmt.Errorf("has no check")
	}
	return nil
}

// exitAddr decodes a string field holding an address.
func (l *Lock) exitAddr(val any) ([]byte, bool) {
	s, ok := val.(string)
	if !ok {
		return nil, false
	}
	addr, err := l.AddrBytes(s)
	return addr, err == nil
}

func exitText(val any) bool {
	s, ok := val.(string)
	return ok && s != "" && len(s) <= maxExitString
}

// exitAmount reports whether val is a decimal string holding a positive
// integer of at most 128 bits.
func exitAmount(val any) bool {
	amount, ok := val.(string)
	if !ok || amount == "" || len(amount) > 39 || strings.Trim(amount, "0123456789") != "" {
		return false
	}
	n, ok := math.NewIntFromString(amount)
	return ok && n.IsPositive() && n.BigInt().BitLen() <= 128
}

func (l *Lock) validCW20Asset(value any) bool {
	asset, ok := value.(map[string]any)
	if !ok || len(asset) != 2 {
		return false
	}
	info, ok := asset["info"].(map[string]any)
	if !ok || len(info) != 1 {
		return false
	}
	if _, ok := l.exitAddr(info["cw20"]); !ok {
		return false
	}
	return exitAmount(asset["amount"])
}

// ExitKindNames returns the contract kinds of the exit catalog, sorted.
func ExitKindNames() []string {
	return slices.Sorted(slices.Values(append(slices.Collect(maps.Keys(exitKinds)), cw20Kind)))
}

// ExitMessageNames returns the exit messages of a contract kind, sorted.
func ExitMessageNames(kind string) []string {
	if kind == cw20Kind {
		return core.CW20ExitNames()
	}
	return slices.Sorted(maps.Keys(exitKinds[kind]))
}

// validNativeAsset reports whether value is
// {"info":{"native_token":{"denom":<string>}},"amount":<uint>}.
func validNativeAsset(value any) bool {
	asset, ok := value.(map[string]any)
	if !ok || len(asset) != 2 {
		return false
	}
	info, ok := asset["info"].(map[string]any)
	if !ok || len(info) != 1 {
		return false
	}
	native, ok := info["native_token"].(map[string]any)
	if !ok || len(native) != 1 || !exitText(native["denom"]) {
		return false
	}
	return exitAmount(asset["amount"])
}

func exitNames(msgs map[string]map[string]exitField) string {
	return strings.Join(slices.Sorted(maps.Keys(msgs)), ", ")
}

// checkDelegatedRewards refuses a delegated withdrawal whose owner is listed.
func (l *Lock) checkDelegatedRewards(msg sdk.Msg) error {
	execute, ok := msg.(*wasmtypes.MsgExecuteContract)
	if !ok {
		return nil
	}
	var top map[string]json.RawMessage
	if json.Unmarshal(execute.Msg, &top) != nil {
		return nil
	}
	raw, ok := top["withdraw_rewards"]
	if !ok {
		return nil
	}
	var body map[string]json.RawMessage
	if json.Unmarshal(raw, &body) != nil {
		return nil
	}
	owner, ok := l.addressField(body, "owner")
	if !ok || !l.Cfg.IsListed(owner) {
		return nil
	}
	return lockedf("withdraw_rewards of a listed owner requires direct recovery")
}

// checkSpends runs the checks that apply to contract executes by any sender:
// cw20 allowance spends and delegated reward withdrawals of listed owners.
func (l *Lock) checkSpends(msg sdk.Msg) error {
	if err := l.checkCW20Allowance(msg); err != nil {
		return err
	}
	return l.checkDelegatedRewards(msg)
}
