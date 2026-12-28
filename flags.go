package main

import (
	"context"
	"fmt"
	"math/big"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
)

var flagsABI = mustABI(`{"type":"function","name":"bannerProgress","stateMutability":"view","inputs":[{"type":"address"},{"type":"uint256"},{"type":"uint256"}],"outputs":[{"type":"uint256"},{"type":"tuple[]","components":[{"name":"bannerId","type":"uint256"},{"name":"miningRights","type":"uint256"},{"name":"releaseDays","type":"uint256"},{"name":"activeDays","type":"uint256"},{"name":"claimed","type":"uint256"},{"name":"fullyReleased","type":"bool"}]}]}`)

type flagRow struct {
	BannerId, MiningRights, ReleaseDays, ActiveDays, Claimed *big.Int
	FullyReleased                                            bool
}

type bannerRaw struct {
	Count, Active, Day, Next     uint64
	Win, Lose, WinLive, LoseLive uint64
	Face                         *big.Int
}

func (b bannerRaw) complete(n, active, day uint64) bool {
	return b.Next == n && b.Count == n && b.Active == active && b.Day == day
}

// Banners are append-only. Refresh the active count when the day changes.
func (b bannerRaw) resume(row *Row, day uint64) bannerRaw {
	if b.Day == day && b.Count <= row.Banners && b.Active+(row.Banners-b.Count) == row.activeBanners {
		b.Count, b.Active = row.Banners, row.activeBanners
		return b
	}
	return bannerRaw{Count: row.Banners, Active: row.activeBanners, Day: day}
}

const flagPage = 50

func (b bannerRaw) appendPage(raw []byte, face *big.Int) (bannerRaw, error) {
	v, err := flagsABI.Unpack("bannerProgress", raw)
	if err != nil {
		return b, err
	}
	var flags []flagRow
	if err = copyABI(v[1], &flags); err != nil {
		return b, err
	}
	if v[0].(*big.Int).Cmp(new(big.Int).SetUint64(b.Count)) != 0 || uint64(len(flags)) != min(flagPage, b.Count-b.Next) {
		return b, fmt.Errorf("帅旗页与快照不符")
	}
	b.Face = new(big.Int).Set(orZero(b.Face))
	for _, f := range flags {
		if f.MiningRights.Cmp(face) >= 0 {
			b.Win++
			if !f.FullyReleased {
				b.WinLive++
			}
		} else {
			b.Lose++
			if !f.FullyReleased {
				b.LoseLive++
			}
		}
		b.Face.Add(b.Face, f.MiningRights)
		b.Next++
	}
	return b, nil
}

