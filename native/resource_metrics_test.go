package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHistoryKeepsServiceAndGPUReadingsSeparate(t *testing.T) {
	var c settings
	c.History.Enabled, c.History.Interval, c.History.Days = true, 5, 7
	c.History.Fields = []string{"cpu", "gpu", "gram"}
	h, err := openHistory(c, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer h.db.Close()
	now := time.Now()
	sample := reading{now: now, cores: make([]*float64, 4), values: map[string]*float64{"cpu": fp(25), "gpu": fp(60), "gram": fp(1048576)},
		serviceSamples: map[string]serviceSample{"task.service": {CPU: fp(31), RAM: fp(4194304), GPU: fp(12), GRAM: fp(524288)}}}
	h.sample(sample)
	archive, err := h.query(context.Background(), "1h")
	if err != nil {
		t.Fatal(err)
	}
	rows := archive["rows"].([][]any)
	if len(rows) != 1 || rows[0][2] != 60.0 || rows[0][3] != 1048576.0 {
		t.Fatalf("unexpected system GPU rows: %v", rows)
	}
	legacy := now.Add(-30 * time.Second).Unix()
	for _, row := range []int64{legacy, legacy - 30} {
		if _, err := h.db.Exec("INSERT INTO service_samples(ts, unit, cpu) VALUES(?, 'task.service', 80)", row); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.db.Exec("INSERT INTO core_samples VALUES(?, ?)", legacy, []byte(`[1,2,3,4]`)); err != nil {
		t.Fatal(err)
	}
	services, err := h.queryServices(context.Background(), archive, []string{"task.service", "empty.service"}, 8)
	if err != nil {
		t.Fatal(err)
	}
	var service [][]any
	if err := json.Unmarshal(services["task.service"], &service); err != nil {
		t.Fatal(err)
	}
	if len(service) != 3 || service[0][1] != 10.0 || service[1][1] != 20.0 || service[2][1] != 31.0 ||
		service[2][2] != 4194304.0 || service[2][3] != 12.0 || service[2][4] != 524288.0 || len(services["empty.service"]) != 0 {
		t.Fatalf("unexpected service rows: %v", services)
	}
}

func TestProcessAndServiceCPUShareUsesAllLogicalCPUs(t *testing.T) {
	if got := hostCPUShare(.02, 1, 4); got != .5 {
		t.Fatalf("2%% of one core gave %v%% of four cores", got)
	}
	if got := hostCPUShare(4, 1, 4); got != 100 {
		t.Fatalf("four busy cores gave %v%%", got)
	}
}

func TestGPUCountersFromDRM(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "card4", "device")
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "card4-DP-1", "device"), 0700); err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{
		"gpu_busy_percent": "35\n", "mem_info_vram_used": "1024000\n", "mem_info_vram_total": "2048000\n",
	} {
		if err := os.WriteFile(filepath.Join(path, key), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	devices := drmDevices(root)
	busy, used, total := gpuMetrics(devices)
	if len(devices) != 1 || busy == nil || *busy != 35 || *used != 1024000 || *total != 2048000 {
		t.Fatal("DRM card metrics or connector filtering are incorrect")
	}
	device, id, engines, vram := parseDRM("drm-pdev: 0000:01:00.0\ndrm-client-id: 9\ndrm-engine-gfx: 500000000 ns\n" +
		"drm-engine-capacity-gfx: 2\ndrm-memory-vram: 16 MiB\ndrm-resident-vram: 512 KiB\n")
	key := drmEngine{device: device, client: id, name: "gfx"}
	usage := engineUsage(map[drmEngine]drmCounter{key: {}},
		map[drmEngine]drmCounter{key: engines["gfx"]}, time.Second)
	if id != "9" || vram == nil || *vram != 524288 || usage == nil || *usage != 25 {
		t.Fatal("DRM engine or memory accounting is incorrect")
	}
}
