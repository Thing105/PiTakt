package main

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log"
	"maps"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/BurntSushi/toml"
)

const cookieName = "pitakt_session"

type session struct {
	expiry, window time.Time
	requests       int
}

type application struct {
	c                       settings
	auth                    credentials
	dir, assets             string
	current                 atomic.Pointer[reading]
	mu                      sync.Mutex
	sessions                map[string]session
	nextLogin, nextPassword time.Time
	history                 *history
	historySlot             chan struct{}
	serverCtx               context.Context
	ntfy                    atomic.Pointer[ntfyRuntime]
	nextTest                time.Time
	updates                 atomic.Pointer[packageUpdates]
	preferences             sync.Mutex
	discovery               sync.Mutex
	livePrefs               atomic.Pointer[dashboardSettings]
}

func jsonResponse(w http.ResponseWriter, code int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(payload)
}

func reject(w http.ResponseWriter, code int) { jsonResponse(w, code, object{"error": code}) }

func input(w http.ResponseWriter, r *http.Request) (map[string]string, bool) {
	if r.Header.Get("X-PiTakt") != "1" {
		reject(w, 403)
		return nil, false
	}
	t, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if t != "application/json" || r.ContentLength > 4096 {
		reject(w, 400)
		return nil, false
	}
	defer r.Body.Close()
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	var result map[string]string
	if decoder.Decode(&result) != nil || result == nil {
		reject(w, 400)
		return nil, false
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		reject(w, 400)
		return nil, false
	}
	return result, true
}

func token(r *http.Request) string {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return ""
	}
	return c.Value
}

func (app *application) cookie(w http.ResponseWriter, token string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: token, Path: "/", MaxAge: maxAge, HttpOnly: true,
		SameSite: http.SameSiteStrictMode, Secure: app.c.Secure})
}

func (app *application) login(w http.ResponseWriter, r *http.Request) {
	body, ok := input(w, r)
	if !ok {
		return
	}
	app.mu.Lock()
	defer app.mu.Unlock()
	now := time.Now()
	if now.Before(app.nextLogin) {
		reject(w, 429)
		return
	}
	app.nextLogin = now.Add(2 * time.Second)
	if !matchesPassword(body["password"], app.auth.Hash) || body["username"] != app.auth.Username {
		reject(w, 401)
		return
	}
	for key, s := range app.sessions {
		if !now.Before(s.expiry) {
			delete(app.sessions, key)
		}
	}
	delete(app.sessions, token(r))
	if len(app.sessions) >= 32 {
		var oldestKey string
		var oldest time.Time
		for key, s := range app.sessions {
			if oldest.IsZero() || s.expiry.Before(oldest) {
				oldest, oldestKey = s.expiry, key
			}
		}
		delete(app.sessions, oldestKey)
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		reject(w, 503)
		return
	}
	key := base64.RawURLEncoding.EncodeToString(raw)
	lifetime := app.c.SessionMinutes * 60
	app.sessions[key] = session{now.Add(time.Duration(lifetime) * time.Second), now, 0}
	app.cookie(w, key, lifetime)
	jsonResponse(w, 200, object{"ok": true})
}

