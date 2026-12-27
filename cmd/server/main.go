package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"rat/internal/proto"
)

//go:embed static/index.html
var indexHTML []byte

type client struct {
	mu       sync.Mutex
	info     proto.AgentInfo
	lastSeen time.Time
	tasks    chan proto.Task
	screen   []byte
	screenAt time.Time
}

type server struct {
	password string
	token    string
	secret   []byte

	mu      sync.Mutex
	clients map[string]*client
	waiters map[string]chan *proto.TaskResult
}

type clientView struct {
	ID        string          `json:"id"`
	Info      proto.AgentInfo `json:"info"`
	Online    bool            `json:"online"`
	LastSeen  int64           `json:"last_seen"`
	ScreenAt  int64           `json:"screen_at"`
	HasScreen bool            `json:"has_screen"`
	Queued    int             `json:"queued"`
}

const (
	pollWait       = 20 * time.Second
	onlineWindow   = 45 * time.Second
	defaultTimeout = 60 * time.Second
	maxBodyBytes   = 8 << 20
	maxUploadBytes = 48 << 20
	maxResultBytes = 80 << 20
)

func main() {
	password := os.Getenv("ADMIN_PASSWORD")
	if password == "" {
		password = "admin"
		log.Println("WARNING: ADMIN_PASSWORD is not set, using default 'admin'")
	}
	token := os.Getenv("AGENT_TOKEN")
	if token == "" {
		token = "rat-token-123"
		log.Println("WARNING: AGENT_TOKEN is not set, using default 'rat-token-123'")
	}
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	secret := sha256.Sum256([]byte("rat-panel-session:" + password + ":" + token))
	s := &server{
		password: password,
		token:    token,
		secret:   secret[:],
		clients:  map[string]*client{},
		waiters:  map[string]chan *proto.TaskResult{},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /", s.handleIndex)
	mux.HandleFunc("POST /api/login", s.handleLogin)
	mux.HandleFunc("POST /api/logout", s.handleLogout)
	mux.HandleFunc("GET /api/me", s.handleMe)

	mux.Handle("GET /api/clients", s.auth(http.HandlerFunc(s.handleClients)))
	mux.Handle("POST /api/exec", s.auth(http.HandlerFunc(s.handleExec)))
	mux.Handle("POST /api/screen", s.auth(http.HandlerFunc(s.handleScreen)))
	mux.Handle("POST /api/fs/list", s.auth(http.HandlerFunc(s.handleFSList)))
	mux.Handle("POST /api/fs/download", s.auth(http.HandlerFunc(s.handleFSDownload)))
	mux.Handle("POST /api/fs/delete", s.auth(http.HandlerFunc(s.handleFSDelete)))
	mux.Handle("POST /api/fs/upload", s.auth(http.HandlerFunc(s.handleFSUpload)))
	mux.Handle("POST /api/power", s.auth(http.HandlerFunc(s.handlePower)))
	mux.Handle("POST /api/info", s.auth(http.HandlerFunc(s.handleInfo)))
	mux.Handle("POST /api/processes", s.auth(http.HandlerFunc(s.handleProcesses)))
	mux.Handle("POST /api/clipboard", s.auth(http.HandlerFunc(s.handleClipboard)))
	mux.Handle("POST /api/ping", s.auth(http.HandlerFunc(s.handlePing)))

	mux.HandleFunc("POST /agent/register", s.handleAgentRegister)
	mux.HandleFunc("GET /agent/poll", s.handleAgentPoll)
	mux.HandleFunc("POST /agent/result", s.handleAgentResult)

	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Printf("RAT panel listening on :%s", port)
	if err := srv.ListenAndServe(); err != nil {
		log.Fatal(err)
	}
}

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(b)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"ok": false, "error": msg})
}

func readJSON(r *http.Request, v any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(io.LimitReader(r.Body, maxBodyBytes))
	return dec.Decode(v)
}

func clientIP(r *http.Request) string {
	if ip := r.Header.Get("CF-Connecting-IP"); ip != "" {
		return ip
	}
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		return strings.TrimSpace(strings.Split(xff, ",")[0])
	}
	return r.RemoteAddr
}

func (s *server) makeSession() string {
	exp := strconv.FormatInt(time.Now().Add(7*24*time.Hour).Unix(), 10)
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(exp))
	return exp + "." + hex.EncodeToString(mac.Sum(nil))
}

