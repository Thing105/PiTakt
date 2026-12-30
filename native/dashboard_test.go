package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func dashboardFixture(t *testing.T) *application {
	t.Helper()
	c := settings{Interval: 5, Rules: map[string]rule{
		"service": {Enabled: true, Threshold: 1},
	}}
	c.History.Enabled, c.History.Cores = true, true
	c.History.Interval, c.History.Days = 60, 7
	c.History.Fields = []string{"cpu", "ram"}
	c.Modules.Processes = true
	return &application{c: c, dir: t.TempDir(), sessions: map[string]session{
		"private-test": {expiry: time.Now().Add(time.Minute)},
	}}
}

func requestDashboard(app *application, method, path string, body []byte, csrf bool) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, bytes.NewReader(body))
	r.AddCookie(&http.Cookie{Name: cookieName, Value: "private-test"})
	r.Header.Set("Content-Type", "application/json")
	if csrf {
		r.Header.Set("X-PiTakt", "1")
	}
	w := httptest.NewRecorder()
	app.handler().ServeHTTP(w, r)
	return w
}

func TestDashboardSettingsSaveLocalAndKeepReservedRulesOut(t *testing.T) {
	app := dashboardFixture(t)
	settings := dashboardFrom(app.c)
	if _, exists := settings.Rules["service"]; exists {
		t.Fatal("reserved rule should not appear in the dashboard settings")
	}
	settings.Interval = 1
	settings.Services = []string{"AdGuardHome.service"}
	body, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	if w := requestDashboard(app, "POST", "/api/settings", body, false); w.Code != 403 {
		t.Fatalf("missing CSRF header returned %d", w.Code)
	}
	if w := requestDashboard(app, "POST", "/api/settings", body, true); w.Code != 200 {
		t.Fatalf("valid settings returned %d: %s", w.Code, w.Body)
	}
	if live := app.livePrefs.Load(); live.Interval != 1 || live.Services[0] != "AdGuardHome.service" {
		t.Fatal("live preferences did not update")
	}
	file, err := os.ReadFile(filepath.Join(app.dir, settingsFile))
	if err != nil || strings.Contains(string(file), "token") {
		t.Fatalf("could not read safe persisted settings: %v", err)
	}
	if err = loadDashboardSettings(app.dir, &app.c); err != nil || app.c.Interval != 1 {
		t.Fatalf("saved settings did not load at startup: %v", err)
	}
}

func TestNtfyWebSettingsKeepTokenPrivateAndPersistRemoval(t *testing.T) {
	app := dashboardFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	app.serverCtx = ctx
	app.activateNtfy(ntfyProfile{ntfyConnection{false, "https://ntfy.sh", "test", 3, 1}, "original-token"})
	const path = "/api/ntfy/settings"
	body := []byte(`{"enabled":"false","server":"https://ntfy.sh","topic":"test","priority":"4","retries":"1","token":"replacement-token"}`)
	if w := requestDashboard(app, "POST", path, body, false); w.Code != 403 {
		t.Fatalf("missing CSRF header returned %d", w.Code)
	}
	if w := requestDashboard(app, "POST", path, body, true); w.Code != 200 || strings.Contains(w.Body.String(), "replacement-token") {
		t.Fatalf("unexpected save response status: %d", w.Code)
	}
	if w := requestDashboard(app, "GET", path, nil, false); w.Code != 200 ||
		strings.Contains(w.Body.String(), "replacement-token") || !strings.Contains(w.Body.String(), `"has_token":true`) {
		t.Fatalf("unexpected load response status: %d", w.Code)
	}
	if info, err := os.Stat(filepath.Join(app.dir, ntfySettingsFile)); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("ntfy file must be private")
	}
	clear := []byte(`{"enabled":"false","server":"https://ntfy.sh","topic":"test","priority":"4","retries":"1","clear_token":"true"}`)
	if w := requestDashboard(app, "POST", path, clear, true); w.Code != 200 {
		t.Fatalf("token removal returned %d", w.Code)
	}
	profile, err := loadNtfyProfile(app.dir, app.c, "original-token")
	if err != nil || profile.Token != "" || profile.Priority != 4 {
		t.Fatal("the saved connection or token removal did not survive reloading")
	}
}

func TestProcessPageFiltersWithoutChangingSharedSnapshot(t *testing.T) {
	app := dashboardFixture(t)
	rows := []taskRow{{PID: 1, Name: "init"}, {PID: 42, Name: "adguard", RSS: 4096}}
	app.current.Store(&reading{processList: rows})
	w := requestDashboard(app, "GET", "/api/processes?page=1&sort=ram&q=adguard", nil, false)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "adguard") ||
		strings.Contains(w.Body.String(), "init") || rows[0].PID != 1 {
		t.Fatalf("unexpected filtered results: %s", w.Body)
	}
}

func TestCoreHistoryPersistsWithIndependentSeries(t *testing.T) {
	var c settings
	c.History.Enabled, c.History.Cores = true, true
	c.History.Interval, c.History.Days = 5, 7
	c.History.Fields = []string{"cpu"}
	h, err := openHistory(c, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer h.db.Close()
	h.sample(reading{now: time.Now(), values: map[string]*float64{"cpu": fp(25)}, cores: []*float64{fp(30), nil, fp(20), fp(10)}})
	rows, err := h.queryCores(context.Background(), "1h")
	if err != nil || len(rows) != 1 || string(rows[0][1].(json.RawMessage)) != "[30,null,20,10]" {
		t.Fatalf("unexpected core series: %v, %v", rows, err)
	}
}
