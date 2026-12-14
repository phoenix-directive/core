package keeper

import (
	"context"
	"fmt"

	"cosmossdk.io/core/store"

	"github.com/terra-money/core/v2/x/alliance/types"

	"cosmossdk.io/log/v2"

	"github.com/cosmos/cosmos-sdk/codec"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

type Keeper struct {
	storeService       store.KVStoreService
	cdc                codec.BinaryCodec
	accountKeeper      types.AccountKeeper
	bankKeeper         types.BankKeeper
	stakingKeeper      types.StakingKeeper
	distributionKeeper types.DistributionKeeper
	feeCollectorName   string // name of the FeeCollector ModuleAccount
	authorityAddr      string // name of the Gov ModuleAccount for permissioned messages
}

func NewKeeper(
	cdc codec.BinaryCodec,
	storeService store.KVStoreService,
	accountKeeper types.AccountKeeper,
	bankKeeper types.BankKeeper,
	stakingKeeper types.StakingKeeper,
	distributionKeeper types.DistributionKeeper,
	feeCollectorName string,
	authorityAddr string,
) Keeper {
	// make sure the fee collector module account exists
	if accountKeeper.GetModuleAddress(feeCollectorName) == nil {
		panic(fmt.Sprintf("%s module account has not been set", feeCollectorName))
	}

	return Keeper{
		storeService:       storeService,
		cdc:                cdc,
		accountKeeper:      accountKeeper,
		bankKeeper:         bankKeeper,
		stakingKeeper:      stakingKeeper,
		distributionKeeper: distributionKeeper,
		feeCollectorName:   feeCollectorName,
		authorityAddr:      authorityAddr,
	}
}

func (k Keeper) Logger(ctx sdk.Context) log.Logger {
	return ctx.Logger().With("module", fmt.Sprintf("x/%s", types.ModuleName))
}

func (k Keeper) StakingHooks() Hooks {
	return Hooks{
		k: k,
	}
}

func (k Keeper) StoreService() store.KVStoreService {
	return k.storeService
}

func (k Keeper) GetAuthority() string {
	return k.authorityAddr
}

// isolated runs fn on a branch of ctx's state and keeps what fn wrote only if
// it returns without an error or a panic.
func isolated(ctx context.Context, fn func(ctx context.Context) error) (err error) {
	branch, write := sdk.UnwrapSDKContext(ctx).CacheContext()
	defer func() {
		if r := recover(); r != nil {
			switch r.(type) {
			case storetypes.ErrorOutOfGas, storetypes.ErrorGasOverflow:
				// The transaction is out of gas, which is not ours to absorb.
				panic(r)
			}
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	if err = fn(branch); err != nil {
		return err
	}
	write()
	return nil
}