func (s *server) checkSession(v string) bool {
	parts := strings.SplitN(v, ".", 2)
	if len(parts) != 2 {
		return false
	}
	exp, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return false
	}
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(parts[0]))
	want := hex.EncodeToString(mac.Sum(nil))
	return subtle.ConstantTimeCompare([]byte(want), []byte(parts[1])) == 1
}

func (s *server) authed(r *http.Request) bool {
	c, err := r.Cookie("rat_session")
	if err != nil {
		return false
	}
	return s.checkSession(c.Value)
}

func (s *server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.authed(r) {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(indexHTML)
}

func (s *server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	if subtle.ConstantTimeCompare([]byte(req.Password), []byte(s.password)) != 1 {
		time.Sleep(400 * time.Millisecond)
		log.Printf("failed login from %s", clientIP(r))
		writeErr(w, http.StatusUnauthorized, "неверный пароль")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     "rat_session",
		Value:    s.makeSession(),
		Path:     "/",
		MaxAge:   7 * 24 * 3600,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"),
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *server) handleLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     "rat_session",
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"),
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *server) handleMe(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "authed": s.authed(r)})
}

func (s *server) handleClients(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	views := make([]clientView, 0, len(s.clients))
	for _, c := range s.clients {
		c.mu.Lock()
		views = append(views, clientView{
			ID:        c.info.ID,
			Info:      c.info,
			Online:    time.Since(c.lastSeen) < onlineWindow,
			LastSeen:  c.lastSeen.Unix(),
			ScreenAt:  c.screenAt.Unix(),
			HasScreen: len(c.screen) > 0,
			Queued:    len(c.tasks),
		})
		c.mu.Unlock()
	}
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "clients": views, "now": time.Now().Unix()})
}

func (s *server) getClient(id string) *client {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.clients[id]
}

func (s *server) getOrCreateClient(id string) *client {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.clients[id]
	if !ok {
		c = &client{tasks: make(chan proto.Task, 32)}
		s.clients[id] = c
	}
	return c
}

func (s *server) doTask(ctx context.Context, clientID, typ string, args any, timeout time.Duration) (*proto.TaskResult, error) {
	c := s.getClient(clientID)
	if c == nil {
		return nil, errors.New("клиент не найден")
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	task := proto.Task{ID: randHex(8), Type: typ, Args: raw}

	ch := make(chan *proto.TaskResult, 1)
	s.mu.Lock()
	s.waiters[task.ID] = ch
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.waiters, task.ID)
		s.mu.Unlock()
	}()

	c.mu.Lock()
	online := time.Since(c.lastSeen) < 60*time.Second
	c.mu.Unlock()
	if !online {
		return nil, errors.New("клиент офлайн")
	}

	select {
	case c.tasks <- task:
	default:
		return nil, errors.New("очередь клиента переполнена")
	}

	if timeout <= 0 {
		timeout = defaultTimeout
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case res := <-ch:
		return res, nil
	case <-timer.C:
		return nil, errors.New("таймаут ожидания ответа от клиента")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *server) handleExec(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID      string `json:"id"`
		Command string `json:"command"`
		Cwd     string `json:"cwd"`
	}
	if err := readJSON(r, &req); err != nil || req.ID == "" || strings.TrimSpace(req.Command) == "" {
		writeErr(w, http.StatusBadRequest, "нужны id и command")
		return
	}
	start := time.Now()
	res, err := s.doTask(r.Context(), req.ID, "exec", proto.ExecArgs{Command: req.Command, Cwd: req.Cwd}, 58*time.Second)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"success":     res.OK,
		"output":      res.Output,
		"duration_ms": time.Since(start).Milliseconds(),
	})
}

func (s *server) handleScreen(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if err := readJSON(r, &req); err != nil || req.ID == "" {
		writeErr(w, http.StatusBadRequest, "нужен id")
		return
	}
	res, err := s.doTask(r.Context(), req.ID, "screenshot", struct{}{}, 20*time.Second)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	if !res.OK || len(res.Files) == 0 {
		msg := res.Output
		if msg == "" {
			msg = "не удалось получить скриншот"
		}
		writeErr(w, http.StatusBadGateway, msg)
		return
	}
	img, err := base64.StdEncoding.DecodeString(res.Files[0].B64)
	if err != nil || len(img) == 0 {
		writeErr(w, http.StatusBadGateway, "битые данные скриншота")
		return
	}
	if c := s.getClient(req.ID); c != nil {
		c.mu.Lock()
		c.screen = img
		c.screenAt = time.Now()
		c.mu.Unlock()
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Screen-Time", strconv.FormatInt(time.Now().UnixMilli(), 10))
	w.Write(img)
}

func (s *server) handleFSList(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID   string `json:"id"`
		Path string `json:"path"`
	}
	if err := readJSON(r, &req); err != nil || req.ID == "" {
		writeErr(w, http.StatusBadRequest, "нужен id")
		return
	}
	res, err := s.doTask(r.Context(), req.ID, "fs_list", proto.PathArgs{Path: req.Path}, 30*time.Second)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	if !res.OK {
		writeErr(w, http.StatusBadGateway, res.Output)
		return
	}
	var listing proto.FSListing
	if err := json.Unmarshal([]byte(res.Output), &listing); err != nil {
		writeErr(w, http.StatusBadGateway, "некорректный ответ клиента")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "listing": listing})
}

