package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

const powerRequestLifetime = 5 * time.Minute

type powerRequest struct {
	action  string
	expires time.Time
}

type powerRequests struct {
	mu      sync.Mutex
	pending map[string]powerRequest
	execute func(context.Context, string, string) error
}

func newPowerRequests(execute func(context.Context, string, string) error) *powerRequests {
	return &powerRequests{pending: make(map[string]powerRequest), execute: execute}
}

func (p *powerRequests) create(action string) (string, error) {
	if p.execute == nil {
		return "", errors.New("本机电源操作不可用")
	}
	if action != "reboot" && action != "shutdown" {
		return "", errors.New("不支持的电源操作")
	}
	var token [32]byte
	if _, err := rand.Read(token[:]); err != nil {
		return "", fmt.Errorf("创建确认请求失败: %w", err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	for id, req := range p.pending {
		if !now.Before(req.expires) {
			delete(p.pending, id)
		}
	}
	if len(p.pending) >= 128 {
		return "", errors.New("待确认的电源操作过多")
	}
	id := hex.EncodeToString(token[:])
	p.pending[id] = powerRequest{action: action, expires: now.Add(powerRequestLifetime)}
	return "/power/" + id, nil
}

func (p *powerRequests) find(id string, consume bool) (powerRequest, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	req, ok := p.pending[id]
	if ok && (consume || !time.Now().Before(req.expires)) {
		delete(p.pending, id)
	}
	return req, ok && time.Now().Before(req.expires)
}

func (s *Server) handlePowerPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.cfg.Store.Settings().MCP.Enabled {
		http.Error(w, "MCP 已关闭", http.StatusNotFound)
		return
	}
	req, ok := s.power.find(r.PathValue("id"), false)
	if !ok {
		http.Error(w, "请求不存在或已过期", http.StatusNotFound)
		return
	}
	action := "关闭"
	if req.action == "reboot" {
		action = "重启"
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprintf(w, `<!doctype html><html lang="zh-CN"><meta charset="utf-8"><title>确认%s树莓派</title><body>
<h1>确认%s树莓派</h1><p>此操作将%s运行 pi-panel 的树莓派。请输入 pi 用户的 sudo 密码。</p>
<form method="post"><label>sudo 密码 <input type="password" name="password" autocomplete="current-password" required></label>
<button type="submit" name="confirm" value="yes">确认%s</button></form></body></html>`, action, action, action, action)
}

func (s *Server) handlePowerConfirm(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.cfg.Store.Settings().MCP.Enabled {
		http.Error(w, "MCP 已关闭", http.StatusNotFound)
		return
	}
	if r.Header.Get("Origin") == "" || !sameOrigin(r) {
		http.Error(w, "请求来源不被允许", http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "无效的确认请求", http.StatusBadRequest)
		return
	}
	password := r.PostForm.Get("password")
	if r.PostForm.Get("confirm") != "yes" || password == "" || strings.ContainsAny(password, "\r\n\x00") {
		http.Error(w, "请确认操作并输入有效的 sudo 密码", http.StatusBadRequest)
		return
	}
	key := "power:" + clientKey(r)
	if s.limiter.blocked(key) {
		http.Error(w, "尝试次数过多，请稍后重试", http.StatusTooManyRequests)
		return
	}
	req, ok := s.power.find(r.PathValue("id"), true)
	if !ok {
		http.Error(w, "请求不存在或已过期", http.StatusNotFound)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if err := s.power.execute(ctx, req.action, password); err != nil {
		s.limiter.failure(key)
		http.Error(w, "操作失败："+err.Error(), http.StatusForbidden)
		return
	}
	s.limiter.success(key)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprintln(w, "请求已提交，树莓派即将执行操作。")
}
