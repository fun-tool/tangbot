package main

import (
	"strings"

	"github.com/ethereum/go-ethereum/accounts/abi"
)

func mustABI(lines ...string) abi.ABI {
	a, err := abi.JSON(strings.NewReader("[" + strings.Join(lines, ",") + "]"))
	if err != nil {
		panic(err)
	}
	return a
}

var registryABI = mustABI(
	`{"type":"event","name":"Bound","inputs":[{"type":"address","name":"apprentice","indexed":true},{"type":"address","name":"master","indexed":true},{"type":"uint8","name":"sect","indexed":false}]}`,
	`{"type":"function","name":"masterOf","stateMutability":"view","inputs":[{"type":"address"}],"outputs":[{"type":"address"}]}`,
	`{"type":"function","name":"sectOf","stateMutability":"view","inputs":[{"type":"address"}],"outputs":[{"type":"uint8"}]}`,
	`{"type":"function","name":"canBind","stateMutability":"view","inputs":[{"type":"address"},{"type":"uint8"},{"type":"address"}],"outputs":[{"type":"bool"},{"type":"string"}]}`,
	`{"type":"function","name":"bind","stateMutability":"nonpayable","inputs":[{"type":"uint8"},{"type":"address"}],"outputs":[]}`,
)

var viewsABI = mustABI(
	`{"type":"function","name":"previewMiningRights","stateMutability":"nonpayable","inputs":[{"type":"address"}],"outputs":[{"type":"uint256"},{"type":"uint8"}]}`,
)

var stipendABI = mustABI(
	`{"type":"function","name":"claimStipend","stateMutability":"nonpayable","inputs":[],"outputs":[{"type":"uint256"}]}`,
)

var sectNames = []string{
	"长孙无忌", "杜如晦", "魏征", "房玄龄", "高士廉", "萧瑀", "虞世南", "刘政会", "唐俭", "张公谨", "李靖", "李勣",
	"李孝恭", "尉迟敬德", "段志玄", "刘弘基", "屈突通", "殷开山", "柴绍", "长孙顺德", "张亮", "侯君集", "程知节", "秦琼",
}

func sectName(i int) string {
	if i < 0 || i >= len(sectNames) {
		return "—"
	}
	return sectNames[i] + "宗"
}
