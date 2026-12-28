package main

import (
	"context"
	"fmt"

	"github.com/ethereum/go-ethereum/common"
)

// Sect 0 is valid. Keep each address paired with an explicit sect.
type sectAssignment struct {
	Address string `json:"address"`
	Sect    *uint8 `json:"sect"`
}

type sectPlan struct {
	Mode        string           `json:"mode"`
	Assignments []sectAssignment `json:"assignments"`
}

func (p sectPlan) description() string {
	switch p.Mode {
	case "balanced":
		return "平均分配"
	case "fixed":
		return "统一加入" + sectName(int(*p.Assignments[0].Sect))
	default:
		return "逐号随机"
	}
}

func (r *Runner) validateSectPlan(p sectPlan, mentor common.Address) ([]common.Address, []uint8, error) {
	if mentor == (common.Address{}) || len(p.Assignments) == 0 {
		return nil, nil, fmt.Errorf("请核对师傅地址和待拜师子号")
	}
	if p.Mode != "balanced" && p.Mode != "fixed" && p.Mode != "random" {
		return nil, nil, fmt.Errorf("请选择宗门分配方式")
	}
	_, info := r.accounts()
	who := make([]common.Address, len(p.Assignments))
	sects := make([]uint8, len(who))
	seen := make(map[common.Address]bool, len(who))
	cycle := make([]bool, len(sectNames))
	for i, item := range p.Assignments {
		a, err := parseAddr(item.Address)
		if err != nil || info[a].Kind != "member" || a == mentor || seen[a] {
			return nil, nil, fmt.Errorf("宗门计划第 %d 项须为不重复的本地子号，且不能拜自己为师", i+1)
		}
		if item.Sect == nil || int(*item.Sect) >= len(sectNames) {
			return nil, nil, fmt.Errorf("第 %d 个子号的宗门缺失或无效，请重新选择", i+1)
		}
		seen[a] = true
		who[i], sects[i] = a, *item.Sect
		switch p.Mode {
		case "fixed":
			if sects[i] != sects[0] {
				return nil, nil, fmt.Errorf("指定宗门时所有子号应加入同一宗门")
			}
		case "balanced":
			if i < len(cycle) {
				if cycle[sects[i]] {
					return nil, nil, fmt.Errorf("平均分配的前 %d 个子号不能重复入同一宗门", len(cycle))
				}
				cycle[sects[i]] = true
			} else if sects[i] != sects[i%len(cycle)] {
				return nil, nil, fmt.Errorf("宗门分配顺序不一致，请重新核对")
			}
		}
	}
	return who, sects, nil
}

func (r *Runner) BindSubs(ctx context.Context, plan sectPlan, mentor common.Address) error {
	who, sects, err := r.validateSectPlan(plan, mentor)
	if err != nil {
		return err
	}
	sq, seat, err := r.ready()
	if err != nil {
		return err
	}
	if err := r.Refresh(ctx); err != nil {
		return err
	}
	rows := r.rowsByAddr()
	// Reject stale previews to preserve the exact assignments the user approved.
	checks := make([][]byte, len(who))
	for i, a := range who {
		row := rows[a]
		if row == nil || row.Bound || !row.Delegated {
			return fmt.Errorf("%s 的委托或拜师状态已变化，请刷新后重新确认宗门", a.Hex())
		}
		checks[i], err = registryABI.Pack("canBind", a, sects[i], mentor)
		if err != nil {
			return err
		}
	}
	out, errs := r.chain.CallBatch(ctx, Mainnet.Registry, checks)
	for i, a := range who {
		if errs[i] != nil {
			return fmt.Errorf("检查 %s 能否拜师失败：%w", a.Hex(), errs[i])
		}
		v, err := registryABI.Unpack("canBind", out[i])
		if err != nil {
			return err
		}
		if ok, _ := v[0].(bool); !ok {
			return fmt.Errorf("%s 不能拜 %s 为师，未发送交易：%v", a.Hex(), mentor.Hex(), v[1])
		}
	}
	r.st.Logf("", "子号拜师 · %s · %d 号 · 师傅 %s", plan.description(), len(who), mentor.Hex())
	defer r.forceSeats()
	for start := 0; start < len(who); start += 100 {
		if err := ctx.Err(); err != nil {
			return err
		}
		end := min(start+100, len(who))
		rec, err := sq.Send(ctx, seat, "bindSome", who[start:end], sects[start:end], mentor)
		if err != nil {
			return err
		}
		if !verifiedBindings(rec, who[start:end], sects[start:end], mentor) {
			return fmt.Errorf("拜师回执与计划不符，部分账号可能已绑定，已停止后续批次，请核对 %s", rec.TxHash.Hex())
		}
		r.st.Logf("ok", "拜师 %d/%d 个（Gas %d）", end, len(who), rec.GasUsed)
	}
	r.st.Logf("ok", "子号拜师完成 · %s · %d 个拜 %s 为师", plan.description(), len(who), mentor.Hex())
	return nil
}
