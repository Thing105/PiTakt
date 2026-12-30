package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var fixtureSession = strings.Repeat("P", 43)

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
		digest(fixtureSession): {expiry: time.Now().Add(time.Minute)},
	}}
}

func requestDashboard(app *application, method, path string, body []byte, csrf bool) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, bytes.NewReader(body))
	r.AddCookie(&http.Cookie{Name: cookieName, Value: fixtureSession})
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

func TestAlertBatchSendsEnabledRulesInOrderAndReportsFailedDelivery(t *testing.T) {
	messages := make(chan string, 8)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			w.WriteHeader(400)
			return
		}
		messages <- string(body)
		if strings.Contains(string(body), "Memory") {
			w.WriteHeader(403)
			return
		}
		w.WriteHeader(204)
	}))
	defer receiver.Close()
	app := dashboardFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	app.serverCtx = ctx
	app.activateNtfy(ntfyProfile{ntfyConnection{true, receiver.URL, "test", 3, 0}, ""})
	const path = "/api/ntfy/test-alerts"
	if w := requestDashboard(app, "POST", path, []byte(`{}`), true); w.Code != 422 {
		t.Fatalf("no enabled rules returned %d", w.Code)
	}
	app.livePrefs.Store(&dashboardSettings{Rules: map[string]rule{
		"cpu": {Enabled: true}, "ram": {Enabled: true}, "voltage": {Enabled: true}, "swap": {Enabled: false},
	}})
	app.current.Store(&reading{values: map[string]*float64{"cpu": fp(21.3)}})
	if w := requestDashboard(app, "POST", path, []byte(`{}`), true); w.Code != 202 {
		t.Fatalf("batch returned %d", w.Code)
	}
	if w := requestDashboard(app, "POST", "/api/ntfy/test", []byte(`{}`), true); w.Code != 429 {
		t.Fatalf("overlapping test returned %d", w.Code)
	}
	for index, want := range []string{
		"[TEST] PiTakt: CPU utilization alert. Current value: 21.3%.",
		"[TEST] PiTakt: Memory utilization alert. Current value: 63.5%.",
		"[TEST] PiTakt: Undervoltage alert. Current value: clear.",
	} {
		select {
		case message := <-messages:
			if message != want {
				t.Fatalf("unexpected test message %q", message)
			}
			if index == 0 {
				app.current.Store(&reading{values: map[string]*float64{"ram": fp(63.5)}, body: object{"voltage": false}})
			}
		case <-time.After(testAlertInterval + time.Second):
			t.Fatal("test message did not arrive")
		}
	}
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		report := app.ntfy.Load().notifier.status()
		if report.State != "pending" {
			if report != (testDelivery{State: "failed", Total: 3, Sent: 2}) || len(messages) != 0 {
				t.Fatalf("unexpected final delivery report: %+v", report)
			}
			return
		}
	}
	t.Fatal("batch did not finish")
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

func TestCoreHistoryRetains64CoresInChronologicalBuckets(t *testing.T) {
	var c settings
	c.History.Enabled, c.History.Cores = true, true
	c.History.Interval, c.History.Days = 5, 7
	h, err := openHistory(c, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer h.db.Close()
	samples := make([]*float64, 64)
	samples[63] = fp(52)
	now := time.Now()
	h.sample(reading{now: now.Add(-30 * time.Second), cores: samples})
	latest := append([]*float64(nil), samples...)
	latest[63] = fp(72)
	h.sample(reading{now: now.Add(-10 * time.Second), cores: latest})
	if err := h.flush(now); err != nil {
		t.Fatal(err)
	}
	rows, err := h.queryCores(context.Background(), "1h")
	if err != nil || len(rows) != 2 {
		t.Fatalf("unexpected rows: %v, %v", rows, err)
	}
	for i, want := range []float64{52, 72} {
		var values []*float64
		if err := json.Unmarshal(rows[i][1].(json.RawMessage), &values); err != nil ||
			len(values) != 64 || values[63] == nil || *values[63] != want {
			t.Fatalf("unexpected core payload in bucket %d", i)
		}
	}
}
