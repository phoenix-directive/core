package keeper

import (
	"bytes"
	"context"
	"math/big"
	"sort"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
)

// position is one module delegation at the moment it was read.
type position struct {
	addr      sdk.ValAddress
	validator stakingtypes.Validator
	shares    math.LegacyDec
	// tokens is the value x/staking would return for the shares, rounded down.
	tokens math.Int
}

// backing is B: the token value of the module's delegations and nothing else.
// A bank balance is never part of it.
type backing struct {
	positions []position
	// floor sums each position rounded down. It is what the module could
	// undelegate, and it prices exits.
	floor math.Int
	// exact is the unrounded value. It prices deposits, so splitting the pool
	// over validators cannot discard backing in the depositor's favor.
	exact *big.Rat
}

func (b backing) byValidator(addr sdk.ValAddress) math.Int {
	for _, p := range b.positions {
		if bytes.Equal(p.addr, addr) {
			return p.tokens
		}
	}
	return math.ZeroInt()
}

// readBacking reads every delegation of the delegator account from the
// current transaction state, in validator-address byte order.
func (k *Keeper) readBacking(ctx context.Context) (backing, error) {
	out := backing{floor: math.ZeroInt(), exact: new(big.Rat)}
	delegations, err := k.staking.GetAllDelegatorDelegations(ctx, k.delegator)
	if err != nil {
		return out, err
	}
	for _, d := range delegations {
		addr, err := sdk.ValAddressFromBech32(d.ValidatorAddress)
		if err != nil {
			return out, err
		}
		v, err := k.staking.GetValidator(ctx, addr)
		if err != nil {
			return out, err
		}
		p := position{addr: addr, validator: v, shares: d.Shares, tokens: math.ZeroInt()}
		if v.DelegatorShares.IsPositive() {
			p.tokens = v.TokensFromShares(d.Shares).TruncateInt()
			value := new(big.Int).Mul(d.Shares.BigInt(), v.Tokens.BigInt())
			out.exact.Add(out.exact, new(big.Rat).SetFrac(value, v.DelegatorShares.BigInt()))
		}
		out.floor = out.floor.Add(p.tokens)
		out.positions = append(out.positions, p)
	}
	sort.Slice(out.positions, func(i, j int) bool { return bytes.Compare(out.positions[i].addr, out.positions[j].addr) < 0 })
	return out, nil
}

// sharesForBacking returns floor(added × supply / before): the shares a
// deposit mints for the backing it actually added. Rounding down keeps the
// rate from falling for existing holders.
func sharesForBacking(added *big.Rat, supply math.Int, before *big.Rat) math.Int {
	if added.Sign() <= 0 || before.Sign() <= 0 || !supply.IsPositive() {
		return math.ZeroInt()
	}
	num := new(big.Int).Mul(added.Num(), supply.BigInt())
	num.Mul(num, before.Denom())
	den := new(big.Int).Mul(added.Denom(), before.Num())
	return math.NewIntFromBigInt(num.Quo(num, den))
}

// mulDivFloor returns floor(a × b / c) for non-negative a, b and positive c.
func mulDivFloor(a, b, c math.Int) math.Int {
	n := new(big.Int).Mul(a.BigInt(), b.BigInt())
	return math.NewIntFromBigInt(n.Quo(n, c.BigInt()))
}
