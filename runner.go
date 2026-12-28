package main

import (
	"context"
	"fmt"
	"math/big"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
)

type Runner struct {
	refreshMu sync.Mutex
	lastFull  time.Time
	mu        sync.Mutex
	chain     *Chain
	ks        *Keystore
	st        *State

	squad *Squad
	cfg   *Config

	claimMu          sync.Mutex
	claims           map[common.Address]claimable
	claimedAt        time.Time
	claimSeq         uint64
	claimDay         uint64
	backgroundMu     sync.Mutex
	backgroundCancel context.CancelFunc

	seatsAt time.Time

	statsMu    sync.Mutex
	stats      map[common.Address]bannerRaw
	statsAt    time.Time
	flagCursor int
}

type claimable struct {
	MiningStatus uint8
	Mining       *big.Int
	Stipend      *big.Int
}

type Row struct {
	progressSeq      uint64
	FlagsPending     bool   `json:"flagsPending"`
	Banners          uint64 `json:"banners"`
	activeBanners    uint64
	stipendCandidate bool
	MiningStatus     uint8          `json:"miningStatus"`
	Who              common.Address `json:"who"`
	Source           string         `json:"source"`
	DelegatedTo      string         `json:"delegatedTo,omitempty"`
	Delegated        bool           `json:"delegated"`
	Member           bool           `json:"member"`
	Bound            bool           `json:"bound"`
	Sect             int            `json:"sect"`
	Master           string         `json:"master"`
	Stamina          uint64         `json:"stamina"`
	GamesToday       uint64         `json:"gamesToday"`
	DayTotal         uint64         `json:"dayTotal"`
	InQueue          bool           `json:"inQueue"`

	Wallet         string `json:"wallet"`
	Rewards        string `json:"rewards"`
	Lineage        string `json:"lineage"`
	LineagePending string `json:"lineagePending"`
	SectPrize      string `json:"sectPrize"`
	Mining         string `json:"mining"`
	Stipend        string `json:"stipend"`
	Gas            string `json:"gas"`
	Recoverable    string `json:"recoverable"`
	Unreleased     string `json:"unreleased"`

	Win      uint64 `json:"win"`
	Lose     uint64 `json:"lose"`
	WinLive  uint64 `json:"winLive"`
	LoseLive uint64 `json:"loseLive"`
}

type Totals struct {
	FlagsPending int    `json:"flagsPending"`
	Accounts     int    `json:"accounts"`
	Members      int    `json:"members"`
	InQueue      int    `json:"inQueue"`
	GamesToday   uint64 `json:"gamesToday"`
	StaminaLeft  uint64 `json:"staminaLeft"`
	DayTotal     uint64 `json:"dayTotal"`
	Win          uint64 `json:"win"`
	Lose         uint64 `json:"lose"`
	WinLive      uint64 `json:"winLive"`
	LoseLive     uint64 `json:"loseLive"`
	MasterFT     string `json:"masterFT"`
	Rewards      string `json:"rewards"`
	SectPrize    string `json:"sectPrize"`
	SectWinners  int    `json:"sectWinners"`
	TotalFT      string `json:"totalFT"`
	Recoverable  string `json:"recoverable"`
	Unreleased   string `json:"unreleased"`
	LockedInGame string `json:"lockedInGame"`
}

func NewRunner(c *Chain, ks *Keystore, st *State) *Runner {
	return &Runner{chain: c, ks: ks, st: st, stats: make(map[common.Address]bannerRaw), claims: map[common.Address]claimable{}}
}

func (r *Runner) Squad() *Squad {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.squad
}

func (r *Runner) Config() *Config {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cfg
}

func masterAddress(meta []VaultMeta) common.Address {
	for _, m := range meta {
		if m.Kind == "master" {
			return common.HexToAddress(m.Address)
		}
	}
	return common.Address{}
}

