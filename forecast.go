package main

import (
	"context"
	"fmt"
	"math/big"
	"net/http"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
)

type flagAge struct {
	Remaining int `json:"remaining"`
	Win       int `json:"win"`
	Lose      int `json:"lose"`
}

func flagAges(c *Chain, ctx context.Context, row *Row, block uint64, busy func() bool) ([]flagAge, error) {
	var counts [61]flagAge
	if row.Banners > 100000 {
		return nil, fmt.Errorf("旗量过大，请使用手动测算")
	}
	winFace := new(big.Int).Mul(oneToken, big.NewInt(180))
	loseFace := new(big.Int).Mul(oneToken, big.NewInt(90))
	for pos := uint64(0); pos < row.Banners; {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if busy() {
			return nil, fmt.Errorf("当前有任务，暂停读取旗龄")
		}
		var data [][]byte
		for j := 0; j < 16 && pos+uint64(j)*flagPage < row.Banners; j++ {
			d, err := flagsABI.Pack("bannerProgress", row.Who, new(big.Int).SetUint64(pos+uint64(j)*flagPage), big.NewInt(flagPage))
			if err != nil {
				return nil, err
			}
			data = append(data, d)
		}
		raw, errs := c.CallBatchAt(ctx, Mainnet.Banner, data, hexutil.EncodeUint64(block))
		for i, b := range raw {
			if errs[i] != nil {
				return nil, fmt.Errorf("旗龄读取失败，请稍后重试")
			}
			v, err := flagsABI.Unpack("bannerProgress", b)
			var rows []flagRow
			if err != nil || len(v) != 2 || !v[0].(*big.Int).IsUint64() || v[0].(*big.Int).Uint64() != row.Banners ||
				copyABI(v[1], &rows) != nil || uint64(len(rows)) != min(flagPage, row.Banners-pos) {
				return nil, fmt.Errorf("旗龄与区块快照不一致，请刷新后重试")
			}
			for _, f := range rows {
				if f.ReleaseDays.Cmp(big.NewInt(60)) != 0 || f.ActiveDays.Cmp(f.ReleaseDays) > 0 ||
					f.FullyReleased != (f.ActiveDays.Cmp(f.ReleaseDays) == 0) {
					return nil, fmt.Errorf("旗释放规则不匹配")
				}
				if f.FullyReleased {
					continue
				}
				k := 60 - int(f.ActiveDays.Uint64())
				counts[k].Remaining = k
				switch {
				case f.MiningRights.Cmp(winFace) == 0:
					counts[k].Win++
				case f.MiningRights.Cmp(loseFace) == 0:
					counts[k].Lose++
				default:
					return nil, fmt.Errorf("旗面额不匹配")
				}
			}
			pos += uint64(len(rows))
		}
	}
	out := make([]flagAge, 0)
	for _, g := range counts {
		if g.Remaining > 0 {
			out = append(out, g)
		}
	}
	return out, nil
}

func (s *Server) handleFlagAges(w http.ResponseWriter, req *http.Request) {
	address := req.URL.Query().Get("who")
	if !common.IsHexAddress(address) {
		s.fail(w, 400, fmt.Errorf("账号无效"))
		return
	}
	a := common.HexToAddress(address)
	v := s.st.Snapshot()
	var row *Row
	for _, r := range v.Rows {
		if r.Who == a {
			row = r
			break
		}
	}
	if row == nil || v.Block == 0 {
		s.fail(w, 400, fmt.Errorf("该账号没有本地快照"))
		return
	}
	if !s.forecastMu.TryLock() {
		s.fail(w, 409, fmt.Errorf("正在读取旗龄，请稍后重试"))
		return
	}
	defer s.forecastMu.Unlock()
	ctx, cancel := context.WithTimeout(req.Context(), 15*time.Second)
	defer cancel()
	groups, err := flagAges(s.chain, ctx, row, v.Block, func() bool { return s.st.Busy() != "" })
	if err != nil {
		s.fail(w, 503, err)
		return
	}
	s.writeJSON(w, 200, map[string]any{"block": v.Block, "profile": groups})
}
