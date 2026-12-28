package main

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/rpc"
)

type Chain struct {
	confirmed        uint64 // Guarded by mu.
	book             *claimBook
	state            *State
	local            func(common.Address) bool
	authorizedSender func(common.Address) bool
	mu               sync.Mutex
	dialMu           sync.Mutex
	sendMu           sync.Mutex
	journalPath      string
	rpcs             []string
	singleRPC        bool // Filtering unhealthy RPCs must not lower the replay quorum.
	cur              int
	c                *ethclient.Client
	chainID          int64
	gasPrice         *big.Int
	peers            map[int]*ethclient.Client
}

const (
	defaultGasPrice = 12_000_000_000
	txWait          = 3 * time.Minute
	maxTxGas        = 16_000_000
	anubisGasCap    = 1 << 24
)

var errTxTooLarge = errors.New("单笔交易所需 Gas 超过当前可用上限（程序最多 1600 万）")

func txGasLimit(block uint64) uint64 { return min(block, maxTxGas) }

func NewChain(rpcs []string, chainID int64) *Chain {
	return &Chain{rpcs: rpcs, singleRPC: len(rpcs) == 1, chainID: chainID, gasPrice: big.NewInt(defaultGasPrice)}
}

func probeRPC(ctx context.Context, endpoint string, chainID int64) (uint64, string) {
	cl, err := rpc.DialContext(ctx, endpoint)
	if err != nil {
		return 0, "连接失败"
	}
	defer cl.Close()
	var id, height hexutil.Uint64
	req := []rpc.BatchElem{
		{Method: "eth_chainId", Result: &id},
		{Method: "eth_blockNumber", Result: &height},
	}
	if err := cl.BatchCallContext(ctx, req); err != nil {
		if ctx.Err() != nil {
			return 0, "检查超时"
		}
		return 0, "请求失败"
	}
	if req[0].Error != nil || uint64(id) != uint64(chainID) {
		return 0, "链 ID 校验失败"
	}
	if req[1].Error != nil || height == 0 {
		return 0, "区块高度无效"
	}
	return uint64(height), ""
}

// Filter before starting any workers. Reads and broadcasts share this list.
func (c *Chain) checkStartupRPCs(ctx context.Context, report func(string, string)) error {
	const maxLag = 5
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	type probe struct {
		endpoint, reason string
		height           uint64
	}
	var nodes []*probe
	var wg sync.WaitGroup
	seen := make(map[string]bool)
	for _, endpoint := range c.rpcs {
		if seen[endpoint] {
			continue
		}
		seen[endpoint] = true
		n := &probe{endpoint: endpoint}
		nodes = append(nodes, n)
		wg.Go(func() { n.height, n.reason = probeRPC(ctx, endpoint, c.chainID) })
	}
	wg.Wait()

	var heights []uint64
	for _, n := range nodes {
		if n.reason == "" {
			heights = append(heights, n.height)
		}
	}
	slices.Sort(heights)
	var tip uint64
	if count := len(heights); count > 0 {
		tip = heights[count-1]
		// Ignore an isolated high reading when two other heads agree.
		if count >= 3 && tip-heights[count-2] > maxLag && heights[count-2]-heights[count-3] <= maxLag {
			tip = heights[count-2]
		}
	}
	var active []string
	for _, n := range nodes {
		switch {
		case n.reason != "":
		case n.height > tip:
			n.reason = fmt.Sprintf("高度 %d 异常领先参考高度 %d", n.height, tip)
		case tip-n.height > maxLag:
			n.reason = fmt.Sprintf("高度 %d，落后 %d 个区块", n.height, tip-n.height)
		default:
			active = append(active, n.endpoint)
			continue
		}
		name := "自定义 RPC"
		if slices.Contains(defaultRPCs, n.endpoint) {
			name = strings.TrimSuffix(strings.TrimPrefix(n.endpoint, "https://"), ".anubispace.org")
		}
		report("warn", fmt.Sprintf("本次停用 %s · %s", name, n.reason))
	}
	c.rpcs = active
	if len(active) == 0 {
		return errors.New("没有可用的 RPC，请检查网络或节点配置后重新启动")
	}
	report("ok", fmt.Sprintf("RPC 检查完成 · 启用 %d/%d · 参考高度 %d", len(active), len(nodes), tip))
	return nil
}