func (r *Runner) accounts() ([]common.Address, map[common.Address]VaultMeta) {
	meta := r.ks.Meta()
	info := make(map[common.Address]VaultMeta, len(meta))
	var master []common.Address
	var subs []common.Address
	for _, m := range meta {
		a := common.HexToAddress(m.Address)
		if _, dup := info[a]; dup {
			continue
		}
		info[a] = m
		if m.Kind == "master" {
			master = append(master, a)
		} else {
			subs = append(subs, a)
		}
	}
	return append(master, subs...), info
}

func (r *Runner) Attach(ctx context.Context, addr common.Address) error {
	master := masterAddress(r.ks.Meta())
	if master == (common.Address{}) {
		return fmt.Errorf("密钥文件里没有主号，先导入主号")
	}
	code, err := r.chain.CodeAt(ctx, addr)
	if err != nil {
		return err
	}
	if len(code) == 0 {
		return fmt.Errorf("%s 上没有合约", addr.Hex())
	}
	sq := NewSquad(r.chain, addr, master)
	cfg, err := sq.Config(ctx)
	if err != nil {
		return fmt.Errorf("读合约配置失败，这个地址可能不是本程序的合约：%w", err)
	}
	if err := verifySquadCode(ctx, sq, code, cfg, master); err != nil {
		return err
	}
	r.mu.Lock()
	r.squad, r.cfg = sq, cfg
	r.mu.Unlock()
	r.st.Set(func(v *View) {
		v.Contract = addr.Hex()
		v.MasterReady = false
	})
	r.st.Logf("ok", "已载入合约 %s（代码校验通过）", short(addr))
	return nil
}

func (r *Runner) Deploy(ctx context.Context) (common.Address, error) {
	master := r.ks.Master()
	if master == nil {
		return common.Address{}, fmt.Errorf("先解锁，并确认已导入主号")
	}
	addr, err := DeploySquad(ctx, r.chain, master)
	if err != nil {
		return common.Address{}, err
	}
	r.st.Logf("ok", "合约部署在 %s", addr.Hex())
	return addr, r.Attach(ctx, addr)
}

func (r *Runner) ready() (*Squad, *Seat, error) {
	if r.ks.Locked() {
		return nil, nil, fmt.Errorf("先解锁密钥文件")
	}
	sq := r.Squad()
	if sq == nil {
		return nil, nil, fmt.Errorf("还没载入合约：在「设置」里部署或载入")
	}
	master := r.ks.Master()
	if master == nil {
		return nil, nil, fmt.Errorf("密钥文件里没有主号")
	}
	if cfg := r.Config(); cfg == nil || cfg.Master != master.Address || sq.master != master.Address || cfg.Impl != sq.impl {
		return nil, nil, fmt.Errorf("当前主号与合约不一致，请重新载入合约")
	}
	return sq, master, nil
}

func (r *Runner) Refresh(ctx context.Context) error {
	return r.refresh(ctx, false)
}

