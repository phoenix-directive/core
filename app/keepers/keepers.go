package keepers

import (
	icq "github.com/cosmos/ibc-apps/modules/async-icq/v8"
	icqkeeper "github.com/cosmos/ibc-apps/modules/async-icq/v8/keeper"
	icqtypes "github.com/cosmos/ibc-apps/modules/async-icq/v8/types"
	capabilitykeeper "github.com/cosmos/ibc-go/modules/capability/keeper"
	capabilitytypes "github.com/cosmos/ibc-go/modules/capability/types"
	ibcfee "github.com/cosmos/ibc-go/v11/modules/apps/29-fee"
	ibcfeekeeper "github.com/cosmos/ibc-go/v11/modules/apps/29-fee/keeper"
	ibcfeetypes "github.com/cosmos/ibc-go/v11/modules/apps/29-fee/types"

	// #nosec G702

	"path/filepath"

	ibctransfer "github.com/cosmos/ibc-go/v11/modules/apps/transfer"
	"github.com/spf13/cast"

	log "cosmossdk.io/log/v2"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	evidencekeeper "github.com/cosmos/cosmos-sdk/x/evidence/keeper"
	feegrantkeeper "github.com/cosmos/cosmos-sdk/x/feegrant/keeper"

	"github.com/cosmos/cosmos-sdk/baseapp"
	"github.com/cosmos/cosmos-sdk/codec"
	"github.com/cosmos/cosmos-sdk/runtime"
	"github.com/cosmos/cosmos-sdk/server"
	servertypes "github.com/cosmos/cosmos-sdk/server/types"
	sdk "github.com/cosmos/cosmos-sdk/types"

	authcodec "github.com/cosmos/cosmos-sdk/x/auth/codec"
	authkeeper "github.com/cosmos/cosmos-sdk/x/auth/keeper"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"

	authzkeeper "github.com/cosmos/cosmos-sdk/x/authz/keeper"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	crisiskeeper "github.com/cosmos/cosmos-sdk/x/crisis/keeper"
	crisistypes "github.com/cosmos/cosmos-sdk/x/crisis/types"
	distrkeeper "github.com/cosmos/cosmos-sdk/x/distribution/keeper"
	distrtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"
	govtypesv1beta1 "github.com/cosmos/cosmos-sdk/x/gov/types/v1beta1"

	"github.com/cosmos/cosmos-sdk/x/feegrant"
	govkeeper "github.com/cosmos/cosmos-sdk/x/gov/keeper"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"

	mintkeeper "github.com/cosmos/cosmos-sdk/x/mint/keeper"
	minttypes "github.com/cosmos/cosmos-sdk/x/mint/types"

	consensusparamkeeper "github.com/cosmos/cosmos-sdk/x/consensus/keeper"
	consensusparamtypes "github.com/cosmos/cosmos-sdk/x/consensus/types"

	paramskeeper "github.com/cosmos/cosmos-sdk/x/params/keeper"
	paramstypes "github.com/cosmos/cosmos-sdk/x/params/types"
	slashingkeeper "github.com/cosmos/cosmos-sdk/x/slashing/keeper"
	slashingtypes "github.com/cosmos/cosmos-sdk/x/slashing/types"

	stakingkeeper "github.com/cosmos/cosmos-sdk/x/staking/keeper"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
	upgradekeeper "github.com/cosmos/cosmos-sdk/x/upgrade/keeper"
	upgradetypes "github.com/cosmos/cosmos-sdk/x/upgrade/types"

	"github.com/cosmos/ibc-go/v11/modules/apps/packet-forward-middleware"
	packetforwardkeeper "github.com/cosmos/ibc-go/v11/modules/apps/packet-forward-middleware/keeper"
	packetforwardtypes "github.com/cosmos/ibc-go/v11/modules/apps/packet-forward-middleware/types"

	icacontrollertypes "github.com/cosmos/ibc-go/v11/modules/apps/27-interchain-accounts/controller/types"
	icahostkeeper "github.com/cosmos/ibc-go/v11/modules/apps/27-interchain-accounts/host/keeper"
	icahosttypes "github.com/cosmos/ibc-go/v11/modules/apps/27-interchain-accounts/host/types"
	icatypes "github.com/cosmos/ibc-go/v11/modules/apps/27-interchain-accounts/types"
	ibctransferkeeper "github.com/cosmos/ibc-go/v11/modules/apps/transfer/keeper"
	ibctransfertypes "github.com/cosmos/ibc-go/v11/modules/apps/transfer/types"
	ibcclienttypes "github.com/cosmos/ibc-go/v11/modules/core/02-client/types"
	ibcconnectiontypes "github.com/cosmos/ibc-go/v11/modules/core/03-connection/types"
	porttypes "github.com/cosmos/ibc-go/v11/modules/core/05-port/types"
	ibcexported "github.com/cosmos/ibc-go/v11/modules/core/exported"
	solomachine "github.com/cosmos/ibc-go/v11/modules/light-clients/06-solomachine"
	ibctm "github.com/cosmos/ibc-go/v11/modules/light-clients/07-tendermint"

	evidencetypes "github.com/cosmos/cosmos-sdk/x/evidence/types"

	ibckeeper "github.com/cosmos/ibc-go/v11/modules/core/keeper"

	ibchooks "github.com/cosmos/ibc-apps/modules/ibc-hooks/v11"
	ibchookskeeper "github.com/cosmos/ibc-apps/modules/ibc-hooks/v11/keeper"
	ibchookstypes "github.com/cosmos/ibc-apps/modules/ibc-hooks/v11/types"
	ratelimit "github.com/cosmos/ibc-go/v11/modules/apps/rate-limiting"
	ratelimitkeeper "github.com/cosmos/ibc-go/v11/modules/apps/rate-limiting/keeper"
	ratelimittypes "github.com/cosmos/ibc-go/v11/modules/apps/rate-limiting/types"

	"github.com/CosmWasm/wasmd/x/wasm"
	wasmkeeper "github.com/CosmWasm/wasmd/x/wasm/keeper"
	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	icahost "github.com/cosmos/ibc-go/v11/modules/apps/27-interchain-accounts/host"
	customwasmkeeper "github.com/terra-money/core/v2/x/wasm/keeper"

	icacontroller "github.com/cosmos/ibc-go/v11/modules/apps/27-interchain-accounts/controller"
	icacontrollerkeeper "github.com/cosmos/ibc-go/v11/modules/apps/27-interchain-accounts/controller/keeper"
	tokenfactorykeeper "github.com/terra-money/core/v2/x/tokenfactory/keeper"
	tokenfactorytypes "github.com/terra-money/core/v2/x/tokenfactory/types"

	"github.com/terra-money/core/v2/x/alliance"
	alliancekeeper "github.com/terra-money/core/v2/x/alliance/keeper"
	alliancetypes "github.com/terra-money/core/v2/x/alliance/types"
	custombankkeeper "github.com/terra-money/core/v2/x/bank/keeper"
	feesharekeeper "github.com/terra-money/core/v2/x/feeshare/keeper"
	feesharetypes "github.com/terra-money/core/v2/x/feeshare/types"
	liquidstakingkeeper "github.com/terra-money/core/v2/x/liquidstaking/keeper"
	liquidstakingtypes "github.com/terra-money/core/v2/x/liquidstaking/types"

	terraappconfig "github.com/terra-money/core/v2/app/config"
	"github.com/terra-money/core/v2/app/recoverylock"
	// unnamed import of statik for swagger UI support
	_ "github.com/terra-money/core/v2/client/docs/statik"
)

