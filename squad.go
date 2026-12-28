package main

import (
	"bytes"
	"context"
	"fmt"
	"math/big"
	"strings"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
)

var squadABIParsed = func() abi.ABI {
	a, err := abi.JSON(strings.NewReader(squadABI))
	if err != nil {
		panic(err)
	}
	return a
}()

// Keep these bits in sync with Squad.sol.
const (
	claimArena   = 1
	claimMining  = 2
	claimLineage = 4
	claimStipend = 8
	claimSect    = 16
	sweepFT      = 32
	claimDaily   = claimMining | claimLineage | claimStipend | claimSect
	claimAll     = claimArena | claimDaily
)

const (
	gasDeploy    = 6_000_000
	claimReserve = 190_000
)

type Squad struct {
	chain  *Chain
	impl   common.Address
	master common.Address
	abi    abi.ABI
}

type Config struct {
	Arena    common.Address `json:"arena"`
	Token    common.Address `json:"token"`
	GasToken common.Address `json:"gasToken"`
	Registry common.Address `json:"registry"`
	Master   common.Address `json:"master"`
	Impl     common.Address `json:"impl"`
}

type pulseRaw struct {
	Wallet           *big.Int
	Rewards          *big.Int
	Lineage          *big.Int
	LineagePending   *big.Int
	Sect             *big.Int
	Gas              *big.Int
	Stamina          *big.Int
	GamesToday       *big.Int
	Banners          *big.Int
	ActiveBanners    *big.Int
	SectId           uint8
	Master           common.Address
	InQueue          bool
	Delegated        bool
	Claimed          *big.Int
	StipendCandidate bool
	DelegatedTo      common.Address
	Member           bool
}

type Overview struct {
	ChainTime       uint64 `json:"chainTime"`
	GameID          uint64 `json:"gameId"`
	OldestUnsettled uint64 `json:"oldestUnsettled"`
	Waiting         uint64 `json:"waiting"`
	Day             uint64 `json:"day"`
	Fee             string `json:"fee"`
	MasterFT        string `json:"masterFT"`
	MasterGas       string `json:"masterGas"`

	WinFace      *big.Int `json:"-"`
	FeeWei       *big.Int `json:"-"`
	MasterFTWei  *big.Int `json:"-"`
	MasterGasWei *big.Int `json:"-"`
}

func NewSquad(c *Chain, impl, master common.Address) *Squad {
	return &Squad{chain: c, impl: impl, master: master, abi: squadABIParsed}
}

func (s *Squad) viewBatch(ctx context.Context, to common.Address, inputs [][]byte, block string) ([][]byte, []error) {
	from := make([]common.Address, len(inputs))
	for i := range from {
		from[i] = s.master
	}
	return s.chain.callBatchFrom(ctx, to, inputs, from, block)
}

func (s *Squad) callAt(ctx context.Context, to common.Address, method string, args ...any) ([]any, error) {
	in, err := s.abi.Pack(method, args...)
	if err != nil {
		return nil, fmt.Errorf("%s 编码失败: %w", method, err)
	}
	raw, errs := s.viewBatch(ctx, to, [][]byte{in}, "latest")
	if errs[0] != nil {
		return nil, fmt.Errorf("%s 调用失败: %w", method, errs[0])
	}
	vals, err := s.abi.Unpack(method, raw[0])
	if err != nil {
		return nil, fmt.Errorf("%s 解码失败: %w", method, err)
	}
	return vals, nil
}

var errOldSquad = fmt.Errorf("这是旧版本程序部署的合约，与当前程序不一致：请在「设置 → 合约」点「部署新合约」，再委托参赛账号并加入新名册，原拜师关系和余额保留")

func (s *Squad) Config(ctx context.Context) (*Config, error) {
	v, err := s.callAt(ctx, s.impl, "config")
	if err != nil {
		return nil, errOldSquad
	}
	if len(v) != 6 {
		return nil, errOldSquad
	}
	get := func(i int) common.Address { a, _ := v[i].(common.Address); return a }
	return &Config{Arena: get(0), Token: get(1), GasToken: get(2), Registry: get(3), Master: get(4), Impl: get(5)}, nil
}