func (r *Runner) refresh(ctx context.Context, idle bool) (err error) {
	r.refreshMu.Lock()
	defer r.refreshMu.Unlock()
	start := time.Now()
	defer func() {
		if err != nil {
			r.st.Set(func(v *View) { v.BalanceError = err.Error() })
		}
	}()
	n, err := r.height(ctx)
	if err != nil {
		return err
	}
	if idle {
		snap := r.st.Snapshot()
		if r.st.Busy() != "" {
			return nil
		}
		if n == snap.Block && snap.Overview != nil && snap.BalanceError == "" && !r.lastFull.IsZero() {
			r.claimMu.Lock()
			changed := r.claimedAt.After(r.lastFull)
			r.claimMu.Unlock()
			r.statsMu.Lock()
			changed = changed || r.statsAt.After(r.lastFull)
			r.statsMu.Unlock()
			if !changed {
				return nil
			}
		}
	}
	master := masterAddress(r.ks.Meta())
	sq := r.Squad()
	r.mu.Lock()
	stale := r.seatsAt.IsZero() || (sq == nil && time.Since(r.seatsAt) > 15*time.Second)
	r.mu.Unlock()
	if stale && sq == nil {
		if err = r.refreshSeats(ctx); err != nil {
			return err
		}
		r.mu.Lock()
		r.seatsAt = time.Now()
		r.mu.Unlock()
	}
	if master == (common.Address{}) || sq == nil {
		if master != (common.Address{}) {
			if err = r.refreshMasterBinding(ctx, master); err != nil {
				return err
			}
		}
		r.st.Set(func(v *View) {
			v.BalanceError = ""
			v.Block = n
			v.GasPrice = r.chain.GasPrice().String()
			v.RefreshMS = time.Since(start).Milliseconds()
		})
		return nil
	}
	who, info := r.accounts()
	if len(who) == 0 || who[0] != master {
		return fmt.Errorf("主号已变动，请重新刷新")
	}
	ov, pulses, err := sq.dashboard(ctx, n, who)
	if err != nil {
		return err
	}
	if idle && r.st.Busy() != "" {
		return nil
	}
	r.lastFull = start
	stats := make([]bannerRaw, len(who))
	r.statsMu.Lock()
	at := r.statsAt
	for i, a := range who {
		stats[i] = r.stats[a]
	}
	r.statsMu.Unlock()
	rows, totals := r.buildRows(who, info, pulses, stats, ov)
	flagsUpdated := "无旗"
	if !at.IsZero() {
		flagsUpdated = panelTime(at)
	}
	if totals.FlagsPending > 0 {
		flagsUpdated = fmt.Sprintf("待补 %d 号", totals.FlagsPending)
	}
	r.st.Set(func(v *View) {
		v.Block = n
		v.GasPrice = r.chain.GasPrice().String()
		v.RefreshMS = time.Since(start).Milliseconds()
		v.FlagsUpdated = flagsUpdated
		v.SeatInfo = nil
		v.SeatsUpdated = panelTime(time.Now())
		v.MasterGas = ov.MasterGas
		v.MasterBound = rows[0].Bound
		v.MasterUpline = rows[0].Master
		v.MasterSect = rows[0].Sect
		v.Overview = ov
		v.Rows = rows
		v.BaseVersion++
		v.Totals = totals
		v.MasterReady = rows[0].Delegated
		v.BalancesUpdated = panelTime(time.Now())
		v.BalanceError = ""
	})
	return nil
}

func (r *Runner) forceSeats() {
	r.mu.Lock()
	r.seatsAt = time.Time{}
	r.mu.Unlock()
}

func (r *Runner) refreshMasterBinding(ctx context.Context, master common.Address) error {
	data, _ := registryABI.Pack("masterOf", master)
	out, err := r.chain.Call(ctx, Mainnet.Registry, data)
	if err != nil {
		return err
	}
	v, err := registryABI.Unpack("masterOf", out)
	if err != nil {
		return err
	}
	upline := v[0].(common.Address)
	sect := -1
	if upline != (common.Address{}) {
		data, _ = registryABI.Pack("sectOf", master)
		if out, err = r.chain.Call(ctx, Mainnet.Registry, data); err == nil {
			if v, err := registryABI.Unpack("sectOf", out); err == nil {
				sect = int(v[0].(uint8))
			}
		}
	}
	r.st.Set(func(v *View) {
		v.MasterBound = upline != (common.Address{})
		v.MasterUpline = ""
		if v.MasterBound {
			v.MasterUpline = upline.Hex()
		}
		v.MasterSect = sect
	})
	return nil
}

