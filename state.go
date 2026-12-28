package main

import (
	"fmt"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
)

const mainnetChainID int64 = 6714

var utcPlus8 = time.FixedZone("UTC（+8）", 8*3600)

func panelTime(t time.Time) string {
	return t.In(utcPlus8).Format("15:04:05")
}

var Mainnet = &Network{
	Label:    "主网",
	Arena:    common.HexToAddress("0xFf39BF97Df2C382C967adB80356D516247441111"),
	Views:    common.HexToAddress("0xff32dBeA9D475a7Daec1C183b659d760Fb0F1111"),
	Token:    common.HexToAddress("0xFfF115A7a3c811108ec4e1a7D2272a5e862e1111"),
	Registry: common.HexToAddress("0xff1aa4615ce1bfde2ccdc3d32d65622db5f51111"),
	Reward:   common.HexToAddress("0xff17aACc42BA090486E4Dd015460f9e3554b1111"),
	Banner:   common.HexToAddress("0xff198582FCC450e781440d916ee0C0e9BAAf1111"),
	Sect:     common.HexToAddress("0xff1A9886C0d4C6ABDb1650A74CF7D926E4e91111"),
	Lineage:  common.HexToAddress("0xfF1Fed9863EcB604Ac5C93237E7d1c131ab71111"),
	Stipend:  common.HexToAddress("0xfF2611f29b5638abE2b6e4CEEF2E5789B8441111"),
	// Anubis uses a system ERC-20 for gas payments.
	GasToken: common.HexToAddress("0x83fd06F0846d9D90B3016bF670Efe2E0B11cDe14"),
}

type Network struct {
	Label    string
	Arena    common.Address
	Views    common.Address
	Token    common.Address
	Registry common.Address
	Reward   common.Address
	Banner   common.Address
	Sect     common.Address
	Lineage  common.Address
	Stipend  common.Address
	GasToken common.Address
}

type Line struct {
	At   string `json:"at"`
	Kind string `json:"kind"`
	Text string `json:"text"`
}

type View struct {
	ProgressSeq    uint64 `json:"progressSeq"`
	BaseVersion    uint64 `json:"baseVersion"`
	ClaimVersion   string `json:"claimVersion"`
	ProgressSource string `json:"progressSource"`
	ProgressBlock  uint64 `json:"progressBlock"`
	ProgressAt     string `json:"progressAt"`

	FlagsUpdated string `json:"flagsUpdated"`

	RefreshMS    int64            `json:"refreshMs"`
	Latest       map[string]Claim `json:"latest"`
	ClaimBytes   int              `json:"claimBytes"`
	ClaimCount   int              `json:"claimCount"`
	HistoryError string           `json:"historyError,omitempty"`

	Pending         *PendingTransaction `json:"pending,omitempty"`
	PendingError    string              `json:"pendingError,omitempty"`
	MnemonicSources []MnemonicSource    `json:"mnemonicSources"`
	ImportCommands  map[string]string   `json:"importCommands"`
	Settings        Settings            `json:"settings"`
	Locked          bool                `json:"locked"`
	LockIn          int                 `json:"lockIn"`
	Seats           []VaultMeta         `json:"seats"`
	Master          string              `json:"master"`

	SeatInfo     []SeatInfo `json:"seatInfo"`
	SeatsUpdated string     `json:"seatsUpdated,omitempty"`
	MasterGas    string     `json:"masterGas"`
	Busy         string     `json:"busy"`
	Contract     string     `json:"contract"`

	Block    uint64 `json:"block"`
	GasPrice string `json:"gasPrice"`

	MasterReady  bool   `json:"masterReady"`
	MasterBound  bool   `json:"masterBound"`
	MasterSect   int    `json:"masterSect"`
	MasterUpline string `json:"masterUpline"`

	Overview        *Overview `json:"overview"`
	Rows            []*Row    `json:"rows"`
	Totals          *Totals   `json:"totals"`
	BalancesUpdated string    `json:"balancesUpdated,omitempty"`
	BalanceError    string    `json:"balanceError,omitempty"`
	ClaimScan       string    `json:"claimScan,omitempty"`
	Batch           Progress  `json:"batch"`
	Log             []Line    `json:"log"`
}

type State struct {
	closing bool
	mu      sync.RWMutex
	v       View
	logs    []Line
}

func NewState() *State {
	return &State{}
}

func (s *State) Snapshot() View {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := s.v
	out.Log = append([]Line(nil), s.logs...)
	out.Rows = append([]*Row(nil), s.v.Rows...)
	out.SeatInfo = append([]SeatInfo(nil), s.v.SeatInfo...)
	return out
}

func (s *State) Set(fn func(v *View)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(&s.v)
}

func (s *State) Logf(kind, format string, args ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	line := Line{At: panelTime(time.Now()), Kind: kind, Text: redactRPCURL(fmt.Sprintf(format, args...))}
	if len(s.logs) > 0 && s.logs[0].Text == line.Text {
		s.logs[0].At = line.At
		return
	}
	s.logs = append([]Line{line}, s.logs...)
	if len(s.logs) > 300 {
		s.logs = s.logs[:300]
	}
}

func (s *State) TryBusy(what string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing || s.v.Busy != "" {
		return false
	}
	s.v.Busy = what
	return true
}

func (s *State) Idle() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.v.Busy = ""
}

func (s *State) Busy() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.v.Busy
}

func (s *State) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closing = true
}
