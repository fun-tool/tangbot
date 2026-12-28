package main

import (
	"bytes"
	"context"
	"fmt"
	"math/big"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
)

func (s *Squad) readPages(ctx context.Context, block uint64, who []common.Address, method string, size int) (*Overview, [][]any, error) {
	// Read the roster from the master only when delegated to this implementation at the pinned block.
	to := s.impl
	code, err := s.chain.codeAtBlock(ctx, s.master, new(big.Int).SetUint64(block))
	if err != nil {
		return nil, nil, err
	}
	if bytes.Equal(code, delegationCode(s.impl)) {
		to = s.master
	}
	pages := chunkAddresses(who, size)
	inputs := make([][]byte, len(pages)+1)
	inputs[0], _ = s.abi.Pack("overview")
	for i, page := range pages {
		data, err := s.abi.Pack(method, page)
		if err != nil {
			return nil, nil, err
		}
		inputs[i+1] = data
	}
	tag := hexutil.EncodeUint64(block)
	values := make([][]any, len(inputs))
	problems := make([]error, len(inputs))
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	const group = 16
	var wg sync.WaitGroup
	for worker := 0; worker < min(2, (len(inputs)+group-1)/group); worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for start := worker * group; start < len(inputs) && ctx.Err() == nil; start += group * 2 {
				end := min(len(inputs), start+group)
				raw, errs := s.viewBatch(ctx, to, inputs[start:end], tag)
				for j, b := range raw {
					i := start + j
					m := method
					if i == 0 {
						m = "overview"
					}
					if errs[j] != nil && ctx.Err() == nil {
						retry, e := s.viewBatch(ctx, to, inputs[i:i+1], tag)
						b, errs[j] = retry[0], e[0]
					}
					if errs[j] == nil {
						values[i], errs[j] = s.abi.Unpack(m, b)
					}
					if errs[j] != nil {
						problems[i] = fmt.Errorf("区块 %d %s 第 %d 项：%w", block, m, i, errs[j])
						cancel()
						return
					}
				}
			}
		}()
	}
	wg.Wait()
	for _, e := range problems {
		if e != nil {
			return nil, nil, e
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	return parseOverview(values[0]), values[1:], nil
}

func (s *Squad) dashboard(ctx context.Context, block uint64, who []common.Address) (*Overview, []pulseRaw, error) {
	const size = 24
	ov, vals, err := s.readPages(ctx, block, who, "pulses", size)
	if err != nil {
		return nil, nil, err
	}
	rows := make([]pulseRaw, 0, len(who))
	for i, v := range vals {
		var page []pulseRaw
		if err = copyABI(v[0], &page); err != nil || len(page) != min(size, len(who)-len(rows)) {
			return nil, nil, fmt.Errorf("账号页 %d 不完整", i+1)
		}
		rows = append(rows, page...)
	}
	return ov, rows, nil
}

func (r *Runner) height(ctx context.Context) (uint64, error) {
	n, err := r.chain.BlockNumber(ctx)
	if err != nil {
		return 0, err
	}
	r.chain.mu.Lock()
	floor := r.chain.confirmed
	r.chain.mu.Unlock()
	if n < floor {
		return 0, fmt.Errorf("节点高度 %d 落后于刚确认的区块 %d，等待同步", n, floor)
	}
	return n, nil
}

func (r *Runner) playSnapshot(ctx context.Context, selected []common.Address) (*Overview, map[common.Address]*Row, bool, error) {
	sq := r.Squad()
	if sq == nil {
		return nil, nil, false, fmt.Errorf("尚未载入配套合约")
	}
	n, err := r.height(ctx)
	if err != nil {
		return nil, nil, false, err
	}
	who := make([]common.Address, 1, len(selected)+1)
	who[0] = sq.master
	for _, a := range selected {
		if a != sq.master {
			who = append(who, a)
		}
	}
	const size = 64
	ov, vals, err := sq.readPages(ctx, n, who, "playState", size)
	if err != nil {
		return nil, nil, false, err
	}
	rows := make(map[common.Address]*Row, len(who))
	for i, v := range vals {
		words, ok := v[0].([]*big.Int)
		if !ok || len(words) != min(size, len(who)-i*size) {
			return nil, nil, false, fmt.Errorf("入场进度页 %d 不完整", i+1)
		}
		for j, w := range words {
			a := who[i*size+j]
			rows[a] = &Row{Who: a, GamesToday: w.Uint64(), Stamina: new(big.Int).Rsh(w, 64).Uint64(), Delegated: w.Bit(128) == 1, Bound: w.Bit(129) == 1, InQueue: w.Bit(130) == 1, Member: w.Bit(131) == 1}
		}
	}
	r.publishPlayState(n, ov, rows, "链上核对")
	return ov, rows, rows[sq.master].Delegated, nil
}

func (r *Runner) publishPlayState(n uint64, ov *Overview, rows map[common.Address]*Row, source string) {
	r.st.Set(func(v *View) {
		v.ProgressBlock = n
		v.ProgressSource = source
		v.ProgressAt = panelTime(time.Now())
		if !v.Batch.Running || v.Overview == nil || v.Totals == nil || v.Block > n {
			return
		}
		// Copy changed rows to keep published snapshots immutable.
		v.ProgressSeq++
		total := *v.Totals
		total.GamesToday, total.StaminaLeft, total.DayTotal, total.InQueue = 0, 0, 0, 0
		total.Members = 0
		for i, old := range v.Rows {
			row := old
			if p := rows[old.Who]; p != nil && (old.GamesToday != p.GamesToday || old.Stamina != p.Stamina || old.InQueue != p.InQueue || old.Delegated != p.Delegated || old.Bound != p.Bound || old.Member != p.Member) {
				next := *old
				next.progressSeq = v.ProgressSeq
				next.GamesToday, next.Stamina, next.DayTotal = p.GamesToday, p.Stamina, p.GamesToday+p.Stamina
				next.InQueue, next.Delegated, next.Bound, next.Member = p.InQueue, p.Delegated, p.Bound, p.Member
				row = &next
				v.Rows[i] = row
			}
			if row.Member {
				total.Members++
			}
			total.GamesToday += row.GamesToday
			total.StaminaLeft += row.Stamina
			total.DayTotal += row.DayTotal
			if row.InQueue {
				total.InQueue++
			}
		}
		total.LockedInGame = fmtUnits(new(big.Int).Mul(ov.FeeWei, new(big.Int).SetUint64(uint64(total.InQueue))))
		v.Totals = &total
		next := *ov
		v.Overview = &next
		v.MasterGas = ov.MasterGas
	})
}

// Reconcile individual entries with the master event before updating progress.
func applyEntries(rec *types.Receipt, master common.Address, chunk []common.Address, ov *Overview, rows map[common.Address]*Row, price *big.Int) bool {
	if rec == nil || rec.Status != types.ReceiptStatusSuccessful || rec.BlockNumber == nil || ov == nil || ov.MasterGasWei == nil {
		return false
	}
	want := map[common.Address]bool{}
	for _, a := range chunk {
		want[a] = true
	}
	var joined []common.Address
	var positions []uint64
	var summary []any
	event := squadABIParsed.Events["Played"]
	game := ov.GameID
	oldest := ov.OldestUnsettled
	for _, l := range rec.Logs {
		if l == nil || l.Removed || len(l.Topics) == 0 {
			continue
		}
		switch {
		case l.Address == master && l.Topics[0] == event.ID:
			if summary != nil {
				return false
			}
			v, err := event.Inputs.Unpack(l.Data)
			if err != nil || len(v) != 6 {
				return false
			}
			summary = v
		case l.Address == Mainnet.Arena && l.Topics[0] == settledTopic && len(l.Topics) == 2:
			oldest = new(big.Int).SetBytes(l.Topics[1][:]).Uint64() + 1
		case l.Address == Mainnet.Arena && l.Topics[0] == joinedTopic:
			if len(l.Topics) != 2 || len(l.Data) != 32 {
				return false
			}
			a := common.BytesToAddress(l.Topics[1][:])
			pos := new(big.Int).SetBytes(l.Data)
			if !want[a] || rows[a] == nil || rows[a].Stamina == 0 || !pos.IsUint64() || pos.Uint64() < 1 || pos.Uint64() > seatsPerGame {
				return false
			}
			delete(want, a)
			if len(positions) > 0 && pos.Uint64() != positions[len(positions)-1]%seatsPerGame+1 {
				return false
			}
			if pos.Uint64() == seatsPerGame {
				game++
			}
			joined = append(joined, a)
			positions = append(positions, pos.Uint64())
		}
	}
	if len(joined) == 0 || summary == nil || summary[0].(*big.Int).Uint64() != uint64(len(joined)) ||
		summary[3].(*big.Int).Uint64() != ov.Day || summary[4].(*big.Int).Uint64() != game ||
		summary[5].(*big.Int).Uint64() != positions[len(positions)-1]%seatsPerGame {
		return false
	}
	if rec.EffectiveGasPrice != nil {
		price = rec.EffectiveGasPrice
	}
	if price == nil {
		return false
	}
	for i, a := range joined {
		p := rows[a]
		p.GamesToday++
		p.Stamina--
		p.InQueue = true
		if positions[i] == seatsPerGame {
			for _, r := range rows {
				r.InQueue = false
			}
		}
	}
	ov.GameID, ov.Waiting, ov.OldestUnsettled = game, summary[5].(*big.Int).Uint64(), oldest
	if game > 0 && oldest == 0 {
		ov.OldestUnsettled = 1
	}
	fee := new(big.Int).Mul(new(big.Int).SetUint64(rec.GasUsed), price)
	ov.MasterGasWei = new(big.Int).Sub(ov.MasterGasWei, fee)
	ov.MasterGas = fmtUnits(ov.MasterGasWei)
	return true
}