// module account permissions
var maccPerms = map[string][]string{
	// The delegator account mints and burns the receipt. The rewards and
	// claims accounts only hold coins.
	liquidstakingtypes.DelegatorAccount: {authtypes.Minter, authtypes.Burner},
	liquidstakingtypes.RewardsAccount:   nil,
	liquidstakingtypes.ClaimsAccount:    nil,
	ibcfeetypes.ModuleName:              nil,
	authtypes.FeeCollectorName:          nil,
	distrtypes.ModuleName:               nil,
	icatypes.ModuleName:                 nil,
	minttypes.ModuleName:                {authtypes.Minter},
	stakingtypes.BondedPoolName:         {authtypes.Burner, authtypes.Staking},
	icqtypes.ModuleName:                 nil,
	stakingtypes.KeyRotationFeePoolName: {authtypes.Burner},
	stakingtypes.NotBondedPoolName:      {authtypes.Burner, authtypes.Staking},
	govtypes.ModuleName:                 {authtypes.Burner},
	ibctransfertypes.ModuleName:         {authtypes.Minter, authtypes.Burner},
	wasmtypes.ModuleName:                {authtypes.Burner},
	tokenfactorytypes.ModuleName:        {authtypes.Burner, authtypes.Minter},
	alliancetypes.ModuleName:            {authtypes.Burner, authtypes.Minter},
	alliancetypes.RewardsPoolName:       nil,
}

