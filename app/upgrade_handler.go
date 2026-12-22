package app

import (
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	upgradetypes "github.com/cosmos/cosmos-sdk/x/upgrade/types"
	ratelimittypes "github.com/cosmos/ibc-go/v11/modules/apps/rate-limiting/types"
	terraappconfig "github.com/terra-money/core/v2/app/config"
	v2_21 "github.com/terra-money/core/v2/app/upgrades/v2.21"
	v2_22 "github.com/terra-money/core/v2/app/upgrades/v2.22"
	v2_22_1 "github.com/terra-money/core/v2/app/upgrades/v2.22.1"
	v2_22_2 "github.com/terra-money/core/v2/app/upgrades/v2.22.2"
	v2_23 "github.com/terra-money/core/v2/app/upgrades/v2.23"
	v2_23_2 "github.com/terra-money/core/v2/app/upgrades/v2.23.2"
	liquidstakingtypes "github.com/terra-money/core/v2/x/liquidstaking/types"
)

// RegisterUpgradeHandlers returns upgrade handlers
func (app *TerraApp) RegisterUpgradeHandlers() {
	app.Keepers.UpgradeKeeper.SetUpgradeHandler(
		terraappconfig.Upgrade2_21,
		v2_21.CreateUpgradeHandler(
			app.GetModuleManager(),
			app.GetConfigurator(),
			app.Keepers,
		),
	)
	app.Keepers.UpgradeKeeper.SetUpgradeHandler(
		terraappconfig.Upgrade2_22,
		v2_22.CreateUpgradeHandler(
			app.GetModuleManager(),
			app.GetConfigurator(),
			app.Keepers,
		),
	)
	app.Keepers.UpgradeKeeper.SetUpgradeHandler(
		terraappconfig.Upgrade2_22_1,
		v2_22_1.CreateUpgradeHandler(app.GetModuleManager(), app.GetConfigurator()),
	)
	app.Keepers.UpgradeKeeper.SetUpgradeHandler(
		terraappconfig.Upgrade2_22_2,
		v2_22_2.CreateUpgradeHandler(app.GetModuleManager(), app.GetConfigurator()),
	)
	// The SDK checks for the previous on-chain handler at startup.
	if app.ChainID() == "pisco-1" {
		app.Keepers.UpgradeKeeper.SetUpgradeHandler(terraappconfig.Upgrade2_22_2_rc,
			v2_22_2.CreateUpgradeHandler(app.GetModuleManager(), app.GetConfigurator()))
	}
	app.Keepers.UpgradeKeeper.SetUpgradeHandler(
		terraappconfig.Upgrade2_23,
		v2_23.CreateUpgradeHandler(app.GetModuleManager(), app.GetConfigurator(), app.Keepers),
	)
	app.Keepers.UpgradeKeeper.SetUpgradeHandler(
		terraappconfig.Upgrade2_23_2,
		v2_23_2.CreateUpgradeHandler(app.GetModuleManager()),
	)
	app.Keepers.UpgradeKeeper.SetUpgradeHandler(
		terraappconfig.Upgrade2_23_3,
		v2_23_2.CreateUpgradeHandler(app.GetModuleManager()),
	)
}

func (app *TerraApp) RegisterUpgradeStores() {
	upgradeInfo, err := app.Keepers.UpgradeKeeper.ReadUpgradeInfoFromDisk()
	if err != nil {
		panic(err)
	}

	// Add stores for new modules
	if upgradeInfo.Name == terraappconfig.Upgrade2_23 && !app.Keepers.UpgradeKeeper.IsSkipHeight(upgradeInfo.Height) {
		storeUpgrades := storetypes.StoreUpgrades{
			Added: []string{ratelimittypes.StoreKey, liquidstakingtypes.StoreKey},
		}
		app.SetStoreLoader(upgradetypes.UpgradeStoreLoader(upgradeInfo.Height, &storeUpgrades))
	}
}
