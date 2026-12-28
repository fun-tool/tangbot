package main

import (
	"context"
	"fmt"
	"math/big"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
)

const claimProbeGas = 13_000_000
const claimGroup = 24
const maxClaimPasses = 32
const advanceMining = 1 << 6 // Local opt-in flag. Never send this bit to the contract.

type claimJob struct {
	who  common.Address
	mask int
}

func harvestArgs(jobs []claimJob) []any {
	who := make([]common.Address, len(jobs))
	masks := make([]*big.Int, len(jobs))
	for i, j := range jobs {
		who[i] = j.who
		masks[i] = big.NewInt(int64(j.mask))
	}
	return []any{who, masks, big.NewInt(claimReserve)}
}

// Never split a transaction after broadcast.
func fitHarvest(ctx context.Context, jobs []claimJob, probe func([]claimJob, uint64) (int, error)) (int, error) {
	for n := min(len(jobs), claimGroup); n > 0; n /= 2 {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		limit := uint64(claimProbeGas)
		if n == 1 {
			limit = maxTxGas
		}
		done, err := probe(jobs[:n], limit)
		if err != nil {
			if !capacityError(err) {
				return 0, err
			}
		} else if done == n {
			return n, nil
		}
	}
	return 0, nil
}

func (r *Runner) planClaims(ctx context.Context, sq *Squad, who []common.Address, mask int, sweep bool) ([]claimJob, int, error) {
	block, err := r.height(ctx)
	if err != nil {
		return nil, 0, err
	}
	ov, ps, err := sq.dashboard(ctx, block, who)
	if err != nil {
		return nil, 0, err
	}
	var rows []*Row
	for i, p := range ps {
		if p.Delegated {
			rows = append(rows, &Row{Who: who[i], Banners: p.Banners.Uint64(), stipendCandidate: p.StipendCandidate})
		}
	}
	if len(rows) == 0 {
		return nil, 0, fmt.Errorf("选中的账号均未完成委托")
	}
	scanMask := mask
	if mask == advanceMining {
		scanMask = claimMining
	}
	quotes, err := r.quote(ctx, rows, block, scanMask, func(p int) {
		r.st.Set(func(v *View) { v.ClaimScan = fmt.Sprintf("所选账号报价 %d%% · #%d", p, block) })
	})
	if err != nil {
		return nil, 0, err
	}
	if scanMask&claimDaily != 0 {
		r.st.Set(func(v *View) { v.ClaimScan = fmt.Sprintf("已核对所选 %d 号 · #%d", len(rows), block) })
	}
	if ov.OldestUnsettled != 0 && ov.OldestUnsettled <= ov.GameID && mask&(claimMining|claimStipend|advanceMining) != 0 {
		r.st.Logf("warn", "仍有 %d 桌未裁决。日赏、封赏可能触发裁决，暂未入账的奖励需等裁决后再核对", ov.GameID-ov.OldestUnsettled+1)
	}
	incomplete := 0
	var jobs []claimJob
	for i, p := range ps {
		if !p.Delegated {
			continue
		}
		a := who[i]
		c := quotes[a]
		if mask == advanceMining {
			if c.Mining == nil {
				incomplete++
			} else if c.MiningStatus == 2 && c.Mining.Sign() == 0 {
				jobs = append(jobs, claimJob{a, claimMining})
			}
			continue
		}
		if (mask&claimMining != 0 && (c.Mining == nil || c.MiningStatus == 2 || c.MiningStatus == 3)) || (mask&claimStipend != 0 && c.Stipend == nil) {
			incomplete++
		}
		m := 0
		if mask&claimArena != 0 && p.Rewards.Sign() > 0 {
			m |= claimArena
		}
		if mask&claimMining != 0 && orZero(c.Mining).Sign() > 0 {
			m |= claimMining
		}
		if mask&claimLineage != 0 && p.Lineage.Sign() > 0 {
			m |= claimLineage
		}
		if mask&claimStipend != 0 && orZero(c.Stipend).Sign() > 0 {
			m |= claimStipend
		}
		if mask&claimSect != 0 && p.Sect.Sign() > 0 {
			m |= claimSect
		}
		// Skip sweeping wallets whose sect prize has already been claimed.
		if mask == claimSect && m == 0 {
			continue
		}
		if sweep && a != sq.master && (m != 0 || p.Wallet.Sign() > 0) {
			m |= sweepFT
		}
		if m != 0 {
			jobs = append(jobs, claimJob{a, m})
		}
	}
	return jobs, incomplete, nil
}

