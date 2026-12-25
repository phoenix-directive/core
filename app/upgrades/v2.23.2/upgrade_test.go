package v2_23_2_test

import (
	"maps"
	"testing"

	upgradetypes "github.com/cosmos/cosmos-sdk/x/upgrade/types"
	ibctm "github.com/cosmos/ibc-go/v11/modules/light-clients/07-tendermint"
	"github.com/stretchr/testify/require"

	v2_23_2 "github.com/terra-money/core/v2/app/upgrades/v2.23.2"
	"github.com/terra-money/core/v2/x/alliance/testutil"
	alliancetypes "github.com/terra-money/core/v2/x/alliance/types"
)

// Check the returned map directly because the SDK retains old entries even
// when a handler omits them.
func TestUpgradeChangesNoModuleVersion(t *testing.T) {
	app := testutil.Setup(t)
	ctx := app.NewContext(false)
	versions := app.GetModuleManager().GetVersionMap()
	versions["retired"] = 1
	want := maps.Clone(versions)

	handler := v2_23_2.CreateUpgradeHandler(app.GetModuleManager())
	after, err := handler(ctx, upgradetypes.Plan{Name: "v2.23.2"}, versions)
	require.NoError(t, err)
	require.Equal(t, want, after)
}

// Exercise the registered plan with the version entries that the SDK
// persisted, including the version-zero light client.
func TestScheduledUpgrade(t *testing.T) {
	for _, name := range []string{"v2.23.2", "v2.23.3"} {
		t.Run(name, func(t *testing.T) { checkScheduledUpgrade(t, name) })
	}
}
func checkScheduledUpgrade(t *testing.T, name string) {
	app := testutil.Setup(t)
	ctx := app.NewContext(false)
	k := app.UpgradeKeeper
	versions, err := k.GetModuleVersionMap(ctx)
	require.NoError(t, err)

	plan := upgradetypes.Plan{Name: name, Height: 2}
	require.NoError(t, k.ScheduleUpgrade(ctx, plan))
	header := ctx.HeaderInfo()
	header.Height = plan.Height
	ctx = ctx.WithHeaderInfo(header).WithBlockHeight(plan.Height)
	_, err = app.PreBlocker(ctx, nil)
	require.NoError(t, err)

	height, err := k.GetDoneHeight(ctx, plan.Name)
	require.NoError(t, err)
	require.Equal(t, plan.Height, height)
	after, err := k.GetModuleVersionMap(ctx)
	require.NoError(t, err)
	require.Equal(t, versions, after)
}

// A binary-only upgrade cannot migrate a module from an older version.
func TestUpgradeRejectsOlderModuleVersions(t *testing.T) {
	app := testutil.Setup(t)
	ctx := app.NewContext(false)
	versions := app.GetModuleManager().GetVersionMap()
	versions[alliancetypes.ModuleName] = 6

	handler := v2_23_2.CreateUpgradeHandler(app.GetModuleManager())
	after, err := handler(ctx, upgradetypes.Plan{Name: "v2.23.2"}, versions)
	require.ErrorContains(t, err, "apply prerequisite upgrades first")
	require.Nil(t, after)
	require.Equal(t, uint64(6), versions[alliancetypes.ModuleName])
}

func TestUpgradeRequiresZeroVersionModule(t *testing.T) {
	app := testutil.Setup(t)
	versions := app.GetModuleManager().GetVersionMap()
	require.Contains(t, versions, ibctm.ModuleName)
	require.Zero(t, versions[ibctm.ModuleName])
	delete(versions, ibctm.ModuleName)

	handler := v2_23_2.CreateUpgradeHandler(app.GetModuleManager())
	after, err := handler(app.NewContext(false), upgradetypes.Plan{Name: "v2.23.2"}, versions)
	require.ErrorContains(t, err, ibctm.ModuleName)
	require.Nil(t, after)
}