// Transfer hooks leave the ICS-20 packet encoding to the transfer module.
type transferHooks struct {
	ibchooks.IBCMiddleware
	porttypes.PacketDataUnmarshaler
}

type TerraAppKeepers struct {
	RecoveryLock *recoverylock.Lock

	CapabilityKeeper *capabilitykeeper.Keeper
	ICQKeeper        icqkeeper.Keeper
	IBCFeeKeeper     ibcfeekeeper.Keeper
	// Stores Keys
	keys    map[string]*storetypes.KVStoreKey
	tkeys   map[string]*storetypes.TransientStoreKey
	memKeys map[string]*storetypes.MemoryStoreKey

	// keepers
	AccountKeeper         authkeeper.AccountKeeper
	BankKeeper            custombankkeeper.Keeper
	StakingKeeper         *stakingkeeper.Keeper
	SlashingKeeper        slashingkeeper.Keeper
	MintKeeper            mintkeeper.Keeper
	DistrKeeper           distrkeeper.Keeper
	GovKeeper             govkeeper.Keeper
	CrisisKeeper          crisiskeeper.Keeper
	UpgradeKeeper         *upgradekeeper.Keeper
	ParamsKeeper          paramskeeper.Keeper
	ConsensusParamsKeeper consensusparamkeeper.Keeper
	IBCKeeper             *ibckeeper.Keeper // IBC Keeper must be a pointer in the app, so we can SetRouter on it correctly
	EvidenceKeeper        evidencekeeper.Keeper
	TransferKeeper        *ibctransferkeeper.Keeper
	AuthzKeeper           authzkeeper.Keeper
	FeeGrantKeeper        feegrantkeeper.Keeper
	ICAControllerKeeper   *icacontrollerkeeper.Keeper
	ICAHostKeeper         *icahostkeeper.Keeper
	PacketForwardKeeper   *packetforwardkeeper.Keeper
	RatelimitKeeper       *ratelimitkeeper.Keeper
	TokenFactoryKeeper    tokenfactorykeeper.Keeper
	AllianceKeeper        alliancekeeper.Keeper
	FeeShareKeeper        feesharekeeper.Keeper
	LiquidStakingKeeper   *liquidstakingkeeper.Keeper

	// IBC hooks
	IBCHooksKeeper      *ibchookskeeper.Keeper
	TransferStack       porttypes.IBCModule
	Ics20WasmHooks      *ibchooks.WasmHooks
	HooksICS4Wrapper    ibchooks.ICS4Middleware
	TMLightClientModule ibctm.LightClientModule

	WasmKeeper customwasmkeeper.Keeper
}

