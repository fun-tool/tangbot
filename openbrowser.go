package main

import (
	"crypto/rand"
	"crypto/subtle"
	"fmt"
	"html"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// The browser receives a temporary launch file with a single-use ticket.
type browserLaunch struct {
	mu       sync.Mutex
	host     string
	path     string
	ticket   string
	deadline time.Time
}

func newBrowserLaunch(host string) (*browserLaunch, error) {
	ip, _, err := net.SplitHostPort(host)
	if err != nil || !net.ParseIP(ip).IsLoopback() || !localHost(host) {
		return nil, fmt.Errorf("只允许本机登录")
	}
	dir, err := os.MkdirTemp("", "tangbot-launch-*")
	if err != nil {
		return nil, err
	}
	if err := protectDirectory(dir, true); err != nil {
		os.Remove(dir)
		return nil, err
	}
	l := &browserLaunch{host: host, path: filepath.Join(dir, "open.html"), ticket: rand.Text(), deadline: time.Now().Add(time.Minute)}
	dst := "http://" + host + "/#launch=" + l.ticket
	page := `<!doctype html><meta charset="utf-8"><meta name="referrer" content="no-referrer"><meta http-equiv="refresh" content="0;url=` + html.EscapeString(dst) + `"><title>TangBot</title>`
	if err := atomicPrivateWrite(l.path, []byte(page)); err != nil {
		l.close()
		return nil, err
	}
	time.AfterFunc(time.Until(l.deadline), l.close)
	return l, nil
}

func (l *browserLaunch) close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.clear()
}

func (l *browserLaunch) clear() {
	if l.ticket == "" {
		return
	}
	l.ticket = ""
	_ = os.Remove(l.path)
	_ = os.Remove(filepath.Dir(l.path))
}

func (l *browserLaunch) consume(ticket string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ticket == "" || !time.Now().Before(l.deadline) || subtle.ConstantTimeCompare([]byte(ticket), []byte(l.ticket)) != 1 {
		return false
	}
	l.clear()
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

func (l *browserLaunch) fileURL() string {
	path := filepath.ToSlash(l.path)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return (&url.URL{Scheme: "file", Path: path}).String()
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
		log.Printf("  打不开浏览器。请在终端用 -no-open 启动以获取登录链接")
	}
}
