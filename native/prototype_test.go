package main

import (
	"context"
	"crypto/tls"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHistorySelectsConfiguredMetricsAndBoundsRows(t *testing.T) {
	var c settings
	c.History.Enabled, c.History.Interval, c.History.Days = true, 10, 7
	c.History.Fields = []string{"cpu", "temperature"}
	h, err := openHistory(c, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer h.db.Close()
	now := time.Now()
	h.sample(reading{now: now, values: map[string]*float64{"cpu": fp(10), "ram": fp(80)}})
	h.sample(reading{now: now.Add(-time.Hour), values: map[string]*float64{"cpu": fp(30)}})
	result, err := h.query(context.Background(), "1h")
	if err != nil {
		t.Fatal(err)
	}
	rows := result["rows"].([][]any)
	if len(rows) != 1 || rows[0][1] != 10.0 || rows[0][2] != nil {
		t.Fatalf("unexpected rows: %#v", rows)
	}
}

func TestProtectedRoutesAndLoopbackAssets(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<title>PiTakt</title>"), 0600); err != nil {
		t.Fatal(err)
	}
	app := &application{assets: dir, sessions: map[string]session{}, historySlot: make(chan struct{}, 1)}
	handler := app.handler()
	for _, tc := range []struct {
		method, path string
		code         int
	}{
		{"GET", "/", 200}, {"GET", "/assets/credentials.toml", 404}, {"GET", "/api/live", 401},
		{"GET", "/api/history", 401}, {"POST", "/api/ntfy/test", 401}, {"POST", "/api/login", 403},
		{"GET", "/api/password", 405},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, tc.path, strings.NewReader("{}"))
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != tc.code {
				t.Fatal(fmt.Sprintf("got %d, want %d", w.Code, tc.code))
			}
			if w.Header().Get("Content-Security-Policy") == "" {
				t.Fatal("missing policy")
			}
		})
	}
}

func TestSampleShapeOnLinux(t *testing.T) {
	var cfg settings
	cfg.Mount = "/"
	cfg.Top = 5
	cfg.Modules.Processes = true
	cfg.Modules.Threads = true
	cfg.Modules.Network = true
	s := newSampler()
	s.sample(cfg, true)
	r := s.sample(cfg, true)
	body := r.body
	if body["cpu"] == nil || len(body["cores"].([]*float64)) == 0 || r.values["ram"] == nil {
		t.Fatal("missing resource metrics")
	}
	if len(body["top"].(object)["threads"].([]taskRow)) == 0 {
		t.Fatal("missing thread metrics")
	}
	standby := s.sample(cfg, false)
	if len(standby.processList) != 0 || len(standby.body["network"].([]object)) != 0 || s.tasks != nil {
		t.Fatal("standby collected dashboard-only details")
	}
	if standby.values["cpu"] == nil || standby.values["ram"] == nil || len(standby.cores) != len(r.cores) {
		t.Fatal("standby omitted recorded resource metrics")
	}
	resumed := s.sample(cfg, true)
	if len(resumed.processList) == 0 {
		t.Fatal("dashboard did not resume process collection")
	}
	for _, row := range resumed.processList {
		if row.CPU != nil {
			t.Fatal("dashboard reused process counters across standby")
		}
	}
}

func TestLANAccessChecksSubnetAndHost(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	handler := lanHandler("192.168.10.2", "pi.local", "8765", netip.MustParsePrefix("192.168.10.0/24"), next)
	for _, trial := range []struct {
		remote, host string
		want         int
	}{
		{"192.168.10.3:1234", "PI.local.:8765", 204},
		{"192.168.10.3:1234", "PI.local.", 204},
		{"192.168.10.3:1234", "192.168.10.2:8765", 204},
		{"192.168.10.3:1234", "192.168.10.2", 204},
		{"192.168.10.3:1234", "unknown.example:8765", 421},
		{"192.168.10.3:1234", "unknown.example", 421},
		{"192.168.10.3:1234", "pi.local:80", 421},
		{"192.168.10.3:1234", "pi.local:", 421},
		{"192.168.10.3:1234", "pi.local:8765:8765", 421},
		{"192.168.10.3:1234", "", 421},
		{"192.168.11.3:1234", "pi.local:8765", 403},
		{"192.168.11.3:1234", "pi.local", 403},
	} {
		request := httptest.NewRequest(http.MethodGet, "https://pi.local:8765/", nil)
		request.Host, request.RemoteAddr = trial.host, trial.remote
		reply := httptest.NewRecorder()
		handler.ServeHTTP(reply, request)
		if reply.Code != trial.want {
			t.Errorf("%s to %s: got %d, want %d", trial.remote, trial.host, reply.Code, trial.want)
		}
		if trial.want == 421 && !strings.Contains(reply.Body.String(), "https://pi.local:8765/monitor") {
			t.Errorf("missing canonical HTTPS address for %q", trial.host)
		}
	}
	for _, invalid := range []settings{
		{LANHost: "0.0.0.0"}, {LANHost: "::"}, {LANHost: "198.51.100.2"},
		{LANHost: "192.168.10.2", LANName: "pi.example"}, {LANHost: "192.168.10.2", Secure: true},
	} {
		if validateLAN(invalid) == nil {
			t.Errorf("accepted invalid LAN address or mode: %s %s", invalid.LANHost, invalid.LANName)
		}
	}
}

func TestLANHTTPSConfigAndSecureSessionCookie(t *testing.T) {
	cfg := settings{LANHost: "192.168.10.2", LANName: "pi.example.net", LANTLSCert: "cert.pem", LANTLSKey: "key.pem"}
	if err := validateLAN(cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := loadLANTLS(cfg, t.TempDir()); err == nil {
		t.Fatal("missing TLS files were accepted")
	}
	cfg.LANTLSKey = ""
	if validateLAN(cfg) == nil {
		t.Fatal("incomplete TLS settings were accepted")
	}
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	app := &application{}
	httpResponse := httptest.NewRecorder()
	app.cookie(httpResponse, req, fixtureSession, 60)
	req.TLS = &tls.ConnectionState{}
	httpsResponse := httptest.NewRecorder()
	app.cookie(httpsResponse, req, fixtureSession, 60)
	plain, secure := httpResponse.Result().Cookies()[0], httpsResponse.Result().Cookies()[0]
	if plain.Secure || !secure.Secure || secure.Name != "__Host-"+plain.Name {
		t.Fatal("session cookie did not reflect the connection security")
	}
	app.sessions = map[string]session{digest(fixtureSession): {expiry: time.Now().Add(time.Minute), tls: true}}
	req.TLS = nil
	req.AddCookie(plain)
	if app.authorize(httptest.NewRecorder(), req) {
		t.Fatal("an HTTPS session was accepted over HTTP")
	}
}

func TestInvalidMutationBody(t *testing.T) {
	for _, body := range []string{"{", strings.Repeat("x", 4097), "}", "{}{}"} {
		r := httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(body))
		r.Header.Set("X-PiTakt", "1")
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		if _, ok := input(w, r); ok || w.Code != 400 {
			t.Fatalf("got %d for malformed request", w.Code)
		}
	}
}
