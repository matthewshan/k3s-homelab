// minecraft-console is a small web page for running commands on Minecraft
// servers through itzg's SSH remote console, with autocomplete.
package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

//go:embed web
var webFS embed.FS

var version = "dev"

const historySize = 50

type HistoryEntry struct {
	Time    time.Time `json:"time"`
	Command string    `json:"command"`
	Status  string    `json:"status"` // ok, blocked, error
	Output  []string  `json:"output,omitempty"`
	Note    string    `json:"note,omitempty"`
}

type server struct {
	cfg     ServerConfig
	console *Console

	histMu  sync.Mutex
	history []HistoryEntry

	playersMu sync.Mutex
	players   *playersReply
	playersAt time.Time
}

type App struct {
	log     *slog.Logger
	auth    *Auth
	catalog *Catalog
	servers map[string]*server
	order   []string
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "pack-ids" {
		if err := packIDs(os.Args[2:], os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	cfg, err := loadConfig(envOr("CONFIG_FILE", "/config/servers.json"))
	if err != nil {
		return err
	}
	password := os.Getenv("APP_PASSWORD")
	authDisabled := os.Getenv("AUTH_DISABLED") == "true"
	if password == "" && !authDisabled {
		return errors.New("APP_PASSWORD is empty (set AUTH_DISABLED=true to run without a login)")
	}
	if authDisabled {
		log.Warn("login is disabled: anyone who can reach this page controls the servers")
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	app := &App{
		log:     log,
		auth:    NewAuth(password, authDisabled, os.Getenv("COOKIE_INSECURE") == "true"),
		catalog: NewCatalog(log, cfg.Servers),
		servers: map[string]*server{},
	}
	for i := range cfg.Servers {
		s := &server{cfg: cfg.Servers[i]}
		s.console = NewConsole(&s.cfg, log)
		app.servers[s.cfg.ID] = s
		app.order = append(app.order, s.cfg.ID)
		go s.console.Run(ctx)
	}
	go app.catalog.Run(ctx)

	srv := &http.Server{
		Addr:              envOr("LISTEN_ADDR", ":8080"),
		Handler:           app.routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(shutdownCtx)
	}()
	log.Info("listening", "addr", srv.Addr, "version", version, "servers", len(app.order))
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func (a *App) routes() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(webFS, "web")
	files := http.FileServer(http.FS(static))
	mux.Handle("GET /", noCache(files))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
	mux.HandleFunc("GET /api/session", a.handleSession)
	mux.HandleFunc("POST /api/login", a.handleLogin)
	mux.HandleFunc("POST /api/logout", a.handleLogout)
	mux.Handle("GET /api/servers", a.protected(a.handleServers))
	mux.Handle("GET /api/servers/{id}/catalog", a.protected(a.handleCatalog))
	mux.Handle("GET /api/servers/{id}/players", a.protected(a.handlePlayers))
	mux.Handle("GET /api/servers/{id}/history", a.protected(a.handleHistory))
	mux.Handle("GET /api/servers/{id}/log", a.protected(a.handleLog))
	mux.Handle("POST /api/servers/{id}/command", a.protected(a.handleCommand))
	return securityHeaders(mux)
}

func securityHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hd := w.Header()
		hd.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		hd.Set("X-Content-Type-Options", "nosniff")
		hd.Set("Referrer-Policy", "no-referrer")
		h.ServeHTTP(w, r)
	})
}

func noCache(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		h.ServeHTTP(w, r)
	})
}

// protected requires a session. State-changing requests must also carry the
// X-Requested-With header, which a cross-site form or image can't send.
func (a *App) protected(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !a.auth.Authenticated(r) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "login required"})
			return
		}
		if r.Method != http.MethodGet && r.Header.Get("X-Requested-With") != "minecraft-console" {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "missing X-Requested-With header"})
			return
		}
		h(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func (a *App) server(w http.ResponseWriter, r *http.Request) *server {
	s, ok := a.servers[r.PathValue("id")]
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "unknown server"})
		return nil
	}
	return s
}

func (a *App) handleSession(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"authenticated": a.auth.Authenticated(r), "authDisabled": a.auth.disabled, "version": version})
}

func (a *App) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-Requested-With") != "minecraft-console" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "missing X-Requested-With header"})
		return
	}
	var body struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad request"})
		return
	}
	ok, throttled := a.auth.Login(w, body.Password)
	switch {
	case throttled:
		a.log.Warn("login throttled", "event", "login", "client", clientIP(r))
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many failed logins, try again in a few minutes"})
	case !ok:
		a.log.Warn("login failed", "event", "login", "client", clientIP(r))
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "wrong password"})
	default:
		a.log.Info("login", "event", "login", "client", clientIP(r))
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}
}

func (a *App) handleLogout(w http.ResponseWriter, r *http.Request) {
	a.auth.Logout(w)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *App) handleServers(w http.ResponseWriter, r *http.Request) {
	type info struct {
		ID      string        `json:"id"`
		Name    string        `json:"name"`
		Edition string        `json:"edition"`
		Status  ConsoleStatus `json:"status"`
	}
	out := []info{}
	for _, id := range a.order {
		s := a.servers[id]
		out = append(out, info{ID: id, Name: s.cfg.Name, Edition: s.cfg.Edition, Status: s.console.Status()})
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *App) handleCatalog(w http.ResponseWriter, r *http.Request) {
	s := a.server(w, r)
	if s == nil {
		return
	}
	enc, ok := a.catalog.Get(s.cfg.ID)
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "autocomplete data not downloaded yet"})
		return
	}
	w.Header().Set("ETag", enc.etag)
	w.Header().Set("Cache-Control", "private, no-cache")
	if r.Header.Get("If-None-Match") == enc.etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Encoding", "gzip")
	w.Header().Set("Vary", "Accept-Encoding")
	w.Write(enc.gz)
}