func (c *Chain) SetGasPrice(wei *big.Int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gasPrice = new(big.Int).Set(wei)
}

func (c *Chain) GasPrice() *big.Int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return new(big.Int).Set(c.gasPrice)
}

func (c *Chain) Dial(ctx context.Context) error {
	c.dialMu.Lock()
	defer c.dialMu.Unlock()
	if c.client() != nil {
		return nil
	}
	c.mu.Lock()
	start := c.cur
	c.mu.Unlock()
	var reason string
	for offset := range c.rpcs {
		i := (start + offset) % len(c.rpcs)
		attemptCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		cl, err := ethclient.DialContext(attemptCtx, c.rpcs[i])
		if err != nil {
			reason = "节点地址或连接异常"
			cancel()
			continue
		}
		id, err := cl.ChainID(attemptCtx)
		cancel()
		if err != nil {
			reason = "无法读取链 ID，请检查网络和节点权限"
			if display, ok := safeRPCError(err).(*rpcDisplayError); ok {
				reason = display.Error()
			}
			cl.Close()
			continue
		}
		if id.Cmp(big.NewInt(c.chainID)) != 0 {
			reason = fmt.Sprintf("错误的链 ID %s", id)
			cl.Close()
			continue
		}
		c.mu.Lock()
		c.c, c.cur = cl, i
		c.mu.Unlock()
		return nil
	}
	return fmt.Errorf("请检查 RPC 节点：%s", reason)
}

func (c *Chain) client() *ethclient.Client {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.c
}

