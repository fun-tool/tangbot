package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rpc"
)

type PendingTransaction struct {
	Raw      hexutil.Bytes  `json:"raw,omitempty"`
	Resolved bool           `json:"resolved"`
	Outcome  string         `json:"outcome,omitempty"`
	ChainID  int64          `json:"chainId"`
	Hash     common.Hash    `json:"hash"`
	From     common.Address `json:"from"`
	Nonce    uint64         `json:"nonce"`
	Created  time.Time      `json:"created"`
}

func (c *Chain) lockJournal() (func(), error) {
	if c.journalPath == "" {
		return func() {}, nil
	}
	return lockVault(c.journalPath)
}

func (c *Chain) writeJournal(tx *types.Transaction) error {
	if c.journalPath == "" {
		return nil
	}
	from, err := types.Sender(types.LatestSignerForChainID(tx.ChainId()), tx)
	if err != nil {
		return err
	}
	if !tx.ChainId().IsInt64() || tx.ChainId().Int64() != c.chainID || c.authorizedSender == nil || !c.authorizedSender(from) {
		return errors.New("交易网络或签名主号不一致，未广播")
	}
	raw, err := tx.MarshalBinary()
	if err != nil {
		return err
	}
	return c.saveJournal(&PendingTransaction{Raw: raw, ChainID: c.chainID, Hash: tx.Hash(), From: from, Nonce: tx.Nonce(), Created: time.Now()})
}

func (c *Chain) saveJournal(p *PendingTransaction) error {
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	return atomicPrivateWrite(c.journalPath, data)
}

func (c *Chain) markJournal(h common.Hash, outcome string) error {
	if c.journalPath == "" {
		return nil
	}
	p, err := c.pending()
	if err != nil || p == nil || p.Hash != h {
		return err
	}
	p.Resolved, p.Outcome, p.Raw = true, outcome, nil
	return c.saveJournal(p)
}

func (c *Chain) pending() (*PendingTransaction, error) {
	if c.journalPath == "" {
		return nil, nil
	}
	b, err := readPrivateFile(c.journalPath)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var p PendingTransaction
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, fmt.Errorf("待确认交易记录损坏，禁止发送新交易：%w", err)
	}
	if p.ChainID != c.chainID || p.Hash == (common.Hash{}) {
		return nil, fmt.Errorf("待确认交易记录链或哈希无效")
	}
	return &p, nil
}

func (c *Chain) checkPending(ctx context.Context) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	p, err := c.pending()
	if err != nil {
		return err
	}
	if p != nil && !p.Resolved {
		return fmt.Errorf("上一笔 %s 尚未确认，请先在设置中同步 Nonce", p.Hash)
	}
	return nil
}

func (c *Chain) resolvePending(h common.Hash, outcome string) error {
	release, err := c.lockJournal()
	if err != nil {
		return err
	}
	defer release()
	return c.markJournal(h, outcome)
}

type pendingState struct {
	latest, pending uint64
	known           bool
	outcome         string
	receipt         *types.Receipt
}

func (c *Chain) inspectPending(ctx context.Context, i int, p *PendingTransaction) (pendingState, error) {
	var state pendingState
	cl, err := rpc.DialContext(ctx, c.rpcs[i])
	if err != nil {
		return state, err
	}
	defer cl.Close()
	var id, latest, pending *hexutil.Uint64
	var tx *struct{ Hash common.Hash }
	var rec *types.Receipt
	req := []rpc.BatchElem{
		{Method: "eth_chainId", Result: &id},
		{Method: "eth_getTransactionCount", Args: []any{p.From, "latest"}, Result: &latest},
		{Method: "eth_getTransactionCount", Args: []any{p.From, "pending"}, Result: &pending},
		{Method: "eth_getTransactionByHash", Args: []any{p.Hash}, Result: &tx},
		{Method: "eth_getTransactionReceipt", Args: []any{p.Hash}, Result: &rec},
	}
	if err := cl.BatchCallContext(ctx, req); err != nil {
		return state, err
	}
	if id == nil || uint64(*id) != uint64(c.chainID) {
		return state, errors.New("节点链 ID 不符")
	}
	state.known = tx != nil || rec != nil
	if latest != nil {
		state.latest = uint64(*latest)
	}
	if pending != nil {
		state.pending = uint64(*pending)
	}
	for _, item := range req {
		if item.Error != nil {
			return state, item.Error
		}
	}
	if latest == nil || pending == nil || *pending < *latest || (tx != nil && tx.Hash != p.Hash) || (rec != nil && rec.TxHash != p.Hash) {
		return state, errors.New("节点返回的交易或 nonce 异常")
	}
	if rec != nil {
		state.receipt = rec
		state.outcome = "confirmed"
		if state.latest <= p.Nonce || rec.Status > 1 {
			return state, errors.New("回执与 nonce 不符")
		}
		if rec.Status == 0 {
			state.outcome = "reverted"
		}
	} else if state.latest > p.Nonce {
		state.outcome = "nonce-consumed"
	}
	return state, nil
}

