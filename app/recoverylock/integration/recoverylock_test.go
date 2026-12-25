package integration_test

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"cosmossdk.io/log/v2"
	"cosmossdk.io/math"
	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	abci "github.com/cometbft/cometbft/abci/types"
	"github.com/cometbft/cometbft/crypto/ed25519"
	tmproto "github.com/cometbft/cometbft/proto/tendermint/types"
	tmtypes "github.com/cometbft/cometbft/types"
	dbm "github.com/cosmos/cosmos-db"
	"github.com/cosmos/cosmos-sdk/baseapp"
	"github.com/cosmos/cosmos-sdk/client"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	simutil "github.com/cosmos/cosmos-sdk/testutil/sims"
	sdk "github.com/cosmos/cosmos-sdk/types"
	txtypes "github.com/cosmos/cosmos-sdk/types/tx"
	"github.com/cosmos/cosmos-sdk/types/tx/signing"
	authsign "github.com/cosmos/cosmos-sdk/x/auth/signing"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	vestingtypes "github.com/cosmos/cosmos-sdk/x/auth/vesting/types"
	"github.com/cosmos/cosmos-sdk/x/authz"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	crisistypes "github.com/cosmos/cosmos-sdk/x/crisis/types"
	distrtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"
	"github.com/cosmos/cosmos-sdk/x/feegrant"
	govv1 "github.com/cosmos/cosmos-sdk/x/gov/types/v1"
	govv1beta1 "github.com/cosmos/cosmos-sdk/x/gov/types/v1beta1"
	slashingtypes "github.com/cosmos/cosmos-sdk/x/slashing/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
	icacontroller "github.com/cosmos/ibc-go/v11/modules/apps/27-interchain-accounts/controller/types"
	icatypes "github.com/cosmos/ibc-go/v11/modules/apps/27-interchain-accounts/types"
	ibcfeetypes "github.com/cosmos/ibc-go/v11/modules/apps/29-fee/types"
	transfertypes "github.com/cosmos/ibc-go/v11/modules/apps/transfer/types"
	channeltypes "github.com/cosmos/ibc-go/v11/modules/core/04-channel/types"
	alliancetypes "github.com/terra-money/core/v2/x/alliance/types"
	feesharetypes "github.com/terra-money/core/v2/x/feeshare/types"
	liquidstakingtypes "github.com/terra-money/core/v2/x/liquidstaking/types"
	tokenfactorytypes "github.com/terra-money/core/v2/x/tokenfactory/types"

	"github.com/stretchr/testify/require"

	"github.com/terra-money/core/v2/app"
	"github.com/terra-money/core/v2/app/ante/blacklist"
	"github.com/terra-money/core/v2/app/config"
	"github.com/terra-money/core/v2/app/params"
	"github.com/terra-money/core/v2/app/recoverylock"
	"github.com/terra-money/core/v2/app/recoverylock/core"
)

//go:embed testdata/catalog.wasm
var catalogContract []byte

func TestRecoveryLockSignedTransactions(t *testing.T) {
	for _, chainID := range []string{recoverylock.ChainID, "pisco-1"} {
		t.Run(chainID, func(t *testing.T) { testRecoveryLockSignedTransactions(t, chainID) })
	}
}

