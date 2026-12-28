package main

import (
	"context"
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
)

const (
	joinReserve      = 440_000
	settlementMargin = 1_800_000
)

// Use pre-refund gas consumption and reserve room for newly triggered settlements.
func adaptiveGas(probe, reserve uint64, left, pending *big.Int, triggers int) (uint64, bool) {
	if left == nil || !left.IsUint64() || left.Uint64() > probe || pending == nil || !pending.IsUint64() || triggers < 0 {
		return 0, false
	}
	used := probe - left.Uint64()
	extra := min(uint64(triggers), max(uint64(1), pending.Uint64()))
	limit := used + max(reserve+50_000, used/12) + extra*settlementMargin
	return min(limit, uint64(maxTxGas)), limit <= maxTxGas
}

func (r *Runner) gasForLimit(limit uint64) *big.Int {
	need := new(big.Int).Mul(new(big.Int).SetUint64(limit), r.chain.GasPrice())
	return need.Add(need, new(big.Int).Div(need, big.NewInt(20)))
}

func claimTriggers(jobs []claimJob) int {
	triggers := 0
	for _, j := range jobs {
		if j.mask&claimMining != 0 {
			triggers++
		}
		if j.mask&claimStipend != 0 {
			triggers++
		}
	}
	return triggers
}

var settledTopic = crypto.Keccak256Hash([]byte("GameSettled(uint256)"))

func settledTables(rec *types.Receipt) int {
	n := 0
	for _, l := range rec.Logs {
		if l != nil && !l.Removed && l.Address == Mainnet.Arena && len(l.Topics) == 2 && l.Topics[0] == settledTopic {
			n++
		}
	}
	return n
}

type entryPlan struct {
	input   []byte
	limit   uint64
	players int
}

func capacityError(err error) bool {
	msg := err.Error()
	return containsFold(msg, "out of gas") || containsFold(msg, "outofgas") || containsFold(msg, "gas required exceeds")
}

// Reduce the batch only for gas capacity failures.
func (s *Squad) probePlay(ctx context.Context, chunk []common.Address, targets []uint64, day uint64) (entryPlan, string, error) {
	n := len(chunk)
	args := []any{chunk, big.NewInt(joinReserve), new(big.Int).SetUint64(day), targets}
	res, err := s.Simulate(ctx, "playTo", args...)
	if err != nil {
		if capacityError(err) {
			return entryPlan{}, "预演 Gas 不足", nil
		}
		return entryPlan{}, "", err
	}

	// Accept a pending-block result only if the whole batch passes.
	entered := res[0].(*big.Int)
	left := res[3].(*big.Int)
	if res[2].(bool) || (entered.Uint64() < uint64(n) && left.Uint64() >= joinReserve) {
		next, err := s.simulateAt(ctx, true, maxTxGas, "playTo", args...)
		if err == nil && !next[2].(bool) && next[0].(*big.Int).Cmp(big.NewInt(int64(n))) == 0 {
			res, entered, left = next, next[0].(*big.Int), next[3].(*big.Int)
		}
	}
	if res[2].(bool) {
		return entryPlan{}, "", nil
	}
	limit, fits := adaptiveGas(maxTxGas, joinReserve, left, res[4].(*big.Int), n)
	if limit == 0 || !entered.IsUint64() || entered.Uint64() > uint64(n) {
		return entryPlan{}, "", fmt.Errorf("入场预演返回值异常，未发送")
	}
	if got := int(entered.Uint64()); got < n {
		if left.Uint64() < joinReserve {
			return entryPlan{}, fmt.Sprintf("预演仅通过 %d/%d 号，剩余 Gas 低于 %d", got, n, joinReserve), nil
		}
		return entryPlan{}, "", fmt.Errorf("仅 %d/%d 号通过入场预检，未发送，请核对余额和资格", got, n)
	}
	if !fits {
		return entryPlan{}, fmt.Sprintf("预演消耗 %d Gas，加上安全余量及裁决预留后超过 1,600 万", maxTxGas-left.Uint64()), nil
	}
	data, err := s.abi.Pack("playTo", args...)
	return entryPlan{input: data, limit: limit, players: n}, "", err
}
