package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"
)

type point struct {
	unix        int64
	values      [systemFieldCount]*float64
	cores       []*float64
	gpu, gram   *float64
	frequency   *float64
	services    map[string]serviceSample
	logicalCPUs int
}

type history struct {
	mu                         sync.Mutex
	revision                   atomic.Int64
	db                         *sql.DB
	fields                     []string
	cores                      bool
	recordGPU, recordGRAM      bool
	interval, timeToKeep       time.Duration
	pending                    []point
	throttling                 []throttleEvent
	lastThrottle               *bool
	lastThrottleAt             time.Time
	due, lastWrite, retryAfter time.Time
}

var windows = map[string]int64{"1h": 3600, "24h": 86400, "7d": 604800, "30d": 2592000}

const maxRecordedCores = 128

func openHistory(c settings, dir string) (*history, error) {
	path, err := filepath.Abs(filepath.Join(dir, "history.sqlite"))
	if err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: path}
	q := u.Query()
	for _, pragma := range []string{"busy_timeout(150)", "cache_size(-96)", "mmap_size(0)", "max_page_count(2048)", "temp_store(FILE)"} {
		q.Add("_pragma", pragma)
	}
	u.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err = db.Exec("CREATE TABLE IF NOT EXISTS samples (ts INTEGER PRIMARY KEY, " + strings.Join(fields[:systemFieldCount], " REAL, ") + " REAL)"); err != nil {
		db.Close()
		return nil, err
	}
	if _, err = db.Exec("CREATE TABLE IF NOT EXISTS core_samples (ts INTEGER PRIMARY KEY, readings BLOB NOT NULL)"); err != nil {
		db.Close()
		return nil, err
	}
	if _, err = db.Exec("CREATE TABLE IF NOT EXISTS gpu_samples (ts INTEGER PRIMARY KEY, gpu REAL, gram REAL)"); err != nil {
		db.Close()
		return nil, err
	}
	if _, err = db.Exec(`CREATE TABLE IF NOT EXISTS service_samples (
		ts INTEGER NOT NULL, unit TEXT NOT NULL, cpu REAL, ram REAL, gpu REAL, gram REAL,
		PRIMARY KEY(ts, unit)) WITHOUT ROWID`); err != nil {
		db.Close()
		return nil, err
	}
	if _, err = db.Exec("CREATE TABLE IF NOT EXISTS service_cpu_capacity (ts INTEGER PRIMARY KEY, cores INTEGER NOT NULL)"); err != nil {
		db.Close()
		return nil, err
	}
	if err = initializePerformanceHistory(db); err != nil {
		db.Close()
		return nil, err
	}
	h := &history{db: db, fields: c.History.Fields, cores: c.History.Cores, interval: time.Duration(c.History.Interval) * time.Second,
		recordGPU: slices.Contains(c.History.Fields, "gpu"), recordGRAM: slices.Contains(c.History.Fields, "gram"),
		timeToKeep: time.Duration(c.History.Days) * 24 * time.Hour, pending: make([]point, 0, 32),
		throttling: make([]throttleEvent, 0, 32)}
	h.revision.Store(time.Now().UnixNano())
	return h, nil
}

func (h *history) sample(r reading) {
	h.mu.Lock()
	defer h.mu.Unlock()
	active, available := r.body["throttle"].(bool)
	h.observeThrottle(r.now, active, available)
	if h.due.IsZero() || !r.now.Add(50*time.Millisecond).Before(h.due) {
		if h.due.IsZero() {
			h.due = r.now.Add(h.interval)
		} else {
			h.due = h.due.Add((max(0, r.now.Sub(h.due)/h.interval) + 1) * h.interval)
		}
		p := point{unix: r.now.Unix(), services: r.serviceSamples, logicalCPUs: max(1, len(r.cores)), frequency: r.frequencyMHz}
		if h.cores {
			p.cores = r.cores[:min(maxRecordedCores, len(r.cores))]
		}
		for i, field := range fields[:systemFieldCount] {
			if slices.Contains(h.fields, field) {
				p.values[i] = r.values[field]
			}
		}
		if h.recordGPU {
			p.gpu = r.values["gpu"]
		}
		if h.recordGRAM {
			p.gram = r.values["gram"]
		}
		if len(h.pending) == cap(h.pending) {
			copy(h.pending, h.pending[1:])
			h.pending = h.pending[:len(h.pending)-1]
		}
		h.pending = append(h.pending, p)
	}
	buffered := len(h.pending) + len(h.throttling)
	if buffered > 0 && !r.now.Before(h.retryAfter) &&
		(h.lastWrite.IsZero() || buffered >= 5 || r.now.Sub(h.lastWrite) >= 5*time.Minute) {
		if err := h.flushLocked(r.now); err != nil {
			h.retryAfter = r.now.Add(time.Minute)
		} else {
			h.lastWrite = r.now
		}
	}
}

