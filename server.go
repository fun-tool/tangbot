package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ethereum/go-ethereum/common"
)

type Server struct {
	restoreMu     sync.Mutex
	forecastMu    sync.Mutex
	ks            *Keystore
	st            *State
	run           *Runner
	batch         *Batch
	chain         *Chain
	token         string
	launch        *browserLaunch
	settings      *SettingsStore
	startContract string

	taskMu     sync.Mutex
	taskCancel context.CancelFunc
}

func NewServer(ks *Keystore, st *State, run *Runner, b *Batch, c *Chain) (*Server, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return nil, err
	}
	settings, err := LoadSettings(ks.Path()+".settings.json", c.chainID)
	if err != nil {
		return nil, err
	}
	c.journalPath = ks.Path() + ".pending.json"
	commands := terminalImportCommands(ks.Path())
	st.Set(func(v *View) { v.ImportCommands = commands })
	book, err := loadClaims(ks.Path() + ".claims.json")
	if err != nil {
		return nil, err
	}
	c.book = book
	c.local = func(a common.Address) bool {
		ks.mu.RLock()
		defer ks.mu.RUnlock()
		if ks.vault == nil {
			return false
		}
		target := a.Hex()
		for _, seat := range ks.vault.Public {
			if strings.EqualFold(seat.Address, target) {
				return true
			}
		}
		return false
	}
	c.authorizedSender = func(a common.Address) bool {
		m := ks.Master()
		return m != nil && m.Address == a
	}
	c.state = st
	return &Server{settings: settings, ks: ks, st: st, run: run, batch: b, chain: c, token: hex.EncodeToString(buf)}, nil
}

func (s *Server) Token() string { return s.token }

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	routes := map[string]struct {
		h     http.HandlerFunc
		write bool
	}{
		"/api/claims":              {s.handleClaims, false},
		"/api/state":               {s.handleState, false},
		"/api/flag-ages":           {s.handleFlagAges, false},
		"/api/unlock":              {s.handleUnlock, true},
		"/api/lock":                {s.handleLock, true},
		"/api/settings":            {s.handleSettings, true},
		"/api/derive":              {s.handleDeriveSaved, true},
		"/api/vault/reload":        {s.handleVaultReload, true},
		"/api/deploy":              {s.handleDeploy, true},
		"/api/attach":              {s.handleAttach, true},
		"/api/delegate":            {s.handleDelegate, true},
		"/api/roster/add":          {s.handleAddMembers, true},
		"/api/roster/remove":       {s.handleRemoveMembers, true},
		"/api/delegate/revoke":     {s.handleRevoke, true},
		"/api/bind/master":         {s.handleBindMaster, true},
		"/api/bind/subs":           {s.handleBindSubs, true},
		"/api/play/start":          {s.handlePlayStart, true},
		"/api/stop":                {s.handleStop, true},
		"/api/harvest":             {s.handleHarvest, true},
		"/api/scan":                {s.handleScan, true},
		"/api/transaction/recover": {s.handleRecoverTransaction, true},
	}
	for path, r := range routes {
		mux.HandleFunc(path, s.guard(r.h, r.write))
	}
	if s.launch != nil {
		mux.HandleFunc("POST /api/launch", s.handleLaunch)
	}
	mux.HandleFunc("/api/", http.NotFound)
	mux.Handle("/", uiHandler())
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		mux.ServeHTTP(w, r)
	})
}

func (s *Server) guard(h http.HandlerFunc, write bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		method := http.MethodGet
		if write {
			method = http.MethodPost
		}
		if r.Method != method {
			w.Header().Set("Allow", method)
			s.fail(w, 405, fmt.Errorf("只接受 %s", method))
			return
		}
		if !localHost(r.Host) {
			s.fail(w, 403, fmt.Errorf("只接受本机访问，收到的 Host 是 %q", r.Host))
			return
		}
		if o := r.Header.Get("Origin"); (write || o != "") && !s.sameOrigin(o, r.Host) {
			s.fail(w, 403, fmt.Errorf("跨站请求被拒绝"))
			return
		}
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Token")), []byte(s.token)) != 1 {
			s.fail(w, 401, fmt.Errorf("访问令牌不对，请用启动时打印的地址打开页面"))
			return
		}
		if write {
			switch r.URL.Path {
			case "/api/lock", "/api/unlock", "/api/deploy", "/api/stop", "/api/scan", "/api/vault/reload":
				if err := s.body(r, &struct{}{}); err != nil {
					s.fail(w, 400, err)
					return
				}
			}
		}
		h(w, r)
	}
}

