package iometer

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const CacheFile = "electricity.json"

type Snapshot struct {
	Configured bool         `json:"configured"`
	State      string       `json:"state"`
	UpdatedAt  *time.Time   `json:"updated_at,omitempty"`
	PowerW     *float64     `json:"power_w"`
	History    chartHistory `json:"history"`
}

type Monitor struct {
	cfg     Config
	mu      sync.RWMutex
	meter   string
	latest  reading
	state   string
	history history
}

func NewMonitor(cfg Config) *Monitor {
	state := "waiting"
	if !cfg.Enabled() {
		state = "unconfigured"
	}
	return &Monitor{cfg: cfg, state: state}
}

func (m *Monitor) maxAge() time.Duration { return max(3*m.cfg.Interval, 3*time.Minute) }

func (m *Monitor) record(r reading, now time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r.At.After(now.Add(time.Minute)) {
		m.state = "stale"
		return false
	}
	changed := false
	if r.Meter != "" && m.meter != "" && r.Meter != m.meter {
		m.history = history{}
		m.latest = reading{}
		changed = true
	}
	if r.Meter != "" {
		m.meter = r.Meter
	}
	if r.At.Before(m.latest.At) || r.At.Before(m.history.LastAt) {
		m.state = "stale"
		return changed
	}
	m.state = "online"
	m.latest = r
	return m.history.record(r.At, *r.PowerW, now) || changed
}

func (m *Monitor) snapshot(now time.Time) Snapshot {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s := Snapshot{Configured: m.cfg.Enabled(), State: m.state, History: m.history.chart(now)}
	if !m.latest.At.IsZero() {
		at := m.latest.At
		s.UpdatedAt = &at
		if s.State == "online" && (now.Sub(at) > m.maxAge() || at.After(now.Add(time.Minute))) {
			s.State = "stale"
		}
		if s.State == "online" {
			s.PowerW = m.latest.PowerW
		}
	}
	return s
}

func (m *Monitor) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(m.snapshot(time.Now()))
}

// Run owns the only IOmeter connection and the only history writer. It
// checkpoints periodically and after the first sample, then saves on shutdown.
func (m *Monitor) Run(ctx context.Context, path string, onError func(error)) {
	if !m.cfg.Enabled() {
		return
	}
	if err := m.load(path, time.Now()); err != nil {
		onError(err)
	}
	client := newClient()
	defer client.CloseIdleConnections()
	url := "http://" + m.cfg.IP + "/v1/reading"
	var dirty bool
	var saved time.Time
	defer func() {
		if dirty {
			if err := m.save(path); err != nil {
				onError(err)
			}
		}
	}()
	for {
		r, err := poll(ctx, client, url)
		if ctx.Err() != nil {
			return
		}
		now := time.Now()
		if err != nil {
			m.mu.Lock()
			m.state = "offline"
			if errors.Is(err, errNoPower) {
				m.state = "waiting"
			}
			m.mu.Unlock()
		} else if m.record(r, now) {
			dirty = true
		}
		if dirty && now.Sub(saved) >= 5*time.Minute {
			if err := m.save(path); err != nil {
				onError(err)
			} else {
				dirty = false
			}
			saved = now
		}
		timer := time.NewTimer(m.cfg.Interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

type diskHistory struct {
	Version int     `json:"version"`
	IP      string  `json:"ip"`
	Meter   string  `json:"meter,omitempty"`
	History history `json:"history"`
}

func (m *Monitor) load(path string, now time.Time) error {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	const limit = 1024 * 1024
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return err
	}
	var d diskHistory
	if len(data) > limit || json.Unmarshal(data, &d) != nil || d.Version != 1 || d.IP != m.cfg.IP ||
		len(d.History.Samples) > int(retention/time.Minute)+2 {
		return errors.New("invalid or incompatible IOmeter history")
	}
	for i, s := range d.History.Samples {
		if s.At.IsZero() || s.At.After(now.Add(time.Minute)) || !s.At.Equal(s.At.Truncate(time.Minute)) ||
			!finite(s.SumW) || s.SumW < 0 || s.Count <= 0 || s.Count > 60 ||
			(i > 0 && !s.At.After(d.History.Samples[i-1].At)) {
			return errors.New("invalid IOmeter history sample")
		}
	}
	if n := len(d.History.Samples); n > 0 && (d.History.LastAt.After(now.Add(time.Minute)) ||
		!d.History.LastAt.Truncate(time.Minute).Equal(d.History.Samples[n-1].At)) {
		return errors.New("invalid IOmeter history timestamp")
	}
	d.History.prune(now)
	m.mu.Lock()
	m.meter, m.history = d.Meter, d.History
	m.mu.Unlock()
	return nil
}

func (m *Monitor) save(path string) error {
	m.mu.RLock()
	data, err := json.Marshal(diskHistory{1, m.cfg.IP, m.meter, m.history})
	m.mu.RUnlock()
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".electricity-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