var scanNoopTopic = crypto.Keccak256Hash([]byte("MiningRightsScanNoop(address,uint256)"))

func harvestEvidence(rec *types.Receipt, jobs []claimJob, master common.Address) (int, int, int, bool) {
	members := make(map[common.Address]int, len(jobs))
	for _, j := range jobs {
		members[j.who] = j.mask
	}
	paid := extractClaims(rec, func(a common.Address) bool { return members[a] != 0 })
	seen := map[common.Address]int{}
	for _, p := range paid {
		a := common.HexToAddress(p.Account)
		for bit := 1; bit <= claimSect; bit <<= 1 {
			if p.Kind == claimName(bit) {
				seen[a] |= bit
			}
		}
	}
	swept, pages := 0, 0
	for _, l := range rec.Logs {
		if l == nil || l.Removed || len(l.Topics) < 2 {
			continue
		}
		a := common.BytesToAddress(l.Topics[1][:])
		if l.Address == Mainnet.Token && len(l.Topics) == 3 && l.Topics[0] == transferTopic && members[a]&sweepFT != 0 && common.BytesToAddress(l.Topics[2][:]) == master && new(big.Int).SetBytes(l.Data).Sign() > 0 {
			swept++
			seen[a] |= sweepFT
		}
		if l.Address == Mainnet.Banner && l.Topics[0] == scanNoopTopic && members[a]&claimMining != 0 {
			pages++
			seen[a] |= claimMining
		}
	}
	complete := true
	for a, m := range members {
		if seen[a]&m != m {
			complete = false
		}
	}
	return len(paid), swept, pages, complete
}