func localHost(host string) bool {
	h := host
	if i := strings.LastIndex(host, ":"); i >= 0 && !strings.Contains(host[i:], "]") {
		h = host[:i]
	}
	switch strings.Trim(h, "[]") {
	case "127.0.0.1", "localhost", "::1":
		return true
	}
	return false
}

func (s *Server) sameOrigin(origin, host string) bool {
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	return u.Scheme == "http" && u.Host == host && u.User == nil && u.Path == "" && u.RawQuery == "" && u.Fragment == ""
}

func (s *Server) writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) fail(w http.ResponseWriter, code int, err error) {
	s.writeJSON(w, code, map[string]string{"error": redactRPCURL(err.Error())})
}

func (s *Server) ok(w http.ResponseWriter) { s.writeJSON(w, 200, s.withAccounts(s.snapshot())) }

func (s *Server) snapshot() View {
	v := s.st.Snapshot()
	book := s.chain.book
	book.mu.RLock()
	v.Latest, v.ClaimCount = book.latest, len(book.entries)
	v.ClaimBytes = book.bytesOnDisk
	if v.ClaimCount != 0 {
		v.ClaimVersion = book.entries[0].Hash
	}
	book.mu.RUnlock()
	var err error
	if v.Pending, err = s.chain.pending(); err != nil {
		v.PendingError = err.Error()
	}
	if v.Pending != nil {
		v.Pending.Raw = nil
		if v.Pending.Resolved {
			v.Pending = nil
		}
	}
	v.Locked = s.ks.Locked()
	if lim := s.ks.IdleLimit(); lim > 0 && !v.Locked && v.Busy == "" {
		if left := lim - s.ks.IdleFor(); left > 0 {
			v.LockIn = int(left.Seconds())
		}
	}
	return v
}

func (s *Server) withAccounts(v View) View {
	v.Settings = s.settings.Get()
	v.Seats = s.ks.Meta()
	v.MnemonicSources = s.ks.MnemonicSources()
	if a := masterAddress(v.Seats); a != (common.Address{}) {
		v.Master = a.Hex()
	}
	return v
}

func (s *Server) body(r *http.Request, out any) error {
	defer r.Body.Close()
	d := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 512<<10))
	d.DisallowUnknownFields()
	if err := d.Decode(out); err != nil {
		return fmt.Errorf("请求格式有误或包含不支持的字段")
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("请求只能包含一个 JSON 对象")
	}
	return nil
}

func (s *Server) busy(what string, fn func(ctx context.Context) error) error {
	if !s.st.TryBusy(what) {
		return fmt.Errorf("正在%s，等它做完", s.st.Busy())
	}
	defer s.st.Idle()
	defer s.ks.Touch()
	s.run.stopBackground()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if err := fn(ctx); err != nil {
		s.st.Logf("bad", "%s失败：%v", what, err)
		return err
	}
	s.run.forceSeats()
	rctx, rcancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer rcancel()
	_ = s.run.Refresh(rctx)
	return nil
}

