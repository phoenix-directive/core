package app

import (
	icq "github.com/cosmos/ibc-apps/modules/async-icq/v8"
	icqtypes "github.com/cosmos/ibc-apps/modules/async-icq/v8/types"
	capabilitytypes "github.com/cosmos/ibc-go/modules/capability/types"
	ibcfee "github.com/cosmos/ibc-go/v11/modules/apps/29-fee"
	ibcfeetypes "github.com/cosmos/ibc-go/v11/modules/apps/29-fee/types"

	// #nosec G702

	"github.com/cosmos/cosmos-sdk/types/module"
	"github.com/cosmos/cosmos-sdk/x/auth"
	authsims "github.com/cosmos/cosmos-sdk/x/auth/simulation"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	"github.com/cosmos/cosmos-sdk/x/auth/vesting"
	"github.com/cosmos/cosmos-sdk/x/authz"
	authzmodule "github.com/cosmos/cosmos-sdk/x/authz/module"
	"github.com/cosmos/cosmos-sdk/x/bank"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	"github.com/cosmos/cosmos-sdk/x/crisis"
	crisistypes "github.com/cosmos/cosmos-sdk/x/crisis/types"
	distr "github.com/cosmos/cosmos-sdk/x/distribution"
	distrtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"
	"github.com/cosmos/cosmos-sdk/x/evidence"
	feegrantmodule "github.com/cosmos/cosmos-sdk/x/feegrant/module"
	"github.com/cosmos/cosmos-sdk/x/genutil"
	genutiltypes "github.com/cosmos/cosmos-sdk/x/genutil/types"
	"github.com/cosmos/ibc-go/modules/capability"

	"github.com/cosmos/cosmos-sdk/x/gov"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"

	"github.com/cosmos/cosmos-sdk/x/mint"
	minttypes "github.com/cosmos/cosmos-sdk/x/mint/types"

	consensus "github.com/cosmos/cosmos-sdk/x/consensus"

	"github.com/cosmos/cosmos-sdk/x/params"
	"github.com/cosmos/cosmos-sdk/x/slashing"
	slashingtypes "github.com/cosmos/cosmos-sdk/x/slashing/types"
	"github.com/cosmos/cosmos-sdk/x/staking"

	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
	"github.com/cosmos/cosmos-sdk/x/upgrade"

	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	ibchookstypes "github.com/cosmos/ibc-apps/modules/ibc-hooks/v11/types"
	ica "github.com/cosmos/ibc-go/v11/modules/apps/27-interchain-accounts"
	icatypes "github.com/cosmos/ibc-go/v11/modules/apps/27-interchain-accounts/types"
	"github.com/cosmos/ibc-go/v11/modules/apps/packet-forward-middleware"
	packetforwardtypes "github.com/cosmos/ibc-go/v11/modules/apps/packet-forward-middleware/types"
	ibctransfer "github.com/cosmos/ibc-go/v11/modules/apps/transfer"
	ibctransfertypes "github.com/cosmos/ibc-go/v11/modules/apps/transfer/types"
	ibc "github.com/cosmos/ibc-go/v11/modules/core"

	alliancetypes "github.com/terra-money/core/v2/x/alliance/types"
	feesharetypes "github.com/terra-money/core/v2/x/feeshare/types"
	tokenfactorytypes "github.com/terra-money/core/v2/x/tokenfactory/types"

	vestingtypes "github.com/cosmos/cosmos-sdk/x/auth/vesting/types"
	consensusparamtypes "github.com/cosmos/cosmos-sdk/x/consensus/types"
	evidencetypes "github.com/cosmos/cosmos-sdk/x/evidence/types"
	paramstypes "github.com/cosmos/cosmos-sdk/x/params/types"
	upgradetypes "github.com/cosmos/cosmos-sdk/x/upgrade/types"

	solomachine "github.com/cosmos/ibc-go/v11/modules/light-clients/06-solomachine"
	ibctm "github.com/cosmos/ibc-go/v11/modules/light-clients/07-tendermint"

	ibchooks "github.com/cosmos/ibc-apps/modules/ibc-hooks/v11"
	ratelimit "github.com/cosmos/ibc-go/v11/modules/apps/rate-limiting"
	ratelimittypes "github.com/cosmos/ibc-go/v11/modules/apps/rate-limiting/types"

	"github.com/CosmWasm/wasmd/x/wasm"
	custombankmodule "github.com/terra-money/core/v2/x/bank"
	customwasmodule "github.com/terra-money/core/v2/x/wasm"

	"github.com/terra-money/core/v2/x/tokenfactory"

	"github.com/terra-money/core/v2/x/alliance"
	feeshare "github.com/terra-money/core/v2/x/feeshare"
	"github.com/terra-money/core/v2/x/liquidstaking"
	liquidstakingtypes "github.com/terra-money/core/v2/x/liquidstaking/types"

	ibcexported "github.com/cosmos/ibc-go/v11/modules/core/exported"
	terrappsparams "github.com/terra-money/core/v2/app/params"

	"github.com/cosmos/cosmos-sdk/x/feegrant"
)