func (s *Squad) Overview(ctx context.Context) (*Overview, error) {
	v, err := s.callAt(ctx, s.impl, "overview")
	if err != nil {
		return nil, err
	}
	return parseOverview(v), nil
}
func parseOverview(v []any) *Overview {
	b := func(i int) *big.Int {
		if x, ok := v[i].(*big.Int); ok {
			return x
		}
		return new(big.Int)
	}
	return &Overview{
		WinFace: b(8), ChainTime: b(7).Uint64(), GameID: b(0).Uint64(), OldestUnsettled: b(1).Uint64(), Waiting: b(2).Uint64(), Day: b(4).Uint64(),
		Fee: fmtUnits(b(3)), MasterFT: fmtUnits(b(5)), MasterGas: fmtUnits(b(6)),
		FeeWei: b(3), MasterFTWei: b(5), MasterGasWei: b(6),
	}
}

func copyABI(in any, out any) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("%v", r)
		}
	}()
	abi.ConvertType(in, out)
	return nil
}

func (s *Squad) Simulate(ctx context.Context, method string, args ...any) ([]any, error) {
	return s.simulateGas(ctx, maxTxGas, method, args...)
}

func (s *Squad) simulateGas(ctx context.Context, gas uint64, method string, args ...any) ([]any, error) {
	return s.simulateAt(ctx, false, gas, method, args...)
}

func (s *Squad) simulateAt(ctx context.Context, pending bool, gas uint64, method string, args ...any) ([]any, error) {
	in, err := s.abi.Pack(method, args...)
	if err != nil {
		return nil, err
	}
	var out []byte
	err = s.chain.retry(ctx, func(ctx context.Context, cl *ethclient.Client) error {
		var err error
		msg := ethereum.CallMsg{From: s.master, To: &s.master, Data: in, Gas: gas}
		if pending {
			out, err = cl.PendingCallContract(ctx, msg)
		} else {
			out, err = cl.CallContract(ctx, msg, nil)
		}
		return err
	})
	if err != nil {
		return nil, explainCallError(err)
	}
	return s.abi.Unpack(method, out)
}

func (s *Squad) Send(ctx context.Context, master *Seat, method string, args ...any) (*types.Receipt, error) {
	if master == nil || master.Address != s.master || master.Kind != "master" {
		return nil, fmt.Errorf("签名账号与合约主号不一致")
	}
	if err := s.requireDelegated(ctx, master.Address); err != nil {
		return nil, err
	}
	in, err := s.abi.Pack(method, args...)
	if err != nil {
		return nil, fmt.Errorf("%s 编码失败: %w", method, err)
	}
	if _, err := s.Simulate(ctx, method, args...); err != nil {
		return nil, fmt.Errorf("模拟失败，未广播：%w", err)
	}
	rec, err := s.chain.SendCall(ctx, master, s.master, in, maxTxGas)
	if err != nil {
		return nil, err
	}
	if rec.Status == 0 {
		return rec, fmt.Errorf("%s 被链上回滚（交易 %s）", method, rec.TxHash.Hex())
	}
	return rec, nil
}

func (s *Squad) requireDelegated(ctx context.Context, who common.Address) error {
	code, err := s.chain.CodeAt(ctx, who)
	if err != nil {
		return err
	}
	if bytes.Equal(code, delegationCode(s.impl)) {
		return nil
	}
	if len(code) == 0 {
		return fmt.Errorf("主号 %s 还没委托到合约，先做「委托」", short(who))
	}
	return fmt.Errorf("主号 %s 委托到了别的合约（%x）", short(who), code)
}