func samePending(a, b pendingState) bool {
	if a.known != b.known || a.pending != b.pending || a.latest != b.latest || a.outcome != b.outcome {
		return false
	}
	if a.receipt == nil || b.receipt == nil {
		return a.receipt == b.receipt
	}
	return a.receipt.TxHash == b.receipt.TxHash && a.receipt.BlockHash == b.receipt.BlockHash && a.receipt.Status == b.receipt.Status && a.receipt.ContractAddress == b.receipt.ContractAddress
}

func (c *Chain) pendingConsensus(ctx context.Context, p *PendingTransaction, minNodes int) (pendingState, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	type result struct {
		state pendingState
		err   error
	}
	results := make(chan result, len(c.rpcs))
	nodes := make(map[string]bool)
	for i, endpoint := range c.rpcs {
		if nodes[endpoint] {
			continue
		}
		nodes[endpoint] = true
		go func() {
			state, err := c.inspectPending(ctx, i, p)
			results <- result{state, err}
		}()
	}
	var state pendingState
	count := 0
	for range nodes {
		r := <-results
		if r.err != nil && (r.state.known || r.state.latest > p.Nonce || r.state.pending > p.Nonce) {
			return state, errors.New("节点查到交易、回执或更高的 nonce，但核查数据不完整，保留记录")
		}

		if r.err != nil {
			continue
		}
		if count > 0 && !samePending(state, r.state) {
			return state, fmt.Errorf("节点交易状态不一致（latest/pending %d/%d、%d/%d），保留记录", state.latest, state.pending, r.state.latest, r.state.pending)
		}
		state = r.state
		count++
	}
	if count < minNodes {
		return state, fmt.Errorf("核查成功的节点有 %d 个，至少需要 %d 个，保留记录", count, minNodes)
	}
	return state, nil
}

func (c *Chain) RecoverPending(ctx context.Context, hash common.Hash, syncOnly bool) (string, error) {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	release, err := lockVault(c.journalPath)
	if err != nil {
		return "", err
	}
	defer release()
	p, err := c.pending()
	if err != nil {
		return "", err
	}
	if p == nil || p.Resolved || p.Hash != hash {
		return "", errors.New("待确认交易已变更，请刷新后再操作")
	}
	var tx types.Transaction
	if err := tx.UnmarshalBinary(p.Raw); err != nil {
		return "", fmt.Errorf("原交易数据损坏：%w", err)
	}
	from, err := types.Sender(types.LatestSignerForChainID(tx.ChainId()), &tx)
	if err != nil || tx.Hash() != p.Hash || from != p.From || tx.Nonce() != p.Nonce || !tx.ChainId().IsInt64() || tx.ChainId().Int64() != c.chainID {
		return "", errors.New("原交易数据校验失败")
	}
	if !syncOnly && (c.authorizedSender == nil || !c.authorizedSender(from)) {
		return "", errors.New("请解锁原交易对应的主号后再重发")
	}
	minNodes := 2
	if syncOnly || c.singleRPC {
		minNodes = 1
	}
	state, err := c.pendingConsensus(ctx, p, minNodes)
	if err != nil {
		return "", fmt.Errorf("本地 nonce %d，%w", p.Nonce, err)
	}
	info := fmt.Sprintf("本地 nonce %d，链上 latest %d，pending %d。", p.Nonce, state.latest, state.pending)
	if state.receipt != nil {
		var deployment *common.Address
		if tx.To() == nil {
			expected := crypto.CreateAddress(from, tx.Nonce())
			deployment = &expected
		}
		if err := verifyReceipt(state.receipt, tx.Hash(), deployment); err != nil {
			return "", err
		}
		if err := c.recordClaims(ctx, state.receipt); err != nil {
			return "", err
		}
	}
	switch state.outcome {
	case "confirmed":
		return info + "原交易已确认，已解除等待", c.markJournal(p.Hash, state.outcome)
	case "reverted":
		return info + "原交易已回滚，已解除等待，请检查原因", c.markJournal(p.Hash, state.outcome)
	case "nonce-consumed":
		return info + "原 nonce 已被使用，未查到原交易回执，已解除等待，请核对链上结果", c.markJournal(p.Hash, state.outcome)
	}
	if state.known || state.pending != p.Nonce || state.latest != p.Nonce {
		return "", errors.New(info + "节点仍可查到原交易或 nonce 不空闲，保留记录")
	}
	if c.chainID == mainnetChainID && tx.Gas() > anubisGasCap {
		return info + "原交易 Gas 超限，节点未查到交易或回执，已解除等待，请重新发起原操作", c.markJournal(p.Hash, "oversized-unseen")
	}
	if syncOnly {
		return "", errors.New(info + "未查到原交易，但 Gas 未超限，仍可能上链。已保留记录，未重发")
	}
	if err := c.broadcastAll(ctx, &tx); err != nil {
		return "", fmt.Errorf("%s%w", info, err)
	}
	return info + "已重发同一笔交易 " + p.Hash.Hex() + "，等待上链后再次检查", nil
}
