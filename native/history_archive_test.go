package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestHistoryETagSkipsQueryAndChangesWithNewSamples(t *testing.T) {
	app := dashboardFixture(t)
	db, err := openHistory(app.c, app.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.db.Close()
	app.history, app.historySlot = db, make(chan struct{}, 1)
	const path = "/api/history?range=7d&cores=1&services=1&performance=1"
	first := requestDashboard(app, http.MethodGet, path, nil, false)
	if first.Code != 200 || first.Header().Get("ETag") == "" {
		t.Fatalf("initial history returned %d and no reusable tag", first.Code)
	}
	request := httptest.NewRequest(http.MethodGet, path, nil)
	request.AddCookie(&http.Cookie{Name: cookieName, Value: fixtureSession})
	request.Header.Set("If-None-Match", first.Header().Get("ETag"))
	reply := httptest.NewRecorder()
	app.historySlot <- struct{}{}
	app.handler().ServeHTTP(reply, request)
	<-app.historySlot
	if reply.Code != 304 || reply.Body.Len() != 0 {
		t.Fatalf("unchanged history returned %d", reply.Code)
	}
	db.sample(reading{now: time.Now(), values: map[string]*float64{"cpu": fp(25)}})
	reply = httptest.NewRecorder()
	app.handler().ServeHTTP(reply, request)
	if reply.Code != 200 || reply.Header().Get("ETag") == first.Header().Get("ETag") {
		t.Fatalf("new sample did not invalidate the tag: %d", reply.Code)
	}
}

func TestHistoryArchiveExtremaExportAndClear(t *testing.T) {
	var c settings
	c.History.Interval, c.History.Days, c.History.Cores = 60, 7, true
	c.History.Fields = fields
	h, err := openHistory(c, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer h.db.Close()
	now := time.Now().Truncate(time.Second)
	old := point{unix: now.Add(-2 * time.Hour).Unix()}
	old.values[0] = fp(4)
	recent := point{unix: now.Unix(), cores: []*float64{fp(48), nil}, gpu: fp(15), logicalCPUs: 4,
		services: map[string]serviceSample{"demo.service": {CPU: fp(12.5), RAM: fp(4096)}}}
	recent.values[0] = fp(48)
	h.pending = append(h.pending, old, recent)
	if err := h.flush(now); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for window, expected := range map[string][2]float64{"all": {4, 48}, "1h": {48, 48}} {
		values, err := h.extrema(ctx, window)
		if err != nil || values["cpu"] != expected || len(values) != 1 {
			t.Fatalf("bad extrema for %s: %v, %v", window, values, err)
		}
	}
	var output bytes.Buffer
	if err := h.export(ctx, &output, 8, now); err != nil {
		t.Fatal(err)
	}
	var archive struct {
		Schema   int `json:"schema_version"`
		System   []object
		Cores    []object
		Services []object
	}
	if err := json.Unmarshal(output.Bytes(), &archive); err != nil {
		t.Fatal(err)
	}
	if archive.Schema != 1 || len(archive.System) != 2 || len(archive.Cores) != 1 || len(archive.Services) != 1 ||
		archive.Services[0]["unit"] != "demo.service" || archive.Services[0]["cpu"] != 12.5 ||
		archive.System[1]["gpu"] != float64(15) {
		t.Fatalf("bad archive: %v", archive)
	}
	h.pending = append(h.pending, recent)
	if err := h.clear(ctx); err != nil {
		t.Fatal(err)
	}
	if len(h.pending) != 0 {
		t.Fatal("deleted samples could still be written from the pending batch")
	}
	for _, table := range append(append([]string{}, sampleTables...), "service_cpu_capacity") {
		var count int
		if err := h.db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&count); err != nil || count != 0 {
			t.Fatalf("clear left %d records in %s: %v", count, table, err)
		}
	}
}
