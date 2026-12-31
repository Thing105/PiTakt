package main

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

type dashboardSettings struct {
	Interval        int             `json:"interval"`
	Services        []string        `json:"services"`
	HistoryEnabled  bool            `json:"history_enabled"`
	HistoryInterval int             `json:"history_interval"`
	Retention       int             `json:"retention"`
	HistoryFields   []string        `json:"history_fields"`
	ExtremaRange    string          `json:"extrema_range"`
	RecordCores     bool            `json:"record_cores"`
	ShowGPU         bool            `json:"show_gpu"`
	ShowGRAM        bool            `json:"show_gram"`
	Automatic       bool            `json:"automatic"`
	Recovery        bool            `json:"recovery"`
	Rules           map[string]rule `json:"rules"`
}

const settingsFile = "dashboard-settings.json"

func dashboardFrom(c settings) dashboardSettings {
	rules := make(map[string]rule, len(labels))
	for key, value := range c.Rules {
		if _, ok := labels[key]; ok {
			rules[key] = value
		}
	}
	return dashboardSettings{
		Interval: c.Interval, Services: c.Services, HistoryEnabled: c.History.Enabled,
		HistoryInterval: c.History.Interval, Retention: c.History.Days, HistoryFields: c.History.Fields,
		ExtremaRange: c.ExtremaRange,
		RecordCores:  c.History.Cores, ShowGPU: c.ShowGPU, ShowGRAM: c.ShowGRAM,
		Automatic: c.Ntfy.Automatic, Recovery: c.Ntfy.Recovery, Rules: rules,
	}
}

func (d dashboardSettings) apply(c *settings) error {
	if d.ExtremaRange != "" && !validExtremaRange(d.ExtremaRange) {
		return errors.New("invalid min and max range")
	}
	if d.Interval < 1 || d.Interval > 300 || d.HistoryInterval < 5 || d.HistoryInterval > 86400 ||
		d.HistoryEnabled && d.HistoryInterval < d.Interval || d.Retention < 1 || d.Retention > 365 ||
		len(d.Services) > 16 || len(d.HistoryFields) > len(fields) || len(d.Rules) > 8 ||
		d.HistoryEnabled && len(d.HistoryFields) == 0 && !d.RecordCores {
		return errors.New("invalid interval, retention or list size")
	}
	for i, unit := range d.Services {
		if !validWatchedUnit(unit) || slices.Contains(d.Services[:i], unit) {
			return errors.New("invalid service")
		}
	}
	for i, name := range d.HistoryFields {
		if !slices.Contains(fields, name) || slices.Contains(d.HistoryFields[:i], name) {
			return errors.New("invalid history metric")
		}
	}
	for key, r := range d.Rules {
		_, ok := labels[key]
		ceiling := 100
		if key == "temperature" || key == "critical" {
			ceiling = 150
		}
		if key == "voltage" || key == "throttle" {
			ceiling = 1
		}
		if !ok || r.Threshold < 1 || r.Threshold > ceiling || r.Duration < 0 || r.Duration > 86400 ||
			r.Cooldown < 0 || r.Cooldown > 604800 || r.Hysteresis < 0 || r.Hysteresis >= r.Threshold {
			return errors.New("invalid alert rule")
		}
	}
	if a, b := d.Rules["temperature"], d.Rules["critical"]; a.Enabled && b.Enabled && a.Threshold >= b.Threshold {
		return errors.New("temperature warning must be lower than critical")
	}
	c.Interval, c.Services = d.Interval, d.Services
	c.ShowGPU, c.ShowGRAM = d.ShowGPU, d.ShowGRAM
	c.ExtremaRange = d.ExtremaRange
	if len(d.Services) > 0 {
		c.Modules.Services = true
	}
	c.History.Enabled, c.History.Interval, c.History.Days, c.History.Fields, c.History.Cores = d.HistoryEnabled, d.HistoryInterval, d.Retention, d.HistoryFields, d.RecordCores
	c.Ntfy.Automatic, c.Ntfy.Recovery, c.Rules = d.Automatic, d.Recovery, d.Rules
	return nil
}

