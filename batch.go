package main

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
)

const (
	seatsPerGame = 24
	maxWave      = 3 * seatsPerGame
)

func validateWave(n int) error {
	if n < 1 || n > maxWave {
		return fmt.Errorf("每笔入场数量须为 1 至 %d 的整数", maxWave)
	}
	return nil
}

var joinedTopic = crypto.Keccak256Hash([]byte("PlayerJoinedQueue(address,uint256)"))

type Plan struct {
	Who        []common.Address
	Rounds     int // Zero uses all available stamina.
	Wave       int
	KeepDaily  bool
	AutoClaim  bool
	KeepInSubs bool
}

func (p Plan) claimLabel() string {
	if p.KeepInSubs {
		return "领取五项奖励，FT 留在子号"
	}
	return "领取五项奖励，子号全部 FT 归集到主号"
}

type Progress struct {
	RunID       string `json:"runID"`
	GasLimit    uint64 `json:"gasLimit"`
	GasUsed     uint64 `json:"-"`
	GasPerEntry uint64 `json:"gasPerEntry"`
	LastMS      int64  `json:"lastMs"`
	Running     bool   `json:"running"`
	Step        string `json:"step"`
	Reason      string `json:"reason,omitempty"`
	Accounts    int    `json:"accounts"`
	Finished    int    `json:"finished"`
	GamesDone   uint64 `json:"gamesDone"`
	GamesGoal   uint64 `json:"gamesGoal"`
	Entered     int    `json:"entered"`
	Txs         int    `json:"txs"`
	Funded      string `json:"funded"`
}

type Batch struct {
	mu     sync.Mutex
	run    *Runner
	st     *State
	cancel context.CancelFunc
	prog   Progress
	funded *big.Int
}

func NewBatch(r *Runner, st *State) *Batch { return &Batch{run: r, st: st} }

func (b *Batch) set(fn func(p *Progress)) {
	b.mu.Lock()
	fn(&b.prog)
	p := b.prog
	b.mu.Unlock()
	b.st.Set(func(v *View) { v.Batch = p })
}

func (b *Batch) Stop() {
	b.mu.Lock()
	c := b.cancel
	b.mu.Unlock()
	if c != nil {
		b.st.Logf("warn", "收到停止：当前交易确认后停下")
		c()
	}
}

func (b *Batch) Start(p Plan) error {
	if p.Rounds < 0 || p.Rounds > maxRoundsSetting {
		return fmt.Errorf("局数无效")
	}
	if err := validateWave(p.Wave); err != nil {
		return err
	}
	if len(p.Who) == 0 {
		return fmt.Errorf("请至少选择一个账号")
	}
	if _, _, err := b.run.ready(); err != nil {
		return err
	}
	if err := b.run.ks.requireLocalAccounts(p.Who); err != nil {
		return err
	}
	if !b.st.TryBusy("一键轮回") {
		return fmt.Errorf("正在%s，等它做完", b.st.Busy())
	}
	b.run.stopBackground()
	ctx, cancel := context.WithCancel(context.Background())
	b.mu.Lock()
	b.cancel = cancel
	b.funded = new(big.Int)
	b.mu.Unlock()
	b.set(func(pr *Progress) {
		*pr = Progress{RunID: fmt.Sprint(time.Now().UnixNano()), Running: true, Step: "准备", Accounts: len(p.Who), Funded: "0"}
	})
	go func() {
		defer cancel()
		defer b.st.Idle()
		defer b.run.ks.Touch()
		reason := b.loop(ctx, p)
		b.run.invalidateClaims()
		b.set(func(pr *Progress) {
			pr.Running = false
			pr.Step = "已结束"
			pr.Reason = reason
		})
		b.mu.Lock()
		b.cancel = nil
		b.mu.Unlock()
		rctx, rcancel := context.WithTimeout(context.Background(), 30*time.Second)
		_ = b.run.Refresh(rctx)
		rcancel()
	}()
	return nil
}

