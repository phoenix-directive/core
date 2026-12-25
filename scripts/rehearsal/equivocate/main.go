// Command equivocate submits double-sign evidence against a validator whose
// consensus key the caller holds. It signs two precommits for different
// blocks at one past height and broadcasts them as duplicate-vote evidence,
// which x/evidence then slashes, jails and tombstones.
//
// It is a test tool for rehearsals of delayed evidence: the infraction
// height is chosen exactly, so a test can place it before or after a move
// of stake. It can only accuse a key it is given.
//
//	go run ./scripts/rehearsal/equivocate -node tcp://127.0.0.1:26657 \
//	    -chain-id fixture -seed <64 hex digits> -height 40
package main

import (
	"context"
	stded25519 "crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"flag"
	"fmt"
	"os"

	"github.com/cometbft/cometbft/crypto"
	"github.com/cometbft/cometbft/crypto/ed25519"
	cmtjson "github.com/cometbft/cometbft/libs/json"
	"github.com/cometbft/cometbft/privval"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	rpchttp "github.com/cometbft/cometbft/rpc/client/http"
	"github.com/cometbft/cometbft/types"
)

func main() {
	node := flag.String("node", "tcp://127.0.0.1:26657", "RPC address of a node")
	chainID := flag.String("chain-id", "", "chain ID")
	seed := flag.String("seed", "", "the validator's Ed25519 seed, 64 hex digits")
	keyFile := flag.String("key-file", "", "the validator's priv_validator_key.json, instead of -seed")
	height := flag.Int64("height", 0, "the height of the infraction")
	flag.Parse()
	if err := run(*node, *chainID, *seed, *keyFile, *height); err != nil {
		fmt.Fprintln(os.Stderr, "equivocate:", err)
		os.Exit(1)
	}
}

func loadKey(seed, keyFile string) (crypto.PrivKey, error) {
	switch {
	case seed != "" && keyFile != "":
		return nil, fmt.Errorf("give -seed or -key-file, not both")
	case seed != "":
		raw, err := hex.DecodeString(seed)
		if err != nil || len(raw) != ed25519.SeedSize {
			return nil, fmt.Errorf("-seed must be %d hex digits", 2*ed25519.SeedSize)
		}
		return ed25519.PrivKey(stded25519.NewKeyFromSeed(raw)), nil
	case keyFile != "":
		raw, err := os.ReadFile(keyFile)
		if err != nil {
			return nil, err
		}
		var key privval.FilePVKey
		if err := cmtjson.Unmarshal(raw, &key); err != nil {
			return nil, fmt.Errorf("%s: %w", keyFile, err)
		}
		return key.PrivKey, nil
	}
	return nil, fmt.Errorf("give -seed or -key-file")
}

func run(node, chainID, seed, keyFile string, height int64) error {
	if chainID == "" || height <= 0 {
		return fmt.Errorf("-chain-id and a positive -height are required")
	}
	key, err := loadKey(seed, keyFile)
	if err != nil {
		return err
	}
	client, err := rpchttp.New(node, "/websocket")
	if err != nil {
		return err
	}
	ctx := context.Background()
	block, err := client.Block(ctx, &height)
	if err != nil {
		return err
	}

	// The validator set at the infraction height, one page at a time.
	var validators []*types.Validator
	for page := 1; ; page++ {
		perPage := 100
		res, err := client.Validators(ctx, &height, &page, &perPage)
		if err != nil {
			return err
		}
		validators = append(validators, res.Validators...)
		if len(validators) >= res.Total {
			break
		}
	}
	set := types.NewValidatorSet(validators)
	address := key.PubKey().Address()
	index, validator := set.GetByAddress(address)
	if validator == nil {
		return fmt.Errorf("validator %X was not in the set at height %d", address, height)
	}

	vote := func() (*types.Vote, error) {
		hash, parts := make([]byte, 32), make([]byte, 32)
		if _, err := rand.Read(hash); err != nil {
			return nil, err
		}
		if _, err := rand.Read(parts); err != nil {
			return nil, err
		}
		v := &types.Vote{
			Type: cmtproto.PrecommitType, Height: height, Round: 0,
			BlockID:          types.BlockID{Hash: hash, PartSetHeader: types.PartSetHeader{Total: 1, Hash: parts}},
			Timestamp:        block.Block.Time,
			ValidatorAddress: address, ValidatorIndex: index,
		}
		v.Signature, err = key.Sign(types.VoteSignBytes(chainID, v.ToProto()))
		return v, err
	}
	first, err := vote()
	if err != nil {
		return err
	}
	second, err := vote()
	if err != nil {
		return err
	}
	evidence, err := types.NewDuplicateVoteEvidence(first, second, block.Block.Time, set)
	if err != nil {
		return err
	}
	res, err := client.BroadcastEvidence(ctx, evidence)
	if err != nil {
		return err
	}
	fmt.Printf("{\"evidence_hash\":\"%X\",\"validator\":\"%X\",\"height\":%d,\"power\":%d}\n",
		res.Hash, address, height, validator.VotingPower)
	return nil
}