func (r *Runner) Harvest(ctx context.Context, who []common.Address, mask int, sweep bool) error {
	sq, master, err := r.ready()
	if err != nil {
		return err
	}
	if err = r.ks.requireLocalAccounts(who); err != nil {
		return err
	}
	r.stopBackground()
	if err = sq.requireDelegated(ctx, master.Address); err != nil {
		return err
	}
	var sendLimit uint64
	probe := func(jobs []claimJob, limit uint64) (int, error) {
		sim, err := sq.simulateGas(ctx, limit, "harvestSome", harvestArgs(jobs)...)
		if err != nil {
			return 0, err
		}
		if len(jobs) == 1 && jobs[0].mask == sweepFT && sim[1].(*big.Int).Sign() == 0 {
			return 0, nil
		}
		done := int(sim[0].(*big.Int).Uint64())
		if done == len(jobs) {
			var fits bool
			sendLimit, fits = adaptiveGas(limit, claimReserve, sim[2].(*big.Int), sim[3].(*big.Int), claimTriggers(jobs))
			if sendLimit == 0 {
				return 0, fmt.Errorf("模拟 Gas 异常")
			}
			if !fits && len(jobs) > 1 {
				return 0, nil
			}
		}
		return done, nil
	}
	batches := 0
	for pass := 1; pass <= maxClaimPasses; pass++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rc, cancel := context.WithTimeout(ctx, 3*time.Minute)
		jobs, unknown, err := r.planClaims(rc, sq, who, mask, sweep)
		cancel()
		if err != nil {
			return err
		}
		if len(jobs) == 0 {
			if unknown > 0 {
				return fmt.Errorf("%d 个账号未报价、需翻页或预算不足，已停止空领", unknown)
			}
			if pass == 1 {
				r.st.Logf("ok", "当前没有符合本次操作条件的账号")
			}
			return nil
		}
		skipped := 0
		recheck := false
		for len(jobs) > 0 {
			// Keep previously split claims for one account in separate batches.
			window := distinctClaims(jobs)
			n, err := fitHarvest(ctx, window, probe)
			if err != nil {
				return fmt.Errorf("领取模拟失败，未广播：%w", err)
			}
			if n == 0 {
				j := jobs[0]
				jobs = jobs[1:]
				if mask != claimSect && j.mask&(j.mask-1) != 0 {
					var split []claimJob
					for bit := 1; bit <= sweepFT; bit <<= 1 {
						if j.mask&bit != 0 {
							split = append(split, claimJob{j.who, bit})
						}
					}
					jobs = append(split, jobs...)
					r.st.Logf("warn", "%s 单号整组未通过模拟，改为分奖励核对", short(j.who))
					continue
				}
				skipped++
				r.st.Logf("warn", "%s 项目 %s 在 1600 万 Gas 下未通过或无需执行，已跳过，未广播", short(j.who), claimName(j.mask))
				continue
			}
			if n < len(window) {
				r.st.Logf("warn", "领取预演未能处理整批，缩至 %d 号", n)
			}
			input, err := sq.abi.Pack("harvestSome", harvestArgs(jobs[:n])...)
			if err != nil {
				return err
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			balance, err := r.chain.Balance(ctx, master.Address)
			if err != nil {
				return fmt.Errorf("领取前核对主号 Gas 余额失败：%w", err)
			}
			if balance.Cmp(r.gasForLimit(sendLimit)) < 0 {
				return fmt.Errorf("主号 Gas 低于 %s，未发送下一笔领取", fmtUnits(r.gasForLimit(sendLimit)))
			}
			rec, err := r.chain.SendCall(ctx, master, master.Address, input, sendLimit)
			if err != nil {
				return fmt.Errorf("领取任务已停止，请核查在途交易与领取记录。%w", err)
			}
			if rec.Status != types.ReceiptStatusSuccessful {
				return fmt.Errorf("领取已回滚，未自动重发 %s", rec.TxHash)
			}
			batches++
			r.invalidateClaims()
			done := countEvent(rec, "Harvested")
			paid, swept, pages, complete := harvestEvidence(rec, jobs[:n], master.Address)
			r.st.Logf("ok", "领取第 %d 笔 · 完成 %d/%d · 到账 %d 项 · 归集 %d 号 · 空页 %d · 裁决 %d 桌 · Gas %d / %d", batches, done, n, paid, swept, pages, settledTables(rec), rec.GasUsed, sendLimit)
			if done > n || paid+swept+pages == 0 {
				return fmt.Errorf("回执未能确认本批结果，停止并核对 %s", rec.TxHash)
			}
			if done != n || !complete {
				if mask == advanceMining {
					return fmt.Errorf("仅部分推进，已停止避免重复空扫 %s", rec.TxHash)
				}
				r.st.Logf("warn", "仅部分完成，按最新区块重查剩余项目")
				recheck = true
				break
			}
			jobs = jobs[n:]
		}
		if recheck {
			continue
		}
		if skipped != 0 {
			return fmt.Errorf("%d 项未通过单号模拟，其余已按回执处理，请查看运行日志", skipped)
		}
		if mask == advanceMining {
			if unknown > 0 {
				return fmt.Errorf("%d 个号日赏读取失败，未翻页", unknown)
			}
			return nil
		}
	}
	return fmt.Errorf("已到 %d 趟上限，请刷新核对剩余金额", maxClaimPasses)
}

func claimName(mask int) string {
	if mask == claimSect|sweepFT {
		return "宗门奖并归集"
	}
	return map[int]string{claimArena: "擂台", claimMining: "日赏", claimLineage: "师承", claimStipend: "封赏", claimSect: "宗门", sweepFT: "归集"}[mask]
}

func distinctClaims(jobs []claimJob) []claimJob {
	end := min(len(jobs), claimGroup)
	seen := map[common.Address]bool{}
	for i, j := range jobs[:end] {
		if seen[j.who] {
			return jobs[:i]
		}
		seen[j.who] = true
	}
	return jobs[:end]
}
