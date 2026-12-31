package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestWebhookSettingsAndPutTest(t *testing.T) {
	type received struct {
		method, contentType string
		event               alertEvent
	}
	events := make(chan received, 2)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var event alertEvent
		if err := json.NewDecoder(r.Body).Decode(&event); err != nil {
			w.WriteHeader(400)
			return
		}
		events <- received{r.Method, r.Header.Get("Content-Type"), event}
		w.WriteHeader(204)
	}))
	defer target.Close()
	app := dashboardFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	app.serverCtx = ctx
	app.activateWebhook(webhookProfile{webhookConnection: webhookConnection{Method: http.MethodPost}})
	const secret = "local-test-bearer-token"
	configure := func(endpoint, token string, csrf bool) *httptest.ResponseRecorder {
		payload, err := json.Marshal(map[string]string{"enabled": "true", "url": endpoint,
			"token": token, "method": "PUT", "retries": "0"})
		if err != nil {
			t.Fatal(err)
		}
		return requestDashboard(app, http.MethodPost, "/api/webhook/settings", payload, csrf)
	}
	if response := configure(target.URL, "", false); response.Code != 403 {
		t.Fatal("custom API settings accepted a request without the CSRF header")
	}
	if response := configure(target.URL, secret, true); response.Code != 400 {
		t.Fatal("custom API settings accepted a plaintext bearer token")
	}
	if response := configure("https://example.net/alerts", secret, true); response.Code != 200 || bytes.Contains(response.Body.Bytes(), []byte(secret)) {
		t.Fatal("custom API could not keep the saved token private")
	}
	profile, err := loadWebhookProfile(app.dir)
	if err != nil || profile.Token != secret {
		t.Fatal("custom API token did not persist")
	}
	req, err := profile.request(ctx, alertEvent{})
	if err != nil || req.Header.Get("Authorization") != "Bearer "+secret {
		t.Fatal("HTTPS request did not use the saved Bearer token")
	}
	if response := configure(target.URL, "", true); response.Code != 200 || app.webhook.Load().profile.Token != "" {
		t.Fatal("changing the endpoint did not clear the old token")
	}
	if response := requestDashboard(app, http.MethodPost, "/api/webhook/test", []byte("{}"), true); response.Code != 202 {
		t.Fatalf("test returned %d", response.Code)
	}
	select {
	case got := <-events:
		if got.method != "PUT" || got.contentType != "application/json" || !got.event.Test || got.event.State != "test" {
			t.Fatalf("unexpected test delivery: %#v", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("custom test did not reach the endpoint")
	}
}

func TestBothDestinationsReceiveAlertAndRecovery(t *testing.T) {
	texts := make(chan string, 2)
	events := make(chan alertEvent, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ntfy":
			body, _ := io.ReadAll(r.Body)
			texts <- string(body)
		case "/webhook":
			var event alertEvent
			if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&event) != nil {
				w.WriteHeader(400)
				return
			}
			events <- event
		default:
			w.WriteHeader(404)
			return
		}
		w.WriteHeader(204)
	}))
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ntfy := openNotifier(ctx, ntfySettings{Server: server.URL, Topic: "ntfy", Priority: 3}, "")
	profile := webhookProfile{webhookConnection: webhookConnection{Enabled: true, URL: server.URL + "/webhook", Method: http.MethodPost}}
	webhook := openDelivery(ctx, 0, profile.request)
	ntfyRules, apiRules := rules{state: make(map[string]*ruleState)}, rules{state: make(map[string]*ruleState)}
	config := settings{Interval: 5, Rules: map[string]rule{"cpu": {Enabled: true, Threshold: 75, Hysteresis: 3}}}
	config.Ntfy.Recovery = true
	sample := reading{body: object{"host": "test-pi"}, values: map[string]*float64{"cpu": fp(95)}, now: time.Now()}
	for _, state := range []string{"triggered", "recovered"} {
		ntfyRules.apply(config, ntfy, sample)
		apiRules.apply(config, webhook, sample)
		select {
		case message := <-texts:
			if message != alertMessage("cpu", &sample, sample.values["cpu"], state == "recovered") {
				t.Fatal("ntfy text changed")
			}
		case <-time.After(3 * time.Second):
			t.Fatal("missing ntfy delivery")
		}
		select {
		case event := <-events:
			if event.Host != "test-pi" || event.Rule != "cpu" || event.State != state ||
				event.Test || event.Value == nil || *event.Value != *sample.values["cpu"] ||
				event.Threshold == nil || *event.Threshold != 75 || event.Unit != "percent" {
				t.Fatalf("unexpected custom API event: %#v", event)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("missing custom API delivery")
		}
		sample.now = sample.now.Add(5 * time.Second)
		sample.values["cpu"] = fp(20)
	}
}

func TestRuleRetainsAlertAndRecoveryWhenQueueIsFull(t *testing.T) {
	notifier := &notification{jobs: make(chan job, 1)}
	notifier.jobs <- job{}
	rules := rules{state: make(map[string]*ruleState)}
	config := settings{Interval: 1, Rules: map[string]rule{"cpu": {Enabled: true, Threshold: 75, Hysteresis: 3}}}
	config.Ntfy.Recovery = true
	current := reading{now: time.Now(), values: map[string]*float64{"cpu": fp(95)}}
	rules.apply(config, notifier, current)
	rule := rules.state["cpu"]
	if rule.open || rule.pending == nil {
		t.Fatal("full queue consumed the threshold crossing")
	}
	<-notifier.jobs
	current.now = current.now.Add(time.Second)
	current.values["cpu"] = fp(20)
	rules.apply(config, notifier, current)
	if !rule.open || rule.pending == nil || !rule.pending.recovery {
		t.Fatal("recovery was lost behind the delayed alert")
	}
	alert := <-notifier.jobs
	current.now = current.now.Add(time.Second)
	rules.apply(config, notifier, current)
	recovery := <-notifier.jobs
	if rule.open || rule.pending != nil || alert.recovery || !recovery.recovery || alert.delivery != recovery.delivery {
		t.Fatal("alert and recovery were not queued in order")
	}
}
