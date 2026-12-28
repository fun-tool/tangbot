package main

import (
	"context"
	"fmt"
	"math/big"
	"slices"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
)

type membership struct{ member, delegated bool }

func (r *Runner) rosterStatus(ctx context.Context, sq *Squad, who []common.Address) (map[common.Address]membership, error) {
	if err := sq.requireDelegated(ctx, sq.master); err != nil {
		return nil, err
	}
	block, err := r.height(ctx)
	if err != nil {
		return nil, err
	}
	pages := chunkAddresses(who, 256)
	inputs := make([][]byte, len(pages))
	for i, part := range pages {
		inputs[i], err = sq.abi.Pack("memberBits", part)
		if err != nil {
			return nil, err
		}
	}
	result := make(map[common.Address]membership, len(who))
	raw, errs := sq.viewBatch(ctx, sq.master, inputs, hexutil.EncodeUint64(block))
	for i, part := range pages {
		if errs[i] != nil {
			return nil, errs[i]
		}
		vals, err := sq.abi.Unpack("memberBits", raw[i])
		if err != nil {
			return nil, fmt.Errorf("名册读取失败，请核对主号委托：%w", err)
		}
		members, delegated := vals[0].(*big.Int), vals[1].(*big.Int)
		for j, a := range part {
			result[a] = membership{members.Bit(j) == 1, delegated.Bit(j) == 1}
		}
	}
	return result, nil
}

// Remove in reverse order to keep predecessors valid across batches.
func (r *Runner) removalOrder(ctx context.Context, sq *Squad, who []common.Address) ([]common.Address, []common.Address, error) {
	block, err := r.height(ctx)
	if err != nil {
		return nil, nil, err
	}
	wanted := make(map[common.Address]bool, len(who))
	for _, a := range who {
		wanted[a] = true
	}
	var targets, prev []common.Address
	var cursor, before common.Address
	seen := map[common.Address]bool{}
	for len(wanted) > 0 {
		in, err := sq.abi.Pack("membersPage", cursor, big.NewInt(512))
		if err != nil {
			return nil, nil, err
		}
		out, errs := sq.viewBatch(ctx, sq.master, [][]byte{in}, hexutil.EncodeUint64(block))
		if errs[0] != nil {
			return nil, nil, errs[0]
		}
		v, err := sq.abi.Unpack("membersPage", out[0])
		if err != nil {
			return nil, nil, err
		}
		page := v[0].([]common.Address)
		if len(page) == 0 || (cursor != (common.Address{}) && page[0] != cursor) {
			return nil, nil, fmt.Errorf("名册页不完整，请重新核对")
		}
		for _, a := range page {
			if seen[a] || a == (common.Address{}) {
				return nil, nil, fmt.Errorf("名册页重复或无效")
			}
			seen[a] = true
			if wanted[a] {
				targets = append(targets, a)
				prev = append(prev, before)
				delete(wanted, a)
			}
			before = a
		}
		cursor = v[1].(common.Address)
		if cursor == (common.Address{}) && len(wanted) > 0 {
			return nil, nil, fmt.Errorf("名册已变化，请刷新后核对")
		}
	}
	slices.Reverse(targets)
	slices.Reverse(prev)
	return targets, prev, nil
}

func (r *Runner) AddMembers(ctx context.Context, who []common.Address) error {
	return r.changeRoster(ctx, who, true)
}
func (r *Runner) RemoveMembers(ctx context.Context, who []common.Address) error {
	return r.changeRoster(ctx, who, false)
}

const maxRosterBatch = 600

