package v2_23_test

import (
	"encoding/binary"
	"testing"
	"time"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/query"
	"github.com/cosmos/cosmos-sdk/x/authz"
	authzmodule "github.com/cosmos/cosmos-sdk/x/authz/module"
	banktest "github.com/cosmos/cosmos-sdk/x/bank/testutil"
	bank "github.com/cosmos/cosmos-sdk/x/bank/types"
	"github.com/stretchr/testify/require"

	"github.com/terra-money/core/v2/x/alliance/testutil"
)

func grantAddress(id uint64) sdk.AccAddress {
	a := make(sdk.AccAddress, 20)
	binary.BigEndian.PutUint64(a[12:], id)
	return a
}

func TestAuthorizationExpiryBacklog(t *testing.T) {
	app := testutil.Setup(t)
	k := app.AuthzKeeper
	deadline := time.Unix(1800000000, 0).UTC()
	later := deadline.Add(time.Hour)
	ctx := app.NewContext(false).WithBlockHeight(100).WithBlockTime(deadline.Add(-time.Second))
	owner, last, control := grantAddress(500), grantAddress(401), grantAddress(402)
	coins := func(n int64) sdk.Coins { return sdk.NewCoins(sdk.NewInt64Coin(sdk.DefaultBondDenom, n)) }
	require.NoError(t, banktest.FundAccount(ctx, app.BankKeeper, owner, coins(100)))
	msg := bank.NewMsgSend(owner, grantAddress(501), coins(1))
	url := sdk.MsgTypeURL(msg)
	grant := func(to sdk.AccAddress, exp *time.Time) {
		require.NoError(t, k.SaveGrant(ctx, to, owner, authz.NewGenericAuthorization(url), exp))
	}
	for i := uint64(1); i <= 401; i++ {
		grant(grantAddress(i), &deadline)
	}
	grant(control, &later)
	exec := func(to sdk.AccAddress) error {
		_, err := k.DispatchActions(ctx, to, []sdk.Msg{msg})
		return err
	}
	visible := func(to sdk.AccAddress, expected bool) {
		rows, err := k.GranteeGrants(ctx, &authz.QueryGranteeGrantsRequest{Grantee: to.String()})
		require.NoError(t, err)
		pair, err := k.Grants(ctx, &authz.QueryGrantsRequest{Granter: owner.String(), Grantee: to.String(), MsgTypeUrl: url})
		if expected {
			require.NoError(t, err)
			require.Len(t, rows.Grants, 1)
			require.Len(t, pair.Grants, 1)
			require.Equal(t, rows.Grants[0].Expiration, pair.Grants[0].Expiration)
		} else {
			require.ErrorIs(t, err, authz.ErrNoAuthorizationFound)
			require.Empty(t, rows.Grants)
		}
	}
	block := func(h int64, offset time.Duration, count int) {
		ctx = ctx.WithBlockHeight(h).WithBlockTime(deadline.Add(offset))
		require.NoError(t, authzmodule.BeginBlocker(ctx, k))
		seen := map[string]bool{}
		page := &query.PageRequest{Limit: 37}
		for {
			result, err := k.GranterGrants(ctx, &authz.QueryGranterGrantsRequest{Granter: owner.String(), Pagination: page})
			require.NoError(t, err)
			for _, g := range result.Grants {
				require.False(t, seen[g.Grantee])
				seen[g.Grantee] = true
			}
			if len(result.Pagination.NextKey) == 0 {
				break
			}
			page.Key = result.Pagination.NextKey
		}
		require.Len(t, seen, count)
		t.Logf("height %d time %s grants %d", h, ctx.BlockTime(), len(seen))
		visible(control, true)
		require.NoError(t, exec(control))
	}
	block(100, -time.Second, 402)
	visible(last, true)
	require.NoError(t, exec(last))
	block(101, 0, 402)
	visible(last, true)
	require.NoError(t, exec(last))
	block(102, time.Second, 202)
	visible(grantAddress(1), false)
	visible(last, true)
	require.ErrorIs(t, exec(last), authz.ErrAuthorizationExpired)
	// Replace one expired row while leaving a different one in the queue.
	renewed := grantAddress(400)
	grant(renewed, &later)
	require.NoError(t, exec(renewed))
	// The renewal leaves an empty old queue item that counts against the cap.
	block(103, 2*time.Second, 3)
	visible(last, true)
	require.ErrorIs(t, exec(last), authz.ErrAuthorizationExpired)
	block(104, 3*time.Second, 2)
	visible(last, false)
	visible(renewed, true)
	require.NoError(t, exec(renewed))
}
