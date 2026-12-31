package main

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"
)

func TestPerformanceHistoryKeepsShortThrottleEvents(t *testing.T) {
	var c settings
	c.History.Interval, c.History.Days = 60, 7
	c.History.Fields = []string{"temperature"}
	h, err := openHistory(c, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer h.db.Close()
	now := time.Now().Add(-3 * time.Minute).Truncate(time.Second)
	for _, step := range []struct {
		elapsed time.Duration
		active  bool
	}{
		{0, false}, {5 * time.Second, true}, {15 * time.Second, false}, {time.Minute, false},
	} {
		h.sample(reading{now: now.Add(step.elapsed), frequencyMHz: fp(1800), body: object{"throttle": step.active},
			values: map[string]*float64{"temperature": fp(68)}})
	}
	if err := h.finish(now.Add(2 * time.Minute)); err != nil {
		t.Fatal(err)
	}
	scope := object{"start": now.Add(3 * time.Second).Unix(), "end": now.Add(2 * time.Minute).Unix(), "bucket_seconds": int64(10)}
	ctx := context.Background()
	performance, err := h.queryPerformance(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	want := [][]any{{now.Unix(), false}, {now.Unix() + 5, true}, {now.Unix() + 15, false}, {now.Unix() + 120, nil}}
	if !reflect.DeepEqual(performance["throttle"], want) {
		t.Fatalf("throttle data = %#v; want %#v", performance["throttle"], want)
	}
	if !reflect.DeepEqual(performance["frequency"], [][]any{{now.Unix() + 60, float64(1800)}}) {
		t.Fatalf("frequency data = %#v", performance["frequency"])
	}
	var body bytes.Buffer
	if err := h.export(ctx, &body, 4, now); err != nil {
		t.Fatal(err)
	}
	var exported struct {
		Frequency []object `json:"cpu_frequency"`
		Events    []object `json:"throttling_events"`
	}
	if err := json.Unmarshal(body.Bytes(), &exported); err != nil || len(exported.Frequency) != 2 || len(exported.Events) != 4 {
		t.Fatalf("frequency or throttle events missing from export: %v", err)
	}
	if err := h.clear(ctx); err != nil {
		t.Fatal(err)
	}
	performance, err = h.queryPerformance(ctx, scope)
	if err != nil || len(performance["frequency"].([][]any)) != 0 || len(performance["throttle"].([][]any)) != 0 {
		t.Fatalf("clear left performance data: %v, %v", performance, err)
	}
}
