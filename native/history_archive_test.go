package main

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"time"
)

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