func (s *Server) async(what string, fn func(ctx context.Context) error) error {
	if !s.st.TryBusy(what) {
		return fmt.Errorf("正在%s，等它做完", s.st.Busy())
	}
	s.run.stopBackground()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	s.taskMu.Lock()
	s.taskCancel = cancel
	s.taskMu.Unlock()
	s.st.Logf("", "开始：%s", what)
	go func() {
		defer s.st.Idle()
		defer s.ks.Touch()
		defer func() {
			s.taskMu.Lock()
			s.taskCancel = nil
			s.taskMu.Unlock()
			cancel()
		}()
		if err := fn(ctx); err != nil {
			if errors.Is(err, context.Canceled) {
				s.st.Logf("warn", "%s已停止", what)
			} else {
				s.st.Logf("bad", "%s失败：%v", what, err)
			}
		} else {
			s.st.Logf("ok", "%s完成", what)
		}
		if ctx.Err() != nil {
			return
		}
		s.run.forceSeats()
		rctx, rcancel := context.WithTimeout(ctx, 20*time.Second)
		defer rcancel()
		_ = s.run.Refresh(rctx)
	}()
	return nil
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	v := s.snapshot()
	var payload any
	// Send all rows changed since the last sequence in the same snapshot.
	base := fmt.Sprintf("%s/%d/%s", v.Batch.RunID, v.BaseVersion, v.ClaimVersion)
	if seq, e := strconv.ParseUint(r.Header.Get("X-Progress-Seq"), 10, 64); e == nil && seq <= v.ProgressSeq &&
		v.Batch.Running && v.Batch.RunID != "" && v.BaseVersion > 0 && r.Header.Get("X-Progress-Base") == base {
		changed := make([]*Row, 0)
		for _, row := range v.Rows {
			if row.progressSeq > seq {
				changed = append(changed, row)
			}
		}
		payload = map[string]any{
			"changes": changed, "batch": v.Batch, "progressSeq": v.ProgressSeq, "progressBlock": v.ProgressBlock,
			"progressSource": v.ProgressSource, "progressAt": v.ProgressAt, "overview": v.Overview,
			"totals": v.Totals, "masterGas": v.MasterGas, "busy": v.Busy, "log": v.Log,
			"claimScan": v.ClaimScan, "balanceError": v.BalanceError, "historyError": v.HistoryError,
			"pending": v.Pending, "pendingError": v.PendingError, "lockIn": v.LockIn, "locked": v.Locked,
		}
	} else {
		payload = s.withAccounts(v)
	}
	body, err := json.Marshal(payload)
	if err != nil {
		s.fail(w, 500, fmt.Errorf("快照编码失败"))
		return
	}
	tag := fmt.Sprintf("\"%x\"", sha256.Sum256(body))
	w.Header().Set("ETag", tag)
	if r.Header.Get("If-None-Match") == tag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(body)
}

func (s *Server) handleUnlock(w http.ResponseWriter, r *http.Request) {
	if !s.ks.Exists() || !s.ks.Locked() {
		s.fail(w, 400, fmt.Errorf("尚未导入或已解锁"))
		return
	}
	if err := s.async("等待终端解锁", func(ctx context.Context) error {
		fmt.Println("\n  网页请求解锁主网钱包。请确认是本人操作。")
		fmt.Println("  输入时显示星号和位数，留空回车取消。")
		pw, err := askPassword(false)
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err = s.ks.Unlock(pw); err != nil {
			return err
		}
		if ctx.Err() != nil {
			s.ks.Lock()
			return ctx.Err()
		}
		s.restoreConnection(ctx)
		return nil
	}); err != nil {
		s.fail(w, 400, err)
		return
	}
	s.ok(w)
}

func (s *Server) handleLock(w http.ResponseWriter, r *http.Request) {
	if !s.st.TryBusy("上锁") {
		s.fail(w, 400, fmt.Errorf("请先停止运行并等待当前交易完成"))
		return
	}
	defer s.st.Idle()
	s.ks.Lock()
	s.st.Logf("", "已上锁")
	s.ok(w)
}

func (s *Server) saveConnection() error {
	cfg := s.run.Config()
	if cfg == nil {
		return nil
	}
	return s.settings.Update(func(v *Settings) {
		if v.Master != "" && !strings.EqualFold(v.Master, cfg.Master.Hex()) {
			v.Selected, v.All = nil, true
		}
		v.Master, v.Contract = cfg.Master.Hex(), cfg.Impl.Hex()
	})
}