func pause(ctx context.Context, failures int) bool {
	d := time.Duration(3<<min(failures, 4)) * time.Second
	return sleepCtx(ctx, min(d, 30*time.Second))
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

func (b *Batch) loop(ctx context.Context, p Plan) string {
	var ov *Overview
	var rows map[common.Address]*Row
	var synced time.Time
	sinceSync := 0
	failures := 0
	fail := func(format string, args ...any) bool {
		if ctx.Err() != nil {
			return false
		}
		msg := fmt.Sprintf(format, args...)
		ov = nil
		failures++
		if failures >= 4 {
			b.st.Logf("bad", "连续失败，已停止：%s", msg)
			return false
		}
		b.st.Logf("bad", "%s（第 %d 次，自动重试）", msg, failures)
		b.set(func(pr *Progress) { pr.Reason = msg })
		return pause(ctx, failures)
	}
	var day uint64
	dayKnown := false
	var goals map[common.Address]uint64
	claimedDay := uint64(1<<63 - 1)
	lastWaitLog := ""
	lastWaitAt := time.Time{}

	for ctx.Err() == nil {
		if ov == nil || sinceSync >= 8 || time.Since(synced) >= 15*time.Second {
			rctx, cancel := context.WithTimeout(ctx, 40*time.Second)
			var err error
			var masterReady bool
			ov, rows, masterReady, err = b.run.playSnapshot(rctx, p.Who)
			cancel()
			if err != nil {
				if !fail("读取链上状态失败：%v", err) {
					break
				}
				continue
			}
			if !masterReady {
				return "主号未委托给当前合约，已停止"
			}
			if ov.MasterGasWei == nil {
				if !fail("未读取到主号 Gas 余额") {
					break
				}
				continue
			}
			synced, sinceSync = time.Now(), 0
		}

		if !dayKnown || ov.Day != day {
			if dayKnown {
				if !p.KeepDaily {
					b.st.Logf("warn", "已于 08:00 UTC（+8）换日，本次轮回结束，昨日局数已清零")
					return "已换日"
				}
				b.st.Logf("ok", "已到新的一天，按新体力重新计算目标，继续打")
			}
			day, dayKnown = ov.Day, true
			goals = make(map[common.Address]uint64, len(p.Who))
			for _, a := range p.Who {
				row := rows[a]
				if row == nil {
					continue
				}
				full := row.GamesToday + row.Stamina
				g := full
				if p.Rounds > 0 {
					g = min(uint64(p.Rounds), full)
				}
				goals[a] = g
			}
			if p.AutoClaim && claimedDay != day {
				claimedDay = day
				ov = nil
				b.set(func(pr *Progress) {
					pr.Step = "开局前" + p.claimLabel()
				})
				if err := b.run.Harvest(ctx, p.Who, claimAll, !p.KeepInSubs); err != nil && ctx.Err() == nil {
					if e := b.run.chain.checkPending(ctx); e != nil {
						return e.Error()
					}
					b.st.Logf("warn", "开局前领取未完成：%v（继续打局）", err)
				}
				continue
			}
		}

		var remaining, ready []common.Address
		var done, goal uint64
		finished, queued, unusable := 0, 0, 0
		for _, a := range p.Who {
			row := rows[a]
			g, ok := goals[a]
			if row == nil || !ok {
				unusable++
				continue
			}
			done += min(row.GamesToday, g)
			goal += g
			if row.GamesToday >= g || row.Stamina == 0 {
				finished++
				continue
			}
			if !row.Bound || !row.Delegated || !row.Member {
				unusable++
				continue
			}
			remaining = append(remaining, a)
			if row.InQueue {
				queued++
				continue
			}
			ready = append(ready, a)
		}
		b.set(func(pr *Progress) {
			pr.Finished, pr.GamesDone, pr.GamesGoal = finished, done, goal
		})
		if len(remaining) == 0 {
			if sinceSync > 0 {
				ov = nil
				continue
			}
			msg := fmt.Sprintf("已达目标 %d 个账号，共 %d 局", finished, done)
			if unusable > 0 {
				msg += fmt.Sprintf("（%d 个号未入册、未委托或未拜师，已跳过）", unusable)
			}
			b.st.Logf("ok", "%s", msg)
			if p.AutoClaim && ctx.Err() == nil {
				b.set(func(pr *Progress) { pr.Step = "收尾" + p.claimLabel() })
				if err := b.run.Harvest(ctx, p.Who, claimAll, !p.KeepInSubs); err != nil && ctx.Err() == nil {
					if e := b.run.chain.checkPending(ctx); e != nil {
						return e.Error()
					}
					b.st.Logf("warn", "收尾领取未完成：%v", err)
				}
			}
			ov = nil
			if !p.KeepDaily {
				return msg
			}
			b.set(func(pr *Progress) { pr.Step = msg + "，等待次日 08:00 UTC（+8）换日后继续" })
			for ctx.Err() == nil {
				if !sleepCtx(ctx, time.Minute) {
					break
				}
				rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
				o, err := b.run.Squad().Overview(rctx)
				cancel()
				if err == nil && o.Day != day {
					break
				}
			}
			continue
		}
		if len(ready) == 0 {
			status := fmt.Sprintf("%d 个号在排队等满席（当前桌 %d/24），等别人补位", queued, ov.Waiting)
			if status != lastWaitLog || time.Since(lastWaitAt) > time.Minute {
				b.st.Logf("", "%s", status)
				lastWaitLog, lastWaitAt = status, time.Now()
			}
			b.set(func(pr *Progress) { pr.Step = status; pr.Reason = "" })
			ov = nil
			if !sleepCtx(ctx, 2*time.Second) {
				break
			}
			continue
		}

		order := map[common.Address]int{}
		for i, a := range p.Who {
			order[a] = i
		}
		sort.SliceStable(ready, func(i, j int) bool {
			li := goals[ready[i]] - rows[ready[i]].GamesToday
			lj := goals[ready[j]] - rows[ready[j]].GamesToday
			if li != lj {
				return li > lj
			}
			return order[ready[i]] < order[ready[j]]
		})
		waveStart := time.Now()
		sq, master, err := b.run.ready()
		if err != nil {
			if !fail("%v", err) {
				break
			}
			continue
		}
		plan, err := b.preparePlay(ctx, sq, ready, goals, ov.Day, p.Wave)
		if err != nil {
			if !fail("入场模拟失败：%v", err) {
				break
			}
			continue
		}
		if plan.players == 0 {
			b.st.Logf("warn", "入场预演发现 FT 不足，未发送本批")
			return "模拟发现本批 FT 不足，未发送本批。请核对余额或领取并归集后继续"
		}
		chunk := ready[:plan.players]
		if ctx.Err() != nil {
			break
		}
		if need := b.run.gasForLimit(plan.limit); ov.MasterGasWei.Cmp(need) < 0 {
			msg := fmt.Sprintf("主号 Gas 余额 %s，本笔需预留 %s，30 秒后重查", fmtUnits(ov.MasterGasWei), fmtUnits(need))
			if msg != lastWaitLog {
				b.st.Logf("warn", "%s", msg)
				lastWaitLog = msg
			}
			b.set(func(pr *Progress) { pr.Step, pr.Reason = msg, msg })
			ov = nil
			if !sleepCtx(ctx, 30*time.Second) {
				break
			}
			continue
		}
		b.set(func(pr *Progress) {
			pr.Step = fmt.Sprintf("发送 %d 个号入场", len(chunk))
			pr.GasLimit = plan.limit
		})
		rec, err := b.run.chain.SendCall(ctx, master, master.Address, plan.input, plan.limit)
		if err != nil {
			if errors.Is(err, context.Canceled) {
				break
			}
			msg := fmt.Sprintf("入场未确认，已停止，请核查交易：%v", err)
			b.st.Logf("bad", "%s", msg)
			return msg
		}
		if rec.Status != 1 {
			return fmt.Sprintf("入场交易回滚，已停止 %s", short2(rec.TxHash))
		}
		got := joinedPlayers(rec, chunk)
		if got == 0 {
			return "回执未发现有效入场事件，已停止，请检查日志"
		}
		if applyEntries(rec, master.Address, chunk, ov, rows, b.run.chain.GasPrice()) {
			sinceSync++
			b.run.publishPlayState(rec.BlockNumber.Uint64(), ov, rows, "入场回执")
		} else {
			ov = nil
		}
		if got != len(chunk) {
			ov = nil
		}
		fundedNow := playedFunded(rec)
		failures = 0
		b.mu.Lock()
		b.funded.Add(b.funded, fundedNow)
		totalFunded := fmtUnits(b.funded)
		b.mu.Unlock()
		b.set(func(pr *Progress) {
			pr.Entered += got
			pr.Txs++
			pr.GasUsed += rec.GasUsed
			pr.GasPerEntry = pr.GasUsed / uint64(pr.Entered)
			pr.LastMS = time.Since(waveStart).Milliseconds()
			pr.Funded = totalFunded
			pr.Reason = ""
		})
		note := fmt.Sprintf(" / %d，裁决 %d 桌", plan.limit, settledTables(rec))
		if fundedNow.Sign() > 0 {
			note += fmt.Sprintf("，主号转给子号 %s FT", fmtUnits(fundedNow))
		}
		if got < len(chunk) {
			b.st.Logf("warn", "入场 %d/%d 个（gas %d%s），其余下一波自动重试", got, len(chunk), rec.GasUsed, note)
		} else {
			b.st.Logf("ok", "入场 %d 个（gas %d%s）· 今日进度 %d/%d 局", got, rec.GasUsed, note, done+uint64(got), goal)
		}
	}
	if failures >= 4 {
		return "连续读取或模拟失败，已停止"
	}
	b.st.Logf("warn", "已停止")
	return "已手动停止"
}

func joinedPlayers(rec *types.Receipt, who []common.Address) int {
	want := map[common.Address]bool{}
	for _, a := range who {
		want[a] = true
	}
	n := 0
	for _, l := range rec.Logs {
		if l != nil && !l.Removed && l.Address == Mainnet.Arena && len(l.Topics) == 2 && l.Topics[0] == joinedTopic && want[common.BytesToAddress(l.Topics[1].Bytes())] {
			delete(want, common.BytesToAddress(l.Topics[1].Bytes()))
			n++
		}
	}
	return n
}

func playedFunded(rec *types.Receipt) *big.Int {
	ev := squadABIParsed.Events["Played"]
	for _, l := range rec.Logs {
		if l != nil && !l.Removed && len(l.Topics) > 0 && l.Topics[0] == ev.ID {
			if v, err := ev.Inputs.Unpack(l.Data); err == nil && len(v) >= 2 {
				if f, ok := v[1].(*big.Int); ok {
					return f
				}
			}
		}
	}
	return new(big.Int)
}

func waveSize(limit, ready int) int {
	if ready >= limit || ready < seatsPerGame {
		return min(limit, ready)
	}
	return ready / seatsPerGame * seatsPerGame
}

func (b *Batch) preparePlay(ctx context.Context, sq *Squad, ready []common.Address, goals map[common.Address]uint64, day uint64, limit int) (entryPlan, error) {
	n := waveSize(limit, len(ready))
	if n < limit {
		if n < seatsPerGame {
			b.st.Logf("", "入场尾批 · 仅 %d 号可入场，按实际人数预演", n)
		} else {
			b.st.Logf("", "入场缩批 · 上限 %d 号，当前可入场 %d 号，按整组预演 %d 号", limit, len(ready), n)
		}
	}
	targets := make([]uint64, n)
	for i, a := range ready[:n] {
		targets[i] = goals[a]
	}
	for n > 0 {
		if err := ctx.Err(); err != nil {
			return entryPlan{}, err
		}
		b.set(func(pr *Progress) { pr.Step = fmt.Sprintf("预演 %d 个号入场", n) })
		plan, reason, err := sq.probePlay(ctx, ready[:n], targets[:n], day)
		if err != nil || reason == "" {
			return plan, err
		}
		next := (n - 1) / seatsPerGame * seatsPerGame
		if next == 0 {
			return entryPlan{}, fmt.Errorf("%d 号%s，已到最小批次，未发送", n, reason)
		}
		b.st.Logf("", "入场缩批 · %d → %d 号 · %s", n, next, reason)
		n = next
	}
	return entryPlan{}, fmt.Errorf("没有可入场账号")
}