func (c *Chain) retry(ctx context.Context, fn func(context.Context, *ethclient.Client) error) error {
	var last error = fmt.Errorf("未取得可用节点")
	for attempt := 0; attempt < len(c.rpcs)*2; attempt++ {
		cl := c.client()
		if cl == nil {
			if err := c.Dial(ctx); err != nil {
				return err
			}
			cl = c.client()
			if cl == nil {
				continue
			}
		}
		attemptCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := fn(attemptCtx, cl)
		cancel()
		if err == nil {
			return nil
		} else {
			last = safeRPCError(err)
			if isRevert(last) {
				return last
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		c.mu.Lock()
		if c.c == cl {
			c.c.Close()
			c.c = nil
			c.cur = (c.cur + 1) % len(c.rpcs)
		}
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return last
}

func (c *Chain) batchGasCeiling(ctx context.Context) (uint64, error) {
	var limit uint64
	err := c.retry(ctx, func(ctx context.Context, cl *ethclient.Client) error {
		var head struct {
			GasLimit hexutil.Uint64 `json:"gasLimit"`
		}
		if err := cl.Client().CallContext(ctx, &head, "eth_getBlockByNumber", "latest", false); err != nil {
			return err
		}
		if head.GasLimit == 0 {
			return fmt.Errorf("未读到区块 Gas 上限")
		}
		limit = txGasLimit(uint64(head.GasLimit))
		return nil
	})
	return limit, err
}

func (c *Chain) BlockNumber(ctx context.Context) (uint64, error) {
	var n uint64
	err := c.retry(ctx, func(ctx context.Context, cl *ethclient.Client) error {
		v, err := cl.BlockNumber(ctx)
		n = v
		return err
	})
	return n, err
}

func (c *Chain) CodeAt(ctx context.Context, a common.Address) ([]byte, error) {
	return c.codeAtBlock(ctx, a, nil)
}

func (c *Chain) codeAtBlock(ctx context.Context, a common.Address, block *big.Int) ([]byte, error) {
	var out []byte
	err := c.retry(ctx, func(ctx context.Context, cl *ethclient.Client) error {
		v, err := cl.CodeAt(ctx, a, block)
		out = v
		return err
	})
	return out, err
}

func (c *Chain) Balance(ctx context.Context, a common.Address) (*big.Int, error) {
	var out *big.Int
	err := c.retry(ctx, func(ctx context.Context, cl *ethclient.Client) error {
		v, err := cl.BalanceAt(ctx, a, nil)
		out = v
		return err
	})
	return out, err
}

func (c *Chain) CallBatch(ctx context.Context, to common.Address, datas [][]byte) ([][]byte, []error) {
	return c.CallBatchAt(ctx, to, datas, "latest")
}

func (c *Chain) CallBatchAt(ctx context.Context, to common.Address, datas [][]byte, block string) ([][]byte, []error) {
	return c.callBatchFrom(ctx, to, datas, nil, block)
}

func (c *Chain) callBatchFrom(ctx context.Context, to common.Address, datas [][]byte, from []common.Address, block string) ([][]byte, []error) {
	out := make([][]byte, len(datas))
	errs := make([]error, len(datas))
	if from != nil && len(from) != len(datas) {
		for i := range errs {
			errs[i] = fmt.Errorf("调用地址数量不匹配")
		}
		return out, errs
	}
	if len(datas) > 80 {
		for start := 0; start < len(datas); start += 80 {
			end := min(start+80, len(datas))
			var senders []common.Address
			if from != nil {
				senders = from[start:end]
			}
			values, failures := c.callBatchFrom(ctx, to, datas[start:end], senders, block)
			copy(out[start:end], values)
			copy(errs[start:end], failures)
		}
		return out, errs
	}
	if len(datas) == 0 {
		return out, errs
	}
	reqs := make([]rpc.BatchElem, len(datas))
	results := make([]hexutil.Bytes, len(datas))
	for i, d := range datas {
		call := map[string]any{"to": to, "data": hexutil.Bytes(d)}
		if from != nil {
			call["from"] = from[i]
		}
		reqs[i] = rpc.BatchElem{
			Method: "eth_call",
			Args:   []any{call, block},
			Result: &results[i],
		}
	}
	err := c.retry(ctx, func(ctx context.Context, cl *ethclient.Client) error {
		return cl.Client().BatchCallContext(ctx, reqs)
	})
	if err != nil {
		for i := range errs {
			errs[i] = err
		}
		return out, errs
	}
	for i := range reqs {
		if reqs[i].Error != nil {
			errs[i] = safeRPCError(reqs[i].Error)
			continue
		}
		out[i] = results[i]
	}
	return out, errs
}

func (c *Chain) Call(ctx context.Context, to common.Address, data []byte) ([]byte, error) {
	var out []byte
	err := c.retry(ctx, func(ctx context.Context, cl *ethclient.Client) error {
		v, err := cl.CallContract(ctx, ethereum.CallMsg{To: &to, Data: data}, nil)
		out = v
		return err
	})
	return out, err
}

func (c *Chain) Send(ctx context.Context, tx *types.Transaction) error {
	_, err := c.sendTransaction(ctx, func() (*types.Transaction, error) { return tx, nil })
	return err
}

// Serialize signing, journaling and broadcast. Release the lock before waiting for a receipt.
func (c *Chain) sendTransaction(ctx context.Context, prepare func() (*types.Transaction, error)) (*types.Transaction, error) {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	release, err := c.lockJournal()
	if err != nil {
		return nil, err
	}
	defer release()
	if err := c.checkPending(ctx); err != nil {
		return nil, err
	}
	tx, err := prepare()
	if err != nil {
		return nil, err
	}
	if tx.Gas() > maxTxGas {
		return nil, errTxTooLarge
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := c.writeJournal(tx); err != nil {
		return nil, err
	}
	if err := c.broadcastAll(ctx, tx); err != nil {
		return nil, fmt.Errorf("广播结果未确认，请核查在途交易：%w", err)
	}
	return tx, nil
}

func (c *Chain) peer(ctx context.Context, i int) (*ethclient.Client, error) {
	c.mu.Lock()
	cl := c.peers[i]
	c.mu.Unlock()
	if cl != nil {
		return cl, nil
	}
	dctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cl, err := ethclient.DialContext(dctx, c.rpcs[i])
	if err != nil {
		return nil, err
	}
	id, err := cl.ChainID(dctx)
	if err != nil || id.Cmp(big.NewInt(c.chainID)) != 0 {
		cl.Close()
		return nil, fmt.Errorf("广播节点链 ID 核验失败")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.peers == nil {
		c.peers = map[int]*ethclient.Client{}
	}
	if old := c.peers[i]; old != nil {
		cl.Close()
		return old, nil
	}
	c.peers[i] = cl
	return cl, nil
}

func (c *Chain) dropPeer(i int, cl *ethclient.Client) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.peers[i] == cl {
		delete(c.peers, i)
		cl.Close()
	}
}

func (c *Chain) eachPeer(ctx context.Context, fn func(context.Context, *ethclient.Client) error) []error {
	errs := make([]error, len(c.rpcs))
	var wg sync.WaitGroup
	for i := range c.rpcs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			cl, err := c.peer(ctx, i)
			if err != nil {
				errs[i] = safeRPCError(err)
				return
			}
			actx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			errs[i] = safeRPCError(fn(actx, cl))
			if errs[i] != nil && !isRevert(errs[i]) && !rejectedByNode(errs[i]) {
				c.dropPeer(i, cl)
			}
		}(i)
	}
	wg.Wait()
	return errs
}

func (c *Chain) broadcastAll(ctx context.Context, tx *types.Transaction) error {
	// Broadcast the same signed bytes and return on first acceptance.
	bctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	results := make(chan error, len(c.rpcs))
	for i := range c.rpcs {
		go func() {
			cl, err := c.peer(bctx, i)
			if err != nil {
				results <- safeRPCError(err)
				return
			}
			err = safeRPCError(cl.SendTransaction(bctx, tx))
			if err != nil && alreadyInFlight(err) {
				err = nil
			}
			if err != nil && bctx.Err() == nil && !rejectedByNode(err) {
				c.dropPeer(i, cl)
			}
			results <- err
		}()
	}
	var first error
	for range c.rpcs {
		err := <-results
		if err == nil {
			return nil
		}
		if first == nil || rejectedByNode(err) {
			first = err
		}
	}
	if first == nil {
		return fmt.Errorf("未配置广播节点")
	}
	return first
}

func rejectedByNode(err error) bool {
	m := err.Error()
	for _, k := range []string{"nonce", "underpriced", "insufficient funds", "gas limit", "intrinsic gas", "exceeds", "invalid"} {
		if containsFold(m, k) {
			return true
		}
	}
	return false
}

func (c *Chain) latestNonce(ctx context.Context, a common.Address) (uint64, error) {
	var n uint64
	err := c.retry(ctx, func(ctx context.Context, cl *ethclient.Client) error {
		v, err := cl.NonceAt(ctx, a, nil)
		n = v
		return err
	})
	return n, err
}

func (c *Chain) NextNonce(ctx context.Context, a common.Address) (uint64, error) {
	n, err := c.latestNonce(ctx, a)
	if err != nil {
		return 0, err
	}
	if p, _ := c.pending(); p != nil && p.From == a && p.Resolved && (p.Outcome == "confirmed" || p.Outcome == "reverted") && p.Nonce+1 > n {
		n = p.Nonce + 1
	}
	return n, nil
}

func (c *Chain) SendCall(ctx context.Context, from *Seat, to common.Address, data []byte, gas uint64) (*types.Receipt, error) {
	if gas == 0 {
		var estimated uint64
		var head *types.Header
		err := c.retry(ctx, func(ctx context.Context, cl *ethclient.Client) error {
			var err error
			head, err = cl.HeaderByNumber(ctx, nil)
			if err != nil {
				return err
			}
			estimated, err = cl.EstimateGas(ctx, ethereum.CallMsg{From: from.Address, To: &to, Data: data, GasPrice: c.GasPrice()})
			return err
		})
		if err != nil {
			return nil, fmt.Errorf("整批交易预估失败，未广播：%w", explainCallError(err))
		}
		limit := txGasLimit(head.GasLimit)
		if estimated > limit {
			return nil, fmt.Errorf("整批交易预估失败，未广播：%w", errTxTooLarge)
		}
		gas = min(estimated+estimated/5, limit)
	}
	if gas > maxTxGas {
		return nil, errTxTooLarge
	}
	signed, err := c.sendTransaction(ctx, func() (*types.Transaction, error) {
		nonce, err := c.NextNonce(ctx, from.Address)
		if err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		tx := types.NewTx(&types.LegacyTx{Nonce: nonce, To: &to, Gas: gas, GasPrice: c.GasPrice(), Data: data})
		return from.signTx(tx, types.NewEIP155Signer(big.NewInt(c.chainID)))
	})
	if err != nil {
		return nil, err
	}
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), txWait)
	defer cancel()
	return c.waitTx(wctx, signed)
}