func (s *Server) restoreConnection(ctx context.Context) {
	s.restoreMu.Lock()
	defer s.restoreMu.Unlock()
	address := s.settings.Get().Contract
	if s.startContract != "" {
		address = s.startContract
	}
	if address == "" || s.run.Squad() != nil {
		return
	}
	a, err := parseAddr(address)
	if err == nil {
		err = s.run.Attach(ctx, a)
	}
	if err == nil {
		err = s.saveConnection()
	}
	if err != nil {
		s.st.Logf("warn", "自动载入合约失败，可在「设置」里重新载入：%v", err)
		return
	}
	s.startContract = ""
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Upline      *string   `json:"upline"`
		MasterSect  *int      `json:"masterSect"`
		MasterPlays *bool     `json:"masterPlays"`
		Rounds      *int      `json:"rounds"`
		Wave        *int      `json:"wave"`
		KeepDaily   *bool     `json:"keepDaily"`
		AutoClaim   *bool     `json:"autoClaim"`
		KeepInSubs  *bool     `json:"keepInSubs"`
		All         *bool     `json:"all"`
		Selected    *[]string `json:"selected"`
	}
	if err := s.body(r, &b); err != nil {
		s.fail(w, 400, err)
		return
	}
	err := s.settings.Update(func(v *Settings) {
		if b.Upline != nil {
			v.Upline = strings.TrimSpace(*b.Upline)
		}
		if b.MasterSect != nil {
			v.MasterSect = *b.MasterSect
		}
		if b.MasterPlays != nil {
			v.MasterPlays = *b.MasterPlays
		}
		if b.Rounds != nil {
			v.Rounds = *b.Rounds
		}
		if b.Wave != nil {
			v.Wave = *b.Wave
		}
		if b.KeepDaily != nil {
			v.KeepDaily = *b.KeepDaily
		}
		if b.AutoClaim != nil {
			v.AutoClaim = *b.AutoClaim
		}
		if b.KeepInSubs != nil {
			v.KeepInSubs = *b.KeepInSubs
		}
		if b.All != nil {
			v.All = *b.All
		}
		if b.Selected != nil {
			v.Selected = *b.Selected
		}
	})
	if err != nil {
		s.fail(w, 400, err)
		return
	}
	s.ok(w)
}

func (s *Server) handleDeriveSaved(w http.ResponseWriter, r *http.Request) {
	var req DeriveSavedRequest
	if err := s.body(r, &req); err != nil {
		s.fail(w, 400, fmt.Errorf("派生请求字段无效"))
		return
	}
	if s.ks.Locked() {
		s.fail(w, 400, fmt.Errorf("请先解锁"))
		return
	}
	if err := validateDerivation(req.Start, req.Count); err != nil {
		s.fail(w, 400, err)
		return
	}
	if _, err := parseAddr(req.Source); err != nil {
		s.fail(w, 400, err)
		return
	}
	err := s.async("等待终端确认派生", func(ctx context.Context) error {
		fmt.Printf("\n  请求从 %s 派生 %d 个子号，起始序号 %d。\n", req.Source, req.Count, req.Start)
		fmt.Println("  输入时显示星号和位数，留空回车取消。")
		pw, err := askPassword(false)
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		req.Password = pw
		n, err := s.ks.DeriveSaved(req)
		if err != nil {
			return err
		}
		s.st.Logf("ok", "派生完成：新增 %d 个子号，已有 %d 个跳过。新号需要委托、加入名册和拜师后才能打", n, req.Count-n)
		return nil
	})
	if err != nil {
		s.fail(w, 400, err)
		return
	}
	s.ok(w)
}

func (s *Server) handleVaultReload(w http.ResponseWriter, r *http.Request) {
	err := s.busy("重新读取账号", func(ctx context.Context) error {
		s.ks.Lock()
		if err := s.ks.Load(); err != nil {
			return err
		}
		s.st.Logf("ok", "已重新读取账号，请解锁以载入最新钱包")
		return nil
	})
	if err != nil {
		s.fail(w, 400, err)
		return
	}
	s.ok(w)
}

func (s *Server) handleDeploy(w http.ResponseWriter, r *http.Request) {
	if err := s.busy("部署合约", func(ctx context.Context) error {
		if _, err := s.run.Deploy(ctx); err != nil {
			return err
		}
		return s.saveConnection()
	}); err != nil {
		s.fail(w, 400, err)
		return
	}
	s.ok(w)
}