// ModuleBasics defines the module BasicManager is in charge of setting up basic,
// non-dependant module elements, such as codec registration
// and genesis verification.
var ModuleBasics = module.NewBasicManager(
	auth.AppModuleBasic{},
	genutil.NewAppModuleBasic(genutiltypes.DefaultMessageValidator),
	bank.AppModuleBasic{},
	capability.AppModuleBasic{},
	icq.AppModuleBasic{},
	ibcfee.AppModuleBasic{},
	staking.AppModuleBasic{},
	mint.AppModuleBasic{},
	distr.AppModuleBasic{},
	gov.NewAppModuleBasic(getGovProposalHandlers()),
	params.AppModuleBasic{},
	crisis.AppModuleBasic{},
	slashing.AppModuleBasic{},
	ibc.AppModuleBasic{},
	ibctm.AppModuleBasic{},
	solomachine.AppModuleBasic{},
	feegrantmodule.AppModuleBasic{},
	upgrade.AppModuleBasic{},
	evidence.AppModuleBasic{},
	ibctransfer.AppModuleBasic{},
	vesting.AppModuleBasic{},
	ica.AppModuleBasic{},
	packetforward.AppModuleBasic{},
	authzmodule.AppModuleBasic{},
	tokenfactory.AppModuleBasic{},
	ibchooks.AppModuleBasic{},
	ratelimit.AppModuleBasic{},
	wasm.AppModuleBasic{},
	consensus.AppModuleBasic{},
	alliance.AppModuleBasic{},
	feeshare.AppModuleBasic{},
	liquidstaking.AppModuleBasic{},
)

// NOTE: Any module instantiated in the module manager that is later modified
// must be passed by reference here.
func appModules(app *TerraApp, encodingConfig terrappsparams.EncodingConfig, skipGenesisInvariants bool) []module.AppModule {
	return []module.AppModule{
		capability.NewAppModule(app.appCodec, *app.Keepers.CapabilityKeeper, false),
		ibcfee.NewAppModule(app.Keepers.IBCFeeKeeper),
		icq.NewAppModule(app.Keepers.ICQKeeper, app.GetSubspace(icqtypes.ModuleName)),
		genutil.NewAppModule(
			app.Keepers.AccountKeeper,
			app.Keepers.StakingKeeper,
			app,
			encodingConfig.TxConfig,
		),
		auth.NewAppModule(app.appCodec, app.Keepers.AccountKeeper, nil),
		vesting.NewAppModule(app.Keepers.AccountKeeper, app.Keepers.BankKeeper).
			WithDonationKeepers(app.Keepers.DistrKeeper, app.Keepers.StakingKeeper),
		custombankmodule.NewAppModule(app.appCodec, app.Keepers.BankKeeper, app.Keepers.AccountKeeper),
		crisis.NewAppModule(&app.Keepers.CrisisKeeper, skipGenesisInvariants, app.GetSubspace(crisistypes.ModuleName)),
		feegrantmodule.NewAppModule(app.appCodec, app.Keepers.AccountKeeper, app.Keepers.BankKeeper, app.Keepers.FeeGrantKeeper, app.interfaceRegistry),
		gov.NewAppModule(app.appCodec, &app.Keepers.GovKeeper, app.Keepers.AccountKeeper, app.Keepers.BankKeeper),
		mint.NewAppModule(app.appCodec, app.Keepers.MintKeeper, app.Keepers.AccountKeeper, nil),
		slashing.NewAppModule(app.appCodec, app.Keepers.SlashingKeeper, app.Keepers.AccountKeeper, app.Keepers.BankKeeper, app.Keepers.StakingKeeper, app.interfaceRegistry),
		distr.NewAppModule(app.appCodec, app.Keepers.DistrKeeper, app.Keepers.AccountKeeper, app.Keepers.BankKeeper, app.Keepers.StakingKeeper),
		staking.NewAppModule(app.appCodec, app.Keepers.StakingKeeper, app.Keepers.AccountKeeper, app.Keepers.BankKeeper),
		consensus.NewAppModule(app.appCodec, app.Keepers.ConsensusParamsKeeper),
		upgrade.NewAppModule(app.Keepers.UpgradeKeeper, app.Keepers.AccountKeeper.AddressCodec()),
		evidence.NewAppModule(app.Keepers.EvidenceKeeper),
		ibc.NewAppModule(app.Keepers.IBCKeeper),
		params.NewAppModule(app.Keepers.ParamsKeeper),
		authzmodule.NewAppModule(app.appCodec, app.Keepers.AuthzKeeper, app.Keepers.AccountKeeper, app.Keepers.BankKeeper, app.interfaceRegistry),
		ibctransfer.NewAppModule(app.Keepers.TransferKeeper),
		ica.NewAppModule(app.Keepers.ICAControllerKeeper, app.Keepers.ICAHostKeeper),
		packetforward.NewAppModule(app.Keepers.PacketForwardKeeper),
		customwasmodule.NewAppModule(app.appCodec, &app.Keepers.WasmKeeper, app.Keepers.StakingKeeper, app.Keepers.AccountKeeper, app.Keepers.BankKeeper, app.MsgServiceRouter()),
		ibchooks.NewAppModule(app.Keepers.AccountKeeper),
		ratelimit.NewAppModule(app.Keepers.RatelimitKeeper),
		tokenfactory.NewAppModule(app.Keepers.TokenFactoryKeeper, app.Keepers.AccountKeeper, app.Keepers.BankKeeper, app.GetSubspace(tokenfactorytypes.ModuleName)),
		alliance.NewAppModule(app.appCodec, app.Keepers.AllianceKeeper, app.Keepers.StakingKeeper, app.Keepers.AccountKeeper, app.Keepers.BankKeeper, app.interfaceRegistry, app.GetSubspace(alliancetypes.ModuleName)),
		feeshare.NewAppModule(app.Keepers.FeeShareKeeper, app.Keepers.AccountKeeper),
		liquidstaking.NewAppModule(app.Keepers.LiquidStakingKeeper),
		ibctm.NewAppModule(app.Keepers.TMLightClientModule),
	}
}