func testRecoveryLockSignedTransactions(t *testing.T, chainID string) {
	params.RegisterAddressesConfig()
	require.Equal(t, config.AccountAddressPrefix, recoverylock.AccountPrefix)

	encoding := app.MakeEncodingConfig()
	chain := app.NewTerraApp(log.NewNopLogger(), dbm.NewMemDB(), nil, true, nil,
		t.TempDir(), 0, encoding, simutil.EmptyAppOptions{}, wasmtypes.DefaultNodeConfig())

	listedKey, payerKey, otherKey := secp256k1.GenPrivKey(), secp256k1.GenPrivKey(), secp256k1.GenPrivKey()
	listed, payer, other := addr(listedKey), addr(payerKey), addr(otherKey)
	vault := addr(secp256k1.GenPrivKey())
	unlistedPayerKey := secp256k1.GenPrivKey()
	unlistedPayer := addr(unlistedPayerKey)
	start := time.Unix(1_800_000_000, 0).UTC()
	expiry := start.Add(time.Hour)
	cfg, err := core.NewConfig([][]byte{listed}, vault, [][]byte{payer}, 3, expiry.Unix())
	require.NoError(t, err)
	chain.Keepers.RecoveryLock.Cfg = cfg
	chain.Keepers.RecoveryLock.ChainID = chainID
	baseapp.SetChainID(chainID)(chain.BaseApp)

	val := tmtypes.NewValidator(ed25519.GenPrivKey().PubKey(), 1)
	allianceCoin := sdk.NewInt64Coin("ualliance", 2)
	walletFunds := sdk.NewCoins(sdk.NewInt64Coin(config.BondDenom, 10_000), allianceCoin)
	accounts := make([]authtypes.GenesisAccount, 0, 4)
	balances := make([]banktypes.Balance, 0, 4)
	for _, key := range []cryptotypes.PrivKey{listedKey, payerKey, otherKey, unlistedPayerKey} {
		a := addr(key)
		accounts = append(accounts, authtypes.NewBaseAccount(a, key.PubKey(), 0, 0))
		balances = append(balances, banktypes.Balance{Address: a.String(), Coins: walletFunds})
	}
	state, err := simutil.GenesisStateWithValSet(encoding.Marshaler, app.NewDefaultGenesisState(encoding.Marshaler), tmtypes.NewValidatorSet([]*tmtypes.Validator{val}), accounts, balances...)
	require.NoError(t, err)
	app.GenesisState(state).SetDefaultTerraConfig(encoding.Marshaler)
	configureBankGenesis(encoding, state)
	var allianceGenesis alliancetypes.GenesisState
	encoding.Marshaler.MustUnmarshalJSON(state[alliancetypes.ModuleName], &allianceGenesis)
	zero := math.LegacyZeroDec()
	allianceGenesis.Assets = []alliancetypes.AllianceAsset{
		alliancetypes.NewAllianceAsset(allianceCoin.Denom, zero, zero, math.LegacyOneDec(), zero, start),
	}
	state[alliancetypes.ModuleName] = encoding.Marshaler.MustMarshalJSON(&allianceGenesis)

	genesis, err := json.Marshal(state)
	require.NoError(t, err)
	_, err = chain.InitChain(&abci.RequestInitChain{ChainId: chainID, Time: start, AppStateBytes: genesis})
	require.NoError(t, err)

	block := func(height int64, when time.Time, txs ...[]byte) []*abci.ExecTxResult {
		t.Helper()
		res, err := chain.FinalizeBlock(&abci.RequestFinalizeBlock{Height: height, Time: when, Txs: txs, NextValidatorsHash: []byte{1}})
		require.NoError(t, err)
		_, err = chain.Commit()
		require.NoError(t, err)
		return res.TxResults
	}
	stateCtx := func() sdk.Context {
		return chain.NewUncachedContext(false, tmproto.Header{Height: chain.LastBlockHeight(), ChainID: chainID})
	}
	balance := func(a sdk.AccAddress) int64 {
		return chain.Keepers.BankKeeper.GetBalance(stateCtx(), a, config.BondDenom).Amount.Int64()
	}
	sign := func(msg sdk.Msg, feePayer sdk.AccAddress, keys ...cryptotypes.PrivKey) []byte {
		t.Helper()
		return signTx(t, chain, stateCtx(), encoding.TxConfig, feePayer, nil, keys, msg)
	}
	check := func(tx []byte) *abci.ResponseCheckTx {
		t.Helper()
		res, err := chain.CheckTx(&abci.RequestCheckTx{Tx: tx})
		require.NoError(t, err)
		return res
	}
	send := func(destination sdk.AccAddress) *banktypes.MsgSend {
		return &banktypes.MsgSend{FromAddress: listed.String(), ToAddress: destination.String(),
			Amount: sdk.NewCoins(sdk.NewInt64Coin(config.BondDenom, 2))}
	}

	block(1, start)
	expiration := expiry.Add(time.Hour)
	grant, err := authz.NewMsgGrant(listed, other, authz.NewGenericAuthorization(sdk.MsgTypeURL(&banktypes.MsgSend{})), &expiration)
	require.NoError(t, err)
	allowance, err := feegrant.NewMsgGrantAllowance(&feegrant.BasicAllowance{
		SpendLimit: sdk.NewCoins(sdk.NewInt64Coin(config.BondDenom, 10)),
	}, listed, other)
	require.NoError(t, err)
	valAddr := sdk.ValAddress(val.Address).String()
	allianceDelegation := &alliancetypes.MsgDelegate{DelegatorAddress: listed.String(), ValidatorAddress: valAddr, Amount: allianceCoin}
	unsafeReceiver := &distrtypes.MsgSetWithdrawAddress{DelegatorAddress: listed.String(), WithdrawAddress: other.String()}
	grants := signTx(t, chain, stateCtx(), encoding.TxConfig, nil, nil, []cryptotypes.PrivKey{listedKey}, grant, allowance, allianceDelegation, unsafeReceiver)
	granted := block(2, start.Add(time.Second), grants)
	require.Zero(t, granted[0].Code, granted[0].Log)
	exec := authz.NewMsgExec(other, []sdk.Msg{send(vault)})
	badSend := sign(send(other), payer, listedKey, payerKey)
	selfPaid := sign(send(vault), nil, listedKey)
	nested := sign(&exec, nil, otherKey)
	outerExec := authz.NewMsgExec(other, []sdk.Msg{&exec})
	doubleNested := sign(&outerExec, nil, otherKey)
	amount := sdk.NewInt64Coin(config.BondDenom, 1)
	wallet, recipient := listed.String(), other.String()
	allowedCoins := sdk.NewCoins(amount)
	ordinarySend := &banktypes.MsgSend{FromAddress: recipient, ToAddress: vault.String(), Amount: allowedCoins}
	feeByGrant := signTx(t, chain, stateCtx(), encoding.TxConfig, nil, listed, []cryptotypes.PrivKey{otherKey}, ordinarySend)
	rejected := [][]byte{badSend, selfPaid, nested, doubleNested, feeByGrant}
	// Nested authz messages can reference protected assets even when the
	// grantee is unlisted.
	wrapAuthz := func(inner sdk.Msg, depth int) sdk.Msg {
		for range depth {
			exec := authz.NewMsgExec(other, []sdk.Msg{inner})
			inner = &exec
		}
		return inner
	}
	for _, depth := range []int{3, 5} {
		rejected = append(rejected, sign(wrapAuthz(send(vault), depth), nil, otherKey))
	}
	upperSend := send(vault)
	upperSend.FromAddress = strings.ToUpper(listed.String())
	rejected = append(rejected, sign(wrapAuthz(upperSend, 3), nil, otherKey))
	mixed := authz.NewMsgExec(other, []sdk.Msg{
		&banktypes.MsgSend{FromAddress: other.String(), ToAddress: vault.String(), Amount: sdk.NewCoins(sdk.NewInt64Coin(config.BondDenom, 1))},
		send(vault),
	})
	rejected = append(rejected, sign(wrapAuthz(&mixed, 2), nil, otherKey))
	rejected = append(rejected, sign(wrapAuthz(vestingtypes.NewMsgDonateAllVestingTokens(listed), 1), nil, otherKey))
	wrappedBurn := &tokenfactorytypes.MsgBurn{Sender: other.String(), Amount: sdk.NewInt64Coin(config.BondDenom, 1), BurnFromAddress: listed.String()}
	rejected = append(rejected, sign(wrapAuthz(wrappedBurn, 3), nil, otherKey))
	wrappedAllowance := &wasmtypes.MsgExecuteContract{Sender: other.String(), Contract: vault.String(),
		Msg: []byte(fmt.Sprintf(`{"transfer_from":{"owner":%q,"recipient":%q,"amount":"1"}}`, listed.String(), other.String()))}
	rejected = append(rejected, sign(wrapAuthz(wrappedAllowance, 3), nil, otherKey))
	listedGrant, err := authz.NewMsgGrant(listed, other, authz.NewGenericAuthorization(sdk.MsgTypeURL(&banktypes.MsgSend{})), &expiration)
	require.NoError(t, err)
	listedExec := authz.NewMsgExec(listed, []sdk.Msg{&banktypes.MsgSend{FromAddress: other.String(), ToAddress: listed.String(), Amount: sdk.NewCoins(sdk.NewInt64Coin(config.BondDenom, 1))}})
	listedAllowance, err := feegrant.NewMsgGrantAllowance(&feegrant.BasicAllowance{}, listed, other)
	require.NoError(t, err)
	for _, msg := range []sdk.Msg{
		&tokenfactorytypes.MsgBurn{Sender: recipient, Amount: amount, BurnFromAddress: wallet},
		&tokenfactorytypes.MsgForceTransfer{Sender: recipient, Amount: amount, TransferFromAddress: wallet, TransferToAddress: recipient},
	} {
		rejected = append(rejected, sign(msg, nil, otherKey))
	}
	for _, msg := range []sdk.Msg{
		&banktypes.MsgMultiSend{
			Inputs:  []banktypes.Input{{Address: wallet, Coins: sdk.NewCoins(amount)}},
			Outputs: []banktypes.Output{{Address: recipient, Coins: sdk.NewCoins(amount)}},
		},
		&stakingtypes.MsgDelegate{DelegatorAddress: wallet, ValidatorAddress: valAddr, Amount: amount},
		&stakingtypes.MsgCreateValidator{ValidatorAddress: sdk.ValAddress(listed).String(), Value: amount, MinSelfDelegation: math.OneInt()},
		&stakingtypes.MsgUndelegate{DelegatorAddress: wallet, ValidatorAddress: valAddr, Amount: amount},
		&distrtypes.MsgWithdrawDelegatorReward{DelegatorAddress: wallet, ValidatorAddress: valAddr},
		&stakingtypes.MsgBeginRedelegate{DelegatorAddress: wallet, ValidatorSrcAddress: valAddr, ValidatorDstAddress: sdk.ValAddress(other).String(), Amount: amount},
		&stakingtypes.MsgCancelUnbondingDelegation{DelegatorAddress: wallet, ValidatorAddress: valAddr, Amount: amount, CreationHeight: 1},
		&distrtypes.MsgFundCommunityPool{Depositor: wallet, Amount: allowedCoins},
		&distrtypes.MsgDepositValidatorRewardsPool{Depositor: wallet, ValidatorAddress: valAddr, Amount: allowedCoins},
		&distrtypes.MsgSetWithdrawAddress{DelegatorAddress: wallet, WithdrawAddress: recipient},
		&transfertypes.MsgTransfer{Sender: wallet, Receiver: recipient, SourcePort: "transfer", SourceChannel: "channel-0", Token: amount, TimeoutTimestamp: uint64(expiry.UnixNano())},
		&ibcfeetypes.MsgPayPacketFee{Signer: wallet, SourcePortId: "transfer", SourceChannelId: "channel-0",
			Fee: ibcfeetypes.Fee{RecvFee: allowedCoins}},
		&ibcfeetypes.MsgRegisterPayee{Relayer: wallet, Payee: recipient, PortId: "transfer", ChannelId: "channel-0"},
		&ibcfeetypes.MsgRegisterCounterpartyPayee{Relayer: wallet, CounterpartyPayee: recipient, PortId: "transfer", ChannelId: "channel-0"},
		icacontroller.NewMsgRegisterInterchainAccount("connection-0", wallet, "", channeltypes.ORDERED),
		&wasmtypes.MsgExecuteContract{Sender: wallet, Contract: recipient, Msg: []byte(`{"claim":{}}`)},
		&wasmtypes.MsgInstantiateContract{Sender: wallet, CodeID: 1, Label: "fixture", Msg: []byte("{}")},
		&wasmtypes.MsgMigrateContract{Sender: wallet, Contract: recipient, CodeID: 1, Msg: []byte("{}")},
		&wasmtypes.MsgUpdateAdmin{Sender: wallet, Contract: recipient, NewAdmin: recipient},
		&tokenfactorytypes.MsgCreateDenom{Sender: wallet, Subdenom: "fixture"},
		&alliancetypes.MsgDelegate{DelegatorAddress: wallet, ValidatorAddress: valAddr, Amount: amount},
		&liquidstakingtypes.MsgDeposit{Signer: wallet, Recipient: recipient, Amount: amount, MinShares: math.OneInt(), OperationId: "recovery-test"},
		&liquidstakingtypes.MsgDonate{Signer: wallet, Amount: amount},
		&liquidstakingtypes.MsgRedeem{Signer: wallet, Recipient: recipient, Shares: math.OneInt()},
		&liquidstakingtypes.MsgCancelRedeem{Recipient: wallet, Shares: math.OneInt()},
		&liquidstakingtypes.MsgClaim{Signer: wallet, BatchId: 1},
		&govv1.MsgDeposit{Depositor: wallet, ProposalId: 1, Amount: sdk.NewCoins(amount)},
		&govv1beta1.MsgDeposit{Depositor: wallet, ProposalId: 1, Amount: sdk.NewCoins(amount)},
		&govv1.MsgCancelProposal{Proposer: wallet, ProposalId: 1},
		&feesharetypes.MsgCancelFeeShare{DeployerAddress: wallet, ContractAddress: recipient},
		&feesharetypes.MsgRegisterFeeShare{DeployerAddress: wallet, ContractAddress: recipient, WithdrawerAddress: recipient},
		&feesharetypes.MsgUpdateFeeShare{DeployerAddress: wallet, ContractAddress: recipient, WithdrawerAddress: recipient},
		&crisistypes.MsgVerifyInvariant{Sender: wallet, InvariantModuleName: "bank", InvariantRoute: "total-supply"},
		vestingtypes.NewMsgDonateAllVestingTokens(listed),
		&vestingtypes.MsgCreateVestingAccount{FromAddress: wallet, ToAddress: vault.String(), Amount: allowedCoins, EndTime: expiry.Unix()},
		&vestingtypes.MsgCreatePermanentLockedAccount{FromAddress: wallet, ToAddress: vault.String(), Amount: allowedCoins},
		&vestingtypes.MsgCreatePeriodicVestingAccount{FromAddress: wallet, ToAddress: vault.String(), StartTime: start.Unix(),
			VestingPeriods: []vestingtypes.Period{{Length: 1, Amount: allowedCoins}}},
		&govv1.MsgSubmitProposal{Proposer: wallet, InitialDeposit: allowedCoins, Title: "fixture", Summary: "fixture"},
		&govv1.MsgVote{Voter: wallet, ProposalId: 1, Option: govv1.OptionYes},
		listedGrant,
		&listedExec,
		listedAllowance,
		&feegrant.MsgRevokeAllowance{Granter: wallet, Grantee: recipient},
		&alliancetypes.MsgRedelegate{DelegatorAddress: wallet, ValidatorSrcAddress: valAddr, ValidatorDstAddress: sdk.ValAddress(other).String(), Amount: allianceCoin},
		&wasmtypes.MsgStoreCode{Sender: wallet, WASMByteCode: catalogContract},
		&wasmtypes.MsgClearAdmin{Sender: wallet, Contract: recipient},
		&tokenfactorytypes.MsgMint{Sender: wallet, Amount: amount, MintToAddress: recipient},
		&tokenfactorytypes.MsgChangeAdmin{Sender: wallet, Denom: "factory/" + wallet + "/fixture", NewAdmin: recipient},
		&icacontroller.MsgSendTx{Owner: wallet, ConnectionId: "connection-0", RelativeTimeout: 1,
			PacketData: icatypes.InterchainAccountPacketData{Type: icatypes.EXECUTE_TX, Data: []byte{1}}},
		&slashingtypes.MsgUnjail{ValidatorAddr: sdk.ValAddress(listed).String()},
	} {
		rejected = append(rejected, sign(msg, payer, listedKey, payerKey))
	}
	for i, rejectedTx := range rejected {
		res := check(rejectedTx)
		require.Equal(t, recoverylock.ErrLocked.Codespace(), res.Codespace, "case %d: %s", i, res.Log)
	}
	before := balance(listed)
	refused := block(3, start.Add(2*time.Second), rejected...)
	for _, result := range refused {
		require.Equal(t, recoverylock.ErrLocked.Codespace(), result.Codespace, result.Log)
	}
	require.Equal(t, before, balance(listed))

	checkVestingDonation(t, chain, stateCtx().WithBlockTime(start.Add(2*time.Second)), other, sdk.ValAddress(val.Address))
	checkPacketDispatch(t, chain, stateCtx().WithBlockTime(start.Add(2*time.Second)), listed, vault, other)

	revoke := &authz.MsgRevoke{Granter: listed.String(), Grantee: other.String(), MsgTypeUrl: sdk.MsgTypeURL(&banktypes.MsgSend{})}
	revokeTx := sign(revoke, payer, listedKey, payerKey)
	checked := check(revokeTx)
	require.Zero(t, checked.Code, checked.Log)
	allowed := block(4, start.Add(3*time.Second), revokeTx)
	require.Zero(t, allowed[0].Code, allowed[0].Log)
	require.Equal(t, before, balance(listed))
	grantAfter, _ := chain.Keepers.AuthzKeeper.GetAuthorization(stateCtx(), other, listed, sdk.MsgTypeURL(&banktypes.MsgSend{}))
	require.Nil(t, grantAfter)

	payerBefore := balance(payer)
	vaultTx := sign(send(vault), payer, listedKey, payerKey)
	checked = check(vaultTx)
	require.Zero(t, checked.Code, checked.Log)
	allowed = block(5, start.Add(4*time.Second), vaultTx)
	require.Zero(t, allowed[0].Code, allowed[0].Log)
	require.Equal(t, before-2, balance(listed))
	require.EqualValues(t, 2, balance(vault))
	require.Equal(t, payerBefore-1, balance(payer))

	change := &distrtypes.MsgSetWithdrawAddress{DelegatorAddress: wallet, WithdrawAddress: vault.String()}
	undelegate := &stakingtypes.MsgUndelegate{DelegatorAddress: wallet, ValidatorAddress: valAddr, Amount: amount}
	batched := signTx(t, chain, stateCtx(), encoding.TxConfig, payer, nil, []cryptotypes.PrivKey{listedKey, payerKey}, change, undelegate)
	checked = check(batched)
	require.Equal(t, recoverylock.ErrLocked.Codespace(), checked.Codespace, checked.Log)
	refused = block(6, start.Add(5*time.Second), batched)
	require.Equal(t, recoverylock.ErrLocked.Codespace(), refused[0].Codespace, refused[0].Log)
	for i, msg := range []sdk.Msg{change, undelegate} {
		raw := sign(msg, payer, listedKey, payerKey)
		checked = check(raw)
		require.Zero(t, checked.Code, checked.Log)
		accepted := block(7+int64(i), start.Add(time.Duration(6+i)*time.Second), raw)
		require.Zero(t, accepted[0].Code, accepted[0].Log)
	}
	unbonding, err := chain.Keepers.StakingKeeper.GetUnbondingDelegation(stateCtx(), listed, sdk.ValAddress(val.Address))
	require.NoError(t, err)
	require.Len(t, unbonding.Entries, 1)
	require.Equal(t, amount.Amount, unbonding.Entries[0].Balance)

	nativeClaim := &distrtypes.MsgWithdrawDelegatorReward{DelegatorAddress: wallet, ValidatorAddress: valAddr}
	allianceClaim := &alliancetypes.MsgClaimDelegationRewards{DelegatorAddress: wallet, ValidatorAddress: valAddr, Denom: allianceCoin.Denom}
	allianceUndelegate := &alliancetypes.MsgUndelegate{DelegatorAddress: wallet, ValidatorAddress: valAddr, Amount: allianceCoin}
	for i, msg := range []sdk.Msg{nativeClaim, allianceClaim, allianceUndelegate} {
		raw := sign(msg, payer, listedKey, payerKey)
		checked = check(raw)
		require.Zero(t, checked.Code, checked.Log)
		accepted := block(9+int64(i), start.Add(time.Duration(8+i)*time.Second), raw)
		require.Zero(t, accepted[0].Code, accepted[0].Log)
	}
	allianceEntries, err := chain.Keepers.AllianceKeeper.GetUnbondingsByDenomAndDelegator(stateCtx(), allianceCoin.Denom, listed)
	require.NoError(t, err)
	require.Len(t, allianceEntries, 1)
	require.Equal(t, allianceCoin.Amount, allianceEntries[0].Amount)

	// Give each catalog kind a distinct fixture checksum. The contracts
	// return an event when execution reaches the VM.
	var catalogAddresses []string
	for i, fixture := range []struct {
		kind string
		code []byte
	}{
		{"ve3-asset-staking", catalogContract},
		{"cw20", bytes.Replace(catalogContract, []byte("catalog"), []byte("another"), 1)},
	} {
		store := &wasmtypes.MsgStoreCode{Sender: other.String(), WASMByteCode: fixture.code}
		result := block(12+int64(2*i), start.Add(time.Duration(11+2*i)*time.Second), sign(store, nil, otherKey))
		require.Zero(t, result[0].Code, result[0].Log)
		var data sdk.TxMsgData
		require.NoError(t, encoding.Marshaler.Unmarshal(result[0].Data, &data))
		require.Len(t, data.MsgResponses, 1)
		var stored wasmtypes.MsgStoreCodeResponse
		require.NoError(t, encoding.Marshaler.Unmarshal(data.MsgResponses[0].Value, &stored))
		require.NoError(t, cfg.AddExitCode(stored.Checksum, fixture.kind))

		instantiate := &wasmtypes.MsgInstantiateContract{
			Sender: other.String(), Admin: other.String(), CodeID: stored.CodeID, Label: fixture.kind, Msg: []byte("{}"),
		}
		result = block(13+int64(2*i), start.Add(time.Duration(12+2*i)*time.Second), sign(instantiate, nil, otherKey))
		require.Zero(t, result[0].Code, result[0].Log)
		data.Reset()
		require.NoError(t, encoding.Marshaler.Unmarshal(result[0].Data, &data))
		require.Len(t, data.MsgResponses, 1)
		var instance wasmtypes.MsgInstantiateContractResponse
		require.NoError(t, encoding.Marshaler.Unmarshal(data.MsgResponses[0].Value, &instance))
		catalogAddresses = append(catalogAddresses, instance.Address)
	}
	stakingContract, tokenContract := catalogAddresses[0], catalogAddresses[1]
	execute := func(contract, payload string) *wasmtypes.MsgExecuteContract {
		return &wasmtypes.MsgExecuteContract{Sender: wallet, Contract: contract, Msg: []byte(payload)}
	}
	asset := fmt.Sprintf(`{"amount":"1","info":{"cw20":%q}}`, tokenContract)
	catalogCases := []struct {
		approved *wasmtypes.MsgExecuteContract
		refused  *wasmtypes.MsgExecuteContract
	}{
		{execute(stakingContract, fmt.Sprintf(`{"unstake":{"asset":%s,"recipient":%q}}`, asset, wallet)),
			execute(stakingContract, fmt.Sprintf(`{"unstake":{"asset":%s,"recipient":%q}}`, asset, recipient))},
		{execute(stakingContract, `{"claim_rewards":{}}`),
			execute(stakingContract, fmt.Sprintf(`{"claim_rewards":{"recipient":%q}}`, recipient))},
		{execute(tokenContract, fmt.Sprintf(`{"transfer":{"recipient":%q,"amount":"1"}}`, vault.String())),
			execute(tokenContract, fmt.Sprintf(`{"transfer":{"recipient":%q,"amount":"1"}}`, recipient))},
	}
	for i, tc := range catalogCases {
		approved := sign(tc.approved, payer, listedKey, payerKey)
		refused := sign(tc.refused, payer, listedKey, payerKey)
		unsponsored := sign(tc.approved, nil, listedKey)
		checked = check(approved)
		require.Zero(t, checked.Code, checked.Log)
		require.Equal(t, recoverylock.ErrLocked.Codespace(), check(refused).Codespace)
		require.Equal(t, recoverylock.ErrLocked.Codespace(), check(unsponsored).Codespace)
		walletBalance := balance(listed)
		outcomes := block(16+int64(i), start.Add(time.Duration(15+i)*time.Second), refused, unsponsored, approved)
		require.Equal(t, recoverylock.ErrLocked.Codespace(), outcomes[0].Codespace, outcomes[0].Log)
		require.Equal(t, recoverylock.ErrLocked.Codespace(), outcomes[1].Codespace, outcomes[1].Log)
		require.Zero(t, outcomes[2].Code, outcomes[2].Log)
		found := false
		for _, event := range outcomes[2].Events {
			for _, attribute := range event.Attributes {
				found = found || (event.Type == "wasm" && attribute.Key == "fixture")
			}
		}
		require.True(t, found, "wasm fixture did not execute")
		require.Equal(t, walletBalance, balance(listed))
	}

	blacklist.Blacklist[listed.String()] = true
	t.Cleanup(func() { delete(blacklist.Blacklist, listed.String()) })
	blockedRecovery := sign(send(vault), payer, listedKey, payerKey)
	checked = check(blockedRecovery)
	require.NotZero(t, checked.Code)
	require.Contains(t, checked.Log, "blacklisted")
	beforeBlacklist := balance(listed)
	beforeBlacklistPayer := balance(payer)
	refused = block(19, start.Add(18*time.Second), blockedRecovery)
	require.NotZero(t, refused[0].Code)
	require.Contains(t, refused[0].Log, "blacklisted")
	require.Equal(t, beforeBlacklist, balance(listed))
	require.Equal(t, beforeBlacklistPayer, balance(payer))
	delete(blacklist.Blacklist, listed.String())

	multiSend := &banktypes.MsgMultiSend{
		Inputs:  []banktypes.Input{{Address: wallet, Coins: allowedCoins}},
		Outputs: []banktypes.Output{{Address: vault.String(), Coins: allowedCoins}},
	}
	multi := sign(multiSend, payer, listedKey, payerKey)
	checked = check(multi)
	require.Zero(t, checked.Code, checked.Log)
	beforeMultiSend := balance(vault)
	allowed = block(20, start.Add(19*time.Second), multi)
	require.Zero(t, allowed[0].Code, allowed[0].Log)
	require.Equal(t, beforeMultiSend+amount.Amount.Int64(), balance(vault))

	// An earlier message of the same transaction migrates the ve3 fixture to
	// a code outside the catalog; the execute is checked again when it runs.
	unlisted := &wasmtypes.MsgStoreCode{Sender: other.String(), WASMByteCode: bytes.Replace(catalogContract, []byte("catalog"), []byte("stepped"), 1)}
	result := block(21, start.Add(20*time.Second), sign(unlisted, nil, otherKey))
	require.Zero(t, result[0].Code, result[0].Log)
	var storeData sdk.TxMsgData
	require.NoError(t, encoding.Marshaler.Unmarshal(result[0].Data, &storeData))
	var unlistedCode wasmtypes.MsgStoreCodeResponse
	require.NoError(t, encoding.Marshaler.Unmarshal(storeData.MsgResponses[0].Value, &unlistedCode))
	stakingAddr, err := sdk.AccAddressFromBech32(stakingContract)
	require.NoError(t, err)
	codeBefore := chain.Keepers.WasmKeeper.Keeper.GetContractInfo(stateCtx(), stakingAddr).CodeID
	migrate := &wasmtypes.MsgMigrateContract{Sender: recipient, Contract: stakingContract, CodeID: unlistedCode.CodeID, Msg: []byte("{}")}
	claim := execute(stakingContract, `{"claim_rewards":{}}`)
	migrated := signTx(t, chain, stateCtx(), encoding.TxConfig, payer, nil, []cryptotypes.PrivKey{otherKey, listedKey, payerKey}, migrate, claim)
	checked = check(migrated)
	require.Zero(t, checked.Code, checked.Log)
	refused = block(22, start.Add(21*time.Second), migrated)
	require.Equal(t, recoverylock.ErrLocked.Codespace(), refused[0].Codespace, refused[0].Log)
	require.Contains(t, refused[0].Log, "contract code is not allowed")
	require.Equal(t, codeBefore, chain.Keepers.WasmKeeper.Keeper.GetContractInfo(stateCtx(), stakingAddr).CodeID)

	const direct = signing.SignMode_SIGN_MODE_DIRECT
	const aux = signing.SignMode_SIGN_MODE_DIRECT_AUX
	const amino = signing.SignMode_SIGN_MODE_LEGACY_AMINO_JSON
	activeCtx := stateCtx().WithBlockTime(expiry.Add(-time.Second))
	decorator := recoverylock.Decorator{L: chain.Keepers.RecoveryLock}
	next := func(ctx sdk.Context, _ sdk.Tx, _ bool) (sdk.Context, error) {
		return ctx, nil
	}
	var invalidSigningTxs [][]byte
	for _, tc := range []struct {
		name      string
		msg       sdk.Msg
		keys      []cryptotypes.PrivKey
		uppercase bool
		modes     []signing.SignMode
		fee       int64
		want      string
	}{
		{"uppercase payer", send(vault), []cryptotypes.PrivKey{listedKey, payerKey}, true, []signing.SignMode{direct, direct}, 1, "canonical lowercase Bech32"},
		{"payer direct aux", ordinarySend, []cryptotypes.PrivKey{otherKey, payerKey}, false, []signing.SignMode{direct, aux}, 1, "SIGN_MODE_DIRECT"},
		{"canonical payer with aux signatures and 50 uluna fee", send(vault), []cryptotypes.PrivKey{listedKey, payerKey}, false, []signing.SignMode{aux, aux}, 50, "SIGN_MODE_DIRECT"},
		{"uppercase payer with aux signatures and 50 uluna fee", send(vault), []cryptotypes.PrivKey{listedKey, payerKey}, true, []signing.SignMode{aux, aux}, 50, "canonical lowercase Bech32"},
		{"listed direct aux", send(vault), []cryptotypes.PrivKey{listedKey, payerKey}, false, []signing.SignMode{aux, direct}, 1, "SIGN_MODE_DIRECT"},
		{"listed amino", send(vault), []cryptotypes.PrivKey{listedKey, payerKey}, false, []signing.SignMode{amino, direct}, 1, "SIGN_MODE_DIRECT"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			builder := encoding.TxConfig.NewTxBuilder()
			require.NoError(t, builder.SetMsgs(tc.msg))
			builder.SetFeePayer(payer)
			builder.SetGasLimit(1_000_000)
			builder.SetFeeAmount(sdk.NewCoins(sdk.NewInt64Coin(config.BondDenom, tc.fee)))
			sigs := make([]signing.SignatureV2, len(tc.keys))
			for i, key := range tc.keys {
				account := chain.Keepers.AccountKeeper.GetAccount(stateCtx(), addr(key))
				sigs[i] = signing.SignatureV2{PubKey: key.PubKey(), Sequence: account.GetSequence(),
					Data: &signing.SingleSignatureData{SignMode: tc.modes[i]}}
			}
			require.NoError(t, builder.SetSignatures(sigs...))
			tx := builder.GetTx()
			if tc.uppercase {
				tx.(interface{ GetProtoTx() *txtypes.Tx }).GetProtoTx().AuthInfo.Fee.Payer = strings.ToUpper(payer.String())
			}
			for i, key := range tc.keys {
				sig := sigs[i].Data.(*signing.SingleSignatureData)
				if !tc.uppercase && addr(key).Equals(payer) && sig.SignMode == aux {
					// The SDK signer refuses Direct Aux for the canonical payer.
					// The lock must refuse the mode before signature verification.
					sig.Signature = make([]byte, 64)
					continue
				}
				account := chain.Keepers.AccountKeeper.GetAccount(stateCtx(), addr(key))
				data := authsign.SignerData{Address: addr(key).String(), PubKey: key.PubKey(), ChainID: chainID,
					AccountNumber: account.GetAccountNumber(), Sequence: account.GetSequence()}
				signBytes, err := authsign.GetSignBytesAdapter(context.Background(), encoding.TxConfig.SignModeHandler(), sig.SignMode, data, tx)
				require.NoError(t, err)
				sig.Signature, err = key.Sign(signBytes)
				require.NoError(t, err)
			}
			require.NoError(t, builder.SetSignatures(sigs...))
			_, err := decorator.AnteHandle(activeCtx, tx, false, next)
			require.ErrorIs(t, err, recoverylock.ErrLocked)
			require.ErrorContains(t, err, tc.want)
			raw, err := encoding.TxConfig.TxEncoder()(tx)
			require.NoError(t, err)
			checked := check(raw)
			require.Equal(t, recoverylock.ErrLocked.Codespace(), checked.Codespace, checked.Log)
			require.Contains(t, checked.Log, tc.want)
			invalidSigningTxs = append(invalidSigningTxs, raw)
			for _, inactiveCtx := range []sdk.Context{activeCtx.WithBlockHeight(2), activeCtx.WithBlockTime(expiry)} {
				_, err = decorator.AnteHandle(inactiveCtx, tx, false, next)
				require.NoError(t, err)
			}
		})
	}

	payerBefore = balance(payer)
	listedBefore := balance(listed)
	for _, result := range block(23, expiry.Add(-time.Second), invalidSigningTxs...) {
		require.Equal(t, recoverylock.ErrLocked.Codespace(), result.Codespace, result.Log)
	}
	require.Equal(t, payerBefore, balance(payer))
	require.Equal(t, listedBefore, balance(listed))

	height := int64(24)
	for _, mode := range []signing.SignMode{aux, amino} {
		t.Run(mode.String()+" for unlisted accounts during the lock", func(t *testing.T) {
			raw := signTxWithModes(t, chain, stateCtx(), encoding.TxConfig, unlistedPayer, nil, []signing.SignMode{mode, direct}, []cryptotypes.PrivKey{otherKey, unlistedPayerKey}, ordinarySend)
			checked := check(raw)
			require.Zero(t, checked.Code, checked.Log)
			accepted := block(height, expiry.Add(-time.Second), raw)
			require.Zero(t, accepted[0].Code, accepted[0].Log)
		})
		height++
	}

	after := sign(send(other), nil, listedKey)
	allowed = block(height, expiry, after)
	require.Zero(t, allowed[0].Code, allowed[0].Log)
	for i, mode := range []signing.SignMode{aux, amino} {
		t.Run(mode.String()+" for a listed account after expiry", func(t *testing.T) {
			raw := signTxWithModes(t, chain, stateCtx(), encoding.TxConfig, unlistedPayer, nil, []signing.SignMode{mode, direct}, []cryptotypes.PrivKey{listedKey, unlistedPayerKey}, send(other))
			checked := check(raw)
			require.Zero(t, checked.Code, checked.Log)
			accepted := block(height+int64(i)+1, expiry.Add(time.Duration(i+1)*time.Second), raw)
			require.Zero(t, accepted[0].Code, accepted[0].Log)
		})
	}
}