func (s *server) handleFSDownload(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID   string `json:"id"`
		Path string `json:"path"`
	}
	if err := readJSON(r, &req); err != nil || req.ID == "" || req.Path == "" {
		writeErr(w, http.StatusBadRequest, "нужны id и path")
		return
	}
	res, err := s.doTask(r.Context(), req.ID, "fs_download", proto.PathArgs{Path: req.Path}, 55*time.Second)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	if !res.OK || len(res.Files) == 0 {
		msg := res.Output
		if msg == "" {
			msg = "не удалось скачать файл"
		}
		writeErr(w, http.StatusBadGateway, msg)
		return
	}
	data, err := base64.StdEncoding.DecodeString(res.Files[0].B64)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "битые данные файла")
		return
	}
	name := res.Files[0].Name
	if name == "" {
		name = "file.bin"
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename*=UTF-8''%s", url.PathEscape(name)))
	w.Header().Set("Cache-Control", "no-store")
	w.Write(data)
}

func (s *server) handleFSDelete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID   string `json:"id"`
		Path string `json:"path"`
	}
	if err := readJSON(r, &req); err != nil || req.ID == "" || req.Path == "" {
		writeErr(w, http.StatusBadRequest, "нужны id и path")
		return
	}
	res, err := s.doTask(r.Context(), req.ID, "fs_delete", proto.PathArgs{Path: req.Path}, 30*time.Second)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	if !res.OK {
		writeErr(w, http.StatusBadGateway, res.Output)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "output": res.Output})
}

func (s *server) handleFSUpload(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(maxUploadBytes); err != nil {
		writeErr(w, http.StatusBadRequest, "не удалось прочитать форму")
		return
	}
	id := r.FormValue("id")
	dir := r.FormValue("path")
	file, hdr, err := r.FormFile("file")
	if err != nil {
		writeErr(w, http.StatusBadRequest, "нужен файл")
		return
	}
	defer file.Close()
	if id == "" {
		writeErr(w, http.StatusBadRequest, "нужен id")
		return
	}
	data, err := io.ReadAll(io.LimitReader(file, maxUploadBytes+1))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "ошибка чтения файла")
		return
	}
	if len(data) > maxUploadBytes {
		writeErr(w, http.StatusRequestEntityTooLarge, "файл слишком большой (>48 МБ)")
		return
	}
	res, err := s.doTask(r.Context(), id, "fs_upload", proto.UploadArgs{
		Path: dir,
		Name: hdr.Filename,
		Data: base64.StdEncoding.EncodeToString(data),
	}, 55*time.Second)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	if !res.OK {
		writeErr(w, http.StatusBadGateway, res.Output)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "output": res.Output, "size": len(data)})
}

func (s *server) handlePower(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID     string `json:"id"`
		Action string `json:"action"`
	}
	if err := readJSON(r, &req); err != nil || req.ID == "" || req.Action == "" {
		writeErr(w, http.StatusBadRequest, "нужны id и action")
		return
	}
	switch req.Action {
	case "shutdown", "restart", "lock", "logoff", "sleep":
	default:
		writeErr(w, http.StatusBadRequest, "неизвестное действие")
		return
	}
	go func(id, action string) {
		res, err := s.doTask(context.Background(), id, "power", proto.PowerArgs{Action: action}, 15*time.Second)
		if err != nil {
			log.Printf("power %s on %s: %v", action, id, err)
			return
		}
		if !res.OK {
			log.Printf("power %s on %s failed: %s", action, id, res.Output)
		}
	}(req.ID, req.Action)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *server) handleInfo(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if err := readJSON(r, &req); err != nil || req.ID == "" {
		writeErr(w, http.StatusBadRequest, "нужен id")
		return
	}
	res, err := s.doTask(r.Context(), req.ID, "info", struct{}{}, 20*time.Second)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	if !res.OK {
		writeErr(w, http.StatusBadGateway, res.Output)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Write([]byte(res.Output))
}

func (s *server) handleProcesses(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if err := readJSON(r, &req); err != nil || req.ID == "" {
		writeErr(w, http.StatusBadRequest, "нужен id")
		return
	}
	res, err := s.doTask(r.Context(), req.ID, "processes", struct{}{}, 30*time.Second)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "output": res.Output})
}