func (s *Server) handleAttach(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Address string `json:"address"`
	}
	if err := s.body(r, &b); err != nil {
		s.fail(w, 400, err)
		return
	}
	addr, err := parseAddr(b.Address)
	if err == nil {
		err = s.busy("载入合约", func(ctx context.Context) error {
			if err := s.run.Attach(ctx, addr); err != nil {
				return err
			}
			return s.saveConnection()
		})
	}
	if err != nil {
		s.fail(w, 400, err)
		return
	}
	s.ok(w)
}

type addrBody struct {
	Addresses []string `json:"addresses"`
}

func (s *Server) addresses(r *http.Request) ([]common.Address, error) {
	var b addrBody
	if err := s.body(r, &b); err != nil {
		return nil, err
	}
	who, err := parseAddrs(b.Addresses)
	if err != nil {
		return nil, err
	}
	return who, s.ks.requireLocalAccounts(who)
}

func (s *Server) runWith(w http.ResponseWriter, r *http.Request, what string, fn func(ctx context.Context, who []common.Address) error) {
	who, err := s.addresses(r)
	if err == nil {
		err = s.async(what, func(ctx context.Context) error { return fn(ctx, who) })
	}
	if err != nil {
		s.fail(w, 400, err)
		return
	}
	s.ok(w)
}

func (s *Server) handleDelegate(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Addresses  []string `json:"addresses"`
		Controller string   `json:"controller"`
		Contract   string   `json:"contract"`
	}
	if err := s.body(r, &b); err != nil {
		s.fail(w, 400, err)
		return
	}
	if _, err := parseAddr(b.Contract); err != nil || s.checkController(b.Controller, b.Contract) != nil {
		s.fail(w, 409, fmt.Errorf("请重新核对已解锁的主号和委托合约地址"))
		return
	}
	who, err := parseAddrs(b.Addresses)
	if err == nil {
		err = s.ks.requireLocalAccounts(who)
	}
	if err == nil {
		err = s.async("委托", func(ctx context.Context) error {
			if err := s.checkController(b.Controller, b.Contract); err != nil {
				return err
			}
			return s.run.Delegate(ctx, who)
		})
	}
	if err != nil {
		s.fail(w, 400, err)
		return
	}
	s.ok(w)
}

func (s *Server) handleRevoke(w http.ResponseWriter, r *http.Request) {
	s.runWith(w, r, "取消委托", s.run.RevokeDelegation)
}

func (s *Server) handleBindSubs(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Plan       sectPlan `json:"plan"`
		Master     string   `json:"master"`
		Controller string   `json:"controller"`
		Contract   string   `json:"contract"`
	}
	if err := s.body(r, &b); err != nil {
		s.fail(w, 400, err)
		return
	}
	master, err := parseMentor(b.Master)
	if err == nil {
		_, _, err = s.run.validateSectPlan(b.Plan, master)
	}
	if err == nil {
		if _, e := parseAddr(b.Contract); e != nil || s.checkController(b.Controller, b.Contract) != nil {
			s.fail(w, 409, fmt.Errorf("主号或委托合约已变化，请重新核对拜师计划"))
			return
		}
		err = s.async("子号拜师", func(ctx context.Context) error {
			if e := s.checkController(b.Controller, b.Contract); e != nil {
				return e
			}
			return s.run.BindSubs(ctx, b.Plan, master)
		})
	}
	if err != nil {
		s.fail(w, 400, err)
		return
	}
	s.ok(w)
}

// Recheck the controller and contract after acquiring the task lock.
func (s *Server) checkController(controller, contract string) error {
	m := s.ks.Master()
	if m == nil || !strings.EqualFold(controller, m.Address.Hex()) {
		return fmt.Errorf("主号已变化或钱包未解锁，请重新核对")
	}
	if contract != "" {
		sq := s.run.Squad()
		if sq == nil || !strings.EqualFold(contract, sq.impl.Hex()) || sq.master != m.Address {
			return fmt.Errorf("委托合约已变化，请重新核对")
		}
	}
	return nil
}