func NewTerraAppKeepers(
	appCodec codec.Codec,
	baseApp *baseapp.BaseApp,
	cdc *codec.LegacyAmino,
	appOpts servertypes.AppOptions,
	wasmOpts []wasmkeeper.Option,
	homePath string,
	logger log.Logger,
) (keepers TerraAppKeepers) {
	// Set keys KVStoreKey, TransientStoreKey, MemoryStoreKey
	keepers.GenerateKeys()
	keys := keepers.GetKVStoreKey()
	tkeys := keepers.GetTransientStoreKey()
	sdkConfig := sdk.GetConfig()

	govModuleAddress := authtypes.NewModuleAddress(govtypes.ModuleName).String()

	keepers.ParamsKeeper = keepers.initParamsKeeper(
		appCodec,
		cdc,
		keys[paramstypes.StoreKey],
		tkeys[paramstypes.TStoreKey],
	)

	keepers.ConsensusParamsKeeper = consensusparamkeeper.NewKeeper(
		appCodec,
		runtime.NewKVStoreService(keys[consensusparamtypes.StoreKey]),
		govModuleAddress,
		runtime.EventService{},
	)

	keepers.CapabilityKeeper = capabilitykeeper.NewKeeper(appCodec, keys[capabilitytypes.StoreKey], keepers.memKeys[capabilitytypes.MemStoreKey])
	scopedIBC := keepers.CapabilityKeeper.ScopeToModule(ibcexported.ModuleName)
	scopedICQ := keepers.CapabilityKeeper.ScopeToModule(icqtypes.ModuleName)
	for _, name := range []string{ibctransfertypes.ModuleName, icacontrollertypes.SubModuleName, icahosttypes.SubModuleName, wasmtypes.ModuleName} {
		keepers.CapabilityKeeper.ScopeToModule(name)
	}
	keepers.CapabilityKeeper.Seal()

	keepers.AccountKeeper = authkeeper.NewAccountKeeper(
		appCodec,
		runtime.NewKVStoreService(keys[authtypes.StoreKey]),
		authtypes.ProtoBaseAccount,
		maccPerms,
		authcodec.NewBech32Codec(terraappconfig.AccountAddressPrefix),
		terraappconfig.AccountAddressPrefix,
		authtypes.NewModuleAddress(govtypes.ModuleName).String(),
	)
	keepers.BankKeeper = custombankkeeper.NewBaseKeeper(
		appCodec,
		runtime.NewKVStoreService(keys[banktypes.StoreKey]),
		keepers.AccountKeeper,
		keepers.ModuleAccountAddrs(),
		authtypes.NewModuleAddress(govtypes.ModuleName).String(),
		logger,
	)
	lockCodec := keepers.AccountKeeper.AddressCodec()
	lockDistr := &recoverylock.LazyDistribution{}
	lockWasm := &recoverylock.LazyWasm{}
	chainID := baseApp.ChainID()
	lock := recoverylock.New(chainID, recoverylock.MustConfig(chainID, keepers.ModuleAccountAddrs()), appCodec, lockCodec, lockDistr, lockWasm, baseApp.LastBlockHeight)
	keepers.RecoveryLock = lock
	keepers.BankKeeper.AppendSendRestriction(lock.SendRestriction())
	internalRouter := recoverylock.Router{Inner: baseApp.MsgServiceRouter(), L: lock}
	keepers.StakingKeeper = stakingkeeper.NewKeeper(
		appCodec,
		runtime.NewKVStoreService(keys[stakingtypes.StoreKey]),
		keepers.AccountKeeper,
		recoverylock.StakingBank{BankKeeper: keepers.BankKeeper, L: lock},
		authtypes.NewModuleAddress(govtypes.ModuleName).String(),
		authcodec.NewBech32Codec(sdkConfig.GetBech32ValidatorAddrPrefix()),
		authcodec.NewBech32Codec(sdkConfig.GetBech32ConsensusAddrPrefix()),
	)
	keepers.MintKeeper = mintkeeper.NewKeeper(
		appCodec,
		runtime.NewKVStoreService(keys[minttypes.StoreKey]),
		keepers.StakingKeeper,
		keepers.AccountKeeper,
		keepers.BankKeeper,
		authtypes.FeeCollectorName,
		authtypes.NewModuleAddress(govtypes.ModuleName).String(),
	)
	keepers.DistrKeeper = distrkeeper.NewKeeper(
		appCodec,
		runtime.NewKVStoreService(keys[distrtypes.StoreKey]),
		keepers.AccountKeeper,
		keepers.BankKeeper,
		keepers.StakingKeeper,
		authtypes.FeeCollectorName,
		authtypes.NewModuleAddress(govtypes.ModuleName).String(),
	)
	lockDistr.Keeper = &keepers.DistrKeeper
	keepers.SlashingKeeper = slashingkeeper.NewKeeper(
		appCodec,
		cdc,
		runtime.NewKVStoreService(keys[slashingtypes.StoreKey]),
		keepers.StakingKeeper,
		authtypes.NewModuleAddress(govtypes.ModuleName).String(),
	)
	keepers.CrisisKeeper = *crisiskeeper.NewKeeper(
		appCodec,
		runtime.NewKVStoreService(keys[crisistypes.StoreKey]),
		cast.ToUint(appOpts.Get(server.FlagInvCheckPeriod)),
		keepers.BankKeeper,
		authtypes.FeeCollectorName,
		authtypes.NewModuleAddress(govtypes.ModuleName).String(),
		keepers.AccountKeeper.AddressCodec(),
	)

	// Create upgrade keeper with skip upgrade height and homepath from appOpts
	skipUpgradeHeights := map[int64]bool{}
	for _, h := range cast.ToIntSlice(appOpts.Get(server.FlagUnsafeSkipUpgrades)) {
		skipUpgradeHeights[int64(h)] = true
	}
	keepers.UpgradeKeeper = upgradekeeper.NewKeeper(
		skipUpgradeHeights,
		runtime.NewKVStoreService(keys[upgradetypes.StoreKey]),
		appCodec,
		homePath,
		baseApp,
		authtypes.NewModuleAddress(govtypes.ModuleName).String(),
	)

	keepers.AllianceKeeper = alliancekeeper.NewKeeper(
		appCodec,
		runtime.NewKVStoreService(keys[alliancetypes.StoreKey]),
		keepers.AccountKeeper,
		keepers.BankKeeper,
		keepers.StakingKeeper,
		keepers.DistrKeeper,
		authtypes.FeeCollectorName,
		authtypes.NewModuleAddress(govtypes.ModuleName).String(),
	)
	keepers.BankKeeper.RegisterKeepers(keepers.AllianceKeeper, keepers.StakingKeeper)

	keepers.LiquidStakingKeeper = liquidstakingkeeper.NewKeeper(
		appCodec,
		runtime.NewKVStoreService(keys[liquidstakingtypes.StoreKey]),
		keepers.AccountKeeper,
		keepers.BankKeeper,
		keepers.StakingKeeper,
		keepers.DistrKeeper,
		keepers.SlashingKeeper,
		govModuleAddress,
	)
	// The module's delegator account is the only one that may redelegate
	// instantly, and the module is billed for stake it moved away from a
	// validator that is later slashed.
	keepers.StakingKeeper.SetModuleStaker(keepers.LiquidStakingKeeper.DelegatorAddress(), keepers.LiquidStakingKeeper)

	// NOTE: stakingKeeper above is passed by reference, so that it will contain these hooks
	keepers.StakingKeeper.SetHooks(
		stakingtypes.NewMultiStakingHooks(
			recoverylock.StakingHooks{L: lock, D: &keepers.DistrKeeper},
			keepers.DistrKeeper.Hooks(),
			keepers.SlashingKeeper.Hooks(),
			keepers.AllianceKeeper.StakingHooks(),
			keepers.LiquidStakingKeeper.Hooks(),
		),
	)
	keepers.TokenFactoryKeeper = tokenfactorykeeper.NewKeeper(
		keys[tokenfactorytypes.StoreKey],
		maccPerms,
		keepers.AccountKeeper,
		&keepers.BankKeeper,
		keepers.DistrKeeper,
		appCodec,
		authtypes.NewModuleAddress(govtypes.ModuleName).String(),
	)
	keepers.IBCKeeper = ibckeeper.NewKeeper(
		appCodec,
		runtime.NewKVStoreService(keys[ibcexported.StoreKey]),
		keepers.UpgradeKeeper,
		authtypes.NewModuleAddress(govtypes.ModuleName).String(),
	)
	keepers.IBCFeeKeeper = ibcfeekeeper.NewKeeper(appCodec, keys[ibcfeetypes.StoreKey], keepers.IBCKeeper.ChannelKeeper, keepers.IBCKeeper.ChannelKeeper, keepers.AccountKeeper, keepers.BankKeeper)
	keepers.ICQKeeper = icqkeeper.NewKeeper(appCodec, keys[icqtypes.StoreKey], keepers.IBCKeeper.ChannelKeeper, scopedIBC, scopedICQ, baseApp.GRPCQueryRouter(), govModuleAddress)
	keepers.FeeGrantKeeper = feegrantkeeper.NewKeeper(
		appCodec,
		runtime.NewKVStoreService(keys[feegrant.StoreKey]),
		keepers.AccountKeeper,
	)
	keepers.AuthzKeeper = authzkeeper.NewKeeper(
		runtime.NewKVStoreService(keys[authzkeeper.StoreKey]),
		appCodec,
		internalRouter,
		keepers.AccountKeeper,
	)

	// register the proposal types
	govRouter := govtypesv1beta1.NewRouter()
	govRouter.
		AddRoute(govtypes.RouterKey, govtypesv1beta1.ProposalHandler).
		AddRoute(alliancetypes.RouterKey, alliance.NewAllianceProposalHandler(keepers.AllianceKeeper))

	// Configure the hooks keeper
	hooksKeeper := ibchookskeeper.NewKeeper(
		keys[ibchookstypes.StoreKey],
	)
	keepers.IBCHooksKeeper = &hooksKeeper
	wasmHooks := ibchooks.NewWasmHooks(&hooksKeeper, nil, terraappconfig.AccountAddressPrefix) // The contract keeper needs to be set later
	keepers.Ics20WasmHooks = &wasmHooks
	keepers.HooksICS4Wrapper = ibchooks.NewICS4Middleware(
		keepers.IBCKeeper.ChannelKeeper,
		recoverylock.IBCHooks{WasmHooks: keepers.Ics20WasmHooks, L: lock},
	)

	keepers.RatelimitKeeper = ratelimitkeeper.NewKeeper(appCodec, keepers.AccountKeeper.AddressCodec(),
		runtime.NewKVStoreService(keys[ratelimittypes.StoreKey]), keepers.IBCKeeper.ChannelKeeper,
		keepers.IBCKeeper.ClientKeeper, keepers.BankKeeper, govModuleAddress)
	keepers.TransferKeeper = ibctransferkeeper.NewKeeper(appCodec, keepers.AccountKeeper.AddressCodec(),
		runtime.NewKVStoreService(keys[ibctransfertypes.StoreKey]), keepers.IBCKeeper.ChannelKeeper,
		internalRouter, keepers.AccountKeeper, keepers.BankKeeper, govModuleAddress)
	keepers.PacketForwardKeeper = packetforwardkeeper.NewKeeper(appCodec, keepers.AccountKeeper.AddressCodec(),
		runtime.NewKVStoreService(keys[packetforwardtypes.StoreKey]), keepers.TransferKeeper,
		keepers.IBCKeeper.ChannelKeeper, keepers.BankKeeper, govModuleAddress)
	transferModule := ibctransfer.NewIBCModule(keepers.TransferKeeper)
	hooks := ibchooks.NewIBCMiddleware(transferModule, &keepers.HooksICS4Wrapper)
	keepers.TransferStack = porttypes.NewIBCStackBuilder(keepers.IBCKeeper.ChannelKeeper).Base(transferModule).
		Next(&transferHooks{IBCMiddleware: hooks, PacketDataUnmarshaler: transferModule}).
		Next(packetforward.NewIBCMiddleware(keepers.PacketForwardKeeper, 5, packetforwardkeeper.DefaultForwardTransferPacketTimeoutTimestamp)).
		Next(ratelimit.NewIBCMiddleware(keepers.RatelimitKeeper)).Build()

	keepers.ICAControllerKeeper = icacontrollerkeeper.NewKeeper(
		appCodec,
		runtime.NewKVStoreService(keys[icacontrollertypes.StoreKey]),
		keepers.IBCKeeper.ChannelKeeper,
		internalRouter,
		authtypes.NewModuleAddress(govtypes.ModuleName).String(),
	)
	keepers.ICAHostKeeper = icahostkeeper.NewKeeper(
		appCodec,
		runtime.NewKVStoreService(keys[icahosttypes.StoreKey]),
		keepers.IBCKeeper.ChannelKeeper,
		keepers.AccountKeeper,
		internalRouter,
		baseApp.GRPCQueryRouter(),
		authtypes.NewModuleAddress(govtypes.ModuleName).String(),
	)

	icaControllerStack := porttypes.NewIBCStackBuilder(keepers.IBCKeeper.ChannelKeeper).Base(icacontroller.NewIBCMiddleware(keepers.ICAControllerKeeper)).Next(ibcfee.NewIBCMiddleware(nil, keepers.IBCFeeKeeper)).Build()

	icaHostStack := porttypes.NewIBCStackBuilder(keepers.IBCKeeper.ChannelKeeper).Base(icahost.NewIBCModule(keepers.ICAHostKeeper)).Next(ibcfee.NewIBCMiddleware(nil, keepers.IBCFeeKeeper)).Build()

	// Create evidence Keeper for to register the IBC light client misbehaviour evidence route
	evidenceKeeper := evidencekeeper.NewKeeper(
		appCodec,
		runtime.NewKVStoreService(keys[evidencetypes.StoreKey]),
		keepers.StakingKeeper,
		keepers.SlashingKeeper,
		keepers.AccountKeeper.AddressCodec(),
		runtime.ProvideCometInfoService(),
	)
	// If evidence needs to be handled for the app, set routes in router here and seal
	keepers.EvidenceKeeper = *evidenceKeeper

	wasmDir := filepath.Join(homePath, "data")

	// The last arguments can contain custom message handlers, and custom query handlers,
	// if we want to allow any custom callbacks
	wasmConfig, err := wasm.ReadNodeConfig(appOpts)
	if err != nil {
		panic("error while reading wasm config: " + err.Error())
	}
	availableCapabilities := []string{
		"iterator",
		"staking",
		"stargate",
		"cosmwasm_1_1",
		"cosmwasm_1_2",
		"cosmwasm_1_3",
		"cosmwasm_1_4",
		"cosmwasm_1_5",
		// CosmWasm 2.x: CosmosMsg::Any (the 1.x stargate message under its new
		// name), QueryRequest::Grpc (limited to custom_queriers.AcceptedQueries)
		// and the 2.1/2.2 IBC additions. The IBC callbacks middleware is not
		// wired, so ibc_source_callback / ibc_destination_callback never run.
		"cosmwasm_2_0",
		"cosmwasm_2_1",
		"cosmwasm_2_2",
		"token_factory",
	}
	wasmOpts = append(wasmOpts, wasmkeeper.WithMessageHandlerDecorator(func(next wasmkeeper.Messenger) wasmkeeper.Messenger {
		return recoverylock.WasmMessenger{Next: next, Lock: lock}
	}))
	keepers.WasmKeeper = customwasmkeeper.NewKeeper(
		appCodec,
		runtime.NewKVStoreService(keys[wasmtypes.StoreKey]),
		keepers.AccountKeeper,
		keepers.BankKeeper,
		keepers.StakingKeeper,
		distrkeeper.NewQuerier(keepers.DistrKeeper),
		keepers.IBCFeeKeeper,
		keepers.IBCKeeper.ChannelKeeper,
		keepers.IBCKeeper.ChannelKeeperV2,
		keepers.TransferKeeper,
		internalRouter,
		baseApp.GRPCQueryRouter(),
		wasmDir,
		wasmConfig,
		wasmtypes.VMConfig{},
		availableCapabilities,
		authtypes.NewModuleAddress(govtypes.ModuleName).String(),
		wasmOpts...,
	)

	lockWasm.Keeper = keepers.WasmKeeper.Keeper
	lock.SetContractQuerier(keepers.WasmKeeper.Keeper)
	keepers.Ics20WasmHooks.ContractKeeper = keepers.WasmKeeper.Keeper
	// Setup the contract keepers.WasmKeeper before the
	// hook for the BankKeeper othrwise the WasmKeeper
	// will be nil inside the hooks.
	keepers.TokenFactoryKeeper.SetContractKeeper(keepers.WasmKeeper)
	keepers.BankKeeper.SetHooks(
		custombankkeeper.NewMultiBankHooks(
			keepers.TokenFactoryKeeper.Hooks(),
		),
	)

	// Create fee enabled wasm ibc Stack
	wasmStack := ibcfee.NewIBCMiddleware(wasm.NewIBCHandler(keepers.WasmKeeper, keepers.IBCKeeper.ChannelKeeper, keepers.TransferKeeper, keepers.IBCFeeKeeper), keepers.IBCFeeKeeper)

	// Create static IBC router, add transfer route, then set and seal it
	ibcRouter := porttypes.NewRouter().
		AddRoute(icacontrollertypes.SubModuleName, icaControllerStack).
		AddRoute(icahosttypes.SubModuleName, icaHostStack).
		AddRoute(ibctransfertypes.ModuleName, keepers.TransferStack).
		AddRoute(icqtypes.PortID, icq.NewIBCModule(&keepers.ICQKeeper)).
		AddRoute(wasmtypes.ModuleName, wasmStack)

	keepers.IBCKeeper.SetRouter(ibcRouter)

	govKeeper := govkeeper.NewKeeper(
		appCodec,
		runtime.NewKVStoreService(keys[govtypes.StoreKey]),
		keepers.AccountKeeper,
		keepers.BankKeeper,
		keepers.DistrKeeper,
		internalRouter,
		govtypes.Config{
			MaxMetadataLen: 5100, // define the length of the governance proposal's title and description
		},
		govModuleAddress,
		// The liquid staking module's exclude_stake_from_governance
		// parameter decides whether the stake it delegates counts with the
		// validator it is delegated to, as natively, or is not counted.
		liquidstakingkeeper.NewTally(
			keepers.StakingKeeper, keepers.AccountKeeper.AddressCodec(), keepers.LiquidStakingKeeper.StakeExcludedFromGovernance,
		),
	)

	keepers.FeeShareKeeper = feesharekeeper.NewKeeper(
		appCodec,
		keys[feesharetypes.StoreKey],
		keepers.BankKeeper,
		keepers.WasmKeeper,
		keepers.AccountKeeper,
		authtypes.FeeCollectorName,
		authtypes.NewModuleAddress(govtypes.ModuleName).String(),
	)
	lock.SetFeeShareReader(keepers.FeeShareKeeper)

	// Set legacy router for backwards compatibility with gov v1beta1
	govKeeper.SetLegacyRouter(govRouter)
	keepers.GovKeeper = *govKeeper.SetHooks(
		govtypes.NewMultiGovHooks(
		// register the governance hooks
		),
	)

	clientKeeper := keepers.IBCKeeper.ClientKeeper
	storeProvider := keepers.IBCKeeper.ClientKeeper.GetStoreProvider()

	// Create light client modules
	keepers.TMLightClientModule = ibctm.NewLightClientModule(appCodec, storeProvider)
	clientKeeper.AddRoute(ibctm.ModuleName, &keepers.TMLightClientModule)
	soloMachineModule := solomachine.NewLightClientModule(appCodec, storeProvider)
	clientKeeper.AddRoute(solomachine.ModuleName, &soloMachineModule)

	return keepers
}

