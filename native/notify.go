package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

const testMessage = "This is a test notification from PiTakt."
const testAlertInterval = 3 * time.Second

var labels = map[string]string{"temperature": "CPU temperature warning", "critical": "Critical CPU temperature",
	"cpu": "CPU utilization", "ram": "Memory utilization", "swap": "Swap utilization", "disk": "Storage utilization",
	"voltage": "Undervoltage", "throttle": "Firmware throttling"}

var alertOrder = [...]string{"cpu", "ram", "disk", "swap", "temperature", "critical", "voltage", "throttle"}

func enabledAlertKeys(configured map[string]rule) []string {
	var keys []string
	for _, key := range alertOrder {
		if configured[key].Enabled {
			keys = append(keys, key)
		}
	}
	return keys
}

func alertValue(s *reading, key string) *float64 {
	if s == nil {
		return nil
	}
	switch key {
	case "critical":
		key = "temperature"
	case "swap":
		if s.body["swap_total"] == uint64(0) {
			return nil
		}
	case "voltage", "throttle":
		if flag, ok := s.body[key].(bool); ok {
			if flag {
				return fp(1)
			}
			return fp(0)
		}
		return nil
	}
	return s.values[key]
}

func alertMessage(key string, sample *reading, value *float64, recovery bool) string {
	current := "unavailable"
	switch {
	case key == "swap" && sample != nil && sample.body["swap_total"] == uint64(0):
		current = "swap disabled"
	case value == nil:
	case key == "voltage" || key == "throttle":
		current = "clear"
		if *value != 0 {
			current = "detected"
		}
	case key == "temperature" || key == "critical":
		current = fmt.Sprintf("%.1f °C", *value)
	default:
		current = fmt.Sprintf("%.1f%%", *value)
	}
	state := "alert"
	if recovery {
		state = "cleared"
	}
	return fmt.Sprintf("PiTakt: %s %s. Current value: %s.", labels[key], state, current)
}

type testDelivery struct {
	State string `json:"state"`
	Total int    `json:"total"`
	Sent  int    `json:"sent"`
}

type delivery struct {
	accepted bool
}
type job struct {
	delivery *delivery
	message  string
	recovery bool
}
type notification struct {
	c      ntfySettings
	token  string
	mu     sync.Mutex
	test   testDelivery
	jobs   chan job
	client *http.Client
	ctx    context.Context
}

func openNotifier(ctx context.Context, c ntfySettings, token string) *notification {
	n := &notification{c: c, token: token, test: testDelivery{State: "idle"}, jobs: make(chan job, 8), ctx: ctx}
	n.client = &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	go n.work()
	return n
}
func (n *notification) work() {
	defer n.client.CloseIdleConnections()
	for {
		select {
		case <-n.ctx.Done():
			return
		case j := <-n.jobs:
			if !j.recovery {
				j.delivery.accepted = n.post(n.ctx, j.message)
			} else if j.delivery.accepted {
				n.post(n.ctx, j.message)
			}
		}
	}
}
func (n *notification) status() testDelivery {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.test
}

func (n *notification) submitTest(keys []string, latest func() *reading) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.test.State == "pending" {
		return false
	}
	n.test = testDelivery{State: "pending", Total: len(keys)}
	go n.runTest(keys, latest)
	return true
}

func (n *notification) runTest(keys []string, latest func() *reading) {
	ctx, cancel := context.WithTimeout(n.ctx, 75*time.Second)
	defer cancel()
	if len(keys) == 0 {
		n.finishTest(n.post(ctx, testMessage))
		return
	}
	sent := 0
	for index, key := range keys {
		if index > 0 {
			timer := time.NewTimer(testAlertInterval)
			select {
			case <-ctx.Done():
				timer.Stop()
				n.finishTest(false)
				return
			case <-timer.C:
			}
		}
		sample := latest()
		message := "[TEST] " + alertMessage(key, sample, alertValue(sample, key), false)
		if n.post(ctx, message) {
			n.mu.Lock()
			sent++
			n.test.Sent = sent
			n.mu.Unlock()
		}
		if ctx.Err() != nil {
			break
		}
	}
	n.finishTest(sent == len(keys))
}

func (n *notification) finishTest(success bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.test.State = "failed"
	if success {
		n.test.State = "sent"
	}
}
func (n *notification) submit(j job) bool {
	select {
	case n.jobs <- j:
		return true
	default:
		return false
	}
}
func (n *notification) post(ctx context.Context, message string) bool {
	for attempt := 0; attempt <= n.c.Retries; attempt++ {
		req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(n.c.Server, "/")+"/"+n.c.Topic, strings.NewReader(message))
		if err != nil {
			return false
		}
		req.Header.Set("Content-Type", "text/plain; charset=utf-8")
		req.Header.Set("Priority", string(rune('0'+n.c.Priority)))
		if n.token != "" {
			req.Header.Set("Authorization", "Bearer "+n.token)
		}
		resp, err := n.client.Do(req)
		if err == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 2048))
			resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return true
			}
			if resp.StatusCode != 408 && resp.StatusCode != 429 && resp.StatusCode < 500 {
				return false
			}
		} else {
			var cert *tls.CertificateVerificationError
			if errors.As(err, &cert) {
				return false
			}
		}
		if attempt == n.c.Retries {
			return false
		}
		timer := time.NewTimer(time.Second << attempt)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-timer.C:
		}
	}
	return false
}

type ruleState struct {
	begin, last, previous time.Time
	event                 *delivery
	open                  bool
}

type rules struct{ state map[string]*ruleState }

func (r *rules) apply(c settings, n *notification, s reading) {
	for key, rule := range c.Rules {
		_, ok := labels[key]
		if !ok || !rule.Enabled {
			continue
		}
		val := alertValue(&s, key)
		state := r.state[key]
		if state == nil {
			state = &ruleState{}
			r.state[key] = state
		}
		if s.now.Sub(state.previous) > time.Duration(2*c.Interval)*time.Second {
			state.begin = time.Time{}
		}
		state.previous = s.now
		if val == nil {
			state.begin = time.Time{}
			continue
		}
		threshold := float64(rule.Threshold)
		if state.open {
			if *val < threshold && *val <= threshold-float64(rule.Hysteresis) {
				if c.Ntfy.Recovery && state.event != nil {
					n.submit(job{delivery: state.event, message: alertMessage(key, &s, val, true), recovery: true})
				}
				state.open = false
				state.event = nil
			}
			continue
		}
		if *val < threshold {
			state.begin = time.Time{}
			continue
		}
		if state.begin.IsZero() {
			state.begin = s.now
		}
		if s.now.Sub(state.begin) < time.Duration(rule.Duration)*time.Second ||
			!state.last.IsZero() && s.now.Sub(state.last) < time.Duration(rule.Cooldown)*time.Second {
			continue
		}
		event := &delivery{}
		if n.submit(job{delivery: event, message: alertMessage(key, &s, val, false)}) {
			state.event = event
		}
		state.open = true
		state.last = s.now
		state.begin = time.Time{}
	}
}