func (s *Server) handleBindMaster(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Upline     string `json:"upline"`
		Sect       *int   `json:"sect"`
		Controller string `json:"controller"`
	}
	if err := s.body(r, &b); err != nil {
		s.fail(w, 400, err)
		return
	}
	if b.Sect == nil || *b.Sect < 0 || *b.Sect >= 24 {
		s.fail(w, 400, fmt.Errorf("请明确选择主号宗门"))
		return
	}
	upline, err := parseMentor(b.Upline)
	if err == nil {
		err = s.busy("主号拜师", func(ctx context.Context) error {
			if err := s.checkController(b.Controller, ""); err != nil {
				return err
			}
			if err := s.run.BindMaster(ctx, upline, *b.Sect); err != nil {
				return err
			}
			return s.settings.Update(func(v *Settings) { v.Upline, v.MasterSect = upline.Hex(), *b.Sect })
		})
	}
	if err != nil {
		s.fail(w, 400, err)
		return
	}
	s.ok(w)
}

// Reject a stale reward destination before starting the run.
func (v Settings) autoClaimMode() string {
	if !v.AutoClaim {
		return ""
	}
	if v.KeepInSubs {
		return "rewards"
	}
	return "all"
}

func (s *Server) handleAddMembers(w http.ResponseWriter, r *http.Request) {
	s.runWith(w, r, "加入名册", s.run.AddMembers)
}

func (s *Server) handleRemoveMembers(w http.ResponseWriter, r *http.Request) {
	s.runWith(w, r, "移出名册", s.run.RemoveMembers)
}

func (s *Server) handlePlayStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		addrBody
		ClaimMode string `json:"claimMode"`
	}
	if err := s.body(r, &req); err != nil {
		s.fail(w, 400, err)
		return
	}
	v := s.settings.Get()
	if req.ClaimMode != v.autoClaimMode() {
		s.fail(w, 409, fmt.Errorf("自动领取方式与确认时不一致，请刷新后核对 FT 去向再启动"))
		return
	}
	who, err := parseAddrs(req.Addresses)
	if err != nil {
		s.fail(w, 400, err)
		return
	}
	if !v.MasterPlays {
		master := masterAddress(s.ks.Meta())
		kept := who[:0]
		for _, a := range who {
			if a != master {
				kept = append(kept, a)
			}
		}
		who = kept
	}
	p := Plan{Who: who, Rounds: v.Rounds, Wave: v.Wave,
		KeepDaily: v.KeepDaily, AutoClaim: v.AutoClaim, KeepInSubs: v.KeepInSubs}
	if err := s.batch.Start(p); err != nil {
		s.fail(w, 400, err)
		return
	}
	rounds := "打满当天体力"
	if p.Rounds > 0 {
		rounds = fmt.Sprintf("每号打到 %d 局", p.Rounds)
	}
	if p.AutoClaim {
		rounds += "，自动" + p.claimLabel()
	}
	s.st.Logf("ok", "一键轮回开始：%d 个号，%s，每笔最多 %d 号，按 24 号整组缩批", len(who), rounds, p.Wave)
	s.ok(w)
}

func (s *Server) handleStop(w http.ResponseWriter, r *http.Request) {
	s.batch.Stop()
	s.taskMu.Lock()
	cancel := s.taskCancel
	s.taskMu.Unlock()
	if cancel != nil {
		cancel()
		s.st.Logf("warn", "已请求停止，当前交易确认后停下")
	}
	s.ok(w)
}

func (s *Server) handleHarvest(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Addresses []string `json:"addresses"`
		Mode      string   `json:"mode"`
	}
	if err := s.body(r, &b); err != nil {
		s.fail(w, 400, err)
		return
	}
	who, err := parseAddrs(b.Addresses)
	if err == nil {
		err = s.ks.requireLocalAccounts(who)
	}
	if err != nil {
		s.fail(w, 400, err)
		return
	}
	var mask int
	var sweep bool
	var what string
	switch b.Mode {
	case "next":
		mask, what = advanceMining, "仅推进一个日赏空页"
	case "all":
		mask, sweep, what = claimAll, true, "一键收取（领全部奖励并归集到主号）"
	case "rewards":
		mask, what = claimAll, "领取五项奖励，FT 留在子号"
	case "sect":
		mask, what = claimSect, "单领宗门奖，FT 留在原账号"
	case "sectSweep":
		mask, sweep, what = claimSect, true, "领取宗门奖并归集领奖子号的 FT"
	case "daily":
		mask, sweep, what = claimDaily, false, "领取日赏（不归集）"
	case "ft":
		mask, sweep, what = claimArena, true, "一键回收 FT"
	default:
		s.fail(w, 400, fmt.Errorf("未知的领取方式"))
		return
	}
	if err := s.async(what, func(ctx context.Context) error { return s.run.Harvest(ctx, who, mask, sweep) }); err != nil {
		s.fail(w, 400, err)
		return
	}
	s.ok(w)
}