func loadDashboardSettings(dir string, c *settings) error {
	file, err := os.Open(filepath.Join(dir, settingsFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer file.Close()
	d := dashboardFrom(*c)
	if err = json.NewDecoder(io.LimitReader(file, 8192)).Decode(&d); err != nil {
		return errors.New("invalid dashboard settings file")
	}
	return d.apply(c)
}

func (app *application) dashboardSettings(w http.ResponseWriter, r *http.Request) {
	if !app.authorize(w, r) {
		return
	}
	app.preferences.Lock()
	defer app.preferences.Unlock()
	c := app.c
	if r.Method == "GET" {
		if loadDashboardSettings(app.dir, &c) != nil {
			reject(w, 503)
			return
		}
		jsonResponse(w, 200, object{"settings": dashboardFrom(c)})
		return
	}
	if r.Header.Get("X-PiTakt") != "1" {
		reject(w, 403)
		return
	}
	t, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if t != "application/json" {
		reject(w, 400)
		return
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	dec.DisallowUnknownFields()
	d := dashboardSettings{ShowGPU: c.ShowGPU, ShowGRAM: c.ShowGRAM}
	var extra any
	if dec.Decode(&d) != nil || dec.Decode(&extra) != io.EOF || d.apply(&c) != nil {
		reject(w, 400)
		return
	}
	if app.saveDashboard(d) != nil {
		reject(w, 503)
		return
	}
	restart := app.c.History.Enabled != d.HistoryEnabled || app.c.History.Interval != d.HistoryInterval ||
		app.c.History.Days != d.Retention || app.c.History.Cores != d.RecordCores ||
		!slices.Equal(app.c.History.Fields, d.HistoryFields)
	jsonResponse(w, 200, object{"saved": true, "restart_required": restart})
}

func (app *application) saveDashboard(d dashboardSettings) error {
	if err := savePrivateJSON(filepath.Join(app.dir, settingsFile), d); err != nil {
		return err
	}
	app.livePrefs.Store(&d)
	return nil
}

func savePrivateJSON(path string, value any) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".pitakt-settings-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if err = json.NewEncoder(file).Encode(value); err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(file.Name(), path)
	}
	return err
}

func (app *application) watchService(w http.ResponseWriter, r *http.Request) {
	if !app.authorize(w, r) {
		return
	}
	data, ok := input(w, r)
	if !ok {
		return
	}
	unit, action := data["unit"], data["action"]
	if !validWatchedUnit(unit) || (action != "watch" && action != "unwatch") {
		reject(w, 400)
		return
	}
	app.preferences.Lock()
	defer app.preferences.Unlock()
	c := app.c
	if loadDashboardSettings(app.dir, &c) != nil {
		reject(w, 503)
		return
	}
	d := dashboardFrom(c)
	if action == "watch" && !slices.Contains(d.Services, unit) {
		if len(d.Services) >= 16 {
			reject(w, 409)
			return
		}
		d.Services = append(slices.Clone(d.Services), unit)
	} else if action == "unwatch" {
		d.Services = slices.DeleteFunc(slices.Clone(d.Services), func(item string) bool { return item == unit })
	}
	if app.saveDashboard(d) != nil {
		reject(w, 503)
		return
	}
	jsonResponse(w, 200, object{"services": d.Services})
}

func (app *application) observeDashboard() {
	now := time.Now()
	app.dashboardSeen.Store(&now)
}

func (app *application) dashboardActive(now time.Time, interval int) bool {
	lastSeen := app.dashboardSeen.Load()
	return lastSeen != nil && now.Sub(*lastSeen) < time.Duration(max(15, 3*interval))*time.Second
}

func (app *application) processPage(w http.ResponseWriter, r *http.Request) {
	if !app.authorize(w, r) {
		return
	}
	app.observeDashboard()
	current := app.current.Load()
	if current == nil {
		reject(w, 503)
		return
	}
	q := r.URL.Query()
	page, err := strconv.Atoi(q.Get("page"))
	if q.Get("page") == "" {
		page, err = 1, nil
	}
	if err != nil || page < 1 || page > 200 || len(q.Get("q")) > 80 {
		reject(w, 400)
		return
	}
	filter := strings.ToLower(strings.TrimSpace(q.Get("q")))
	order := q.Get("sort")
	if order != "" && order != "cpu" && order != "ram" && order != "pid" {
		reject(w, 400)
		return
	}
	rows := make([]taskRow, 0, len(current.processList))
	for _, item := range current.processList {
		if filter == "" || strings.Contains(strings.ToLower(item.Name), filter) || strings.Contains(strconv.Itoa(item.PID), filter) {
			rows = append(rows, item)
		}
	}
	switch order {
	case "pid":
		sort.Slice(rows, func(i, j int) bool { return rows[i].PID < rows[j].PID })
	default:
		rank(rows, len(rows), order == "ram")
	}
	start := min((page-1)*25, len(rows))
	watched := app.watchedUnits()
	visible := rows[start:min(start+25, len(rows))]
	for i := range visible {
		if !visible[i].hasCurrentPID() {
			continue
		}
		group := processGroup(visible[i].PID)
		visible[i].Service = serviceNameInGroup(group)
		visible[i].Watched = watchedService(group, visible[i].Service, watched, current.serviceGroups)
	}
	jsonResponse(w, 200, object{"rows": visible, "total": len(rows), "page_size": 25,
		"watched_services": watched,
		"limited":          len(current.processList) >= 4096, "enabled": app.c.Modules.Processes})
}

func (app *application) watchedUnits() []string {
	if prefs := app.livePrefs.Load(); prefs != nil {
		return prefs.Services
	}
	return app.c.Services
}