func (r *Runner) buildRows(who []common.Address, info map[common.Address]VaultMeta, pulses []pulseRaw, stats []bannerRaw, ov *Overview) ([]*Row, *Totals) {
	r.claimMu.Lock()
	claims := make(map[common.Address]claimable, len(r.claims))
	if r.claimDay == ov.Day {
		for k, v := range r.claims {
			claims[k] = v
		}
	}
	r.claimMu.Unlock()

	t := &Totals{Accounts: len(who)}
	sum := func() *big.Int { return new(big.Int) }
	wallets, rewards, sectPrize, recoverable, unreleased := sum(), sum(), sum(), sum(), sum()
	sources := r.sourceLabels()
	rows := make([]*Row, len(who))
	for i, a := range who {
		p, b := pulses[i], stats[i]
		m := info[a]
		c := claims[a]
		if p.Banners.Sign() == 0 {
			c = zeroQuote()
		} else if !p.StipendCandidate {
			c.Stipend = new(big.Int)
		}
		pending := p.Banners.Sign() != 0 && !b.complete(p.Banners.Uint64(), p.ActiveBanners.Uint64(), ov.Day)
		if pending {
			b = bannerRaw{}
			t.FlagsPending++
		}
		mining, stipend := orZero(c.Mining), orZero(c.Stipend)

		unrel := new(big.Int).Sub(orZero(b.Face), p.Claimed)
		unrel.Sub(unrel, mining)
		if unrel.Sign() < 0 {
			unrel.SetInt64(0)
		}
		unrel.Add(unrel, p.LineagePending)
		row := &Row{
			MiningStatus: c.MiningStatus, Who: a,
			Delegated: p.Delegated, Member: p.Member, Bound: p.Master != (common.Address{}), Sect: int(p.SectId),
			Stamina: p.Stamina.Uint64(), GamesToday: p.GamesToday.Uint64(), InQueue: p.InQueue,
			Win: b.Win, Lose: b.Lose, WinLive: b.WinLive, LoseLive: b.LoseLive,
			Banners: p.Banners.Uint64(), activeBanners: p.ActiveBanners.Uint64(), stipendCandidate: p.StipendCandidate, FlagsPending: pending,
			Source: accountSource(m, sources[a]),
		}
		if p.DelegatedTo != (common.Address{}) {
			row.DelegatedTo = p.DelegatedTo.Hex()
		}
		if row.Bound {
			row.Master = p.Master.Hex()
		} else {
			row.Sect = -1
		}
		row.DayTotal = row.Stamina + row.GamesToday
		rec := new(big.Int).Add(p.Rewards, p.Lineage)
		rec.Add(rec, p.Sect).Add(rec, mining).Add(rec, stipend)
		if m.Kind != "master" {
			rec.Add(rec, p.Wallet)
			wallets.Add(wallets, p.Wallet)
		}
		row.Wallet, row.Rewards, row.Lineage = fmtUnits(p.Wallet), fmtUnits(p.Rewards), fmtUnits(p.Lineage)
		row.LineagePending, row.SectPrize, row.Gas = fmtUnits(p.LineagePending), exactUnits(p.Sect), fmtUnits(p.Gas)
		row.Mining, row.Stipend = fmtUnits(mining), fmtUnits(stipend)
		if c.Mining == nil {
			row.Mining = "—"
		}
		if c.Stipend == nil {
			row.Stipend = "—"
		}
		row.Recoverable, row.Unreleased = fmtUnits(rec), fmtUnits(unrel)
		if pending {
			row.Unreleased = "—"
		}
		rows[i] = row

		rewards.Add(rewards, p.Rewards)
		if p.Sect.Sign() > 0 {
			sectPrize.Add(sectPrize, p.Sect)
			t.SectWinners++
		}
		recoverable.Add(recoverable, rec)
		unreleased.Add(unreleased, unrel)
		if row.Member {
			t.Members++
		}
		if row.InQueue {
			t.InQueue++
		}
		t.GamesToday += row.GamesToday
		t.StaminaLeft += row.Stamina
		t.DayTotal += row.DayTotal
		t.Win += row.Win
		t.Lose += row.Lose
		t.WinLive += row.WinLive
		t.LoseLive += row.LoseLive
	}
	total := new(big.Int).Add(ov.MasterFTWei, wallets)
	total.Add(total, rewards)
	locked := new(big.Int).Mul(ov.FeeWei, big.NewInt(int64(t.InQueue)))
	t.MasterFT = ov.MasterFT
	t.Rewards, t.TotalFT = fmtUnits(rewards), fmtUnits(total)
	t.SectPrize = exactUnits(sectPrize)
	t.Recoverable, t.Unreleased, t.LockedInGame = fmtUnits(recoverable), fmtUnits(unreleased), fmtUnits(locked)
	return rows, t
}

