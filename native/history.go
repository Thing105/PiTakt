package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type point struct {
	unix   int64
	values [7]*float64
	cores  []*float64
}

type history struct {
	db                         *sql.DB
	fields                     []string
	cores                      bool
	interval, timeToKeep       time.Duration
	pending                    []point
	due, lastWrite, retryAfter time.Time
}

var windows = map[string]int64{"1h": 3600, "24h": 86400, "7d": 604800, "30d": 2592000}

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
	if _, err = db.Exec("CREATE TABLE IF NOT EXISTS samples (ts INTEGER PRIMARY KEY, " + strings.Join(fields, " REAL, ") + " REAL)"); err != nil {
		db.Close()
		return nil, err
	}
	if _, err = db.Exec("CREATE TABLE IF NOT EXISTS core_samples (ts INTEGER PRIMARY KEY, readings BLOB NOT NULL)"); err != nil {
		db.Close()
		return nil, err
	}
	return &history{db: db, fields: c.History.Fields, cores: c.History.Cores, interval: time.Duration(c.History.Interval) * time.Second,
		timeToKeep: time.Duration(c.History.Days) * 24 * time.Hour, pending: make([]point, 0, 32)}, nil
}

func (h *history) sample(r reading) {
	if h.due.IsZero() || !r.now.Add(50*time.Millisecond).Before(h.due) {
		if h.due.IsZero() {
			h.due = r.now.Add(h.interval)
		} else {
			h.due = h.due.Add((max(0, r.now.Sub(h.due)/h.interval) + 1) * h.interval)
		}
		p := point{unix: r.now.Unix()}
		if h.cores {
			p.cores = r.cores[:min(32, len(r.cores))]
		}
		for i, field := range fields {
			for _, enabled := range h.fields {
				if field == enabled {
					p.values[i] = r.values[field]
					break
				}
			}
		}
		if len(h.pending) == cap(h.pending) {
			copy(h.pending, h.pending[1:])
			h.pending = h.pending[:len(h.pending)-1]
		}
		h.pending = append(h.pending, p)
	}
	if len(h.pending) > 0 && !r.now.Before(h.retryAfter) &&
		(h.lastWrite.IsZero() || len(h.pending) >= 5 || r.now.Sub(h.lastWrite) >= 5*time.Minute) {
		if err := h.flush(r.now); err != nil {
			h.retryAfter = r.now.Add(time.Minute)
		} else {
			h.lastWrite = r.now
		}
	}
}

func (h *history) flush(now time.Time) error {
	if len(h.pending) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("DELETE FROM samples WHERE ts IN (SELECT ts FROM samples WHERE ts < ? ORDER BY ts LIMIT 4096)", now.Add(-h.timeToKeep).Unix()); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM core_samples WHERE ts IN (SELECT ts FROM core_samples WHERE ts < ? ORDER BY ts LIMIT 4096)", now.Add(-h.timeToKeep).Unix()); err != nil {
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
		if _, err = tx.Exec("DELETE FROM samples WHERE ts IN (SELECT ts FROM samples ORDER BY ts LIMIT 4096)"); err != nil {
			return err
		}
		if _, err = tx.Exec("DELETE FROM core_samples WHERE ts IN (SELECT ts FROM core_samples ORDER BY ts LIMIT 4096)"); err != nil {
			return err
		}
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
		if len(p.cores) > 0 {
			blob, marshalErr := json.Marshal(p.cores)
			if marshalErr != nil {
				return marshalErr
			}
			if _, err = tx.Exec("INSERT OR REPLACE INTO core_samples VALUES(?,?)", p.unix, blob); err != nil {
				return err
			}
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	clear(h.pending)
	h.pending = h.pending[:0]
	return nil
}

func (h *history) queryCores(ctx context.Context, window string) ([][]any, error) {
	end := time.Now().Unix()
	span := min(windows[window], int64(h.timeToKeep/time.Second))
	start, width := end-span+1, (span+359)/360
	stmt, err := h.db.PrepareContext(ctx, "SELECT ts, readings FROM core_samples WHERE ts BETWEEN ? AND ? ORDER BY ts DESC LIMIT 1")
	if err != nil {
		return nil, err
	}
	defer stmt.Close()
	rows := make([][]any, 0, 360)
	for first := start; first <= end; first += width {
		var ts int64
		var values json.RawMessage
		err = stmt.QueryRowContext(ctx, first, min(first+width-1, end)).Scan(&ts, &values)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return nil, err
		}
		rows = append(rows, []any{ts, values})
	}
	return rows, nil
}

func (h *history) query(ctx context.Context, window string) (object, error) {
	end := time.Now().Unix()
	span := min(windows[window], int64(h.timeToKeep/time.Second))
	start := end - span + 1
	width := (span + 359) / 360
	columns := make([]string, 0, len(h.fields))
	for _, f := range h.fields {
		columns = append(columns, "avg("+f+")")
	}
	tx, err := h.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	selection := "max(ts)"
	if len(columns) > 0 {
		selection += "," + strings.Join(columns, ",")
	}
	stmt, err := tx.PrepareContext(ctx, "SELECT "+selection+" FROM samples WHERE ts BETWEEN ? AND ?")
	if err != nil {
		return nil, err
	}
	defer stmt.Close()
	rows := make([][]any, 0, 360)
	var stamp sql.NullInt64
	values := make([]sql.NullFloat64, len(h.fields))
	dest := []any{&stamp}
	for i := range values {
		dest = append(dest, &values[i])
	}
	for first := start; first <= end; first += width {
		if err = stmt.QueryRowContext(ctx, first, min(first+width-1, end)).Scan(dest...); err != nil {
			return nil, err
		}
		if !stamp.Valid {
			continue
		}
		row := make([]any, len(dest))
		row[0] = stamp.Int64
		for i, v := range values {
			if v.Valid {
				row[i+1] = v.Float64
			}
		}
		rows = append(rows, row)
	}
	return object{"enabled": true, "fields": h.fields, "rows": rows, "start": start, "end": end, "bucket_seconds": width, "interval": int(h.interval / time.Second)}, nil
}
