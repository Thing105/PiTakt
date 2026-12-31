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
type alertEvent struct {
	Source    string    `json:"source"`
	Host      string    `json:"host,omitempty"`
	Rule      string    `json:"rule,omitempty"`
	State     string    `json:"state"`
	Test      bool      `json:"test"`
	Value     *float64  `json:"value"`
	Threshold *int      `json:"threshold"`
	Unit      string    `json:"unit,omitempty"`
	Message   string    `json:"message"`
	Time      time.Time `json:"timestamp"`
}

func createAlert(key string, sample *reading, value *float64, threshold int, recovery, test bool) alertEvent {
	event := alertEvent{Source: "PiTakt", Rule: key, State: "triggered", Test: test, Value: value,
		Threshold: &threshold, Unit: "percent", Message: alertMessage(key, sample, value, recovery), Time: time.Now().UTC()}
	if sample != nil {
		event.Host, _ = sample.body["host"].(string)
		event.Time = sample.now.UTC()
	}
	if recovery {
		event.State = "recovered"
	}
	if test {
		event.Message = "[TEST] " + event.Message
	}
	switch key {
	case "temperature", "critical":
		event.Unit = "celsius"
	case "voltage", "throttle":
		event.Unit = "flag"
	}
	return event
}

type job struct {
	delivery *delivery
	event    alertEvent
	recovery bool
}
type notification struct {
	retries int
	request func(context.Context, alertEvent) (*http.Request, error)
	mu      sync.Mutex
	test    testDelivery
	jobs    chan job
	client  *http.Client
	ctx     context.Context
}

func openNotifier(ctx context.Context, c ntfySettings, token string) *notification {
	return openDelivery(ctx, c.Retries, func(ctx context.Context, event alertEvent) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.Server, "/")+"/"+c.Topic, strings.NewReader(event.Message))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "text/plain; charset=utf-8")
		req.Header.Set("Priority", string(rune('0'+c.Priority)))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		return req, nil
	})
}

func openDelivery(ctx context.Context, retries int, request func(context.Context, alertEvent) (*http.Request, error)) *notification {
	n := &notification{retries: retries, request: request, test: testDelivery{State: "idle"}, jobs: make(chan job, 2*len(alertOrder)), ctx: ctx}
	n.client = &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{
		MaxIdleConns: 1, MaxIdleConnsPerHost: 1, MaxConnsPerHost: 2, IdleConnTimeout: 15 * time.Second},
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
				j.delivery.accepted = n.post(n.ctx, j.event)
			} else if j.delivery.accepted {
				n.post(n.ctx, j.event)
			}
		}
	}
}
func (n *notification) status() testDelivery {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.test
}

func (n *notification) submitTest(keys []string, configured map[string]rule, latest func() *reading) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.test.State == "pending" {
		return false
	}
	n.test = testDelivery{State: "pending", Total: len(keys)}
	go n.runTest(keys, configured, latest)
	return true
}

func (n *notification) runTest(keys []string, configured map[string]rule, latest func() *reading) {
	ctx, cancel := context.WithTimeout(n.ctx, 75*time.Second)
	defer cancel()
	if len(keys) == 0 {
		event := alertEvent{Source: "PiTakt", State: "test", Test: true, Message: testMessage, Time: time.Now().UTC()}
		if sample := latest(); sample != nil {
			event.Host, _ = sample.body["host"].(string)
		}
		n.finishTest(n.post(ctx, event))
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
		event := createAlert(key, sample, alertValue(sample, key), configured[key].Threshold, false, true)
		if n.post(ctx, event) {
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
func (n *notification) post(ctx context.Context, event alertEvent) bool {
	for attempt := 0; attempt <= n.retries; attempt++ {
		req, err := n.request(ctx, event)
		if err != nil {
			return false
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
		if attempt == n.retries {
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
	pending               *job
	open                  bool
}

func (s *ruleState) enqueue(n *notification, next job) bool {
	if !n.submit(next) {
		if s.pending == nil {
			s.pending = &next
		}
		return false
	}
	s.pending = nil
	if next.recovery {
		s.open, s.event = false, nil
	} else {
		s.open, s.event = true, next.delivery
		s.last, s.begin = next.event.Time, time.Time{}
	}
	return true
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
		if state.pending != nil && !state.enqueue(n, *state.pending) {
			continue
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
					state.enqueue(n, job{delivery: state.event, event: createAlert(key, &s, val, rule.Threshold, true, false), recovery: true})
				} else {
					state.open, state.event = false, nil
				}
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
		state.enqueue(n, job{delivery: event, event: createAlert(key, &s, val, rule.Threshold, false, false)})
	}
}
