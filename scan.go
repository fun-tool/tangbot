package main

import (
	"context"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
)

func zeroQuote() claimable { return claimable{Mining: new(big.Int), Stipend: new(big.Int)} }

func (r *Runner) quote(ctx context.Context, rows []*Row, block uint64, mask int, progress func(int)) (map[common.Address]claimable, error) {
	out := make(map[common.Address]claimable, len(rows))
	tag := hexutil.EncodeUint64(block)
	type item struct {
		who  common.Address
		data []byte
	}
	var mining, stipend []item
	claim, _ := stipendABI.Pack("claimStipend")
	for _, row := range rows {
		a := row.Who
		c := zeroQuote()
		if mask&claimMining != 0 && row.Banners != 0 {
			c.Mining = nil
			d, _ := viewsABI.Pack("previewMiningRights", a)
			mining = append(mining, item{a, d})
		}
		if mask&claimStipend != 0 && row.stipendCandidate {
			c.Stipend = nil
			stipend = append(stipend, item{a, claim})
		}
		out[a] = c
	}
	total, done := len(mining)+len(stipend), 0
	for kind, items := range [][]item{mining, stipend} {
		for len(items) > 0 {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			n := min(24, len(items))
			to := Mainnet.Views
			var from []common.Address
			if kind == 1 {
				to = Mainnet.Stipend
				from = make([]common.Address, n)
			}
			data := make([][]byte, n)
			for i, j := range items[:n] {
				data[i] = j.data
				if from != nil {
					from[i] = j.who
				}
			}
			raw, errs := r.chain.callBatchFrom(ctx, to, data, from, tag)
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			for i, j := range items[:n] {
				c := out[j.who]
				if kind == 0 {
					if v, e := viewsABI.Unpack("previewMiningRights", raw[i]); errs[i] == nil && e == nil {
						c.Mining, c.MiningStatus = v[0].(*big.Int), v[1].(uint8)
					}
				} else if errs[i] == nil {
					if v, e := stipendABI.Unpack("claimStipend", raw[i]); e == nil {
						c.Stipend = v[0].(*big.Int)
					}
				} else if strings.Contains(errs[i].Error(), "Stipend:") && isRevert(errs[i]) {
					c.Stipend = new(big.Int)
				}
				out[j.who] = c
			}
			items = items[n:]
			done += n
			if progress != nil {
				progress(done * 100 / total)
			}
		}
	}
	return out, ctx.Err()
}

func (r *Runner) ScanClaims(ctx context.Context) error {
	snap := r.st.Snapshot()
	if snap.Overview == nil {
		if err := r.Refresh(ctx); err != nil {
			return err
		}
		snap = r.st.Snapshot()
	}
	if snap.Overview == nil {
		return fmt.Errorf("请先在设置中载入合约")
	}
	r.claimMu.Lock()
	r.claimSeq++
	seq := r.claimSeq
	r.claimMu.Unlock()
	progress := func(p int) {
		r.claimMu.Lock()
		defer r.claimMu.Unlock()
		if seq == r.claimSeq {
			r.st.Set(func(v *View) { v.ClaimScan = fmt.Sprintf("扫描可领 %d%% · #%d", p, snap.Block) })
		}
	}
	progress(0)
	quotes, err := r.quote(ctx, snap.Rows, snap.Block, claimDaily, progress)
	r.claimMu.Lock()
	defer r.claimMu.Unlock()
	if seq != r.claimSeq {
		return context.Canceled
	}
	if err != nil {
		r.st.Set(func(v *View) { v.ClaimScan = "扫描中断，保留上次结果" })
		return err
	}
	failed := 0
	for _, q := range quotes {
		if q.Mining == nil || q.Stipend == nil {
			failed++
		}
	}
	r.claims = quotes
	r.claimDay = snap.Overview.Day
	r.claimedAt = time.Now()
	note := fmt.Sprintf("可领扫描 %s · #%d", panelTime(r.claimedAt), snap.Block)
	if failed > 0 {
		note += fmt.Sprintf("（%d 号未读全）", failed)
	}
	r.st.Set(func(v *View) { v.ClaimScan = note })
	return nil
}

func (r *Runner) stopBackground() {
	r.backgroundMu.Lock()
	defer r.backgroundMu.Unlock()
	if r.backgroundCancel != nil {
		r.backgroundCancel()
	}
}

func (r *Runner) pollEvery(ctx context.Context, every time.Duration) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	defer r.stopBackground()
	refresh := func() {
		if r.st.Busy() != "" || !r.ks.hasAccounts() {
			return
		}
		rc, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		if err := r.refresh(rc, true); err != nil {
			if ctx.Err() == nil {
				r.st.Logf("bad", "刷新失败：%v", err)
			}
			return
		}
		v := r.st.Snapshot()
		if v.Overview == nil {
			return
		}
		needFlags := v.Totals != nil && v.Totals.FlagsPending > 0
		needClaims := !r.claimsFresh(10 * time.Minute)
		if !needFlags && !needClaims {
			return
		}
		r.backgroundMu.Lock()
		defer r.backgroundMu.Unlock()
		if r.backgroundCancel != nil || r.st.Busy() != "" {
			return
		}
		bg, stop := context.WithTimeout(ctx, 2*time.Minute)
		r.backgroundCancel = stop
		go func() {
			defer func() { stop(); r.backgroundMu.Lock(); r.backgroundCancel = nil; r.backgroundMu.Unlock() }()
			done := make(chan struct{})
			go func() {
				defer close(done)
				if needFlags {
					if err := r.fillFlags(bg, v); err != nil && bg.Err() == nil {
						r.st.Logf("warn", "%v", err)
					}
				}
			}()
			if needClaims {
				if err := r.ScanClaims(bg); err != nil && bg.Err() == nil {
					r.st.Logf("warn", "可领扫描：%v", err)
				}
			}
			<-done
		}()
	}
	refresh()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			refresh()
		}
	}
}
