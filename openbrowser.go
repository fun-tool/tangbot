package main

import (
	"crypto/rand"
	"crypto/subtle"
	"fmt"
	"log"
	"net"
	"net/http"
	"os/exec"
	"runtime"
	"sync"
	"time"
)

type browserLaunch struct {
	mu       sync.Mutex
	host     string
	ticket   string
	deadline time.Time
}

func newBrowserLaunch(host string) (*browserLaunch, error) {
	ip, _, err := net.SplitHostPort(host)
	if err != nil || !net.ParseIP(ip).IsLoopback() || !localHost(host) {
		return nil, fmt.Errorf("只允许本机登录")
	}
	l := &browserLaunch{host: host, ticket: rand.Text(), deadline: time.Now().Add(3 * time.Minute)}
	dst := "http://" + host + "/?login#launch=" + l.ticket
	log.Print("  若未自动打开，请复制下方整行链接到本机浏览器。3 分钟内有效，限登录一次，请勿分享。")
	fmt.Println(dst)
	if !noOpen {
		go openBrowser(dst)
	}
	time.AfterFunc(time.Until(l.deadline), l.close)
	return l, nil
}

func (l *browserLaunch) close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ticket = ""
}

func (l *browserLaunch) consume(ticket string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ticket == "" || !time.Now().Before(l.deadline) || subtle.ConstantTimeCompare([]byte(ticket), []byte(l.ticket)) != 1 {
		return false
	}
	l.ticket = ""
	return true
}

func (s *Server) handleLaunch(w http.ResponseWriter, r *http.Request) {
	if r.Host != s.launch.host || !s.sameOrigin(r.Header.Get("Origin"), r.Host) {
		s.fail(w, http.StatusForbidden, fmt.Errorf("只允许本机同源登录"))
		return
	}
	if !s.launch.consume(r.Header.Get("X-Launch")) {
		s.fail(w, http.StatusUnauthorized, fmt.Errorf("启动链接已失效，请重新启动程序"))
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]string{"token": s.Token()})
}

func browserCommand(target string) *exec.Cmd {
	switch runtime.GOOS {
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", target)
	case "darwin":
		return exec.Command("open", target)
	default:
		return exec.Command("xdg-open", target)
	}
}

func openBrowser(target string) {
	time.Sleep(400 * time.Millisecond)
	if err := browserCommand(target).Run(); err != nil {
		log.Print("  未能打开默认浏览器，请使用上方完整链接。")
	}
}