func orZero(v *big.Int) *big.Int {
	if v == nil {
		return new(big.Int)
	}
	return v
}

func (r *Runner) rowsByAddr() map[common.Address]*Row {
	rows := r.st.Snapshot().Rows
	out := make(map[common.Address]*Row, len(rows))
	for _, row := range rows {
		out[row.Who] = row
	}
	return out
}

func (r *Runner) claimsFresh(d time.Duration) bool {
	r.claimMu.Lock()
	defer r.claimMu.Unlock()
	return !r.claimedAt.IsZero() && r.claimedAt.Unix()/86400 == time.Now().Unix()/86400 && time.Since(r.claimedAt) < d
}

func (r *Runner) Delegate(ctx context.Context, who []common.Address) error {
	sq, master, err := r.ready()
	if err != nil {
		return err
	}
	seats, err := r.ks.delegationSeats(who, master)
	if err != nil {
		return err
	}
	return r.changeDelegation(ctx, master, seats, sq.impl)
}

func (r *Runner) RevokeDelegation(ctx context.Context, who []common.Address) error {
	master := r.ks.Master()
	if master == nil || r.ks.Locked() {
		return fmt.Errorf("请先解锁主号")
	}
	seats, err := r.ks.delegationSeats(who, nil)
	if err != nil {
		return err
	}
	return r.changeDelegation(ctx, master, seats, common.Address{})
}

func (r *Runner) changeDelegation(ctx context.Context, master *Seat, seats []*Seat, target common.Address) error {
	action := "委托"
	if target == (common.Address{}) {
		action = "撤销委托"
	}
	defer r.forceSeats()
	changed, txs := 0, 0
	for len(seats) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		limit, err := r.chain.batchGasCeiling(ctx)
		if err != nil {
			return err
		}
		n := min(len(seats), authBatchSize(limit))
		if n == 0 {
			return errTxTooLarge
		}
		part := seats[:n]
		seats = seats[n:]
		// Read pending nonces for every batch and skip existing delegations.
		plan, err := r.chain.PlanDelegation(ctx, master, part, target)
		if err != nil {
			return err
		}
		count := len(plan.Accounts)
		if count == 0 {
			continue
		}
		if plan.GasLimit > limit {
			return errTxTooLarge
		}
		hash, err := r.chain.Delegate(ctx, master, part, plan)
		if err != nil {
			return err
		}
		txs++
		r.st.Logf("", "%s第 %d 笔，%d 号已提交 %s", action, txs, count, short2(hash))
		rec, err := r.chain.WaitReceipt(context.WithoutCancel(ctx), hash)
		if err != nil {
			return fmt.Errorf("%s回执未确认，已停止，请核对 %s：%w", action, hash.Hex(), err)
		}
		if rec.Status != types.ReceiptStatusSuccessful {
			return fmt.Errorf("%s交易执行失败，停止后续批次，请核对授权状态 %s", action, hash.Hex())
		}
		if err := r.chain.VerifyDelegation(ctx, part, target, action); err != nil {
			return err
		}
		changed += count
		r.st.Logf("ok", "%s第 %d 笔 · 生效 %d 号 · Gas %d / %d", action, txs, count, rec.GasUsed, plan.GasLimit)
	}
	r.st.Logf("ok", "%s完成 · 变更 %d 号 · 共 %d 笔", action, changed, txs)
	return nil
}

