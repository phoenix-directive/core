package keeper

import (
	"math/big"
	"testing"

	"cosmossdk.io/math"
	"github.com/stretchr/testify/require"
)

func TestWasmPricingUsesExactRationals(t *testing.T) {
	// Decimal conversion would erase this shortfall and overstate safe backing.
	unit := new(big.Int).Exp(big.NewInt(10), big.NewInt(24), nil)
	epsilon := new(big.Rat).SetFrac(big.NewInt(1), unit)
	b := backing{floor: math.NewInt(10), exact: new(big.Rat).Sub(big.NewRat(10, 1), epsilon)}
	require.Equal(t, "9", b.safe().String())
	b.exact.Add(big.NewRat(11, 1), epsilon)
	require.Equal(t, "10", b.safe().String())
	q := depositQuote{before: b.exact, supply: math.NewInt(10)}
	require.Equal(t, "11001", q.rateCeil().String())
	q.before = big.NewRat(11, 1)
	require.Equal(t, "11000", q.rateCeil().String())
}
