package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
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
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/BurntSushi/toml"
)

const cookieName = "pitakt_session"

var version = "vXX.XX"

func (app *application) logicalCPUs() int {
	if latest := app.current.Load(); latest != nil && len(latest.cores) > 0 {
		return len(latest.cores)
	}
	return runtime.NumCPU()
}

type session struct {
	expiry, window time.Time
	issued, renew  time.Time
	requests       int
	tls            bool
	remembered     bool
}

func (s session) expired(now time.Time) bool {
	return !s.expiry.IsZero() && !now.Before(s.expiry)
}

type application struct {
	c                         settings
	auth                      credentials
	cookieScope               string
	dir, assets               string
	current                   atomic.Pointer[reading]
	dashboardSeen             atomic.Pointer[time.Time]
	mu                        sync.Mutex
	sessions                  map[string]session
	nextLogin, nextPassword   time.Time
	history                   *history
	historySlot               chan struct{}
	serverCtx                 context.Context
	ntfy                      atomic.Pointer[ntfyRuntime]
	webhook                   atomic.Pointer[webhookRuntime]
	nextTest, nextWebhookTest time.Time
	updates                   atomic.Pointer[packageUpdates]
	updateRequests            chan struct{}
	preferences               sync.Mutex
	discovery                 sync.Mutex
	livePrefs                 atomic.Pointer[dashboardSettings]
	enrollment                *lanEnrollment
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

func (app *application) sessionCookieName(r *http.Request) string {
	name := cookieName + app.cookieScope
	if r.TLS != nil {
		return "__Host-" + name
	}
	return name
}

func (app *application) sessionToken(r *http.Request) string {
	c, err := r.Cookie(app.sessionCookieName(r))
	if err != nil || len(c.Value) != 43 {
		return ""
	}
	return c.Value
}

func (app *application) token(r *http.Request) string {
	if cookie := app.sessionToken(r); cookie != "" {
		return digest(cookie)
	}
	return ""
}

func (app *application) cookie(w http.ResponseWriter, r *http.Request, token string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: app.sessionCookieName(r), Value: token, Path: "/", MaxAge: maxAge, HttpOnly: true,
		SameSite: http.SameSiteStrictMode, Secure: app.c.Secure || r.TLS != nil})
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
	remember := body["remember"] == "on"
	if remember && !(app.c.Secure || r.TLS != nil) {
		reject(w, 400)
		return
	}
	sessions := maps.Clone(app.sessions)
	changed := remember
	for key, s := range sessions {
		if s.expired(now) {
			delete(sessions, key)
			changed = changed || s.remembered
		}
	}
	current := app.token(r)
	changed = changed || sessions[current].remembered
	delete(sessions, current)
	if len(sessions) >= sessionLimit {
		var oldestKey string
		var oldest time.Time
		for key, s := range sessions {
			if oldestKey == "" || s.issued.Before(oldest) {
				oldest, oldestKey = s.issued, key
			}
		}
		changed = changed || sessions[oldestKey].remembered
		delete(sessions, oldestKey)
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		reject(w, 503)
		return
	}
	key := base64.RawURLEncoding.EncodeToString(raw)
	next := session{issued: now, window: now, tls: r.TLS != nil, remembered: remember}
	maxAge := 0
	if remember {
		next.renew = now.Add(rememberCookieRenewal)
		maxAge = rememberCookieMaxAge
	} else {
		next.expiry = now.Add(time.Duration(app.c.SessionMinutes) * time.Minute)
	}
	sessions[digest(key)] = next
	if changed && app.saveRemembered(sessions) != nil {
		reject(w, 503)
		return
	}
	app.sessions = sessions
	app.cookie(w, r, key, maxAge)
	jsonResponse(w, 200, object{"ok": true})
}