// ModuleAccountAddrs returns all the app's module account addresses.
func (app *TerraAppKeepers) ModuleAccountAddrs() map[string]bool {
	modAccAddrs := make(map[string]bool)

	/* #nosec */
	for acc := range maccPerms {
		modAccAddrs[authtypes.NewModuleAddress(acc).String()] = true
	}

	delete(modAccAddrs, authtypes.NewModuleAddress(alliancetypes.ModuleName).String())
	// Distribution pays liquid staking rewards through a bank call that
	// rejects a blocked recipient, so the rewards account stays open. The
	// delegator and claims accounts stay blocked.
	delete(modAccAddrs, authtypes.NewModuleAddress(liquidstakingtypes.RewardsAccount).String())

	return modAccAddrs
}

// initParamsKeeper init params keeper and its subspaces
func (app *TerraAppKeepers) initParamsKeeper(appCodec codec.BinaryCodec, legacyAmino *codec.LegacyAmino, key, tkey storetypes.StoreKey) paramskeeper.Keeper {
	paramsKeeper := paramskeeper.NewKeeper(appCodec, legacyAmino, key, tkey)

	// Cosmo SDK Base Modules
	paramsKeeper.Subspace(authtypes.ModuleName)
	paramsKeeper.Subspace(banktypes.ModuleName)
	paramsKeeper.Subspace(stakingtypes.ModuleName)
	paramsKeeper.Subspace(minttypes.ModuleName)
	paramsKeeper.Subspace(distrtypes.ModuleName)
	paramsKeeper.Subspace(slashingtypes.ModuleName)
	paramsKeeper.Subspace(govtypes.ModuleName)
	paramsKeeper.Subspace(crisistypes.ModuleName)

	ibcKeyTable := ibcclienttypes.ParamKeyTable()
	ibcKeyTable.RegisterParamSet(&ibcconnectiontypes.Params{})
	// IBC Modules
	paramsKeeper.Subspace(ibctransfertypes.ModuleName).WithKeyTable(ibctransfertypes.ParamKeyTable())
	paramsKeeper.Subspace(ibcexported.ModuleName).WithKeyTable(ibcKeyTable)
	paramsKeeper.Subspace(icahosttypes.SubModuleName).WithKeyTable(icahosttypes.ParamKeyTable())
	paramsKeeper.Subspace(icacontrollertypes.SubModuleName).WithKeyTable(icacontrollertypes.ParamKeyTable())
	paramsKeeper.Subspace(icqtypes.ModuleName).WithKeyTable(icqtypes.ParamKeyTable())
	paramsKeeper.Subspace(packetforwardtypes.ModuleName)
	paramsKeeper.Subspace(ratelimittypes.ModuleName)

	// Custom Modules
	paramsKeeper.Subspace(wasmtypes.ModuleName)
	paramsKeeper.Subspace(tokenfactorytypes.ModuleName).WithKeyTable(tokenfactorytypes.ParamKeyTable())
	paramsKeeper.Subspace(alliancetypes.ModuleName).WithKeyTable(alliancetypes.ParamKeyTable())

	return paramsKeeper
}

// GetSubspace returns a param subspace for a given module name.
func (appKeepers *TerraAppKeepers) GetSubspace(moduleName string) paramstypes.Subspace {
	subspace, _ := appKeepers.ParamsKeeper.GetSubspace(moduleName)
	return subspace
}

// GetMaccPerms returns a copy of the module account permissions
func ModuleAccountAddrs() map[string]bool {
	dupMaccPerms := make(map[string]bool)
	for acc := range maccPerms {
		dupMaccPerms[authtypes.NewModuleAddress(acc).String()] = true
	}
	delete(dupMaccPerms, authtypes.NewModuleAddress(alliancetypes.ModuleName).String())
	// See TerraAppKeepers.ModuleAccountAddrs.
	delete(dupMaccPerms, authtypes.NewModuleAddress(liquidstakingtypes.RewardsAccount).String())

	return dupMaccPerms
}
