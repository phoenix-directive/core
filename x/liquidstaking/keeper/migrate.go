package keeper

import (
	"fmt"
	"slices"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"

	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

// MigratePrototype imports the state of the deposit-only prototype, consensus
// version 1. That module stored one key, its issuance switch and fixed
// roster. Its pool is the delegations of the delegator account and the
// receipt supply, which stay where they are.
//
// The import starts the module from its default genesis and then:
//   - gives the delegator account the burn permission the prototype's stored
//     account lacks, without which no batch could close;
//   - points the pool's rewards at the rewards account. Rewards that accrued
//     under the prototype stay pending in x/distribution and enter the price
//     at the first settlement, which the first deposit runs before it prices;
//   - moves any bond-denom balance of the delegator account to the rewards
//     account. The prototype never counted such a balance as backing;
//   - records every delegation as a position and the receipt supply as
//     issued;
//   - mints min_locked_shares into module custody, so that supply cannot
//     return to zero. The existing holders give up that many base units of
//     value between them, as a first depositor does on a new chain;
//   - schedules the prototype's roster as policy revision 1 for the first
//     boundary. Until then no validator is eligible and deposits are refused.
//
// Deposits stay switched off when governance had switched the prototype off,
// and the module is paused when the imported state does not pass the
// invariants. Stake the prototype
// delegated has no arrival records, so a slash for an infraction that
// predates it is shared natively, as it was under the prototype.
//
// Only a failure to read or write state returns an error and stops the
// upgrade. A roster the module cannot schedule is reported and left out.
func (k *Keeper) MigratePrototype(ctx sdk.Context) error {
	store := k.store.OpenKVStore(ctx)
	key := types.ParamsKey.Bytes()
	raw, err := store.Get(key)
	if err != nil {
		return err
	}
	var old types.PrototypeParams
	if raw != nil {
		if err := k.cdc.Unmarshal(raw, &old); err != nil {
			return fmt.Errorf("liquidstaking: cannot read the prototype's parameters: %w", err)
		}
		if err := store.Delete(key); err != nil {
			return err
		}
	}

	// The stored module account carries the permissions it was created with.
	for _, name := range []string{types.DelegatorAccount, types.RewardsAccount, types.ClaimsAccount} {
		_, want := k.account.GetModuleAddressAndPermissions(name)
		account, ok := k.account.GetModuleAccount(ctx, name).(*authtypes.ModuleAccount)
		if !ok {
			return fmt.Errorf("liquidstaking: module account %s has an unexpected type", name)
		}
		if !slices.Equal(account.Permissions, want) {
			account.Permissions = slices.Clone(want)
			k.account.SetModuleAccount(ctx, account)
		}
	}

	genesis := types.DefaultGenesis()
	if err := k.InitGenesis(ctx, *genesis); err != nil {
		return err
	}
	denom, err := k.staking.BondDenom(ctx)
	if err != nil {
		return err
	}
	swept := k.bank.GetBalance(ctx, k.delegator, denom)
	if swept.IsPositive() {
		if err := k.bank.SendCoinsFromModuleToModule(ctx, types.DelegatorAccount, types.RewardsAccount, sdk.NewCoins(swept)); err != nil {
			return err
		}
	}

	delegations, err := k.staking.GetAllDelegatorDelegations(ctx, k.delegator)
	if err != nil {
		return err
	}
	for _, d := range delegations {
		addr, err := sdk.ValAddressFromBech32(d.ValidatorAddress)
		if err != nil {
			return err
		}
		if err := k.recordShares(ctx, addr, d.Shares); err != nil {
			return err
		}
	}

	supply, locked := k.Supply(ctx).Amount, math.ZeroInt()
	if supply.IsPositive() {
		locked = genesis.Params.MinLockedShares
		if err := k.bank.MintCoins(ctx, types.DelegatorAccount, sdk.NewCoins(sdk.NewCoin(types.ReceiptDenom, locked))); err != nil {
			return err
		}
		supply = supply.Add(locked)
	}
	if err := k.adjust(ctx, func(a *types.Accounting) { a.Supply, a.LockedShares = supply, locked }); err != nil {
		return err
	}
	epoch, err := k.Epoch.Get(ctx)
	if err != nil {
		return err
	}
	epoch.SupplyAtBoundary = supply
	if err := k.Epoch.Set(ctx, epoch); err != nil {
		return err
	}

	roster := "none"
	if len(old.Targets) > 0 {
		revision := types.PolicyRevision{Version: 1, FirstEpoch: epoch.Number + 1, Weights: old.Targets}
		if err := k.SchedulePolicyRevision(ctx, revision); err != nil {
			k.Logger(ctx).Error("the prototype's roster was not scheduled", "error", err)
			roster = "refused: " + err.Error()
		} else {
			roster = fmt.Sprintf("revision 1, %d validators", len(old.Targets))
		}
	}

	// Governance had switched the prototype's deposits off: they stay off,
	// under the same switch, until governance turns them on with
	// MsgSetParams.
	if !old.Enabled && len(old.Targets) > 0 {
		params, err := k.Params.Get(ctx)
		if err != nil {
			return err
		}
		params.DepositsDisabled = true
		if err := k.Params.Set(ctx, params); err != nil {
			return err
		}
	}
	check, _ := ctx.CacheContext()
	if err := k.checkInvariants(check); err != nil {
		if err := k.setPause(ctx, "imported state failed the invariant check: "+err.Error()); err != nil {
			return err
		}
	}
	ctx.EventManager().EmitEvent(sdk.NewEvent("liquidstaking_prototype_imported",
		sdk.NewAttribute("positions", fmt.Sprint(len(delegations))),
		sdk.NewAttribute("supply", supply.String()),
		sdk.NewAttribute("locked_shares", locked.String()),
		sdk.NewAttribute("swept", swept.Amount.String()),
		sdk.NewAttribute("roster", roster)))
	return nil
}