// NOTE: The genutils module must occur after staking so that pools are
// properly initialized with tokens from genesis accounts.
// NOTE: Capability module must occur first so that it can initialize any capabilities
// so that other modules that want to create or claim capabilities afterwards in InitChain
// can do so safely.
var initGenesisOrder = []string{
	capabilitytypes.ModuleName,
	authtypes.ModuleName,
	banktypes.ModuleName,
	distrtypes.ModuleName,
	stakingtypes.ModuleName,
	slashingtypes.ModuleName,
	govtypes.ModuleName,
	minttypes.ModuleName,
	crisistypes.ModuleName,
	genutiltypes.ModuleName,
	evidencetypes.ModuleName,
	authz.ModuleName,
	paramstypes.ModuleName,
	upgradetypes.ModuleName,
	vestingtypes.ModuleName,
	feegrant.ModuleName,
	ibcexported.ModuleName,
	ibctransfertypes.ModuleName,
	icatypes.ModuleName,
	packetforwardtypes.ModuleName,
	tokenfactorytypes.ModuleName,
	ibchookstypes.ModuleName,
	ratelimittypes.ModuleName,
	wasmtypes.ModuleName,
	alliancetypes.ModuleName,
	feesharetypes.ModuleName,
	liquidstakingtypes.ModuleName,
	consensusparamtypes.ModuleName,
	icqtypes.ModuleName,
	ibcfeetypes.ModuleName,
}

var preBlockersOrder = []string{
	upgradetypes.ModuleName,
	authtypes.ModuleName,
}

var beginBlockersOrder = []string{
	upgradetypes.ModuleName,
	capabilitytypes.ModuleName,
	minttypes.ModuleName,
	distrtypes.ModuleName,
	slashingtypes.ModuleName,
	evidencetypes.ModuleName,
	stakingtypes.ModuleName,
	authtypes.ModuleName,
	banktypes.ModuleName,
	govtypes.ModuleName,
	crisistypes.ModuleName,
	genutiltypes.ModuleName,
	authz.ModuleName,
	feegrant.ModuleName,
	paramstypes.ModuleName,
	vestingtypes.ModuleName,
	// additional modules
	ibcexported.ModuleName,
	ibctransfertypes.ModuleName,
	icatypes.ModuleName,
	packetforwardtypes.ModuleName,
	ibchookstypes.ModuleName,
	ratelimittypes.ModuleName,
	wasmtypes.ModuleName,
	tokenfactorytypes.ModuleName,
	alliancetypes.ModuleName,
	feesharetypes.ModuleName,
	consensusparamtypes.ModuleName,
	icqtypes.ModuleName,
	ibcfeetypes.ModuleName,
}

