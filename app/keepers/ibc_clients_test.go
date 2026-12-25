package keepers_test

import (
	"testing"

	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"

	clienttypes "github.com/cosmos/ibc-go/v11/modules/core/02-client/types"
	"github.com/cosmos/ibc-go/v11/modules/core/exported"
	solomachine "github.com/cosmos/ibc-go/v11/modules/light-clients/06-solomachine"
	ibctm "github.com/cosmos/ibc-go/v11/modules/light-clients/07-tendermint"
	"github.com/stretchr/testify/require"

	"github.com/terra-money/core/v2/x/alliance/testutil"
)

func TestIBCClientRoutes(t *testing.T) {
	app := testutil.Setup(t)
	ctx := app.NewContext(false)
	k := app.IBCKeeper.ClientKeeper
	k.SetParams(ctx, clienttypes.NewParams(ibctm.ModuleName, solomachine.ModuleName, exported.Localhost))
	for _, id := range []string{"07-tendermint-0", "06-solomachine-0", exported.LocalhostClientID} {
		_, err := k.Route(ctx, id)
		require.NoError(t, err, id)
	}
}

func TestSoloMachineClientCreation(t *testing.T) {
	app := testutil.Setup(t)
	ctx := app.NewContext(false)
	k := app.IBCKeeper.ClientKeeper
	cdc := app.AppCodec()
	pubKey, err := codectypes.NewAnyWithValue(secp256k1.GenPrivKey().PubKey())
	require.NoError(t, err)
	consensus := &solomachine.ConsensusState{PublicKey: pubKey, Diversifier: "initial", Timestamp: 1}
	initial := solomachine.NewClientState(1, consensus)
	clientID, err := k.CreateClient(ctx, solomachine.ModuleName,
		cdc.MustMarshal(initial), cdc.MustMarshal(consensus))
	require.NoError(t, err)
	state, found := k.GetClientState(ctx, clientID)
	require.True(t, found)
	require.Equal(t, initial, state)

	module, err := k.Route(ctx, clientID)
	require.NoError(t, err)
	require.Equal(t, exported.Active, module.Status(ctx, clientID))

	// Registering an implementation must not bypass the governed allowlist.
	k.SetParams(ctx, clienttypes.NewParams(ibctm.ModuleName))
	_, err = k.Route(ctx, clientID)
	require.ErrorIs(t, err, clienttypes.ErrInvalidClientType)
}
