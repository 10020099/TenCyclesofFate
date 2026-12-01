package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
)

// A bounded character form may be much larger than a short game action.
const maxSocketMessageBytes = 2 << 20

// The larger transport guard allows a friendly error for soft-limit violations.
const maxSocketReadBytes = 4 << 20

type Hub struct {
	mu      sync.RWMutex
	clients map[string]map[*websocket.Conn]*sync.Mutex
}

func newHub() *Hub { return &Hub{clients: make(map[string]map[*websocket.Conn]*sync.Mutex)} }
func (h *Hub) Add(id string, c *websocket.Conn) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.clients[id] == nil {
		h.clients[id] = make(map[*websocket.Conn]*sync.Mutex)
	}
	h.clients[id][c] = &sync.Mutex{}
}
func (h *Hub) Remove(id string, c *websocket.Conn) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.clients[id], c)
	if len(h.clients[id]) == 0 {
		delete(h.clients, id)
	}
}
func (h *Hub) Broadcast(id string, message any) {
	body, err := json.Marshal(message)
	if err != nil {
		return
	}
	var compressed bytes.Buffer
	zw := gzip.NewWriter(&compressed)
	if _, err = zw.Write(body); err != nil {
		return
	}
	if err = zw.Close(); err != nil {
		return
	}
	payload := append([]byte(nil), compressed.Bytes()...)
	h.mu.RLock()
	targets := make([]struct {
		c  *websocket.Conn
		mu *sync.Mutex
	}, 0, len(h.clients[id]))
	for c, m := range h.clients[id] {
		targets = append(targets, struct {
			c  *websocket.Conn
			mu *sync.Mutex
		}{c, m})
	}
	h.mu.RUnlock()
	for _, t := range targets {
		t.mu.Lock()
		_ = t.c.SetWriteDeadline(time.Now().Add(10 * time.Second))
		err := t.c.WriteMessage(websocket.BinaryMessage, payload)
		t.mu.Unlock()
		if err != nil {
			h.Remove(id, t.c)
			_ = t.c.Close()
		}
	}
}
func (h *Hub) Ping(id string, c *websocket.Conn) error {
	h.mu.RLock()
	mu := h.clients[id][c]
	h.mu.RUnlock()
	if mu == nil {
		return errors.New("websocket closed")
	}
	mu.Lock()
	defer mu.Unlock()
	return c.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second))
}
func (h *Hub) SendError(id string, c *websocket.Conn, err error) {
	h.mu.RLock()
	mu := h.clients[id][c]
	h.mu.RUnlock()
	if mu == nil {
		return
	}
	body, _ := json.Marshal(map[string]any{"type": "error", "detail": err.Error()})
	mu.Lock()
	_ = c.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_ = c.WriteMessage(websocket.TextMessage, body)
	mu.Unlock()
}

type App struct {
	store    *Store
	game     *Game
	settings Settings
	mux      *http.ServeMux
}

