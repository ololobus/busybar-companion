// Package latency measures IPv4 round-trip times and exposes recent samples.
package latency

import (
	"context"
	"encoding/json"
	"net/http"
	"net/netip"
	"sync"
	"time"
)

type LossSnapshot struct {
	LastMinute ProbeCounts `json:"last_minute"`
	Window     ProbeCounts `json:"window"`
}

type Snapshot struct {
	RouterMS        *float64     `json:"router_ms"`
	InternetMS      *float64     `json:"internet_ms"`
	MeasuredAt      time.Time    `json:"measured_at"`
	InternetHistory History      `json:"internet_history"`
	InternetLoss    LossSnapshot `json:"internet_loss"`
}

type Probe func(target netip.Addr, timeout time.Duration) (time.Duration, error)

type Monitor struct {
	router, internet netip.Addr
	timeout          time.Duration
	probe            Probe

	mu            sync.RWMutex
	latest        Snapshot
	latestStarted time.Time
	history       historyRing
}

func NewMonitor(router, internet netip.Addr, timeout time.Duration, probe Probe) *Monitor {
	return &Monitor{router: router, internet: internet, timeout: timeout, probe: probe}
}

func (m *Monitor) Run(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	// Keep a steady start cadence even when an echo times out. Bound active
	// work; a skipped launch is not a lost packet.
	pending := make(chan struct{}, 4)
	var workers sync.WaitGroup
	defer workers.Wait()
	for {
		if ctx.Err() != nil {
			return
		}
		select {
		case pending <- struct{}{}:
			startedAt := time.Now().UTC()
			workers.Add(1)
			go func() {
				defer workers.Done()
				defer func() { <-pending }()
				m.sampleAt(startedAt)
			}()
		default:
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Probe both targets independently so a timeout on one does not delay the other.
func (m *Monitor) sampleAt(startedAt time.Time) {
	var next Snapshot
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		next.RouterMS = m.measure(m.router)
	}()
	go func() {
		defer wg.Done()
		next.InternetMS = m.measure(m.internet)
	}()
	wg.Wait()
	next.MeasuredAt = time.Now().UTC()

	m.record(startedAt, next)
}

func (m *Monitor) record(startedAt time.Time, next Snapshot) {
	m.mu.Lock()
	defer m.mu.Unlock()
	// Responses can complete out of order when a newer probe succeeds before
	// an older probe times out. Do not roll the current readings backwards.
	if !startedAt.Before(m.latestStarted) {
		m.latest = next
		m.latestStarted = startedAt
	}
	// Binning by probe start time prevents varying RTTs from shifting points
	// into the next bucket, while MeasuredAt still reports completion time.
	m.history.record(startedAt, next.InternetMS)
}

func (m *Monitor) measure(target netip.Addr) *float64 {
	rtt, err := m.probe(target, m.timeout)
	if err != nil {
		return nil
	}
	ms := float64(rtt) / float64(time.Millisecond)
	return &ms
}

func (m *Monitor) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	m.mu.RLock()
	snapshot := m.latest
	now := time.Now()
	snapshot.InternetHistory = m.history.snapshot(now)
	snapshot.InternetLoss = LossSnapshot{
		LastMinute: m.history.lastMinute(now),
		Window:     snapshot.InternetHistory.counts(),
	}
	m.mu.RUnlock()

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(snapshot)
}