func DeploySquad(ctx context.Context, c *Chain, master *Seat) (common.Address, error) {
	args, err := squadABIParsed.Pack("", Mainnet.Arena, Mainnet.GasToken, master.Address)
	if err != nil {
		return common.Address{}, fmt.Errorf("构造参数编码失败: %w", err)
	}
	code, err := hexutil.Decode(squadBytecode)
	if err != nil {
		return common.Address{}, err
	}
	nonce, err := c.NextNonce(ctx, master.Address)
	if err != nil {
		return common.Address{}, err
	}
	tx := types.NewTx(&types.LegacyTx{Nonce: nonce, Value: big.NewInt(0), Gas: gasDeploy, GasPrice: c.GasPrice(), Data: append(code, args...)})
	signed, err := master.signTx(tx, types.NewEIP155Signer(big.NewInt(c.chainID)))
	if err != nil {
		return common.Address{}, err
	}
	expected := crypto.CreateAddress(master.Address, signed.Nonce())
	if err := c.Send(ctx, signed); err != nil {
		return common.Address{}, err
	}
	rec, err := c.waitReceipt(ctx, signed.Hash(), &expected)
	if err != nil {
		return common.Address{}, err
	}
	if rec.Status != types.ReceiptStatusSuccessful {
		return common.Address{}, fmt.Errorf("部署交易失败：%s", signed.Hash().Hex())
	}
	return expected, nil
}

func verifySquadCode(ctx context.Context, s *Squad, code []byte, cfg *Config, master common.Address) error {
	if cfg.Arena != Mainnet.Arena || cfg.Token != Mainnet.Token || cfg.Registry != Mainnet.Registry || cfg.GasToken != Mainnet.GasToken {
		return fmt.Errorf("合约绑定的不是凌烟阁决主网合约")
	}
	if cfg.Master != master || cfg.Impl != s.impl {
		return fmt.Errorf("合约的主号是 %s，与当前主号 %s 不一致", short(cfg.Master), short(master))
	}
	want, err := s.expectedRuntime()
	if err != nil {
		return err
	}
	if !bytes.Equal(want, code) {
		return errOldSquad
	}
	return nil
}

func (s *Squad) expectedRuntime() ([]byte, error) {
	want, err := hexutil.Decode(squadRuntime)
	if err != nil {
		return nil, err
	}
	// Resolve immutable values from local configuration.
	addresses := map[string]common.Address{
		"ARENA": Mainnet.Arena, "GAS_TOKEN": Mainnet.GasToken, "TOKEN": Mainnet.Token,
		"REGISTRY": Mainnet.Registry, "REWARD": Mainnet.Reward, "BANNER": Mainnet.Banner,
		"SECT": Mainnet.Sect, "LINEAGE": Mainnet.Lineage, "STIPEND": Mainnet.Stipend,
		"IMPL": s.impl, "MASTER": s.master,
	}
	values := map[string][]byte{"DELEGATION_CODEHASH": crypto.Keccak256(delegationCode(s.impl))}
	for name, a := range addresses {
		values[name] = common.LeftPadBytes(a.Bytes(), 32)
	}
	for name, offsets := range squadImmutables {
		if len(values[name]) != 32 {
			return nil, errOldSquad
		}
		for _, off := range offsets {
			copy(want[off:off+32], values[name])
		}
	}
	return want, nil
}

var oneToken = new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil)

func fmtUnits(v *big.Int) string {
	if v == nil {
		return "0"
	}
	neg := v.Sign() < 0
	a := new(big.Int).Abs(v)
	q, m := new(big.Int).QuoRem(a, oneToken, new(big.Int))
	out := q.String()
	if m.Sign() != 0 {
		frac := fmt.Sprintf("%018s", m.String())
		if frac = strings.TrimRight(frac[:4], "0"); frac != "" {
			out += "." + frac
		}
	}
	if neg {
		out = "-" + out
	}
	return out
}

func chunkAddresses(list []common.Address, size int) [][]common.Address {
	var out [][]common.Address
	for start := 0; start < len(list); start += size {
		out = append(out, list[start:min(start+size, len(list))])
	}
	return out
}