func (app *application) authorize(w http.ResponseWriter, r *http.Request) bool {
	now := time.Now()
	key := token(r)
	app.mu.Lock()
	defer app.mu.Unlock()
	known, ok := app.sessions[key]
	if !ok || !now.Before(known.expiry) {
		delete(app.sessions, key)
		reject(w, 401)
		return false
	}
	if now.Sub(known.window) >= time.Second {
		known.window = now
		known.requests = 0
	}
	if known.requests >= 12 {
		reject(w, 429)
		return false
	}
	known.requests++
	app.sessions[key] = known
	return true
}
func (app *application) changePassword(w http.ResponseWriter, r *http.Request) {
	body, ok := input(w, r)
	if !ok {
		return
	}
	if !app.authorize(w, r) {
		return
	}
	app.mu.Lock()
	defer app.mu.Unlock()
	if _, active := app.sessions[token(r)]; !active {
		reject(w, 401)
		return
	}
	now := time.Now()
	if now.Before(app.nextPassword) {
		reject(w, 429)
		return
	}
	app.nextPassword = now.Add(2 * time.Second)
	if !matchesPassword(body["current"], app.auth.Hash) {
		reject(w, 403)
		return
	}
	password := body["password"]
	if len(password) < 12 || len(password) > 256 {
		reject(w, 400)
		return
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		reject(w, 503)
		return
	}
	sum, err := pbkdf2.Key(sha256.New, password, salt, 600000, 32)
	if err != nil {
		reject(w, 503)
		return
	}
	next := app.auth
	next.Hash = hex.EncodeToString(salt) + "$" + hex.EncodeToString(sum)
	if err = app.storeCredentials(next); err != nil {
		reject(w, 503)
		return
	}
	app.auth = next
	clear(app.sessions)
	app.cookie(w, "", -1)
	jsonResponse(w, 200, object{"ok": true})
}
func (app *application) storeCredentials(next credentials) error {
	tmp, err := os.CreateTemp(app.dir, ".native-credentials-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if err = toml.NewEncoder(tmp).Encode(next); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(app.dir, "credentials.toml"))
}

func (app *application) handler() http.Handler {
	mux := http.NewServeMux()
	for pattern, name := range map[string]string{"GET /{$}": "index.html", "GET /monitor": "index.html", "GET /history": "index.html", "GET /processes": "index.html", "GET /settings": "index.html", "GET /alerts": "index.html", "GET /assets/app.css": "app.css", "GET /assets/app.js": "app.js", "GET /assets/pitakt-icon.png": "pitakt-icon.png"} {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			http.ServeFile(w, r, filepath.Join(app.assets, name))
		})
	}
	mux.HandleFunc("POST /api/login", app.login)
	mux.HandleFunc("GET /api/settings", app.dashboardSettings)
	mux.HandleFunc("POST /api/settings", app.dashboardSettings)
	mux.HandleFunc("GET /api/processes", app.processPage)
	mux.HandleFunc("GET /api/services/available", app.availableServices)
	mux.HandleFunc("GET /api/services/process", app.serviceForProcess)
	mux.HandleFunc("POST /api/services/watch", app.watchService)
	mux.HandleFunc("POST /api/password", app.changePassword)
	mux.HandleFunc("POST /api/logout", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := input(w, r); !ok {
			return
		}
		if !app.authorize(w, r) {
			return
		}
		app.mu.Lock()
		delete(app.sessions, token(r))
		app.mu.Unlock()
		app.cookie(w, "", -1)
		jsonResponse(w, 200, object{"ok": true})
	})
	mux.HandleFunc("GET /api/live", func(w http.ResponseWriter, r *http.Request) {
		if !app.authorize(w, r) {
			return
		}
		current := app.current.Load()
		if current == nil {
			reject(w, 503)
			return
		}
		state := "disabled"
		publisher := app.ntfy.Load()
		if publisher != nil && publisher.notifier != nil {
			state = publisher.notifier.status()
		}
		interval := app.c.Interval
		automatic, configuredRules := app.c.Ntfy.Automatic, app.c.Rules
		if preferences := app.livePrefs.Load(); preferences != nil {
			interval = preferences.Interval
			automatic, configuredRules = preferences.Automatic, preferences.Rules
		}
		payload := object{"interval": interval, "data": current.body, "ntfy_test": state, "package_updates": app.updates.Load()}
		if state != "disabled" && automatic {
			limits := make(map[string]int, len(configuredRules))
			for key, rule := range configuredRules {
				if rule.Enabled {
					limits[key] = rule.Threshold
				}
			}
			payload["alert_thresholds"] = limits
		}
		jsonResponse(w, 200, payload)
	})
	mux.HandleFunc("GET /api/history", func(w http.ResponseWriter, r *http.Request) {
		if !app.authorize(w, r) {
			return
		}
		window := r.URL.Query().Get("range")
		if window == "" {
			window = "1h"
		}
		if windows[window] == 0 {
			reject(w, 400)
			return
		}
		if app.history == nil {
			jsonResponse(w, 200, object{"enabled": false, "fields": []string{}, "rows": [][]any{}})
			return
		}
		select {
		case app.historySlot <- struct{}{}:
		default:
			reject(w, 429)
			return
		}
		defer func() { <-app.historySlot }()
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		payload, err := app.history.query(ctx, window)
		if err == nil && r.URL.Query().Get("cores") == "1" && app.history.cores {
			payload["cores"], err = app.history.queryCores(ctx, window)
		}
		if err != nil {
			reject(w, 503)
			return
		}
		jsonResponse(w, 200, payload)
	})
	mux.HandleFunc("GET /api/ntfy/settings", app.ntfySettings)
	mux.HandleFunc("POST /api/ntfy/settings", app.ntfySettings)
	mux.HandleFunc("POST /api/ntfy/test", app.testNotification)
	slots := make(chan struct{}, 8)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		headers := w.Header()
		headers.Set("Cache-Control", "no-store")
		headers.Set("X-Content-Type-Options", "nosniff")
		headers.Set("Referrer-Policy", "no-referrer")
		headers.Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		select {
		case slots <- struct{}{}:
		default:
			reject(w, 429)
			return
		}
		defer func() { <-slots }()
		mux.ServeHTTP(w, r)
	})
}

