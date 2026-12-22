package server

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"stellar-bot-go/internal/auth"
	"stellar-bot-go/internal/bot"
)

//go:embed web/index.html
var webFS embed.FS

const Version = "1.0.0"

type Server struct {
	Mgr    *bot.Manager
	Token  string
	Mode   string // desktop | server
	Listen string

	remoteMu     sync.Mutex
	remoteURL    string
	remoteToken  string
	remoteClient *http.Client
}

func New(mgr *bot.Manager, mode, token string) *Server {
	return &Server{Mgr: mgr, Mode: mode, Token: token, remoteClient: &http.Client{Timeout: 30 * time.Second}}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/api/status", s.auth(s.handleStatus))
	mux.HandleFunc("/api/bots", s.auth(s.handleBots))
	mux.HandleFunc("/api/bots/add", s.auth(s.handleAdd))
	mux.HandleFunc("/api/bots/bulk", s.auth(s.handleBulk))
	mux.HandleFunc("/api/bots/remove", s.auth(s.handleRemove))
	mux.HandleFunc("/api/bots/removeAll", s.auth(s.handleRemoveAll))
	mux.HandleFunc("/api/bots/command", s.auth(s.handleCommand))
	mux.HandleFunc("/api/littleskin/login", s.auth(s.handleLittleSkin))
	mux.HandleFunc("/api/remote/", s.auth(s.handleRemote))
	return mux
}

func (s *Server) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.Token != "" {
			got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if got == "" {
				got = r.URL.Query().Get("token")
			}
			if got != s.Token {
				writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "unauthorized"})
				return
			}
		}
		next(w, r)
	}
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" && r.URL.Path != "/index.html" {
		http.NotFound(w, r)
		return
	}
	data, err := webFS.ReadFile("web/index.html")
	if err != nil {
		http.Error(w, "ui not found", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	s.remoteMu.Lock()
	remoteURL := s.remoteURL
	s.remoteMu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"version": Version,
		"mode":    s.Mode,
		"listen":  s.Listen,
		"bots":    s.Mgr.List(),
		"remote": map[string]any{
			"url":       remoteURL,
			"connected": remoteURL != "",
		},
	})
}

type addRequest struct {
	Host        string   `json:"host"`
	Port        int      `json:"port"`
	Name        string   `json:"name"`
	Names       []string `json:"names"`
	Usernames   []string `json:"usernames"`
	Template    string   `json:"template"`
	Start       int      `json:"start"`
	End         int      `json:"end"`
	Count       int      `json:"count"`
	Password    string   `json:"password"`
	Register    bool     `json:"register"`
	AuthMode    string   `json:"authMode"`
	LSAccount   string   `json:"lsAccount"`
	LSPassword  string   `json:"lsPassword"`
	AutoLogin   *bool    `json:"autoLogin"`
	Reconnect   bool     `json:"reconnect"`
	Concurrency int      `json:"concurrency"`
	DelayMs     int      `json:"delayMs"`
}

func (a *addRequest) names() []string {
	if strings.TrimSpace(a.Template) != "" {
		return bot.BulkNames(a.Template, a.Start, a.End, a.Count)
	}
	if len(a.Names) > 0 {
		return a.Names
	}
	if len(a.Usernames) > 0 {
		return a.Usernames
	}
	if strings.TrimSpace(a.Name) != "" {
		if a.Count > 1 {
			start := a.Start
			if start == 0 {
				start = 1
			}
			return bot.BulkNames(a.Name+"{n}", start, 0, a.Count)
		}
		return []string{a.Name}
	}
	return nil
}

func (s *Server) handleBots(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "bots": s.Mgr.List()})
}

func (s *Server) handleAdd(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "POST only"})
		return
	}
	var req addRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "参数错误: " + err.Error()})
		return
	}
	if strings.TrimSpace(req.Host) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "服务器地址不能为空"})
		return
	}
	names := req.names()
	if len(names) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请填写假人名字"})
		return
	}
	base := bot.Options{
		Host: req.Host, Port: req.Port, Password: req.Password, Register: req.Register,
		AuthMode: req.AuthMode, LSAccount: req.LSAccount, LSPassword: req.LSPassword,
		AutoLogin: req.AutoLogin, Reconnect: req.Reconnect,
	}
	created, err := s.Mgr.AddMany(r.Context(), base, names, req.Concurrency, req.DelayMs)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "created": created, "count": len(created)})
}