func (c *Chain) waitTx(ctx context.Context, tx *types.Transaction) (*types.Receipt, error) {
	type result struct {
		rec *types.Receipt
		err error
	}
	done := make(chan result, 1)
	wctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		rec, err := c.WaitReceipt(wctx, tx.Hash())
		done <- result{rec, err}
	}()
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	missing := 0
	for {
		select {
		case r := <-done:
			return r.rec, r.err
		case <-ticker.C:
			known := false
			for _, err := range c.eachPeer(wctx, func(ctx context.Context, cl *ethclient.Client) error {
				_, _, err := cl.TransactionByHash(ctx, tx.Hash())
				return err
			}) {
				known = known || err == nil
			}
			if known {
				missing = 0
				continue
			}
			if missing++; missing > 3 {
				cancel()
				<-done
				return nil, fmt.Errorf("交易 %s 已被节点丢弃，未上链", tx.Hash().Hex())
			}
			c.broadcastAll(wctx, tx)
		}
	}
}

func (c *Chain) WaitReceipt(ctx context.Context, h common.Hash) (*types.Receipt, error) {
	return c.waitReceipt(ctx, h, nil)
}

func verifyReceipt(rec *types.Receipt, hash common.Hash, deployment *common.Address) error {
	if rec == nil || rec.TxHash != hash || rec.Status > types.ReceiptStatusSuccessful ||
		rec.BlockNumber == nil || !rec.BlockNumber.IsUint64() || rec.BlockHash == (common.Hash{}) {
		return fmt.Errorf("交易 %s 的回执不匹配或缺少区块信息，已停止并保留在途记录", hash)
	}
	if deployment != nil && rec.Status == types.ReceiptStatusSuccessful &&
		(*deployment == (common.Address{}) || rec.ContractAddress != *deployment) {
		return fmt.Errorf("部署回执地址与本地计算的 %s 不一致，已停止。请更换可信 RPC 后核查交易 %s", deployment.Hex(), hash)
	}
	return nil
}