func (sq *Squad) prepareRoster(ctx context.Context, add bool, who, prev []common.Address, ceiling uint64) (entryPlan, error) {
	ceiling = txGasLimit(ceiling)
	method := "addMembers"
	if !add {
		if len(prev) != len(who) {
			return entryPlan{}, fmt.Errorf("名册前驱不匹配")
		}
		method = "removeMembers"
	}
	for n := min(len(who), maxRosterBatch); n > 0; n /= 2 {
		args := []any{who[:n]}
		if !add {
			args = append(args, prev[:n])
		}
		result, err := sq.simulateGas(ctx, ceiling, method, args...)
		if err != nil {
			if n > 1 && capacityError(err) {
				continue
			}
			return entryPlan{}, fmt.Errorf("名册预演失败，未广播：%w", err)
		}
		left := result[1].(*big.Int)
		if result[0].(*big.Int).Cmp(big.NewInt(int64(n))) != 0 || !left.IsUint64() || left.Uint64() > ceiling {
			return entryPlan{}, fmt.Errorf("名册预演结果与计划不一致，未广播，请重新核对")
		}
		used := ceiling - left.Uint64()
		limit := used + used/16 + 25000
		if limit > ceiling {
			continue
		}
		data, err := sq.abi.Pack(method, args...)
		return entryPlan{input: data, players: n, limit: limit}, err
	}
	return entryPlan{}, errTxTooLarge
}

func (r *Runner) changeRoster(ctx context.Context, who []common.Address, add bool) error {
	sq, master, err := r.ready()
	if err != nil {
		return err
	}
	if err = r.ks.requireLocalAccounts(who); err != nil {
		return err
	}
	flags, err := r.rosterStatus(ctx, sq, who)
	if err != nil {
		return err
	}
	var todo, prev []common.Address
	for _, a := range who {
		state, ok := flags[a]
		if !ok {
			continue
		}
		delete(flags, a)
		if state.member == add {
			continue
		}
		if add && !state.delegated {
			return fmt.Errorf("%s 尚未委托到本合约，请先完成委托", short(a))
		}
		todo = append(todo, a)
	}
	action := "加入名册"
	if !add {
		action = "移出名册"
		if len(todo) > 0 {
			todo, prev, err = r.removalOrder(ctx, sq, todo)
			if err != nil {
				return err
			}
		}
	}
	total := len(todo)
	r.st.Logf("", "%s · 待处理 %d 号 · 跳过 %d 号", action, total, len(who)-total)
	defer r.forceSeats()
	for batch := 1; len(todo) > 0; batch++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		ceiling, err := r.chain.batchGasCeiling(ctx)
		if err != nil {
			return err
		}
		if err = sq.requireDelegated(ctx, sq.master); err != nil {
			return err
		}
		plan, err := sq.prepareRoster(ctx, add, todo, prev, ceiling)
		if err != nil {
			return err
		}
		part := todo[:plan.players]
		rec, err := r.chain.SendCall(ctx, master, sq.master, plan.input, plan.limit)
		if err != nil {
			return fmt.Errorf("名册交易未确认，已停止，请核查在途记录：%w", err)
		}
		if rec.Status != types.ReceiptStatusSuccessful || !rosterReceipt(rec, sq.master, add, len(part)) {
			return fmt.Errorf("名册交易回执异常，已停止，请核对 %s", rec.TxHash.Hex())
		}
		got, err := r.rosterStatus(ctx, sq, part)
		if err != nil {
			return fmt.Errorf("名册交易已上链，复查失败：%w", err)
		}
		for _, a := range part {
			if x, ok := got[a]; !ok || x.member != add {
				return fmt.Errorf("%s 的名册状态不符，已停止", short(a))
			}
		}
		todo = todo[len(part):]
		if !add {
			prev = prev[len(part):]
		}
		r.st.Logf("ok", "%s第 %d 笔 · %d 号 · 进度 %d/%d · Gas %d / %d", action, batch, len(part), total-len(todo), total, rec.GasUsed, plan.limit)
	}
	return nil
}

func rosterReceipt(rec *types.Receipt, master common.Address, add bool, n int) bool {
	event := squadABIParsed.Events["RosterChanged"]
	for _, l := range rec.Logs {
		if l != nil && !l.Removed && l.Address == master && len(l.Topics) == 1 && l.Topics[0] == event.ID {
			data, err := event.Inputs.Unpack(l.Data)
			return err == nil && len(data) == 3 && data[0].(bool) == add && data[1].(*big.Int).Cmp(big.NewInt(int64(n))) == 0
		}
	}
	return false
}