func (h *history) flush(now time.Time) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.flushLocked(now)
}

func (h *history) flushLocked(now time.Time) error {
	if len(h.pending) == 0 && len(h.throttling) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	prune := func(until int64) error {
		for _, table := range sampleTables {
			_, err := tx.Exec("DELETE FROM "+table+" WHERE ts IN (SELECT ts FROM "+table+" WHERE ts < ? ORDER BY ts LIMIT 4096)", until)
			if err != nil {
				return err
			}
		}
		return nil
	}
	if err = prune(now.Add(-h.timeToKeep).Unix()); err != nil {
		return err
	}
	var pages, free int
	if err = tx.QueryRow("PRAGMA page_count").Scan(&pages); err != nil {
		return err
	}
	if err = tx.QueryRow("PRAGMA freelist_count").Scan(&free); err != nil {
		return err
	}
	if pages-free >= 2032 {
		if err = prune(now.Unix()); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(`DELETE FROM service_cpu_capacity
		WHERE ts < COALESCE((SELECT MIN(ts) FROM service_samples), ?)`, now.Unix()); err != nil {
		return err
	}
	stmt, err := tx.Prepare("INSERT OR REPLACE INTO samples VALUES(?,?,?,?,?,?,?,?)")
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, p := range h.pending {
		args := []any{p.unix}
		for _, value := range p.values {
			args = append(args, value)
		}
		if _, err = stmt.Exec(args...); err != nil {
			return err
		}
		if p.frequency != nil {
			if _, err = tx.Exec("INSERT OR REPLACE INTO cpu_frequency VALUES (?,?)", p.unix, p.frequency); err != nil {
				return err
			}
		}
		if len(p.cores) > 0 {
			blob, marshalErr := json.Marshal(p.cores)
			if marshalErr != nil {
				return marshalErr
			}
			if _, err = tx.Exec("INSERT OR REPLACE INTO core_samples VALUES(?,?)", p.unix, blob); err != nil {
				return err
			}
		}
		if p.gpu != nil || p.gram != nil {
			if _, err = tx.Exec("INSERT OR REPLACE INTO gpu_samples VALUES(?,?,?)", p.unix, p.gpu, p.gram); err != nil {
				return err
			}
		}
		recordCapacity := false
		for unit, service := range p.services {
			if !h.recordGPU {
				service.GPU = nil
			}
			if !h.recordGRAM {
				service.GRAM = nil
			}
			if service == (serviceSample{}) {
				continue
			}
			// Keep the existing per-core storage unit and store its denominator
			// separately so older backends can still read and append samples.
			if service.CPU != nil {
				service.CPU = fp(*service.CPU * float64(p.logicalCPUs))
				recordCapacity = true
			}
			if _, err = tx.Exec("INSERT OR REPLACE INTO service_samples VALUES(?,?,?,?,?,?)",
				p.unix, unit, service.CPU, service.RAM, service.GPU, service.GRAM); err != nil {
				return err
			}
		}
		if recordCapacity {
			if _, err = tx.Exec("INSERT OR REPLACE INTO service_cpu_capacity VALUES(?,?)", p.unix, p.logicalCPUs); err != nil {
				return err
			}
		}
	}
	for _, event := range h.throttling {
		if _, err = tx.Exec("INSERT OR REPLACE INTO throttle_events VALUES (?,?)", event.unix, event.active); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	h.revision.Add(1)
	clear(h.pending)
	h.pending = h.pending[:0]
	clear(h.throttling)
	h.throttling = h.throttling[:0]
	return nil
}

func (h *history) queryCores(ctx context.Context, window string) ([][]any, error) {
	end := time.Now().Unix()
	span := min(windows[window], int64(h.timeToKeep/time.Second))
	start, width := end-span+1, (span+359)/360
	result, err := h.db.QueryContext(ctx, `SELECT ts, readings FROM core_samples
		WHERE ts IN (SELECT MAX(ts) FROM core_samples WHERE ts BETWEEN ? AND ? GROUP BY (ts - ?) / ?)
		ORDER BY ts`, start, end, start, width)
	if err != nil {
		return nil, err
	}
	defer result.Close()
	rows := make([][]any, 0, 360)
	for result.Next() {
		var ts int64
		var values json.RawMessage
		if err := result.Scan(&ts, &values); err != nil {
			return nil, err
		}
		rows = append(rows, []any{ts, values})
	}
	return rows, result.Err()
}

func (h *history) query(ctx context.Context, window string) (object, error) {
	end := time.Now().Unix()
	span := min(windows[window], int64(h.timeToKeep/time.Second))
	start := end - span + 1
	width := (span + 359) / 360
	columns := make([]string, 0, len(h.fields))
	for _, f := range h.fields {
		if f == "gpu" || f == "gram" {
			columns = append(columns, "avg(g."+f+")")
		} else {
			columns = append(columns, "avg(s."+f+")")
		}
	}
	selection := "max(s.ts)"
	if len(columns) > 0 {
		selection += "," + strings.Join(columns, ",")
	}
	from := " FROM samples AS s"
	if h.recordGPU || h.recordGRAM {
		from += " LEFT JOIN gpu_samples AS g ON s.ts = g.ts"
	}
	result, err := h.db.QueryContext(ctx, "SELECT "+selection+from+
		" WHERE s.ts BETWEEN ? AND ? GROUP BY (s.ts - ?) / ? ORDER BY max(s.ts)", start, end, start, width)
	if err != nil {
		return nil, err
	}
	defer result.Close()
	rows := make([][]any, 0, 360)
	var stamp int64
	values := make([]sql.NullFloat64, len(h.fields))
	dest := []any{&stamp}
	for i := range values {
		dest = append(dest, &values[i])
	}
	for result.Next() {
		if err = result.Scan(dest...); err != nil {
			return nil, err
		}
		row := make([]any, len(dest))
		row[0] = stamp
		for i, v := range values {
			if v.Valid {
				row[i+1] = v.Float64
			}
		}
		rows = append(rows, row)
	}
	if err := result.Err(); err != nil {
		return nil, err
	}
	return object{"enabled": true, "fields": h.fields, "rows": rows, "start": start, "end": end, "bucket_seconds": width, "interval": int(h.interval / time.Second)}, nil
}

const normalizedServiceCPU = `MIN(100.0, s.cpu / COALESCE(1.0 * capacity.cores, (
	SELECT CASE WHEN json_valid(CAST(c.readings AS TEXT))
	THEN 1.0 * NULLIF(json_array_length(CAST(c.readings AS TEXT)), 0) END
	FROM core_samples AS c WHERE c.ts = s.ts), ?))`

func (h *history) queryServices(ctx context.Context, payload object, units []string, logicalCPUs int) (map[string]json.RawMessage, error) {
	values := make(map[string]json.RawMessage, len(units))
	if len(units) == 0 {
		return values, nil
	}
	start, end, width := payload["start"], payload["end"], payload["bucket_seconds"]
	args := []any{float64(max(1, logicalCPUs)), start, end}
	marks := make([]string, len(units))
	for i, unit := range units {
		values[unit] = nil
		args = append(args, unit)
		marks[i] = "?"
	}
	args = append(args, start, width)
	result, err := h.db.QueryContext(ctx, `SELECT s.unit, MAX(s.ts),
		AVG(`+normalizedServiceCPU+`),
		AVG(s.ram), AVG(s.gpu), AVG(s.gram)
		FROM service_samples AS s LEFT JOIN service_cpu_capacity AS capacity ON capacity.ts = s.ts
		WHERE s.ts BETWEEN ? AND ? AND s.unit IN (`+strings.Join(marks, ",")+`)
		GROUP BY s.unit, (s.ts - ?) / ? ORDER BY s.unit, MAX(s.ts)`, args...)
	if err != nil {
		return nil, err
	}
	defer result.Close()
	for result.Next() {
		var unit string
		var stamp int64
		var readings [4]sql.NullFloat64
		if err := result.Scan(&unit, &stamp, &readings[0], &readings[1], &readings[2], &readings[3]); err != nil {
			return nil, err
		}
		buf := values[unit]
		if len(buf) == 0 {
			buf = append(make([]byte, 0, 256), '[')
		} else {
			buf = append(buf, ',')
		}
		buf = strconv.AppendInt(append(buf, '['), stamp, 10)
		for _, value := range readings {
			buf = append(buf, ',')
			if value.Valid {
				buf, err = appendExportValue(buf, value.Float64)
				if err != nil {
					return nil, err
				}
			} else {
				buf = append(buf, "null"...)
			}
		}
		values[unit] = append(buf, ']')
	}
	for unit, buf := range values {
		if len(buf) > 0 {
			values[unit] = append(buf, ']')
		}
	}
	return values, result.Err()
}
