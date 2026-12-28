package main

import (
	"context"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/rpc"
)

type SeatInfo struct {
	Address     string `json:"address"`
	Source      string `json:"source"`
	DelegatedTo string `json:"delegatedTo"`
	Bound       bool   `json:"bound"`
	Master      string `json:"master"`
	Sect        int    `json:"sect"`
	Gas         string `json:"gas"`
	Read        bool   `json:"read"`
}

func (r *Runner) sourceLabels() map[common.Address]string {
	out := map[common.Address]string{}
	for i, src := range r.ks.MnemonicSources() {
		for _, w := range src.wallets {
			out[w.address] = fmt.Sprintf("助记词 %d · %s", i+1, strings.TrimPrefix(w.path, "m/44'/60'/0'/0/"))
		}
	}
	return out
}

func accountSource(m VaultMeta, label string) string {
	if label != "" {
		return label
	}
	switch m.Source {
	case "privkey":
		return "私钥"
	default:
		return "助记词"
	}
}

func (r *Runner) refreshSeats(ctx context.Context) error {
	who, info := r.accounts()
	if len(who) == 0 {
		r.st.Set(func(v *View) { v.SeatInfo = nil; v.MasterGas = "" })
		return nil
	}
	codes := make([]*hexutil.Bytes, len(who))
	balances := make([]*hexutil.Big, len(who))
	for start := 0; start < len(who); start += 40 {
		end := min(start+40, len(who))
		err := r.chain.retry(ctx, func(ctx context.Context, cl *ethclient.Client) error {
			reqs := make([]rpc.BatchElem, 0, (end-start)*2)
			for i := start; i < end; i++ {
				codes[i], balances[i] = nil, nil
				reqs = append(reqs,
					rpc.BatchElem{Method: "eth_getCode", Args: []any{who[i], "latest"}, Result: &codes[i]},
					rpc.BatchElem{Method: "eth_getBalance", Args: []any{who[i], "latest"}, Result: &balances[i]})
			}
			if err := cl.Client().BatchCallContext(ctx, reqs); err != nil {
				return err
			}
			for _, req := range reqs {
				if req.Error != nil {
					return req.Error
				}
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("读取委托状态 / gas 余额失败：%w", err)
		}
	}
	masterCalls := make([][]byte, len(who))
	sectCalls := make([][]byte, len(who))
	for i, a := range who {
		masterCalls[i], _ = registryABI.Pack("masterOf", a)
		sectCalls[i], _ = registryABI.Pack("sectOf", a)
	}
	mOut, mErr := r.chain.CallBatch(ctx, Mainnet.Registry, masterCalls)
	sOut, sErr := r.chain.CallBatch(ctx, Mainnet.Registry, sectCalls)

	sources := r.sourceLabels()
	rows := make([]SeatInfo, len(who))
	masterGas := ""
	for i, a := range who {
		m := info[a]
		row := SeatInfo{Address: a.Hex(), Source: accountSource(m, sources[a]), Sect: -1, Read: true}
		if codes[i] != nil {
			code := *codes[i]
			if len(code) == 23 && code[0] == 0xef && code[1] == 0x01 && code[2] == 0x00 {
				row.DelegatedTo = common.BytesToAddress(code[3:]).Hex()
			}
		}
		bal := new(big.Int)
		if balances[i] != nil {
			bal = balances[i].ToInt()
		}
		row.Gas = fmtUnits(bal)
		if m.Kind == "master" {
			masterGas = row.Gas
		}
		if mErr[i] == nil {
			if v, err := registryABI.Unpack("masterOf", mOut[i]); err == nil {
				if up := v[0].(common.Address); up != (common.Address{}) {
					row.Bound, row.Master = true, up.Hex()
				}
			}
		} else {
			row.Read = false
		}
		if row.Bound && sErr[i] == nil {
			if v, err := registryABI.Unpack("sectOf", sOut[i]); err == nil {
				row.Sect = int(v[0].(uint8))
			}
		}
		rows[i] = row
	}
	r.st.Set(func(v *View) {
		v.SeatInfo = rows
		v.MasterGas = masterGas
		v.SeatsUpdated = panelTime(time.Now())
	})
	return nil
}
