package latency

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"time"
)

const (
	cacheVersion = 1
	maxCacheSize = 1024 * 1024
	// A graceful stop saves every completed probe; periodic checkpoints bound
	// loss after an abrupt stop without writing the entire ring every second.
	CacheInterval = 30 * time.Second
)

type cacheIdentity struct {
	Router   string `json:"router"`
	Internet string `json:"internet"`
	Interval string `json:"interval"`
	Timeout  string `json:"timeout"`
}

type cachedPoint struct {
	Second int64 `json:"second"`
	HistoryPoint
}

type cachedReading struct {
	StartedAt  time.Time `json:"started_at"`
	MeasuredAt time.Time `json:"measured_at"`
	RouterMS   *float64  `json:"router_ms"`
	InternetMS *float64  `json:"internet_ms"`
}

type diskCache struct {
	Version int            `json:"version"`
	Targets cacheIdentity  `json:"targets"`
	Latest  *cachedReading `json:"latest,omitempty"`
	Points  []cachedPoint  `json:"points"`
}

func (m *Monitor) cacheIdentity(interval time.Duration) cacheIdentity {
	return cacheIdentity{m.router.String(), m.internet.String(), interval.String(), m.timeout.String()}
}

// cacheSnapshot takes a consistent copy under the same lock as record and
// ServeHTTP. The timestamps (not relative indices) preserve gaps on restart.
func (m *Monitor) cacheSnapshot(interval time.Duration, now time.Time) diskCache {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c := diskCache{Version: cacheVersion, Targets: m.cacheIdentity(interval), Points: make([]cachedPoint, 0, sampleSize)}
	for at := windowStart(now); !at.After(now); at = at.Add(time.Second) {
		slot := m.history[historyIndex(at)]
		if slot.start.Equal(at) && slot.point.Probes > 0 {
			c.Points = append(c.Points, cachedPoint{at.Unix(), slot.point})
		}
	}
	if !m.latestStarted.IsZero() && !m.latest.MeasuredAt.IsZero() && !m.latestStarted.Before(windowStart(now)) &&
		!m.latestStarted.After(now) && !m.latest.MeasuredAt.After(now) {
		c.Latest = &cachedReading{m.latestStarted, m.latest.MeasuredAt, m.latest.RouterMS, m.latest.InternetMS}
	}
	return c
}

func (m *Monitor) SaveCache(path string, interval time.Duration, now time.Time) error {
	data, err := json.Marshal(m.cacheSnapshot(interval, now))
	if err != nil {
		return err
	}
	return replaceCache(path, data)
}

// replaceCache writes and syncs a private temporary file before renaming it
// over the old checkpoint. Readers never observe a partially written cache.
func replaceCache(path string, data []byte) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".history-*")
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
	// Persist the directory entry as well as file contents on Linux.
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func validRTT(ms *float64) bool {
	return ms == nil || (!math.IsNaN(*ms) && !math.IsInf(*ms, 0) && *ms >= 0)
}

func validPoint(p HistoryPoint) bool {
	return p.Probes > 0 && p.Probes <= math.MaxInt/sampleSize &&
		p.Lost >= 0 && p.Lost <= p.Probes && p.Timeout == (p.Lost > 0) &&
		(p.MS != nil) == (p.Lost < p.Probes) && validRTT(p.MS)
}

// LoadCache is called before sampling starts. An incompatible or corrupt cache
// is ignored by the caller; it cannot spoil live monitoring. The decoded ring
// is populated only after the entire file has been validated.
func (m *Monitor) LoadCache(path string, interval time.Duration, now time.Time) (int, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxCacheSize+1))
	if err != nil {
		return 0, err
	}
	if len(data) > maxCacheSize {
		return 0, errors.New("history cache exceeds size limit")
	}
	var c diskCache
	if err := json.Unmarshal(data, &c); err != nil {
		return 0, fmt.Errorf("invalid history cache: %w", err)
	}
	if c.Version != cacheVersion || len(c.Points) > sampleSize {
		return 0, errors.New("unsupported history cache format")
	}
	if c.Targets != m.cacheIdentity(interval) {
		return 0, errors.New("history cache belongs to different network measurement settings")
	}
	var ring historyRing
	count := 0
	start := windowStart(now).Unix()
	end := now.Unix()
	seen := make(map[int64]bool, len(c.Points))
	for _, p := range c.Points {
		if !validPoint(p.HistoryPoint) || seen[p.Second] {
			return 0, errors.New("invalid or duplicate history sample")
		}
		seen[p.Second] = true
		if p.Second < start || p.Second > end {
			continue // expired or from the future after a clock adjustment
		}
		at := time.Unix(p.Second, 0).UTC()
		ring[historyIndex(at)] = historySlot{at, p.HistoryPoint}
		count++
	}
	var latest Snapshot
	var latestStarted time.Time
	if l := c.Latest; l != nil {
		if l.StartedAt.IsZero() || l.MeasuredAt.Before(l.StartedAt) ||
			!validRTT(l.RouterMS) || !validRTT(l.InternetMS) {
			return 0, errors.New("invalid cached current reading")
		}
		// Old history is useful; old headline RTTs should not look current.
		if !l.MeasuredAt.After(now) && now.Sub(l.MeasuredAt) <= max(historyBucket, interval, m.timeout) &&
			!l.StartedAt.Before(windowStart(now)) {
			latest = Snapshot{RouterMS: l.RouterMS, InternetMS: l.InternetMS, MeasuredAt: l.MeasuredAt}
			latestStarted = l.StartedAt
		}
	}
	m.mu.Lock()
	m.history, m.latest, m.latestStarted = ring, latest, latestStarted
	m.mu.Unlock()
	return count, nil
}

// RunCache performs periodic checkpoints. The caller waits for this goroutine
// and the sampling workers to stop before doing the final synchronous save.
func (m *Monitor) RunCache(ctx context.Context, path string, interval time.Duration, onError func(error)) {
	ticker := time.NewTicker(CacheInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := m.SaveCache(path, interval, time.Now()); err != nil {
				onError(err)
			}
		}
	}
}