func (s *server) addHistory(e HistoryEntry) {
	s.histMu.Lock()
	defer s.histMu.Unlock()
	s.history = append(s.history, e)
	if len(s.history) > historySize {
		s.history = s.history[len(s.history)-historySize:]
	}
}

func (a *App) handleHistory(w http.ResponseWriter, r *http.Request) {
	s := a.server(w, r)
	if s == nil {
		return
	}
	s.histMu.Lock()
	out := append([]HistoryEntry{}, s.history...)
	s.histMu.Unlock()
	writeJSON(w, http.StatusOK, out)
}

func (a *App) handleCommand(w http.ResponseWriter, r *http.Request) {
	s := a.server(w, r)
	if s == nil {
		return
	}
	var body struct {
		Command string `json:"command"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad request"})
		return
	}
	entry := HistoryEntry{Time: time.Now().UTC(), Command: strings.TrimSpace(body.Command)}
	logAttrs := []any{"event", "command", "server", s.cfg.ID, "client", clientIP(r)}

	cmd, err := normalizeCommand(body.Command)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	entry.Command = cmd
	if reason := checkBlocked(cmd); reason != "" {
		entry.Status, entry.Note = "blocked", reason
		a.log.Warn("command blocked", append(logAttrs, "command", cmd, "reason", reason)...)
		s.addHistory(entry)
		writeJSON(w, http.StatusOK, entry)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	out, err := s.console.Exec(ctx, cmd)
	entry.Output = out
	if err != nil {
		entry.Status, entry.Note = "error", err.Error()
	} else {
		entry.Status = "ok"
		if len(out) == 0 {
			entry.Note = "The server printed nothing. Many commands only reply to players in game."
		}
		if s.cfg.AllowlistFromEnv && isAllowlistChange(cmd) {
			entry.Note = "This allow-list change lasts until the next server restart. Also update the allow-list in the server's configuration to keep it."
		}
	}
	logged := out
	if len(logged) > 20 {
		logged = logged[:20]
	}
	a.log.Info("command run", append(logAttrs, "command", cmd, "status", entry.Status, "error", entry.Note, "output", logged)...)
	s.addHistory(entry)
	if f := strings.Fields(strings.ToLower(cmd)); len(f) == 1 && f[0] == "list" {
		s.setPlayers(parsePlayers(out))
	}
	writeJSON(w, http.StatusOK, entry)
}

type playersReply struct {
	Online  int      `json:"online"`
	Max     int      `json:"max"`
	Players []string `json:"players"`
}

var listHeader = regexp.MustCompile(`There are (\d+)/(\d+) players online`)

// parsePlayers reads BDS's `list` reply: a header line, then the names
// separated by commas on the next line.
func parsePlayers(lines []string) *playersReply {
	for i, l := range lines {
		m := listHeader.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		p := &playersReply{Players: []string{}}
		p.Online, _ = strconv.Atoi(m[1])
		p.Max, _ = strconv.Atoi(m[2])
		if p.Online > 0 && i+1 < len(lines) {
			for _, n := range strings.Split(stripLogPrefix(lines[i+1]), ",") {
				if n = strings.TrimSpace(n); n != "" {
					p.Players = append(p.Players, n)
				}
			}
		}
		return p
	}
	return nil
}

var logPrefix = regexp.MustCompile(`^\[[^\]]*\]\s*`)

func stripLogPrefix(s string) string { return logPrefix.ReplaceAllString(s, "") }

func (s *server) setPlayers(p *playersReply) {
	if p == nil {
		return
	}
	s.playersMu.Lock()
	s.players, s.playersAt = p, time.Now()
	s.playersMu.Unlock()
}

func (a *App) handlePlayers(w http.ResponseWriter, r *http.Request) {
	s := a.server(w, r)
	if s == nil {
		return
	}
	s.playersMu.Lock()
	cached, at := s.players, s.playersAt
	s.playersMu.Unlock()
	if cached != nil && time.Since(at) < 15*time.Second {
		writeJSON(w, http.StatusOK, cached)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	out, err := s.console.Exec(ctx, "list")
	p := parsePlayers(out)
	if err != nil || p == nil {
		msg := "could not read the player list"
		if err != nil {
			msg = err.Error()
		}
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": msg})
		return
	}
	s.setPlayers(p)
	writeJSON(w, http.StatusOK, p)
}

// handleLog streams console output as server-sent events.
func (a *App) handleLog(w http.ResponseWriter, r *http.Request) {
	s := a.server(w, r)
	if s == nil {
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	recent, ch, unsub := s.console.Subscribe()
	defer unsub()
	send := func(line string) {
		b, _ := json.Marshal(line)
		fmt.Fprintf(w, "data: %s\n\n", b)
	}
	for _, l := range recent {
		send(l)
	}
	flusher.Flush()
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case l := <-ch:
			send(l)
			flusher.Flush()
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}
