package v2_23_test

import (
	"bytes"
	"encoding/json"
	"testing"

	"cosmossdk.io/collections"
	"github.com/stretchr/testify/require"

	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdktest "github.com/cosmos/cosmos-sdk/testutil"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authkeeper "github.com/cosmos/cosmos-sdk/x/auth/keeper"
	auth "github.com/cosmos/cosmos-sdk/x/auth/types"
	upgradetypes "github.com/cosmos/cosmos-sdk/x/upgrade/types"

	upgrade "github.com/terra-money/core/v2/app/upgrades/v2.23"
	"github.com/terra-money/core/v2/x/alliance/testutil"
	ls "github.com/terra-money/core/v2/x/liquidstaking/types"
)

func assertAccount(t *testing.T, ctx sdk.Context, ak authkeeper.AccountKeeper, addr sdk.AccAddress, id, sequence uint64) {
	t.Helper()
	acc := ak.GetAccount(ctx, addr)
	require.NotNil(t, acc)
	require.Equal(t, id, acc.GetAccountNumber())
	require.Equal(t, sequence, acc.GetSequence())
	resp, err := authkeeper.NewQueryServer(ak).AccountAddressByID(ctx, &auth.QueryAccountAddressByIDRequest{AccountId: id})
	require.NoError(t, err)
	require.Equal(t, addr.String(), resp.AccountAddress)
}

func TestPhoenixAccountNumbers(t *testing.T) {
	app := testutil.Setup(t)
	ctx := app.NewContext(false)
	ak := app.AccountKeeper
	// Recreate the pre-upgrade state without the three xLUNA accounts.
	names := []string{ls.DelegatorAccount, ls.RewardsAccount, ls.ClaimsAccount}
	for _, name := range names {
		ak.RemoveAccount(ctx, ak.GetModuleAccount(ctx, name))
	}
	params := ak.GetParams(ctx)
	params.SigVerifyCostMlDsa65 = 0
	require.NoError(t, ak.Params.Set(ctx, params))
	// A sparse index and deleted high IDs make both count and max+1 wrong.
	existing := auth.NewBaseAccount(bytes.Repeat([]byte{0x42}, 20), nil, 10001, 43)
	ak.SetAccount(ctx, existing)
	const next uint64 = 10020
	require.NoError(t, ak.AccountNumber.Set(ctx, next))
	before := ak.GetAllAccounts(ctx)
	var first []byte
	for range 2 {
		r, _ := ctx.CacheContext()
		vm := app.GetModuleManager().GetVersionMap()
		vm[auth.ModuleName] = 5
		delete(vm, ls.ModuleName)
		handler := upgrade.CreateUpgradeHandler(app.GetModuleManager(), app.GetConfigurator(), app.Keepers)
		after, err := handler(r, upgradetypes.Plan{Name: "v2.23"}, vm)
		require.NoError(t, err)
		require.EqualValues(t, 7, after[auth.ModuleName])
		require.EqualValues(t, auth.DefaultSigVerifyCostMlDsa65, ak.GetParams(r).SigVerifyCostMlDsa65)
		for _, acc := range before {
			assertAccount(t, r, ak, acc.GetAddress(), acc.GetAccountNumber(), acc.GetSequence())
		}
		for i, name := range names {
			assertAccount(t, r, ak, ak.GetModuleAddress(name), next+uint64(i), 0)
		}
		export := app.AppCodec().MustMarshalJSON(ak.ExportGenesis(r))
		if first == nil {
			first = export
		} else {
			require.Equal(t, first, export)
		}
	}
}

func TestPhoenixCounterPreflight(t *testing.T) {
	app := testutil.Setup(t)
	ctx := app.NewContext(false)
	ak := app.AccountKeeper
	m := authkeeper.NewMigrator(ak, nil)
	require.NoError(t, (collections.Item[uint64])(ak.AccountNumber).Remove(ctx))
	require.ErrorIs(t, m.Migrate5to6(ctx), collections.ErrNotFound)
	ak.SetAccount(ctx, auth.NewBaseAccount(bytes.Repeat([]byte{0x44}, 20), nil, 60000, 0))
	for _, n := range []uint64{59999, 60000, 1 << 53} {
		require.NoError(t, ak.AccountNumber.Set(ctx, n))
		require.Error(t, m.Migrate5to6(ctx))
	}
}