func (r *Runner) fillFlagsDirect(ctx context.Context, view View) error {
	if view.Overview == nil || len(view.Rows) == 0 {
		return nil
	}
	day := view.Overview.Day
	type job struct {
		a common.Address
		b bannerRaw
	}
	queue := make([]job, 0, len(view.Rows))
	r.statsMu.Lock()
	for i := range view.Rows {
		row := view.Rows[(r.flagCursor+i)%len(view.Rows)]
		if row.Banners == 0 {
			continue
		}
		b := r.stats[row.Who].resume(row, day)
		if b.Next < b.Count {
			queue = append(queue, job{row.Who, b})
		}
	}
	r.statsMu.Unlock()
	failed := 0
	for len(queue) > 0 {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		n := min(16, len(queue))
		pack := queue[:n]
		queue = queue[n:]
		data := make([][]byte, n)
		for i, j := range pack {
			data[i], _ = flagsABI.Pack("bannerProgress", j.a, new(big.Int).SetUint64(j.b.Next), big.NewInt(flagPage))
		}
		out, errs := r.chain.CallBatchAt(ctx, Mainnet.Banner, data, hexutil.EncodeUint64(view.Block))
		for i, j := range pack {
			if errs[i] != nil {
				failed++
				continue
			}
			b, err := j.b.appendPage(out[i], view.Overview.WinFace)
			if err != nil {
				failed++
				continue
			}
			r.statsMu.Lock()
			r.stats[j.a] = b
			r.statsAt = time.Now()
			r.flagCursor = (r.flagCursor + 1) % len(view.Rows)
			r.statsMu.Unlock()
			if b.Next < b.Count {
				queue = append(queue, job{j.a, b})
			}
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d 个号帅旗页未读完，下轮继续", failed)
	}
	return nil
}

type flagSpan struct {
	who          common.Address
	offset, size uint64
}
type flagTotal struct{ Count, Win, Lose, WinLive, LoseLive, Face *big.Int }

func (r *Runner) flagGroups(view View) ([][]flagSpan, map[common.Address]bannerRaw) {
	var groups [][]flagSpan
	work := make(map[common.Address]bannerRaw)
	r.statsMu.Lock()
	defer r.statsMu.Unlock()
	var load uint64
	for i := range view.Rows {
		row := view.Rows[(r.flagCursor+i)%len(view.Rows)]
		if row.Banners == 0 {
			continue
		}
		b := r.stats[row.Who].resume(row, view.Overview.Day)
		if b.Next >= b.Count {
			continue
		}
		work[row.Who] = b
		for pos := b.Next; pos < b.Count; {
			size := min(uint64(250), b.Count-pos)
			if len(groups) == 0 || len(groups[len(groups)-1]) == 48 || load+size > 250 {
				if len(groups) >= 4096 {
					return groups, work
				}
				groups = append(groups, nil)
				load = 0
			}
			j := len(groups) - 1
			groups[j] = append(groups[j], flagSpan{row.Who, pos, size})
			pos += size
			load += size
		}
	}
	return groups, work
}

func (b bannerRaw) merge(span flagSpan, t flagTotal) (bannerRaw, bool) {
	if span.offset != b.Next || !t.Count.IsUint64() || t.Count.Uint64() != b.Count ||
		!t.Win.IsUint64() || !t.Lose.IsUint64() || t.Win.Uint64() > span.size || t.Lose.Uint64() != span.size-t.Win.Uint64() ||
		t.WinLive.Cmp(t.Win) > 0 || t.LoseLive.Cmp(t.Lose) > 0 {
		return b, false
	}
	b.Win += t.Win.Uint64()
	b.Lose += t.Lose.Uint64()
	b.WinLive += t.WinLive.Uint64()
	b.LoseLive += t.LoseLive.Uint64()
	b.Face = new(big.Int).Add(orZero(b.Face), t.Face)
	b.Next += span.size
	return b, true
}

func (r *Runner) fillFlags(ctx context.Context, view View) error {
	if view.Overview == nil || len(view.Rows) == 0 {
		return nil
	}
	s := r.Squad()
	if s == nil {
		return r.fillFlagsDirect(ctx, view)
	}
	groups, work := r.flagGroups(view)
	failed := false
	for len(groups) > 0 {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		pack := groups[:min(len(groups), 16)]
		groups = groups[len(pack):]
		data := make([][]byte, len(pack))
		for i, g := range pack {
			var who []common.Address
			var offsets, sizes []*big.Int
			for _, j := range g {
				who = append(who, j.who)
				offsets = append(offsets, new(big.Int).SetUint64(j.offset))
				sizes = append(sizes, new(big.Int).SetUint64(j.size))
			}
			encoded, err := s.abi.Pack("flagTotals", who, offsets, sizes)
			if err != nil {
				return err
			}
			data[i] = encoded
		}
		raw, errs := s.viewBatch(ctx, s.impl, data, hexutil.EncodeUint64(view.Block))
		for i, g := range pack {
			var totals []flagTotal
			v, e := s.abi.Unpack("flagTotals", raw[i])
			if errs[i] != nil || e != nil || len(v) != 1 || copyABI(v[0], &totals) != nil || len(totals) != len(g) {
				failed = true
				continue
			}
			r.statsMu.Lock()
			for j, span := range g {
				next, ok := work[span.who].merge(span, totals[j])
				if !ok {
					failed = true
					continue
				}
				work[span.who], r.stats[span.who] = next, next
				r.statsAt = time.Now()
				if next.Next == next.Count {
					r.flagCursor = (r.flagCursor + 1) % len(view.Rows)
				}
			}
			r.statsMu.Unlock()
		}
	}
	if failed {
		return r.fillFlagsDirect(ctx, view)
	}
	return ctx.Err()
}
