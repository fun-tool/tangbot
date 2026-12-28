package main

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/ethereum/go-ethereum/rpc"
)

// Never expose endpoint URLs or HTTP error bodies in logs.
var rpcURL = regexp.MustCompile(`(?i)(?:https?|wss?)://[^\s"<>]+`)

func redactRPCURL(msg string) string {
	if !strings.Contains(msg, "://") {
		return msg
	}
	return rpcURL.ReplaceAllString(msg, "[RPC 地址已隐藏]")
}

type rpcDisplayError struct {
	cause error
	text  string
}

func (e *rpcDisplayError) Error() string { return e.text }
func (e *rpcDisplayError) Unwrap() error { return e.cause }

func safeRPCError(err error) error {
	if err == nil {
		return nil
	}
	var request *url.Error
	var response rpc.HTTPError
	var msg string
	switch {
	case errors.As(err, &request):
		msg = "RPC 连接失败，请检查节点和网络"
		if request.Timeout() {
			msg = "RPC 请求超时"
		}
	case errors.As(err, &response):
		msg = fmt.Sprintf("RPC 请求失败（HTTP %d）", response.StatusCode)
	default:
		msg = redactRPCURL(err.Error())
		if msg == err.Error() {
			return err
		}
	}
	return &rpcDisplayError{cause: err, text: msg}
}

var revertHints = []struct{ key, hint string }{
	{"Funtang: balance", "FT 余额不足"},
	{"insufficient allowance", "FT 授权不足"},
	{"insufficient stamina", "今日体力已用完"},
	{"already in queue", "已在排队中"},
	{"cooldown active", "冷却中"},
	{"master not in tree", "师长地址尚未入宗"},
	{"NotSelf", "必须由主号对自己调用（主号未委托到本合约？）"},
	{"NotMaster", "调用者不是合约主号"},
}

func explainCallError(err error) error {
	if err == nil {
		return nil
	}
	err = safeRPCError(err)
	msg := err.Error()
	var de rpc.DataError
	if errors.As(err, &de) {
		if s, ok := de.ErrorData().(string); ok && s != "" && !strings.Contains(msg, s) {
			msg += " " + s
		}
	}
	for _, h := range revertHints {
		if strings.Contains(msg, h.key) {
			return fmt.Errorf("%s（%w）", h.hint, err)
		}
	}
	return err
}