func addr(key cryptotypes.PrivKey) sdk.AccAddress {
	return sdk.AccAddress(key.PubKey().Address())
}

func signTx(t *testing.T, chain *app.TerraApp, ctx sdk.Context, tc client.TxConfig, payer, granter sdk.AccAddress, keys []cryptotypes.PrivKey, msgs ...sdk.Msg) []byte {
	t.Helper()
	mode, err := authsign.APISignModeToInternal(tc.SignModeHandler().DefaultMode())
	require.NoError(t, err)
	require.Equal(t, signing.SignMode_SIGN_MODE_DIRECT, mode)
	modes := make([]signing.SignMode, len(keys))
	for i := range modes {
		modes[i] = mode
	}
	return signTxWithModes(t, chain, ctx, tc, payer, granter, modes, keys, msgs...)
}

func signTxWithModes(t *testing.T, chain *app.TerraApp, ctx sdk.Context, tc client.TxConfig, payer, granter sdk.AccAddress, modes []signing.SignMode, keys []cryptotypes.PrivKey, msgs ...sdk.Msg) []byte {
	t.Helper()
	builder := tc.NewTxBuilder()
	require.NoError(t, builder.SetMsgs(msgs...))
	builder.SetFeeAmount(sdk.NewCoins(sdk.NewInt64Coin(config.BondDenom, 1)))
	builder.SetGasLimit(1_000_000)
	if len(payer) > 0 {
		builder.SetFeePayer(payer)
	}
	if len(granter) > 0 {
		builder.SetFeeGranter(granter)
	}
	sigs := make([]signing.SignatureV2, len(keys))
	for i, key := range keys {
		account := chain.Keepers.AccountKeeper.GetAccount(ctx, addr(key))
		sigs[i] = signing.SignatureV2{PubKey: key.PubKey(), Sequence: account.GetSequence(),
			Data: &signing.SingleSignatureData{SignMode: modes[i]}}
	}
	require.NoError(t, builder.SetSignatures(sigs...))
	for i, key := range keys {
		account := chain.Keepers.AccountKeeper.GetAccount(ctx, addr(key))
		data := authsign.SignerData{Address: addr(key).String(), PubKey: key.PubKey(), ChainID: ctx.ChainID(),
			AccountNumber: account.GetAccountNumber(), Sequence: account.GetSequence()}
		bytes, err := authsign.GetSignBytesAdapter(context.Background(), tc.SignModeHandler(), modes[i], data, builder.GetTx())
		require.NoError(t, err)
		sig, err := key.Sign(bytes)
		require.NoError(t, err)
		sigs[i].Data.(*signing.SingleSignatureData).Signature = sig
	}
	require.NoError(t, builder.SetSignatures(sigs...))
	b, err := tc.TxEncoder()(builder.GetTx())
	require.NoError(t, err)
	return b
}