func run() error {
	syscall.Umask(0o077)
	base, err := os.UserConfigDir()
	if err != nil {
		base = ""
	}
	defaultDir := ""
	if base != "" {
		defaultDir = filepath.Join(base, "pitakt-native")
	}
	dir := flag.String("data-dir", defaultDir, "Directory containing PiTakt settings and credentials")
	assets := flag.String("assets-dir", os.Getenv("PITAKT_ASSETS_DIR"), "Directory with PiTakt dashboard files")
	args := os.Args[1:]
	action := "serve"
	if len(args) > 0 && (args[0] == "init" || args[0] == "serve") {
		action, args = args[0], args[1:]
	}
	if err := flag.CommandLine.Parse(args); err != nil {
		return err
	}
	if flag.NArg() == 1 && (flag.Arg(0) == "init" || flag.Arg(0) == "serve") {
		action = flag.Arg(0)
	} else if flag.NArg() != 0 {
		return errors.New("usage: pitakt-native [init|serve] [--data-dir directory]")
	}
	if *dir == "" {
		return errors.New("usage: pitakt-native [init|serve] [--data-dir directory]")
	}
	if action == "init" {
		return initialize(*dir, os.Stdout)
	}
	if *assets == "" {
		return errors.New("pass --assets-dir when running an unpackaged build")
	}
	if os.Getenv("GOMEMLIMIT") == "" {
		debug.SetMemoryLimit(7 * 1024 * 1024)
	}
	if os.Getenv("GOGC") == "" {
		debug.SetGCPercent(50)
	}
	c, auth, err := loadSettings(*dir)
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	app := &application{c: c, auth: auth, dir: *dir, assets: *assets, serverCtx: ctx,
		sessions: make(map[string]session), historySlot: make(chan struct{}, 1)}
	handler := app.handler()
	port := strconv.Itoa(c.Port)
	newServer := func(handler http.Handler) *http.Server {
		return &http.Server{Handler: handler, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 6 * time.Second,
			WriteTimeout: 6 * time.Second, IdleTimeout: 15 * time.Second, MaxHeaderBytes: 8192}
	}
	server := newServer(handler)
	listener, err := net.Listen("tcp", net.JoinHostPort(c.Host, port))
	if err != nil {
		return err
	}
	defer listener.Close()
	var lanServer *http.Server
	var lanListener net.Listener
	if c.LANHost != "" {
		subnet, err := lanPrefix(netip.MustParseAddr(c.LANHost))
		if err != nil {
			return err
		}
		lanListener, err = net.Listen("tcp4", net.JoinHostPort(c.LANHost, port))
		if err != nil {
			return err
		}
		defer lanListener.Close()
		lanServer = newServer(lanHandler(c.LANHost, c.LANName, port, subnet, handler))
	}
	if c.History.Enabled {
		app.history, err = openHistory(c, *dir)
		if err != nil {
			return errors.New("cannot open SQLite history")
		}
		defer app.history.db.Close()
	}
	profile, err := loadNtfyProfile(*dir, c, auth.Token)
	if err != nil {
		return err
	}
	app.activateNtfy(profile)
	go app.checkUpdates(ctx)
	sampler := newSampler()
	rules := rules{state: make(map[string]*ruleState)}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer sampler.serviceReader.close()
		ticker := time.NewTicker(time.Duration(c.Interval) * time.Second)
		defer ticker.Stop()
		active := c
		var applied *dashboardSettings
		var publisher *ntfyRuntime
		for {
			if preferences := app.livePrefs.Load(); preferences != nil && applied != preferences {
				if active.Interval != preferences.Interval {
					active.Interval = preferences.Interval
					ticker.Reset(time.Duration(active.Interval) * time.Second)
				}
				active.Services = preferences.Services
				active.Modules.Services = c.Modules.Services || len(active.Services) > 0
				if active.Ntfy.Automatic != preferences.Automatic || !maps.Equal(active.Rules, preferences.Rules) {
					clear(rules.state)
				}
				active.Ntfy.Automatic, active.Ntfy.Recovery, active.Rules = preferences.Automatic, preferences.Recovery, preferences.Rules
				applied = preferences
			}
			current := sampler.sample(active)
			app.current.Store(&current)
			if app.history != nil {
				app.history.sample(current)
			}
			if next := app.ntfy.Load(); next != publisher {
				clear(rules.state)
				publisher = next
			}
			if publisher != nil && publisher.notifier != nil && active.Ntfy.Automatic {
				rules.apply(active, publisher.notifier, current)
			}
			select {
			case <-ctx.Done():
				if app.history != nil {
					if err := app.history.flush(time.Now()); err != nil {
						log.Print("Could not save final history batch")
					}
				}
				return
			case <-ticker.C:
			}
		}
	}()
	serveErr := make(chan error, 2)
	go func() { serveErr <- server.Serve(listener) }()
	if lanServer != nil {
		go func() { serveErr <- lanServer.Serve(lanListener) }()
	}
	select {
	case err = <-serveErr:
	case <-ctx.Done():
	}
	cancel()
	shutdown, stop := context.WithTimeout(context.Background(), 3*time.Second)
	defer stop()
	_ = server.Shutdown(shutdown)
	if lanServer != nil {
		_ = lanServer.Shutdown(shutdown)
	}
	<-done
	if os.Getenv("PITAKT_RESOURCE_DIAGNOSTICS") == "1" {
		var helpers syscall.Rusage
		if syscall.Getrusage(syscall.RUSAGE_CHILDREN, &helpers) == nil {
			log.Printf("helper RSS high-water including pre-exec memory: %d KiB", helpers.Maxrss)
		}
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