func (app *application) authorize(w http.ResponseWriter, r *http.Request) bool {
	now := time.Now()
	key := app.token(r)
	app.mu.Lock()
	defer app.mu.Unlock()
	known, ok := app.sessions[key]
	if !ok || known.expired(now) {
		delete(app.sessions, key)
		reject(w, 401)
		return false
	}
	if known.tls != (r.TLS != nil) {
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
	if known.remembered && r.Method == http.MethodGet && r.URL.Path == "/api/live" && !now.Before(known.renew) {
		app.cookie(w, r, app.sessionToken(r), rememberCookieMaxAge)
		known.renew = now.Add(rememberCookieRenewal)
	}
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
	if _, active := app.sessions[app.token(r)]; !active {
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
	username, password := body["username"], body["password"]
	if username == "" && password == "" || username != "" && !validUsername(username) ||
		password != "" && !validNewPassword(password) {
		reject(w, 400)
		return
	}
	next := app.auth
	if username != "" {
		next.Username = username
	}
	if password != "" {
		hash, err := hashPassword(password)
		if err != nil {
			reject(w, 503)
			return
		}
		next.Hash = hash
	}
	if next == app.auth {
		reject(w, 400)
		return
	}
	if next.InstallationID == "" {
		next.InstallationID = app.cookieScopeID()
	}
	if app.storeCredentials(next) != nil {
		reject(w, 503)
		return
	}
	app.auth = next
	clear(app.sessions)
	_ = app.saveRemembered(nil)
	app.cookie(w, r, "", -1)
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
	for _, name := range []string{"ntfy-google-play.png", "ntfy-app-store.png"} {
		mux.HandleFunc("GET /assets/"+name, func(w http.ResponseWriter, r *http.Request) {
			http.ServeFile(w, r, filepath.Join(app.assets, name))
		})
	}
	mux.HandleFunc("POST /api/login", app.login)
	mux.HandleFunc("GET /api/login/options", app.loginOptions)
	mux.HandleFunc("GET /lan-ca.cer", app.downloadCA)
	mux.HandleFunc("GET /api/settings", app.dashboardSettings)
	mux.HandleFunc("POST /api/settings", app.dashboardSettings)
	mux.HandleFunc("GET /api/processes", app.processPage)
	mux.HandleFunc("GET /api/services/process", app.serviceForProcess)
	mux.HandleFunc("POST /api/services/watch", app.watchService)
	mux.HandleFunc("POST /api/password", app.changePassword)
	mux.HandleFunc("GET /api/history/extrema", app.historyExtrema)
	mux.HandleFunc("POST /api/history/clear", app.clearHistory)
	mux.HandleFunc("GET /api/history/export", app.exportHistory)
	mux.HandleFunc("POST /api/logout", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := input(w, r); !ok {
			return
		}
		if !app.authorize(w, r) {
			return
		}
		app.mu.Lock()
		key := app.token(r)
		if app.sessions[key].remembered {
			sessions := maps.Clone(app.sessions)
			delete(sessions, key)
			if app.saveRemembered(sessions) != nil {
				app.mu.Unlock()
				reject(w, 503)
				return
			}
			app.sessions = sessions
		} else {
			delete(app.sessions, key)
		}
		app.mu.Unlock()
		app.cookie(w, r, "", -1)
		jsonResponse(w, 200, object{"ok": true})
	})
	mux.HandleFunc("GET /api/live", func(w http.ResponseWriter, r *http.Request) {
		if !app.authorize(w, r) {
			return
		}
		app.observeDashboard()
		current := app.current.Load()
		if current == nil {
			reject(w, 503)
			return
		}
		state := "disabled"
		var alertTest *testDelivery
		publisher := app.ntfy.Load()
		deliveryEnabled := publisher != nil && publisher.notifier != nil
		if deliveryEnabled {
			report := publisher.notifier.status()
			state = report.State
			if report.Total > 0 {
				alertTest = &report
			}
		}
		interval := app.c.Interval
		automatic, configuredRules := app.c.Ntfy.Automatic, app.c.Rules
		if preferences := app.livePrefs.Load(); preferences != nil {
			interval = preferences.Interval
			automatic, configuredRules = preferences.Automatic, preferences.Rules
		}
		payload := object{"interval": interval, "data": current.body, "ntfy_test": state, "ntfy_alert_test": alertTest, "package_updates": app.requestUpdates(), "version": version}
		if webhook := app.webhook.Load(); webhook != nil && webhook.notifier != nil {
			payload["webhook_test"] = webhook.notifier.status()
			deliveryEnabled = true
		}
		if automatic {
			limits := make(map[string]int, len(configuredRules))
			for key, rule := range configuredRules {
				if rule.Enabled {
					limits[key] = rule.Threshold
				}
			}
			payload["alert_thresholds"] = limits
			payload["alert_delivery"] = deliveryEnabled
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
		query := r.URL.Query()
		cores := query.Get("cores") == "1" && app.history.cores
		services, performance := query.Get("services") == "1", query.Get("performance") == "1"
		var units []string
		var logicalCPUs int
		if services {
			units, logicalCPUs = app.watchedUnits(), app.logicalCPUs()
		}
		version := strconv.FormatInt(app.history.revision.Load(), 10) + "/" +
			strconv.FormatInt(time.Now().Unix()/60, 10) + "/" + window + "/" + strconv.FormatBool(cores) +
			strconv.FormatBool(services) + strconv.FormatBool(performance) + "/" + strconv.Itoa(logicalCPUs) +
			"/" + strings.Join(units, ",")
		etag := "W/\"" + digest(version) + "\""
		if r.Header.Get("If-None-Match") == etag {
			w.Header().Set("ETag", etag)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		if !app.acquireHistory(w) {
			return
		}
		defer func() { <-app.historySlot }()
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		payload, err := app.history.query(ctx, window)
		if err == nil && cores {
			payload["cores"], err = app.history.queryCores(ctx, window)
		}
		if err == nil && services {
			payload["services"], err = app.history.queryServices(ctx, payload, units, logicalCPUs)
		}
		if err == nil && performance {
			payload["performance"], err = app.history.queryPerformance(ctx, payload)
		}
		if err != nil {
			reject(w, 503)
			return
		}
		w.Header().Set("ETag", etag)
		jsonResponse(w, 200, payload)
	})
	mux.HandleFunc("GET /api/ntfy/settings", app.ntfySettings)
	mux.HandleFunc("POST /api/ntfy/settings", app.ntfySettings)
	mux.HandleFunc("POST /api/ntfy/test", app.testNotification)
	mux.HandleFunc("POST /api/ntfy/test-alerts", app.testNotification)
	mux.HandleFunc("GET /api/webhook/settings", app.webhookSettings)
	mux.HandleFunc("POST /api/webhook/settings", app.webhookSettings)
	mux.HandleFunc("POST /api/webhook/test", app.testNotification)
	mux.HandleFunc("POST /api/webhook/test-alerts", app.testNotification)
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
	lanHost := flag.String("lan-host", "", "Private IPv4 address for HTTPS setup during init")
	lanName := flag.String("lan-name", "", "Optional DNS hostname for HTTPS setup during init")
	lanTLSPort := flag.Int("lan-tls-port", 8766, "LAN HTTPS port for setup during init")
	setupPort := flag.Int("port", 8765, "Dashboard port for setup during init")
	setupUsername := flag.String("username", "admin", "Account name for setup during init")
	setupPassword := flag.Bool("password-stdin", false, "Read the initial password from standard input")
	args := os.Args[1:]
	action := "serve"
	if len(args) > 0 && (args[0] == "init" || args[0] == "serve" || args[0] == "info") {
		action, args = args[0], args[1:]
	}
	if err := flag.CommandLine.Parse(args); err != nil {
		return err
	}
	if flag.NArg() == 1 && (flag.Arg(0) == "init" || flag.Arg(0) == "serve" || flag.Arg(0) == "info") {
		action = flag.Arg(0)
	} else if flag.NArg() != 0 {
		return errors.New("usage: pitakt-native [init|serve|info] [--data-dir directory]")
	}
	if *dir == "" {
		return errors.New("usage: pitakt-native [init|serve|info] [--data-dir directory]")
	}
	if action == "init" {
		options := setupAccount{username: *setupUsername}
		if *setupPassword {
			password, err := io.ReadAll(io.LimitReader(os.Stdin, 257))
			if err != nil || !validNewPassword(string(password)) {
				return errors.New("password must be between 12 and 256 bytes")
			}
			options.password = string(password)
		}
		return initializeAccount(*dir, os.Stdout, settings{LANHost: *lanHost, LANName: *lanName, LANTLSPort: *lanTLSPort, Port: *setupPort}, options)
	}
	if action == "info" {
		return installationInfo(*dir, os.Stdout)
	}
	if *assets == "" {
		return errors.New("pass --assets-dir when running an unpackaged build")
	}
	if runtime.GOARCH == "arm64" && os.Getenv("GOMAXPROCS") == "" {
		// Keep scheduler memory overhead low within the ARM64 Go memory budget.
		runtime.GOMAXPROCS(min(2, runtime.GOMAXPROCS(0)))
	}
	if os.Getenv("GOMEMLIMIT") == "" {
		limitMiB := int64(10)
		if runtime.GOARCH == "arm64" {
			limitMiB = 9
		}
		debug.SetMemoryLimit(limitMiB * 1024 * 1024)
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
		sessions: make(map[string]session), historySlot: make(chan struct{}, 1), updateRequests: make(chan struct{}, 1)}
	app.cookieScope = "-" + app.cookieScopeID()
	app.loadRemembered()
	handler := app.handler()
	port := strconv.Itoa(c.Port)
	newServer := func(handler http.Handler) *http.Server {
		return &http.Server{Handler: handler, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 6 * time.Second,
			WriteTimeout: 6 * time.Second, IdleTimeout: 15 * time.Second, MaxHeaderBytes: 8192}
	}
	type binding struct {
		server   *http.Server
		listener net.Listener
	}
	var bindings []binding
	bind := func(server *http.Server, network, host, port string) error {
		listener, err := net.Listen(network, net.JoinHostPort(host, port))
		if err == nil {
			bindings = append(bindings, binding{server, listener})
		}
		return err
	}
	defer func() {
		for _, b := range bindings {
			b.listener.Close()
		}
	}()
	if err := bind(newServer(handler), "tcp", c.Host, port); err != nil {
		return err
	}
	if c.LANHost != "" {
		subnet, err := lanPrefix(netip.MustParseAddr(c.LANHost))
		if err != nil {
			return err
		}
		tlsConfig, err := loadLANTLS(c, *dir)
		if err != nil {
			return err
		}
		app.enrollment, err = loadLANEnrollment(c, *dir, tlsConfig)
		if err != nil {
			return err
		}
		lanServer := newServer(lanHandler(c.LANHost, c.LANName, port, subnet, handler))
		if c.LANTLSPort == 0 {
			lanServer.TLSConfig = tlsConfig
		}
		if err := bind(lanServer, "tcp4", c.LANHost, port); err != nil {
			return err
		}
		if c.LANTLSPort != 0 {
			tlsPort := strconv.Itoa(c.LANTLSPort)
			secure := newServer(lanHandler(c.LANHost, c.LANName, tlsPort, subnet, handler))
			secure.TLSConfig = tlsConfig
			if err := bind(secure, "tcp4", c.LANHost, tlsPort); err != nil {
				return err
			}
		}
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
	webhookProfile, err := loadWebhookProfile(*dir)
	if err != nil {
		return err
	}
	app.activateWebhook(webhookProfile)
	go app.checkUpdates(ctx, countAPTUpdates)
	sampler := newSampler()
	ntfyRules, webhookRules := rules{state: make(map[string]*ruleState)}, rules{state: make(map[string]*ruleState)}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer sampler.serviceReader.close()
		ticker := time.NewTicker(time.Duration(c.Interval) * time.Second)
		defer ticker.Stop()
		active := c
		var applied *dashboardSettings
		var publisher *ntfyRuntime
		var webhook *webhookRuntime
		for {
			if preferences := app.livePrefs.Load(); preferences != nil && applied != preferences {
				if active.Interval != preferences.Interval {
					active.Interval = preferences.Interval
					ticker.Reset(time.Duration(active.Interval) * time.Second)
				}
				active.Services = preferences.Services
				active.ShowGPU, active.ShowGRAM = preferences.ShowGPU, preferences.ShowGRAM
				active.Modules.Services = c.Modules.Services || len(active.Services) > 0
				if active.Ntfy.Automatic != preferences.Automatic || !maps.Equal(active.Rules, preferences.Rules) {
					clear(ntfyRules.state)
					clear(webhookRules.state)
				}
				active.Ntfy.Automatic, active.Ntfy.Recovery, active.Rules = preferences.Automatic, preferences.Recovery, preferences.Rules
				applied = preferences
			}
			current := sampler.sample(active, app.dashboardActive(time.Now(), active.Interval))
			app.current.Store(&current)
			if next := app.ntfy.Load(); next != publisher {
				clear(ntfyRules.state)
				publisher = next
			}
			if publisher != nil && publisher.notifier != nil && active.Ntfy.Automatic {
				ntfyRules.apply(active, publisher.notifier, current)
			}
			if next := app.webhook.Load(); next != webhook {
				clear(webhookRules.state)
				webhook = next
			}
			if webhook != nil && webhook.notifier != nil && active.Ntfy.Automatic {
				webhookRules.apply(active, webhook.notifier, current)
			}
			if app.history != nil {
				app.history.sample(current)
			}
			select {
			case <-ctx.Done():
				if app.history != nil {
					if err := app.history.finish(time.Now()); err != nil {
						log.Print("Could not save final history batch")
					}
				}
				return
			case <-ticker.C:
			}
		}
	}()
	serveErr := make(chan error, len(bindings))
	for _, b := range bindings {
		go func() {
			if b.server.TLSConfig != nil {
				serveErr <- b.server.ServeTLS(b.listener, "", "")
			} else {
				serveErr <- b.server.Serve(b.listener)
			}
		}()
	}
	select {
	case err = <-serveErr:
	case <-ctx.Done():
	}
	cancel()
	shutdown, stop := context.WithTimeout(context.Background(), 3*time.Second)
	defer stop()
	for _, b := range bindings {
		_ = b.server.Shutdown(shutdown)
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
