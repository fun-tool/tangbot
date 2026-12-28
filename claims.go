package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
)

// Count claims from confirmed receipts only.
type Claim struct {
	Account  string `json:"account"`
	Kind     string `json:"kind"`
	Amount   string `json:"amount"`
	At       int64  `json:"at"`
	Observed bool   `json:"observed,omitempty"`
	Block    uint64 `json:"block"`
	Hash     string `json:"hash"`
	Index    uint   `json:"index"`
}

const historyLimit = 10000

type claimBook struct {
	mu          sync.RWMutex
	path        string
	bytesOnDisk int
	entries     []Claim
	latest      map[string]Claim
}

func loadClaims(path string) (*claimBook, error) {
	b := &claimBook{path: path}
	data, err := readPrivateFile(path)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if err == nil {
		b.bytesOnDisk = len(data)
		if json.Unmarshal(data, &b.entries) != nil || len(b.entries) > historyLimit {
			return nil, fmt.Errorf("领取记录文件损坏，请备份后检查 %s", path)
		}
	}
	b.index()
	return b, nil
}
func (b *claimBook) index() {
	b.latest = map[string]Claim{}
	for _, e := range b.entries {
		a := strings.ToLower(e.Account)
		if _, ok := b.latest[a]; !ok {
			b.latest[a] = e
		}
	}
}
func (b *claimBook) save(entries []Claim) error {
	if len(entries) == 0 {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, e := range b.entries {
		if e.Hash == entries[0].Hash {
			return nil
		}
	}
	next := append(entries[:len(entries):len(entries)], b.entries...)
	next = next[:min(len(next), historyLimit)]
	body, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if err = atomicPrivateWrite(b.path, body); err != nil {
		return err
	}
	b.entries = next
	b.bytesOnDisk = len(body)
	b.index()
	return nil
}
func (s *Server) handleClaims(w http.ResponseWriter, r *http.Request) {
	b := s.chain.book
	b.mu.RLock()
	entries := b.entries
	b.mu.RUnlock()
	s.writeJSON(w, 200, entries)
}

var transferTopic = crypto.Keccak256Hash([]byte("Transfer(address,address,uint256)"))

func extractClaims(rec *types.Receipt, local func(common.Address) bool) []Claim {
	if rec == nil || rec.Status != types.ReceiptStatusSuccessful || rec.BlockNumber == nil {
		return nil
	}
	topics := map[common.Address]struct{ name, signature string }{
		Mainnet.Banner:  {"日赏", "MiningRightsClaimed(address,uint256)"},
		Mainnet.Lineage: {"师承", "LineageRewardClaimed(address,uint256)"},
		Mainnet.Stipend: {"封赏", "StipendClaimed(address,uint256)"},
		Mainnet.Sect:    {"宗门", "SectRewardClaimed(address,uint256)"},
	}
	var out []Claim
	for i := len(rec.Logs) - 1; i >= 0; i-- {
		l := rec.Logs[i]
		if l == nil || l.Removed || len(l.Data) != 32 {
			continue
		}
		var a common.Address
		var name string
		if l.Address == Mainnet.Token && len(l.Topics) == 3 && l.Topics[0] == transferTopic && l.Topics[1] == common.BytesToHash(Mainnet.Reward[:]) {
			a = common.BytesToAddress(l.Topics[2][:])
			name = "擂台"
			if a == Mainnet.Arena {
				continue
			} // Entry fee paid directly from rewards.
		} else if e, ok := topics[l.Address]; ok && len(l.Topics) == 2 && l.Topics[0] == crypto.Keccak256Hash([]byte(e.signature)) {
			name = e.name
			a = common.BytesToAddress(l.Topics[1][:])
		} else {
			continue
		}
		amount := new(big.Int).SetBytes(l.Data)
		if !local(a) || amount.Sign() <= 0 {
			continue
		}
		out = append(out, Claim{Account: a.Hex(), Kind: name, Amount: exactUnits(amount), Block: rec.BlockNumber.Uint64(), Hash: rec.TxHash.Hex(), Index: l.Index})
	}
	return out
}

func exactUnits(n *big.Int) string {
	q, r := new(big.Int).QuoRem(n, oneToken, new(big.Int))
	if r.Sign() == 0 {
		return q.String()
	}
	return q.String() + "." + strings.TrimRight(fmt.Sprintf("%018s", r.String()), "0")
}

func (c *Chain) recordClaims(ctx context.Context, rec *types.Receipt) error {
	if c.book == nil || rec == nil {
		return nil
	}
	entries := extractClaims(rec, c.local)
	if len(entries) == 0 {
		return nil
	}
	var header struct {
		Hash      common.Hash
		Timestamp hexutil.Uint64
	}
	at, observed := time.Now().Unix(), true
	if cl := c.client(); cl != nil {
		timeout, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		if err := cl.Client().CallContext(timeout, &header, "eth_getBlockByHash", rec.BlockHash, false); err == nil && header.Hash == rec.BlockHash && header.Timestamp > 0 {
			at, observed = int64(header.Timestamp), false
		}
	}
	for i := range entries {
		entries[i].At = at
		entries[i].Observed = observed
	}
	err := c.book.save(entries)
	c.state.Set(func(v *View) {
		v.HistoryError = ""
		if err != nil {
			v.HistoryError = "交易已确认，记录保存失败，请核查在途交易。" + err.Error()
		}
	})
	if err != nil {
		return fmt.Errorf("交易已确认，领取记录保存失败：%w", err)
	}
	return nil
}