func (s *Server) handleScan(w http.ResponseWriter, r *http.Request) {
	if err := s.async("刷新可领金额", func(ctx context.Context) error {
		if err := s.run.Refresh(ctx); err != nil {
			return err
		}
		return s.run.ScanClaims(ctx)
	}); err != nil {
		s.fail(w, 400, err)
		return
	}
	s.ok(w)
}

func (s *Server) handleRecoverTransaction(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Hash   common.Hash `json:"hash"`
		Replay bool        `json:"replay"`
	}
	if err := s.body(r, &req); err != nil || req.Hash == (common.Hash{}) {
		s.fail(w, 400, fmt.Errorf("请刷新后核对在途交易哈希"))
		return
	}
	var note string
	if err := s.busy("核查原交易", func(ctx context.Context) error {
		var err error
		note, err = s.chain.RecoverPending(ctx, req.Hash, !req.Replay)
		return err
	}); err != nil {
		s.fail(w, 400, err)
		return
	}
	s.st.Logf("ok", "%s", note)
	s.ok(w)
}

// Mixed-case addresses must pass EIP-55 validation.
func parseMentor(input string) (common.Address, error) {
	s := strings.TrimSpace(input)
	if len(s) != 42 || !strings.EqualFold(s[:2], "0x") {
		return common.Address{}, fmt.Errorf("师傅地址须以 0x 开头并包含 40 位十六进制字符")
	}
	a, err := parseAddr(s)
	if err != nil {
		return common.Address{}, err
	}
	digits := s[2:]
	if digits != strings.ToLower(digits) && digits != strings.ToUpper(digits) && digits != a.Hex()[2:] {
		return common.Address{}, fmt.Errorf("师傅地址大小写校验失败，请重新核对完整地址")
	}
	return a, nil
}

func parseAddr(s string) (common.Address, error) {
	s = strings.TrimSpace(s)
	if !common.IsHexAddress(s) {
		return common.Address{}, fmt.Errorf("请输入有效的地址")
	}
	a := common.HexToAddress(s)
	if a == (common.Address{}) {
		return common.Address{}, fmt.Errorf("地址不能是零地址")
	}
	return a, nil
}

func parseAddrs(in []string) ([]common.Address, error) {
	seen := map[common.Address]bool{}
	var out []common.Address
	for _, value := range in {
		a, err := parseAddr(value)
		if err != nil {
			return nil, err
		}
		if !seen[a] {
			seen[a] = true
			out = append(out, a)
		}
	}
	return out, nil
}

func Listen(addr string) (net.Listener, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("监听地址 %q 格式不对（要像 127.0.0.1:8930）", addr)
	}
	if host != "127.0.0.1" && host != "localhost" && host != "::1" {
		return nil, fmt.Errorf("为了安全只允许绑定本机地址，你写的是 %q", host)
	}
	if host == "localhost" {
		_, port, _ := net.SplitHostPort(addr)
		addr = net.JoinHostPort("127.0.0.1", port)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	log.Printf("  监听 %s", ln.Addr())
	return ln, nil
}

func ListenAuto(addr string) (net.Listener, error) {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("监听地址 %q 格式不对", addr)
	}
	base, err := strconv.Atoi(portStr)
	if err != nil {
		return nil, fmt.Errorf("端口 %q 不是数字", portStr)
	}
	var last error
	for i := 0; i < 20; i++ {
		ln, err := Listen(net.JoinHostPort(host, strconv.Itoa(base+i)))
		if err == nil {
			return ln, nil
		}
		last = err
		if !errors.Is(err, syscall.EADDRINUSE) && !containsFold(err.Error(), "address already in use") {
			return nil, err
		}
	}
	return nil, fmt.Errorf("%d 往后 20 个端口都被占用：%w", base, last)
}