func (s *server) handleClipboard(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID     string `json:"id"`
		Action string `json:"action"`
		Text   string `json:"text"`
	}
	if err := readJSON(r, &req); err != nil || req.ID == "" {
		writeErr(w, http.StatusBadRequest, "нужен id")
		return
	}
	if req.Action != "get" && req.Action != "set" {
		writeErr(w, http.StatusBadRequest, "action: get или set")
		return
	}
	res, err := s.doTask(r.Context(), req.ID, "clipboard", proto.ClipboardArgs{Action: req.Action, Text: req.Text}, 15*time.Second)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	if !res.OK {
		writeErr(w, http.StatusBadGateway, res.Output)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "output": res.Output, "text": res.Output})
}

func (s *server) handlePing(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if err := readJSON(r, &req); err != nil || req.ID == "" {
		writeErr(w, http.StatusBadRequest, "нужен id")
		return
	}
	start := time.Now()
	res, err := s.doTask(r.Context(), req.ID, "ping", struct{}{}, 10*time.Second)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": res.OK, "ms": time.Since(start).Milliseconds(), "output": res.Output})
}

func (s *server) checkAgentToken(r *http.Request) bool {
	tok := r.Header.Get("X-Agent-Token")
	if tok == "" {
		tok = r.URL.Query().Get("token")
	}
	return subtle.ConstantTimeCompare([]byte(tok), []byte(s.token)) == 1
}

func (s *server) handleAgentRegister(w http.ResponseWriter, r *http.Request) {
	if !s.checkAgentToken(r) {
		writeErr(w, http.StatusUnauthorized, "bad token")
		return
	}
	var info proto.AgentInfo
	if err := readJSON(r, &info); err != nil || info.ID == "" {
		writeErr(w, http.StatusBadRequest, "bad info")
		return
	}
	c := s.getOrCreateClient(info.ID)
	c.mu.Lock()
	first := c.lastSeen.IsZero()
	c.info = info
	c.lastSeen = time.Now()
	c.mu.Unlock()
	if first {
		log.Printf("agent connected: %s (%s@%s, %s/%s) from %s", info.ID, info.User, info.Hostname, info.OS, info.Arch, clientIP(r))
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "poll_wait_s": int(pollWait.Seconds())})
}

func (s *server) handleAgentPoll(w http.ResponseWriter, r *http.Request) {
	if !s.checkAgentToken(r) {
		writeErr(w, http.StatusUnauthorized, "bad token")
		return
	}
	id := r.URL.Query().Get("id")
	c := s.getClient(id)
	if c == nil {
		writeErr(w, http.StatusNotFound, "unknown agent, register first")
		return
	}
	c.mu.Lock()
	c.lastSeen = time.Now()
	c.mu.Unlock()

	timer := time.NewTimer(pollWait)
	defer timer.Stop()
	select {
	case task := <-c.tasks:
		c.mu.Lock()
		c.lastSeen = time.Now()
		c.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "task": task})
	case <-timer.C:
		c.mu.Lock()
		c.lastSeen = time.Now()
		c.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	case <-r.Context().Done():
	}
}

func (s *server) handleAgentResult(w http.ResponseWriter, r *http.Request) {
	if !s.checkAgentToken(r) {
		writeErr(w, http.StatusUnauthorized, "bad token")
		return
	}
	var res proto.TaskResult
	defer r.Body.Close()
	if err := json.NewDecoder(io.LimitReader(r.Body, maxResultBytes)).Decode(&res); err != nil || res.ID == "" {
		writeErr(w, http.StatusBadRequest, "bad result")
		return
	}
	if c := s.getClient(res.AgentID); c != nil {
		c.mu.Lock()
		c.lastSeen = time.Now()
		c.mu.Unlock()
	}
	s.mu.Lock()
	ch := s.waiters[res.ID]
	s.mu.Unlock()
	if ch != nil {
		select {
		case ch <- &res:
		default:
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
