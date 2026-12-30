package main

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

const testMessage = "This is a test notification from PiTakt."

var labels = map[string]string{"temperature": "CPU temperature warning", "critical": "Critical CPU temperature",
	"cpu": "CPU utilization", "ram": "Memory utilization", "swap": "Swap utilization", "disk": "Storage utilization",
	"voltage": "Undervoltage", "throttle": "Firmware throttling"}

type delivery struct {
	label    string
	accepted bool
}
type job struct {
	delivery *delivery
	recovery bool
}
type notification struct {
	c      settings
	token  string
	mu     sync.Mutex
	state  string
	next   time.Time
	jobs   chan job
	client *http.Client
	ctx    context.Context
}

func openNotifier(ctx context.Context, c settings, token string) *notification {
	n := &notification{c: c, token: token, state: "idle", jobs: make(chan job, 8), ctx: ctx}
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
			if j.delivery == nil {
				sent := n.post(testMessage)
				n.mu.Lock()
				n.state = "failed"
				if sent {
					n.state = "sent"
				}
				n.mu.Unlock()
			} else if !j.recovery {
				j.delivery.accepted = n.post("PiTakt: " + j.delivery.label + " alert.")
			} else if j.delivery.accepted {
				n.post("PiTakt: " + j.delivery.label + " cleared.")
			}
		}
	}
}
func (n *notification) status() string { n.mu.Lock(); defer n.mu.Unlock(); return n.state }
func (n *notification) submitTest() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	now := time.Now()
	if now.Before(n.next) || n.state == "pending" {
		return false
	}
	select {
	case n.jobs <- job{}:
		n.next = now.Add(30 * time.Second)
		n.state = "pending"
		return true
	default:
		return false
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
func (n *notification) post(message string) bool {
	for attempt := 0; attempt <= n.c.Ntfy.Retries; attempt++ {
		req, err := http.NewRequestWithContext(n.ctx, "POST", strings.TrimRight(n.c.Ntfy.Server, "/")+"/"+n.c.Ntfy.Topic, strings.NewReader(message))
		if err != nil {
			return false
		}
		req.Header.Set("Content-Type", "text/plain; charset=utf-8")
		req.Header.Set("Priority", string(rune('0'+n.c.Ntfy.Priority)))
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
		if attempt == n.c.Ntfy.Retries {
			return false
		}
		timer := time.NewTimer(time.Second << attempt)
		select {
		case <-n.ctx.Done():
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
		label, ok := labels[key]
		if !ok || !rule.Enabled {
			continue
		}
		field := key
		if field == "critical" {
			field = "temperature"
		}
		val := s.values[field]
		if key == "swap" && s.body["swap_total"] == uint64(0) {
			val = nil
		}
		if key == "voltage" || key == "throttle" {
			if flag, ok := s.body[key].(bool); ok {
				val = fp(0)
				if flag {
					*val = 1
				}
			}
		}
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
					n.submit(job{state.event, true})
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
		event := &delivery{label: label}
		if n.submit(job{delivery: event}) {
			state.event = event
		}
		state.open = true
		state.last = s.now
		state.begin = time.Time{}
	}
}