// Check each registry event against the confirmed address and sect.
func verifiedBindings(rec *types.Receipt, who []common.Address, sects []uint8, mentor common.Address) bool {
	if rec == nil || rec.Status != types.ReceiptStatusSuccessful || len(who) == 0 || len(who) != len(sects) || mentor == (common.Address{}) {
		return false
	}
	expected := make(map[common.Hash]common.Hash, len(who))
	for i, a := range who {
		if a == mentor || a == (common.Address{}) || sects[i] >= 24 {
			return false
		}
		expected[common.BytesToHash(a.Bytes())] = common.BytesToHash([]byte{sects[i]})
	}
	if len(expected) != len(who) {
		return false
	}
	sig := registryABI.Events["Bound"].ID
	for _, l := range rec.Logs {
		if l == nil || l.Address != Mainnet.Registry || len(l.Topics) == 0 || l.Topics[0] != sig {
			continue
		}
		if l.Removed || len(l.Topics) != 3 || l.Topics[2] != common.BytesToHash(mentor.Bytes()) || len(l.Data) != 32 {
			return false
		}
		want, ok := expected[l.Topics[1]]
		if !ok || common.BytesToHash(l.Data) != want {
			return false
		}
		delete(expected, l.Topics[1])
	}
	return len(expected) == 0
}

func (r *Runner) BindMaster(ctx context.Context, upline common.Address, sect int) error {
	if r.ks.Locked() {
		return fmt.Errorf("先解锁密钥文件")
	}
	master := r.ks.Master()
	if master == nil {
		return fmt.Errorf("密钥文件里没有主号")
	}
	if sect < 0 || sect > 23 {
		return fmt.Errorf("宗门编号要在 0 到 23 之间")
	}
	if upline == (common.Address{}) {
		return fmt.Errorf("师傅地址不能为零")
	}
	if upline == master.Address {
		return fmt.Errorf("不能拜自己为师")
	}
	data, _ := registryABI.Pack("canBind", master.Address, uint8(sect), upline)
	out, err := r.chain.Call(ctx, Mainnet.Registry, data)
	if err != nil {
		return err
	}
	v, err := registryABI.Unpack("canBind", out)
	if err != nil {
		return err
	}
	if ok, _ := v[0].(bool); !ok {
		return fmt.Errorf("不能拜这个师长：%v", v[1])
	}
	data, _ = registryABI.Pack("bind", uint8(sect), upline)
	rec, err := r.chain.SendCall(ctx, master, Mainnet.Registry, data, 0)
	if err != nil {
		return err
	}
	if rec.Status == 0 {
		return fmt.Errorf("主号拜师交易被回滚：%s", rec.TxHash.Hex())
	}
	if !verifiedBindings(rec, []common.Address{master.Address}, []uint8{uint8(sect)}, upline) {
		return fmt.Errorf("主号拜师回执与计划不符，请核对交易 %s", rec.TxHash.Hex())
	}
	r.forceSeats()
	r.st.Logf("ok", "主号已拜 %s 为师，宗门 %d（%s）", upline.Hex(), sect, sectName(sect))
	return nil
}

func (r *Runner) invalidateClaims() {
	r.claimMu.Lock()
	r.claimedAt = time.Time{}
	r.claimSeq++
	r.claims = map[common.Address]claimable{}
	r.claimMu.Unlock()
	r.st.Set(func(v *View) { v.ClaimScan = "" })
}

func countEvent(rec *types.Receipt, name string) int {
	ev, ok := squadABIParsed.Events[name]
	if !ok || rec == nil {
		return 0
	}
	for _, l := range rec.Logs {
		if len(l.Topics) > 0 && l.Topics[0] == ev.ID {
			v, err := ev.Inputs.Unpack(l.Data)
			if err == nil && len(v) > 0 {
				if n, ok := v[0].(*big.Int); ok {
					return int(n.Int64())
				}
			}
		}
	}
	return 0
}

func short2(h common.Hash) string {
	s := h.Hex()
	return s[:10] + "…"
}

func (k *Keystore) requireLocalAccounts(who []common.Address) error {
	if len(who) == 0 {
		return fmt.Errorf("请至少选择一个本地账号")
	}
	local := map[common.Address]bool{}
	for _, seat := range k.Meta() {
		local[common.HexToAddress(seat.Address)] = true
	}
	for _, a := range who {
		if !local[a] {
			return fmt.Errorf("%s 不在本地账号中，请刷新后重新选择", short(a))
		}
	}
	return nil
}