func (s *Server) handleBulk(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "POST only"})
		return
	}
	var req addRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "参数错误: " + err.Error()})
		return
	}
	if strings.TrimSpace(req.Host) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "服务器地址不能为空"})
		return
	}
	if strings.TrimSpace(req.Template) == "" {
		req.Template = "bot{n}"
	}
	names := bot.BulkNames(req.Template, req.Start, req.End, req.Count)
	if len(names) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "生成的假人列表为空"})
		return
	}
	base := bot.Options{
		Host: req.Host, Port: req.Port, Password: req.Password, Register: req.Register,
		AuthMode: req.AuthMode, LSAccount: req.LSAccount, LSPassword: req.LSPassword,
		AutoLogin: req.AutoLogin, Reconnect: req.Reconnect,
	}
	created, err := s.Mgr.AddMany(r.Context(), base, names, req.Concurrency, req.DelayMs)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "created": created, "count": len(created), "names": names})
}

func (s *Server) handleRemove(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "POST only"})
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "缺少名字"})
		return
	}
	ok := s.Mgr.Remove(req.Name)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "removed": ok})
}

func (s *Server) handleRemoveAll(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "POST only"})
		return
	}
	n := s.Mgr.RemoveAll()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "removed": n})
}

func (s *Server) handleCommand(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "POST only"})
		return
	}
	var req struct {
		Name string `json:"name"`
		All  bool   `json:"all"`
		Text string `json:"text"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Text) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "缺少内容"})
		return
	}
	if req.All {
		n := s.Mgr.Broadcast(req.Text)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "sent": n})
		return
	}
	if err := s.Mgr.Command(req.Name, req.Text); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleLittleSkin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "POST only"})
		return
	}
	var req struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "参数错误"})
		return
	}
	acc, err := auth.LittleSkin(req.Email, req.Password)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "name": acc.Name, "uuid": acc.UUID, "accessToken": acc.AccessToken,
		"sessionServer": acc.SessionServer,
	})
}

// handleRemote 在桌面模式下代理远程 Linux 控制器。
func (s *Server) handleRemote(w http.ResponseWriter, r *http.Request) {
	sub := strings.TrimPrefix(r.URL.Path, "/api/remote")
	switch sub {
	case "/connect":
		var req struct {
			URL   string `json:"url"`
			Token string `json:"token"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "参数错误"})
			return
		}
		url := strings.TrimRight(strings.TrimSpace(req.URL), "/")
		if url == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "控制器地址不能为空"})
			return
		}
		if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
			url = "http://" + url
		}
		status, err := s.remoteDo(http.MethodGet, url, req.Token, "/api/status", nil)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": "连接控制器失败: " + err.Error()})
			return
		}
		s.remoteMu.Lock()
		s.remoteURL = url
		s.remoteToken = req.Token
		s.remoteMu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "remote": json.RawMessage(status)})
		return
	case "/disconnect":
		s.remoteMu.Lock()
		s.remoteURL = ""
		s.remoteToken = ""
		s.remoteMu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	s.remoteMu.Lock()
	url := s.remoteURL
	token := s.remoteToken
	s.remoteMu.Unlock()
	if url == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "尚未连接远程控制器"})
		return
	}
	var body []byte
	if r.Body != nil && r.Method != http.MethodGet {
		body, _ = io.ReadAll(r.Body)
	}
	resp, err := s.remoteDo(r.Method, url, token, "/api"+sub, body)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": "远程请求失败: " + err.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(resp)
}

func (s *Server) remoteDo(method, base, token, path string, body []byte) ([]byte, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, base+path, reader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := s.remoteClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("HTTP %d %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return raw, nil
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