var endBlockerOrder = []string{
	capabilitytypes.ModuleName,
	crisistypes.ModuleName,
	govtypes.ModuleName,
	// Liquid staking must run before x/staking. x/staking computes the
	// block's validator update in its end block, and a slash is sized from
	// the power in that update. Stake the module moves or undelegates in a
	// block has to be in that block's update, as a transaction's would be,
	// or a slash for the next height is sized from stake that the entry
	// heights say had already left.
	liquidstakingtypes.ModuleName,
	stakingtypes.ModuleName,
	authtypes.ModuleName,
	banktypes.ModuleName,
	distrtypes.ModuleName,
	slashingtypes.ModuleName,
	minttypes.ModuleName,
	genutiltypes.ModuleName,
	evidencetypes.ModuleName,
	authz.ModuleName,
	feegrant.ModuleName,
	paramstypes.ModuleName,
	upgradetypes.ModuleName,
	vestingtypes.ModuleName,
	// additional non simd modules
	ibcexported.ModuleName,
	ibctransfertypes.ModuleName,
	icatypes.ModuleName,
	packetforwardtypes.ModuleName,
	ibchookstypes.ModuleName,
	ratelimittypes.ModuleName,
	wasmtypes.ModuleName,
	tokenfactorytypes.ModuleName,
	alliancetypes.ModuleName,
	feesharetypes.ModuleName,
	consensusparamtypes.ModuleName,
	icqtypes.ModuleName,
	ibcfeetypes.ModuleName,
}

func (app *TerraApp) SimulationManager() *module.SimulationManager {
	appCodec := app.appCodec
	// create the simulation manager and define the order of the modules for deterministic simulations
	sm := module.NewSimulationManager(
		auth.NewAppModule(appCodec, app.Keepers.AccountKeeper, authsims.RandomGenesisAccounts),
		authzmodule.NewAppModule(appCodec, app.Keepers.AuthzKeeper, app.Keepers.AccountKeeper, app.Keepers.BankKeeper, app.interfaceRegistry),
		custombankmodule.NewAppModule(appCodec, app.Keepers.BankKeeper, app.Keepers.AccountKeeper),
		feegrantmodule.NewAppModule(appCodec, app.Keepers.AccountKeeper, app.Keepers.BankKeeper, app.Keepers.FeeGrantKeeper, app.interfaceRegistry),
		gov.NewAppModule(appCodec, &app.Keepers.GovKeeper, app.Keepers.AccountKeeper, app.Keepers.BankKeeper),
		mint.NewAppModule(appCodec, app.Keepers.MintKeeper, app.Keepers.AccountKeeper, nil),
		staking.NewAppModule(appCodec, app.Keepers.StakingKeeper, app.Keepers.AccountKeeper, app.Keepers.BankKeeper),
		distr.NewAppModule(appCodec, app.Keepers.DistrKeeper, app.Keepers.AccountKeeper, app.Keepers.BankKeeper, app.Keepers.StakingKeeper),
		slashing.NewAppModule(appCodec, app.Keepers.SlashingKeeper, app.Keepers.AccountKeeper, app.Keepers.BankKeeper, app.Keepers.StakingKeeper, app.interfaceRegistry),
		params.NewAppModule(app.Keepers.ParamsKeeper),
		evidence.NewAppModule(app.Keepers.EvidenceKeeper),
		ibc.NewAppModule(app.Keepers.IBCKeeper),
		ibctransfer.NewAppModule(app.Keepers.TransferKeeper),
		ica.NewAppModule(app.Keepers.ICAControllerKeeper, app.Keepers.ICAHostKeeper),
		customwasmodule.NewAppModule(appCodec, &app.Keepers.WasmKeeper, app.Keepers.StakingKeeper, app.Keepers.AccountKeeper, app.Keepers.BankKeeper, app.BaseApp.MsgServiceRouter()),
		alliance.NewAppModule(appCodec, app.Keepers.AllianceKeeper, app.Keepers.StakingKeeper, app.Keepers.AccountKeeper, app.Keepers.BankKeeper, app.interfaceRegistry, app.Keepers.GetSubspace(alliancetypes.ModuleName)),
		feeshare.NewAppModule(app.Keepers.FeeShareKeeper, app.Keepers.AccountKeeper),
	)

	sm.RegisterStoreDecoders()
	return sm
}
