package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const webhookSettingsFile = "webhook-settings.json"

type webhookConnection struct {
	Enabled bool   `json:"enabled"`
	URL     string `json:"url"`
	Method  string `json:"method"`
	Retries int    `json:"retries"`
}

type webhookProfile struct {
	webhookConnection
	Token string `json:"token"`
}

type webhookRuntime struct {
	profile  webhookProfile
	notifier *notification
	stop     context.CancelFunc
}

func loadWebhookProfile(dir string) (webhookProfile, error) {
	profile := webhookProfile{webhookConnection: webhookConnection{Method: http.MethodPost}}
	file, err := os.Open(filepath.Join(dir, webhookSettingsFile))
	if errors.Is(err, os.ErrNotExist) {
		return profile, nil
	}
	if err != nil {
		return profile, errors.New("invalid custom API settings")
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, 4097))
	if err != nil || len(data) > 4096 || json.Unmarshal(data, &profile) != nil || !profile.valid() {
		return profile, errors.New("invalid custom API settings")
	}
	return profile, nil
}

func (p webhookProfile) valid() bool {
	if p.Method != http.MethodPost && p.Method != http.MethodPut || p.Retries < 0 || p.Retries > 3 ||
		len(p.URL) > 1024 || len(p.Token) > 256 || strings.ContainsFunc(p.Token, func(r rune) bool { return r < '!' || r > '~' }) {
		return false
	}
	if p.URL == "" {
		return !p.Enabled && p.Token == ""
	}
	u, err := url.Parse(p.URL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.ForceQuery || u.RawQuery != "" {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	addr, _ := netip.ParseAddr(u.Hostname())
	return u.Scheme == "http" && p.Token == "" &&
		(strings.EqualFold(u.Hostname(), "localhost") || addr.IsLoopback() || addr.IsPrivate())
}

func (p webhookProfile) request(ctx context.Context, event alertEvent) (*http.Request, error) {
	body, err := json.Marshal(event)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, p.Method, p.URL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if p.Token != "" {
		req.Header.Set("Authorization", "Bearer "+p.Token)
	}
	return req, nil
}

func (app *application) activateWebhook(profile webhookProfile) {
	if active := app.webhook.Load(); active != nil && active.profile == profile {
		return
	}
	ctx, stop := context.WithCancel(app.serverCtx)
	next := &webhookRuntime{profile: profile, stop: stop}
	if profile.Enabled {
		next.notifier = openDelivery(ctx, profile.Retries, profile.request)
	}
	if previous := app.webhook.Swap(next); previous != nil {
		previous.stop()
	}
}

func (app *application) webhookSettings(w http.ResponseWriter, r *http.Request) {
	if !app.authorize(w, r) {
		return
	}
	if r.Method == http.MethodGet {
		profile := app.webhook.Load().profile
		jsonResponse(w, 200, object{"connection": profile.webhookConnection, "has_token": profile.Token != ""})
		return
	}
	data, ok := input(w, r)
	if !ok {
		return
	}
	enabled, enabledErr := strconv.ParseBool(data["enabled"])
	retries, retriesErr := strconv.Atoi(data["retries"])
	if enabledErr != nil || retriesErr != nil || (data["clear_token"] == "true" && data["token"] != "") {
		reject(w, 400)
		return
	}
	app.preferences.Lock()
	defer app.preferences.Unlock()
	profile := app.webhook.Load().profile
	endpoint := strings.TrimSpace(data["url"])
	if profile.URL != endpoint || data["clear_token"] == "true" {
		profile.Token = ""
	}
	profile.webhookConnection = webhookConnection{enabled, endpoint, data["method"], retries}
	if data["token"] != "" {
		profile.Token = data["token"]
	}
	if !profile.valid() {
		reject(w, 400)
		return
	}
	if err := savePrivateJSON(filepath.Join(app.dir, webhookSettingsFile), profile); err != nil {
		reject(w, 503)
		return
	}
	app.activateWebhook(profile)
	jsonResponse(w, 200, object{"connection": profile.webhookConnection, "has_token": profile.Token != ""})
}
