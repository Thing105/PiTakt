package main

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

var sampleTables = []string{"samples", "core_samples", "gpu_samples", "service_samples", "cpu_frequency", "throttle_events"}

func validExtremaRange(value string) bool { return value == "all" || windows[value] > 0 }

func (app *application) acquireHistory(w http.ResponseWriter) bool {
	select {
	case app.historySlot <- struct{}{}:
		return true
	default:
		reject(w, 429)
		return false
	}
}

func (app *application) historyExtrema(w http.ResponseWriter, r *http.Request) {
	if !app.authorize(w, r) {
		return
	}
	if app.history == nil {
		jsonResponse(w, 200, object{"range": "all", "extrema": object{}})
		return
	}
	if !app.acquireHistory(w) {
		return
	}
	defer func() { <-app.historySlot }()
	window := app.c.ExtremaRange
	if !validExtremaRange(window) {
		window = "all"
	}
	if d := app.livePrefs.Load(); d != nil && validExtremaRange(d.ExtremaRange) {
		window = d.ExtremaRange
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	values, err := app.history.extrema(ctx, window)
	if err != nil {
		reject(w, 503)
		return
	}
	jsonResponse(w, 200, object{"range": window, "extrema": values})
}

func (h *history) extrema(ctx context.Context, window string) (map[string][2]float64, error) {
	var since int64
	if seconds := windows[window]; seconds > 0 {
		since = time.Now().Unix() - seconds
	}
	values := make(map[string][2]float64, systemFieldCount)
	columns := make([]string, 0, 2*systemFieldCount)
	var extremes [systemFieldCount][2]sql.NullFloat64
	dest := make([]any, 0, 2*systemFieldCount)
	for i, field := range fields[:systemFieldCount] {
		columns = append(columns, "min("+field+")", "max("+field+")")
		dest = append(dest, &extremes[i][0], &extremes[i][1])
	}
	err := h.db.QueryRowContext(ctx, "SELECT "+strings.Join(columns, ",")+" FROM samples WHERE ts >= ?", since).Scan(dest...)
	if err != nil {
		return nil, err
	}
	for i, pair := range extremes {
		if pair[0].Valid && pair[1].Valid {
			values[fields[i]] = [2]float64{pair[0].Float64, pair[1].Float64}
		}
	}
	return values, nil
}

func (app *application) archiveHistory() (*history, func(), error) {
	if app.history != nil {
		return app.history, func() {}, nil
	}
	if _, err := os.Stat(filepath.Join(app.dir, "history.sqlite")); err != nil {
		return nil, func() {}, err
	}
	h, err := openHistory(app.c, app.dir)
	if err != nil {
		return nil, func() {}, err
	}
	return h, func() { h.db.Close() }, nil
}

func (app *application) clearHistory(w http.ResponseWriter, r *http.Request) {
	if !app.authorize(w, r) {
		return
	}
	data, ok := input(w, r)
	if !ok {
		return
	}
	if data["confirm"] != "delete-all" {
		reject(w, 400)
		return
	}
	if !app.acquireHistory(w) {
		return
	}
	defer func() { <-app.historySlot }()
	h, closeHistory, err := app.archiveHistory()
	defer closeHistory()
	if err == nil {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		err = h.clear(ctx)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		reject(w, 503)
		return
	}
	jsonResponse(w, 200, object{"ok": true})
}

func (h *history) clear(ctx context.Context) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, table := range sampleTables {
		if _, err := tx.ExecContext(ctx, "DELETE FROM "+table); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM service_cpu_capacity"); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	h.revision.Add(1)
	clear(h.pending)
	h.pending = h.pending[:0]
	clear(h.throttling)
	h.throttling = h.throttling[:0]
	h.lastThrottle = nil
	h.due, h.lastWrite, h.retryAfter = time.Time{}, time.Time{}, time.Time{}
	return nil
}

func (app *application) exportHistory(w http.ResponseWriter, r *http.Request) {
	if !app.authorize(w, r) || !app.acquireHistory(w) {
		return
	}
	defer func() { <-app.historySlot }()
	h, closeHistory, err := app.archiveHistory()
	defer closeHistory()
	if errors.Is(err, os.ErrNotExist) {
		reject(w, 404)
		return
	}
	if err != nil {
		reject(w, 503)
		return
	}
	controller := http.NewResponseController(w)
	_ = controller.SetWriteDeadline(time.Now().Add(time.Minute))
	file, err := os.CreateTemp(app.dir, ".history-export-")
	if err != nil {
		reject(w, 503)
		return
	}
	defer file.Close()
	if err := os.Remove(file.Name()); err != nil {
		reject(w, 503)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	now := time.Now()
	if h.flush(now) != nil || h.export(ctx, file, app.logicalCPUs(), now) != nil {
		reject(w, 503)
		return
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		reject(w, 503)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", `attachment; filename="pitakt-history.json"`)
	http.ServeContent(w, r, "pitakt-history.json", time.Time{}, file)
}

func (h *history) export(ctx context.Context, out io.Writer, logicalCPUs int, now time.Time) error {
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	w := bufio.NewWriterSize(out, 16*1024)
	metadata, err := json.Marshal(object{
		"schema_version": 1, "exported_at": now.UTC(), "time_unit": "unix_seconds_utc",
		"units": object{"cpu": "percent", "temperature": "celsius", "ram": "percent",
			"swap": "percent", "disk": "percent", "download": "bytes_per_second",
			"upload": "bytes_per_second", "gpu": "percent", "gram": "bytes",
			"service_cpu": "percent_of_total_cpu", "service_ram": "bytes",
			"core_readings": "percent_by_zero_based_core_index", "frequency_mhz": "megahertz",
			"throttling_active": "1_active_0_inactive_null_unknown"},
	})
	if err != nil {
		return err
	}
	if _, err := w.Write(metadata[:len(metadata)-1]); err != nil {
		return err
	}
	tables := []struct {
		name, query   string
		columns       []string
		rawCoreValues bool
		args          []any
	}{
		{"system", `SELECT s.ts,s.cpu,s.temperature,s.ram,s.swap,s.disk,s.download,s.upload,g.gpu,g.gram
			FROM samples AS s LEFT JOIN gpu_samples AS g ON s.ts = g.ts ORDER BY s.ts`,
			append([]string{"timestamp"}, fields...), false, nil},
		{"cores", "SELECT ts, readings FROM core_samples ORDER BY ts",
			[]string{"timestamp", "core_readings"}, true, nil},
		{"cpu_frequency", "SELECT ts, mhz FROM cpu_frequency ORDER BY ts",
			[]string{"timestamp", "frequency_mhz"}, false, nil},
		{"throttling_events", "SELECT ts, active FROM throttle_events ORDER BY ts",
			[]string{"timestamp", "throttling_active"}, false, nil},
		{"services", `SELECT s.ts,s.unit,` + normalizedServiceCPU + `,s.ram,s.gpu,s.gram
			FROM service_samples AS s LEFT JOIN service_cpu_capacity AS capacity ON capacity.ts = s.ts ORDER BY s.ts,s.unit`,
			[]string{"timestamp", "unit", "cpu", "ram", "gpu", "gram"}, false, []any{max(1, logicalCPUs)}},
	}
	for _, table := range tables {
		if _, err := w.WriteString(",\n\"" + table.name + "\":["); err != nil {
			return err
		}
		if err := exportRows(ctx, tx, w, table.query, table.columns, table.rawCoreValues, table.args); err != nil {
			return err
		}
		if err := w.WriteByte(']'); err != nil {
			return err
		}
	}
	if _, err := w.WriteString("\n}\n"); err != nil {
		return err
	}
	return w.Flush()
}

func exportRows(ctx context.Context, tx *sql.Tx, w *bufio.Writer, query string, columns []string, rawCoreValues bool, args []any) error {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	values, dest := make([]any, len(columns)), make([]any, len(columns))
	for i := range values {
		dest[i] = &values[i]
	}
	keys := make([]string, len(columns))
	for i, column := range columns {
		keys[i] = strconv.Quote(column) + ":"
	}
	record := make([]byte, 0, 256)
	first := true
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return err
		}
		if !first {
			if err := w.WriteByte(','); err != nil {
				return err
			}
		}
		first = false
		record = append(record[:0], '{')
		for i, value := range values {
			if i != 0 {
				record = append(record, ',')
			}
			record = append(record, keys[i]...)
			if rawCoreValues && i == 1 {
				switch raw := value.(type) {
				case []byte:
					value = json.RawMessage(raw)
				case string:
					value = json.RawMessage(raw)
				}
			}
			record, err = appendExportValue(record, value)
			if err != nil {
				return err
			}
		}
		record = append(record, '}', '\n')
		if _, err := w.Write(record); err != nil {
			return err
		}
	}
	return rows.Err()
}

func appendExportValue(record []byte, value any) ([]byte, error) {
	switch value := value.(type) {
	case nil:
		return append(record, "null"...), nil
	case int64:
		return strconv.AppendInt(record, value, 10), nil
	case float64:
		if !math.IsNaN(value) && !math.IsInf(value, 0) {
			return strconv.AppendFloat(record, value, 'g', -1, 64), nil
		}
	}
	encoded, err := json.Marshal(value)
	return append(record, encoded...), err
}