func newApp(st *Store, game *Game, cfg Settings) *App {
	a := &App{store: st, game: game, settings: cfg, mux: http.NewServeMux()}
	a.routes()
	return a
}
func (a *App) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") && r.Method != http.MethodGet && r.Method != http.MethodHead && !sameOrigin(r) {
		writeError(w, http.StatusForbidden, "请求来源无效")
		return
	}
	a.mux.ServeHTTP(w, r)
}
func (a *App) routes() {
	a.mux.HandleFunc("POST /api/register", a.register)
	a.mux.HandleFunc("POST /api/login", a.login)
	a.mux.HandleFunc("POST /api/logout", a.logout)
	a.mux.HandleFunc("POST /api/game/init", a.initGame)
	a.mux.HandleFunc("GET /api/ws", a.websocket)
	a.mux.HandleFunc("GET /api/healthz", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, map[string]string{"status": "ok"}) })
	static := http.FileServer(http.FS(frontendFS()))
	a.mux.Handle("GET /", static)
}
func (a *App) register(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie("player_key"); err == nil {
		if _, authErr := a.store.Authenticate(cookie.Value); authErr == nil {
			writeError(w, http.StatusConflict, "当前浏览器已有登录身份；请先登出后再创建新身份")
			return
		} else if !errors.Is(authErr, sql.ErrNoRows) {
			writeError(w, http.StatusInternalServerError, "读取登录状态失败，请稍后重试")
			return
		}
		// Invalid credentials do not strand the player on the sign-in screen.
	}
	id, token, err := a.store.Register()
	if err != nil {
		log.Printf("register: %v", err)
		writeError(w, 500, "创建账号失败")
		return
	}
	a.setCookie(w, r, token)
	writeJSON(w, 201, map[string]string{"message": "账号已创建。请立即保存下方恢复密钥；密钥只显示这一次。", "username": id, "recovery_key": token})
}
func (a *App) login(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		writeError(w, 403, "请求来源无效")
		return
	}
	var body struct {
		Key string `json:"key"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		writeError(w, 400, "请求格式错误")
		return
	}
	token := strings.TrimSpace(body.Key)
	id, err := a.store.Authenticate(token)
	if err != nil {
		writeError(w, 401, "恢复密钥无效")
		return
	}
	name, err := a.store.Username(id)
	if err != nil {
		writeError(w, 500, "读取账号失败")
		return
	}
	a.setCookie(w, r, token)
	writeJSON(w, 200, map[string]string{"message": "登录成功", "username": name, "user_id": id})
}
func (a *App) setCookie(w http.ResponseWriter, r *http.Request, token string) {
	secure := r.TLS != nil || strings.EqualFold(strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0]), "https")
	http.SetCookie(w, &http.Cookie{Name: "player_key", Value: token, Path: "/", MaxAge: 365 * 24 * 60 * 60, HttpOnly: true, Secure: secure, SameSite: http.SameSiteLaxMode})
}
func (a *App) logout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: "player_key", Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteLaxMode})
	writeJSON(w, 200, map[string]string{"message": "已登出"})
}
func (a *App) initGame(w http.ResponseWriter, r *http.Request) {
	id, ok := a.user(w, r)
	if !ok {
		return
	}
	session, err := a.game.Init(id)
	if err != nil {
		log.Printf("initialize game: %v", err)
		writeError(w, 500, "初始化存档失败")
		return
	}
	writeJSON(w, 200, session)
}
func (a *App) user(w http.ResponseWriter, r *http.Request) (string, bool) {
	cookie, err := r.Cookie("player_key")
	if err != nil {
		writeError(w, 401, "未登录，请先输入恢复密钥")
		return "", false
	}
	id, err := a.store.Authenticate(cookie.Value)
	if err != nil {
		writeError(w, 401, "登录状态无效，请重新登录")
		return "", false
	}
	return id, true
}

var upgrader = websocket.Upgrader{ReadBufferSize: 4096, WriteBufferSize: 4096, HandshakeTimeout: 10 * time.Second, CheckOrigin: func(r *http.Request) bool { return sameOrigin(r) }}

func (a *App) websocket(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie("player_key")
	if err != nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	id, err := a.store.Authenticate(cookie.Value)
	if err != nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	a.game.hub.Add(id, conn)
	done := make(chan struct{})
	defer func() { close(done); a.game.hub.Remove(id, conn); _ = conn.Close() }()
	conn.SetReadLimit(maxSocketReadBytes)
	_ = conn.SetReadDeadline(time.Now().Add(90 * time.Second))
	conn.SetPongHandler(func(string) error { return conn.SetReadDeadline(time.Now().Add(90 * time.Second)) })
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if err := a.game.hub.Ping(id, conn); err != nil {
					_ = conn.Close()
					return
				}
			}
		}
	}()
	if session, e := a.store.GetSession(id); e == nil {
		a.game.hub.Broadcast(id, map[string]any{"type": "full_state", "data": withoutInternal(session)})
	}
	for {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			if !websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
				log.Printf("websocket read (%s): %v", id, err)
			}
			return
		}
		if len(raw) > maxSocketMessageBytes {
			a.game.hub.SendError(id, conn, errors.New("角色资料过大：单次保存最多 2 MiB，请减少故事事件或分批调整"))
			continue
		}
		var msg ClientMessage
		if err := json.Unmarshal(raw, &msg); err != nil {
			a.game.hub.SendError(id, conn, errors.New("请求格式错误，请刷新后重试"))
			continue
		}
		if msg.Action == "" {
			continue
		}
		if err := a.game.BeginAction(id, msg.Action, msg.StateData); err != nil {
			a.game.hub.SendError(id, conn, err)
		}
	}
}
func sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	return err == nil && u.Host != "" && strings.EqualFold(u.Host, r.Host) && (u.Scheme == "http" || u.Scheme == "https")
}
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"detail": message})
}

func runServer(cfg Settings) error {
	st, err := openStore(cfg.DatabasePath)
	if err != nil {
		return fmt.Errorf("open game database: %w", err)
	}
	defer st.Close()
	hub := newHub()
	ai := newAIClient(cfg)
	game := newGame(st, ai, hub, cfg)
	app := newApp(st, game, cfg)
	addr := cfg.Host + ":" + cfg.Port
	srv := &http.Server{Addr: addr, Handler: app, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 90 * time.Second}
	errCh := make(chan error, 1)
	go func() {
		log.Printf("浮生十梦 Go backend listening at http://%s (database: %s)", addr, cfg.DatabasePath)
		errCh <- srv.ListenAndServe()
	}()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	select {
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	}
}
