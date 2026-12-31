package main

import (
	"context"
	"database/sql"
	"slices"
	"time"
)

type throttleEvent struct {
	unix   int64
	active *bool
}

func initializePerformanceHistory(db *sql.DB) error {
	for _, schema := range []string{
		"CREATE TABLE IF NOT EXISTS cpu_frequency (ts INTEGER PRIMARY KEY, mhz REAL NOT NULL)",
		"CREATE TABLE IF NOT EXISTS throttle_events (ts INTEGER PRIMARY KEY, active INTEGER)",
	} {
		if _, err := db.Exec(schema); err != nil {
			return err
		}
	}
	return nil
}

// observeThrottle runs with the history mutex held. Nil marks a lost source.
func (h *history) observeThrottle(now time.Time, active, available bool) {
	if !available && h.lastThrottle == nil ||
		available && h.lastThrottle != nil && *h.lastThrottle == active && now.Sub(h.lastThrottleAt) < time.Hour {
		return
	}
	var state *bool
	if available {
		state = &active
	}
	h.lastThrottle = state
	h.lastThrottleAt = now
	if len(h.throttling) == cap(h.throttling) {
		h.throttling = slices.Delete(h.throttling, 0, 1)
	}
	h.throttling = append(h.throttling, throttleEvent{now.Unix(), state})
}

func (h *history) finish(now time.Time) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.observeThrottle(now, false, false)
	return h.flushLocked(now)
}

func (h *history) queryPerformance(ctx context.Context, payload object) (object, error) {
	start, end, width := payload["start"], payload["end"], payload["bucket_seconds"]
	frequency, err := performanceRows(ctx, h.db, `SELECT MAX(ts), AVG(mhz) FROM cpu_frequency
		WHERE ts BETWEEN ? AND ? GROUP BY (ts - ?) / ? ORDER BY MAX(ts)`, start, end, start, width)
	if err != nil {
		return nil, err
	}
	const eventLimit = 720
	events, err := performanceRows(ctx, h.db, `SELECT ts, active FROM throttle_events
		WHERE ts BETWEEN ? AND ? ORDER BY ts DESC LIMIT ?`, start, end, eventLimit+1)
	if err != nil {
		return nil, err
	}
	limited := len(events) > eventLimit
	if limited {
		events = events[:eventLimit]
	} else {
		initial, err := performanceRows(ctx, h.db, `SELECT ts, active FROM throttle_events
			WHERE ts < ? ORDER BY ts DESC LIMIT 1`, start)
		if err != nil {
			return nil, err
		}
		events = append(events, initial...)
	}
	slices.Reverse(events)
	// SQLite stores booleans as integers. Restore the API type, keeping
	// unknown observations null.
	for _, event := range events {
		if active, ok := event[1].(int64); ok {
			event[1] = active != 0
		}
	}
	return object{"frequency": frequency, "throttle": events, "limited": limited}, nil
}

func performanceRows(ctx context.Context, db *sql.DB, query string, args ...any) ([][]any, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := [][]any{}
	for rows.Next() {
		var ts int64
		var value any
		if err := rows.Scan(&ts, &value); err != nil {
			return nil, err
		}
		result = append(result, []any{ts, value})
	}
	return result, rows.Err()
}
