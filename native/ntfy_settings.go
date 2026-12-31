package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const ntfySettingsFile = "ntfy-settings.json"

type ntfyConnection struct {
	Enabled  bool   `json:"enabled"`
	Server   string `json:"server"`
	Topic    string `json:"topic"`
	Priority int    `json:"priority"`
	Retries  int    `json:"retries"`
}

type ntfyProfile struct {
	ntfyConnection
	Token string `json:"token"`
}

type ntfyRuntime struct {
	profile  ntfyProfile
	notifier *notification
	stop     context.CancelFunc
}

func loadNtfyProfile(dir string, c settings, token string) (ntfyProfile, error) {
	n := c.Ntfy
	profile := ntfyProfile{ntfyConnection{n.Enabled, n.Server, n.Topic, n.Priority, n.Retries}, token}
	file, err := os.Open(filepath.Join(dir, ntfySettingsFile))
	if errors.Is(err, os.ErrNotExist) {
		return profile, nil
	}
	if err != nil {
		return profile, err
	}
	defer file.Close()
	if err := json.NewDecoder(io.LimitReader(file, 4096)).Decode(&profile); err != nil {
		return profile, errors.New("invalid web notification settings")
	}
	return profile, profile.settings().validate(profile.Token)
}

func (p ntfyProfile) settings() ntfySettings {
	return ntfySettings{Enabled: p.Enabled, Server: p.Server, Topic: p.Topic, Priority: p.Priority, Retries: p.Retries}
}

func (app *application) activateNtfy(profile ntfyProfile) {
	if active := app.ntfy.Load(); active != nil && active.profile == profile {
		return
	}
	ctx, stop := context.WithCancel(app.serverCtx)
	next := &ntfyRuntime{profile: profile, stop: stop}
	if profile.Enabled {
		next.notifier = openNotifier(ctx, profile.settings(), profile.Token)
	}
	if previous := app.ntfy.Swap(next); previous != nil {
		previous.stop()
	}
}

func (app *application) ntfySettings(w http.ResponseWriter, r *http.Request) {
	if !app.authorize(w, r) {
		return
	}
	if r.Method == "GET" {
		profile := app.ntfy.Load().profile
		jsonResponse(w, 200, object{"connection": profile.ntfyConnection, "has_token": profile.Token != ""})
		return
	}
	data, ok := input(w, r)
	if !ok {
		return
	}
	enabled, enabledErr := strconv.ParseBool(data["enabled"])
	priority, priorityErr := strconv.Atoi(data["priority"])
	retries, retriesErr := strconv.Atoi(data["retries"])
	if enabledErr != nil || priorityErr != nil || retriesErr != nil || len(data["server"]) > 1024 ||
		(data["clear_token"] == "true" && data["token"] != "") {
		reject(w, 400)
		return
	}
	app.preferences.Lock()
	defer app.preferences.Unlock()
	profile := app.ntfy.Load().profile
	profile.ntfyConnection = ntfyConnection{
		enabled, strings.TrimSpace(data["server"]), strings.TrimSpace(data["topic"]), priority, retries,
	}
	if data["clear_token"] == "true" || data["token"] != "" {
		profile.Token = data["token"]
	}
	if profile.settings().validate(profile.Token) != nil {
		reject(w, 400)
		return
	}
	if err := savePrivateJSON(filepath.Join(app.dir, ntfySettingsFile), profile); err != nil {
		reject(w, 503)
		return
	}
	app.activateNtfy(profile)
	jsonResponse(w, 200, object{"connection": profile.ntfyConnection, "has_token": profile.Token != ""})
}

func (app *application) testNotification(w http.ResponseWriter, r *http.Request) {
	if !app.authorize(w, r) {
		return
	}
	if _, ok := input(w, r); !ok {
		return
	}
	app.preferences.Lock()
	defer app.preferences.Unlock()
	var notifier *notification
	nextTest := &app.nextTest
	if strings.HasPrefix(r.URL.Path, "/api/webhook/") {
		nextTest = &app.nextWebhookTest
		if active := app.webhook.Load(); active != nil {
			notifier = active.notifier
		}
	} else if active := app.ntfy.Load(); active != nil {
		notifier = active.notifier
	}
	if notifier == nil {
		reject(w, 404)
		return
	}
	var batch []string
	configured := app.c.Rules
	if prefs := app.livePrefs.Load(); prefs != nil {
		configured = prefs.Rules
	}
	if strings.HasSuffix(r.URL.Path, "/test-alerts") {
		batch = enabledAlertKeys(configured)
		if len(batch) == 0 {
			reject(w, 422)
			return
		}
	}
	if time.Now().Before(*nextTest) || !notifier.submitTest(batch, configured, app.current.Load) {
		reject(w, 429)
		return
	}
	*nextTest = time.Now().Add(30 * time.Second)
	jsonResponse(w, 202, object{"status": "pending", "total": len(batch)})
}
