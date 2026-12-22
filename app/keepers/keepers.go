package keepers

import (
	"github.com/terra-money/core/v2/app/recoverylock"

	// #nosec G702

	"path/filepath"

	ibctransfer "github.com/cosmos/ibc-go/v8/modules/apps/transfer"
	"github.com/spf13/cast"

	log "cosmossdk.io/log"
	storetypes "cosmossdk.io/store/types"
	evidencekeeper "cosmossdk.io/x/evidence/keeper"
	feegrantkeeper "cosmossdk.io/x/feegrant/keeper"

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
	capabilitykeeper "github.com/cosmos/ibc-go/modules/capability/keeper"
	capabilitytypes "github.com/cosmos/ibc-go/modules/capability/types"

	"cosmossdk.io/x/feegrant"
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

	upgradekeeper "cosmossdk.io/x/upgrade/keeper"
	upgradetypes "cosmossdk.io/x/upgrade/types"
	stakingkeeper "github.com/cosmos/cosmos-sdk/x/staking/keeper"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"

	"github.com/cosmos/ibc-apps/middleware/packet-forward-middleware/v8/packetforward"
	packetforwardkeeper "github.com/cosmos/ibc-apps/middleware/packet-forward-middleware/v8/packetforward/keeper"
	packetforwardtypes "github.com/cosmos/ibc-apps/middleware/packet-forward-middleware/v8/packetforward/types"

	icq "github.com/cosmos/ibc-apps/modules/async-icq/v8"
	icacontrollertypes "github.com/cosmos/ibc-go/v8/modules/apps/27-interchain-accounts/controller/types"
	icahostkeeper "github.com/cosmos/ibc-go/v8/modules/apps/27-interchain-accounts/host/keeper"
	icahosttypes "github.com/cosmos/ibc-go/v8/modules/apps/27-interchain-accounts/host/types"
	icatypes "github.com/cosmos/ibc-go/v8/modules/apps/27-interchain-accounts/types"
	ibcfeekeeper "github.com/cosmos/ibc-go/v8/modules/apps/29-fee/keeper"
	ibcfeetypes "github.com/cosmos/ibc-go/v8/modules/apps/29-fee/types"
	ibctransferkeeper "github.com/cosmos/ibc-go/v8/modules/apps/transfer/keeper"
	ibctransfertypes "github.com/cosmos/ibc-go/v8/modules/apps/transfer/types"
	ibcclienttypes "github.com/cosmos/ibc-go/v8/modules/core/02-client/types"
	ibcconnectiontypes "github.com/cosmos/ibc-go/v8/modules/core/03-connection/types"
	porttypes "github.com/cosmos/ibc-go/v8/modules/core/05-port/types"
	ibcexported "github.com/cosmos/ibc-go/v8/modules/core/exported"

	evidencetypes "cosmossdk.io/x/evidence/types"

	icqkeeper "github.com/cosmos/ibc-apps/modules/async-icq/v8/keeper"
	icqtypes "github.com/cosmos/ibc-apps/modules/async-icq/v8/types"

	ibcfee "github.com/cosmos/ibc-go/v8/modules/apps/29-fee"
	ibckeeper "github.com/cosmos/ibc-go/v8/modules/core/keeper"

	ibchooks "github.com/cosmos/ibc-apps/modules/ibc-hooks/v8"
	ibchookskeeper "github.com/cosmos/ibc-apps/modules/ibc-hooks/v8/keeper"
	ibchookstypes "github.com/cosmos/ibc-apps/modules/ibc-hooks/v8/types"

	"github.com/CosmWasm/wasmd/x/wasm"
	wasmkeeper "github.com/CosmWasm/wasmd/x/wasm/keeper"
	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	icahost "github.com/cosmos/ibc-go/v8/modules/apps/27-interchain-accounts/host"
	customwasmkeeper "github.com/terra-money/core/v2/x/wasm/keeper"

	icacontroller "github.com/cosmos/ibc-go/v8/modules/apps/27-interchain-accounts/controller"
	icacontrollerkeeper "github.com/cosmos/ibc-go/v8/modules/apps/27-interchain-accounts/controller/keeper"
	tokenfactorykeeper "github.com/terra-money/core/v2/x/tokenfactory/keeper"
	tokenfactorytypes "github.com/terra-money/core/v2/x/tokenfactory/types"

	"github.com/terra-money/alliance/x/alliance"
	alliancekeeper "github.com/terra-money/alliance/x/alliance/keeper"
	alliancetypes "github.com/terra-money/alliance/x/alliance/types"
	custombankkeeper "github.com/terra-money/core/v2/x/bank/keeper"
	feesharekeeper "github.com/terra-money/core/v2/x/feeshare/keeper"
	feesharetypes "github.com/terra-money/core/v2/x/feeshare/types"

	terraappconfig "github.com/terra-money/core/v2/app/config"
	// unnamed import of statik for swagger UI support
	_ "github.com/terra-money/core/v2/client/docs/statik"
)