func (c *Chain) waitReceipt(ctx context.Context, h common.Hash, deployment *common.Address) (*types.Receipt, error) {
	delay := 100 * time.Millisecond
	deadline := time.Now().Add(txWait)
	for {
		var rec *types.Receipt
		err := c.retry(ctx, func(ctx context.Context, cl *ethclient.Client) error {
			r, err := cl.TransactionReceipt(ctx, h)
			if err == ethereum.NotFound {
				return nil
			}
			if err != nil {
				return err
			}
			rec = r
			return nil
		})
		if err == nil && rec != nil {
			return c.acceptReceipt(ctx, h, deployment, rec)
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("等回执超时（%s），交易可能还在队列里：%s", txWait, h.Hex())
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
			delay = min(delay*2, 400*time.Millisecond)
		}
	}
}

func (c *Chain) acceptReceipt(ctx context.Context, h common.Hash, deployment *common.Address, rec *types.Receipt) (*types.Receipt, error) {
	if err := verifyReceipt(rec, h, deployment); err != nil {
		return nil, err
	}
	outcome := "confirmed"
	if rec.Status == 0 {
		outcome = "reverted"
	}
	c.mu.Lock()
	c.confirmed = max(c.confirmed, rec.BlockNumber.Uint64())
	c.mu.Unlock()
	if err := c.recordClaims(ctx, rec); err != nil {
		return rec, err
	}
	if err := c.resolvePending(h, outcome); err != nil {
		return rec, fmt.Errorf("交易已上链，但保存回执状态失败：%w", err)
	}
	return rec, nil
}

func isRevert(err error) bool {
	m := err.Error()
	for _, k := range []string{
		"execution reverted", "revert", "gas required exceeds",
		"insufficient funds", "nonce too low", "already known",
		"invalid opcode", "out of gas",
	} {
		if containsFold(m, k) {
			return true
		}
	}
	return false
}

func alreadyInFlight(err error) bool {
	m := err.Error()
	for _, k := range []string{"already known", "already imported", "known transaction"} {
		if containsFold(m, k) {
			return true
		}
	}
	return false
}

func containsFold(s, sub string) bool {
	return sub != "" && strings.Contains(strings.ToLower(s), strings.ToLower(sub))
}