func TestPhoenixGenesisCounter(t *testing.T) {
	app := testutil.Setup(t)
	ak := app.AccountKeeper
	empty := func() sdk.Context {
		return sdktest.DefaultContext(app.Keepers.GetKVStoreKey()[auth.StoreKey], storetypes.NewTransientStoreKey("transient"))
	}
	ctx := empty()
	addr := sdk.AccAddress(bytes.Repeat([]byte{0x51}, 20))
	state := auth.NewGenesisState(auth.DefaultParams(), auth.GenesisAccounts{auth.NewBaseAccount(addr, nil, 9000, 74)})
	// Phoenix exports predate the optional next_account_number field.
	var legacy map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(app.AppCodec().MustMarshalJSON(state), &legacy))
	delete(legacy, "next_account_number")
	oldJSON, err := json.Marshal(legacy)
	require.NoError(t, err)
	var fromOld auth.GenesisState
	app.AppCodec().MustUnmarshalJSON(oldJSON, &fromOld)
	ak.InitGenesis(ctx, fromOld)
	assertAccount(t, ctx, ak, addr, 9000, 74)
	assertAccount(t, ctx, ak, ak.GetModuleAddress(auth.FeeCollectorName), 9001, 0)
	removed := ak.NewAccountWithAddress(ctx, bytes.Repeat([]byte{0x52}, 20))
	ak.SetAccount(ctx, removed)
	ak.RemoveAccount(ctx, removed)
	// Round-trip through the same JSON codec as export and restart.
	raw := app.AppCodec().MustMarshalJSON(ak.ExportGenesis(ctx))
	var imported auth.GenesisState
	app.AppCodec().MustUnmarshalJSON(raw, &imported)
	restarted := empty()
	ak.InitGenesis(restarted, imported)
	assertAccount(t, restarted, ak, addr, 9000, 74)
	require.EqualValues(t, 9003, ak.NewAccountWithAddress(restarted, bytes.Repeat([]byte{0x53}, 20)).GetAccountNumber())
}

func TestAccountCreationGas(t *testing.T) {
	app := testutil.Setup(t)
	ak := app.AccountKeeper
	ctx := app.NewContext(false)
	addr := sdk.AccAddress(bytes.Repeat([]byte{0x5a}, 20))
	cost := func(old bool) uint64 {
		r, _ := ctx.CacheContext()
		r = r.WithGasMeter(storetypes.NewInfiniteGasMeter())
		acc := auth.NewBaseAccountWithAddress(addr)
		if old {
			require.NoError(t, acc.SetAccountNumber(auth.GenerateID(r, acc)))
		} else {
			ak.NewAccount(r, acc)
		}
		ak.SetAccount(r, acc)
		return r.GasMeter().GasConsumed()
	}
	old, next := cost(true), cost(false)
	t.Logf("new account and index write: RC7 %d, sequential %d, delta %+d SDK gas", old, next, int64(next)-int64(old))
}

func TestPhoenixExhaustedCounterRoundTrip(t *testing.T) {
	const last uint64 = 1<<53 - 1
	app := testutil.Setup(t)
	ak := app.AccountKeeper
	empty := func() sdk.Context {
		return sdktest.DefaultContext(app.Keepers.GetKVStoreKey()[auth.StoreKey], storetypes.NewTransientStoreKey("transient"))
	}
	ctx := empty()
	ak.InitGenesis(ctx, *auth.DefaultGenesisState())
	require.NoError(t, ak.AccountNumber.Set(ctx, last))
	addr := sdk.AccAddress(bytes.Repeat([]byte{0x54}, 20))
	final := ak.NewAccountWithAddress(ctx, addr)
	require.Equal(t, last, final.GetAccountNumber())
	ak.SetAccount(ctx, final)

	for _, deleted := range []bool{false, true} {
		if deleted {
			ak.RemoveAccount(ctx, final)
		}
		raw := app.AppCodec().MustMarshalJSON(ak.ExportGenesis(ctx))
		var state auth.GenesisState
		app.AppCodec().MustUnmarshalJSON(raw, &state)
		require.Equal(t, last+1, state.NextAccountNumber)
		restarted := empty()
		ak.InitGenesis(restarted, state)
		if deleted {
			require.Nil(t, ak.GetAccount(restarted, addr))
		} else {
			assertAccount(t, restarted, ak, addr, last, 0)
		}
		require.PanicsWithValue(t, "Terra account number space exhausted", func() {
			ak.NewAccountWithAddress(restarted, bytes.Repeat([]byte{0x55}, 20))
		})
		state.NextAccountNumber = last + 2
		require.PanicsWithValue(t, "invalid next Terra genesis account number", func() {
			ak.InitGenesis(empty(), state)
		})
	}
	invalid := auth.NewGenesisState(auth.DefaultParams(), auth.GenesisAccounts{auth.NewBaseAccount(addr, nil, last+1, 0)})
	require.PanicsWithValue(t, "invalid Terra genesis account number", func() {
		ak.InitGenesis(empty(), *invalid)
	})
}