// module account permissions
var maccPerms = map[string][]string{
	authtypes.FeeCollectorName:     nil,
	distrtypes.ModuleName:          nil,
	icatypes.ModuleName:            nil,
	minttypes.ModuleName:           {authtypes.Minter},
	stakingtypes.BondedPoolName:    {authtypes.Burner, authtypes.Staking},
	stakingtypes.NotBondedPoolName: {authtypes.Burner, authtypes.Staking},
	govtypes.ModuleName:            {authtypes.Burner},
	ibctransfertypes.ModuleName:    {authtypes.Minter, authtypes.Burner},
	ibcfeetypes.ModuleName:         nil,
	icqtypes.ModuleName:            nil,
	wasmtypes.ModuleName:           {authtypes.Burner},
	tokenfactorytypes.ModuleName:   {authtypes.Burner, authtypes.Minter},
	alliancetypes.ModuleName:       {authtypes.Burner, authtypes.Minter},
	alliancetypes.RewardsPoolName:  nil,
}

type TerraAppKeepers struct {
	RecoveryLock *recoverylock.Lock
	// Stores Keys
	keys    map[string]*storetypes.KVStoreKey
	tkeys   map[string]*storetypes.TransientStoreKey
	memKeys map[string]*storetypes.MemoryStoreKey

	// keepers
	AccountKeeper         authkeeper.AccountKeeper
	BankKeeper            custombankkeeper.Keeper
	CapabilityKeeper      *capabilitykeeper.Keeper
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
	TransferKeeper        ibctransferkeeper.Keeper
	AuthzKeeper           authzkeeper.Keeper
	FeeGrantKeeper        feegrantkeeper.Keeper
	ICAControllerKeeper   icacontrollerkeeper.Keeper
	ICAHostKeeper         icahostkeeper.Keeper
	IBCFeeKeeper          ibcfeekeeper.Keeper
	PacketForwardKeeper   packetforwardkeeper.Keeper
	TokenFactoryKeeper    tokenfactorykeeper.Keeper
	AllianceKeeper        alliancekeeper.Keeper
	FeeShareKeeper        feesharekeeper.Keeper
	ICQKeeper             icqkeeper.Keeper

	// IBC hooks
	IBCHooksKeeper   *ibchookskeeper.Keeper
	TransferStack    porttypes.Middleware
	Ics20WasmHooks   *ibchooks.WasmHooks
	HooksICS4Wrapper ibchooks.ICS4Middleware

	// make scoped keepers public for test purposes
	ScopedIBCKeeper           capabilitykeeper.ScopedKeeper
	ScopedTransferKeeper      capabilitykeeper.ScopedKeeper
	ScopedICAControllerKeeper capabilitykeeper.ScopedKeeper
	ScopedICAHostKeeper       capabilitykeeper.ScopedKeeper
	ScopedICQKeeper           capabilitykeeper.ScopedKeeper

	WasmKeeper       customwasmkeeper.Keeper
	scopedWasmKeeper capabilitykeeper.ScopedKeeper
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

	// Create capability keeper and grant capabilities for the modules
	keepers.CapabilityKeeper = capabilitykeeper.NewKeeper(
		appCodec,
		keys[capabilitytypes.StoreKey],
		keepers.memKeys[capabilitytypes.MemStoreKey],
	)
	keepers.ScopedIBCKeeper = keepers.CapabilityKeeper.ScopeToModule(ibcexported.ModuleName)
	keepers.ScopedTransferKeeper = keepers.CapabilityKeeper.ScopeToModule(ibctransfertypes.ModuleName)
	keepers.ScopedICAControllerKeeper = keepers.CapabilityKeeper.ScopeToModule(icacontrollertypes.SubModuleName)
	keepers.ScopedICAHostKeeper = keepers.CapabilityKeeper.ScopeToModule(icahosttypes.SubModuleName)
	keepers.scopedWasmKeeper = keepers.CapabilityKeeper.ScopeToModule(wasmtypes.ModuleName)
	keepers.ScopedICQKeeper = keepers.CapabilityKeeper.ScopeToModule(icqtypes.ModuleName)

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

	// NOTE: stakingKeeper above is passed by reference, so that it will contain these hooks
	keepers.StakingKeeper.SetHooks(
		stakingtypes.NewMultiStakingHooks(
			recoverylock.StakingHooks{L: lock, D: &keepers.DistrKeeper},
			keepers.DistrKeeper.Hooks(),
			keepers.SlashingKeeper.Hooks(),
			keepers.AllianceKeeper.StakingHooks(),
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
		keys[ibcexported.StoreKey],
		keepers.GetSubspace(ibcexported.ModuleName),
		keepers.StakingKeeper,
		keepers.UpgradeKeeper,
		keepers.ScopedIBCKeeper,
		authtypes.NewModuleAddress(govtypes.ModuleName).String(),
	)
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

	keepers.TransferKeeper = ibctransferkeeper.NewKeeper(
		appCodec,
		keys[ibctransfertypes.StoreKey],
		keepers.GetSubspace(ibctransfertypes.ModuleName),
		keepers.HooksICS4Wrapper,
		keepers.IBCKeeper.ChannelKeeper,
		keepers.IBCKeeper.PortKeeper,
		keepers.AccountKeeper,
		keepers.BankKeeper,
		keepers.ScopedTransferKeeper,
		authtypes.NewModuleAddress(govtypes.ModuleName).String(),
	)
	transferIBCModule := ibctransfer.NewIBCModule(keepers.TransferKeeper)

	hooksTransferStack := ibchooks.NewIBCMiddleware(&transferIBCModule, &keepers.HooksICS4Wrapper)
	keepers.PacketForwardKeeper = *packetforwardkeeper.NewKeeper(
		appCodec,
		keepers.keys[packetforwardtypes.StoreKey],
		keepers.TransferKeeper,
		keepers.IBCKeeper.ChannelKeeper,
		keepers.BankKeeper,
		keepers.IBCKeeper.ChannelKeeper,
		authtypes.NewModuleAddress(govtypes.ModuleName).String(),
	)
	keepers.TransferStack = packetforward.NewIBCMiddleware(
		hooksTransferStack,
		&keepers.PacketForwardKeeper,
		5,
		packetforwardkeeper.DefaultForwardTransferPacketTimeoutTimestamp,
	)
	keepers.ICQKeeper = icqkeeper.NewKeeper(
		appCodec,
		keepers.keys[icqtypes.StoreKey],
		keepers.IBCKeeper.ChannelKeeper,
		keepers.IBCKeeper.ChannelKeeper,
		keepers.IBCKeeper.PortKeeper,
		keepers.ScopedICQKeeper,
		baseApp.GRPCQueryRouter(),
		authtypes.NewModuleAddress(govtypes.ModuleName).String(),
	)
	keepers.IBCFeeKeeper = ibcfeekeeper.NewKeeper(
		appCodec,
		keys[ibcfeetypes.StoreKey],
		keepers.IBCKeeper.ChannelKeeper,
		keepers.IBCKeeper.ChannelKeeper,
		keepers.IBCKeeper.PortKeeper,
		keepers.AccountKeeper,
		keepers.BankKeeper,
	)
	keepers.ICAControllerKeeper = icacontrollerkeeper.NewKeeper(
		appCodec,
		keys[icacontrollertypes.StoreKey],
		keepers.GetSubspace(icacontrollertypes.SubModuleName),
		keepers.IBCFeeKeeper,
		keepers.IBCKeeper.ChannelKeeper,
		keepers.IBCKeeper.PortKeeper,
		keepers.ScopedICAControllerKeeper,
		internalRouter,
		authtypes.NewModuleAddress(govtypes.ModuleName).String(),
	)
	keepers.ICAHostKeeper = icahostkeeper.NewKeeper(
		appCodec, keys[icahosttypes.StoreKey],
		keepers.GetSubspace(icahosttypes.SubModuleName),
		keepers.IBCFeeKeeper,
		keepers.IBCKeeper.ChannelKeeper,
		keepers.IBCKeeper.PortKeeper,
		keepers.AccountKeeper,
		keepers.ScopedICAHostKeeper,
		internalRouter,
		authtypes.NewModuleAddress(govtypes.ModuleName).String(),
	)
	keepers.ICAHostKeeper.WithQueryRouter(baseApp.GRPCQueryRouter())

	var icaControllerStack porttypes.IBCModule
	icaControllerStack = icacontroller.NewIBCMiddleware(icaControllerStack, keepers.ICAControllerKeeper)
	icaControllerStack = ibcfee.NewIBCMiddleware(icaControllerStack, keepers.IBCFeeKeeper)

	icaHostIBCModule := icahost.NewIBCModule(keepers.ICAHostKeeper)
	icaHostStack := ibcfee.NewIBCMiddleware(icaHostIBCModule, keepers.IBCFeeKeeper)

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
		keepers.IBCFeeKeeper, // ISC4 Wrapper: fee IBC middleware
		keepers.IBCKeeper.ChannelKeeper,
		keepers.IBCKeeper.PortKeeper,
		keepers.scopedWasmKeeper,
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
	var wasmStack porttypes.IBCModule
	wasmStack = wasm.NewIBCHandler(keepers.WasmKeeper, keepers.IBCKeeper.ChannelKeeper, keepers.IBCFeeKeeper)
	wasmStack = ibcfee.NewIBCMiddleware(wasmStack, keepers.IBCFeeKeeper)

	icqModule := icq.NewIBCModule(keepers.ICQKeeper)
	// Create static IBC router, add transfer route, then set and seal it
	ibcRouter := porttypes.NewRouter().
		AddRoute(icacontrollertypes.SubModuleName, icaControllerStack).
		AddRoute(icahosttypes.SubModuleName, icaHostStack).
		AddRoute(ibctransfertypes.ModuleName, keepers.TransferStack).
		AddRoute(wasmtypes.ModuleName, wasmStack).
		AddRoute(icqtypes.ModuleName, icqModule)

	keepers.IBCKeeper.SetRouter(ibcRouter)

	govKeeper := govkeeper.NewKeeper(
		appCodec,
		runtime.NewKVStoreService(keys[govtypes.StoreKey]),
		keepers.AccountKeeper,
		keepers.BankKeeper,
		keepers.StakingKeeper,
		keepers.DistrKeeper,
		internalRouter,
		govtypes.Config{
			MaxMetadataLen: 5100, // define the length of the governance proposal's title and description
		},
		authtypes.NewModuleAddress(govtypes.ModuleName).String(),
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
	paramsKeeper.Subspace(packetforwardtypes.ModuleName)
	paramsKeeper.Subspace(icqtypes.ModuleName).WithKeyTable(icqtypes.ParamKeyTable())

	// Custom Modules
	paramsKeeper.Subspace(wasmtypes.ModuleName)
	paramsKeeper.Subspace(tokenfactorytypes.ModuleName).WithKeyTable(tokenfactorytypes.ParamKeyTable())
	paramsKeeper.Subspace(feesharetypes.ModuleName).WithKeyTable(feesharetypes.ParamKeyTable())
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

	return dupMaccPerms
}
