package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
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
	s.sample(cfg)
	r := s.sample(cfg)
	body := r.body
	if body["cpu"] == nil || len(body["cores"].([]*float64)) == 0 || r.values["ram"] == nil {
		t.Fatal("missing resource metrics")
	}
	if len(body["top"].(object)["threads"].([]taskRow)) == 0 {
		t.Fatal("missing thread metrics")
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
