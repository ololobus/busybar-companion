package latency

import (
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func testCacheMonitor() *Monitor {
	return NewMonitor(netip.MustParseAddr("192.168.1.1"), netip.MustParseAddr("1.1.1.1"), 2*time.Second, nil)
}

func TestCacheRestoresBothWindowsAndPreservesGaps(t *testing.T) {
	m := testCacheMonitor()
	start := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	router, rtt := 0.65, 20.0
	for i := 0; i < 720; i++ {
		at := start.Add(time.Duration(i) * time.Second)
		s := Snapshot{RouterMS: &router, InternetMS: &rtt, MeasuredAt: at.Add(time.Millisecond)}
		if i%10 == 0 {
			s.InternetMS = nil
		}
		m.record(at, s)
	}
	now := start.Add(719*time.Second + 500*time.Millisecond)
	path := filepath.Join(t.TempDir(), "history.json")
	if err := m.SaveCache(path, time.Second, now); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 || info.Size() > maxCacheSize {
		t.Fatalf("invalid checkpoint file: %v", err)
	}
	restored := testCacheMonitor()
	count, err := restored.LoadCache(path, time.Second, now)
	if err != nil || count != sampleSize {
		t.Fatalf("restored %d slots: %v", count, err)
	}
	if !reflect.DeepEqual(restored.history.snapshot(now), m.history.snapshot(now)) ||
		restored.history.lastMinute(now) != m.history.lastMinute(now) ||
		!reflect.DeepEqual(restored.latest, m.latest) {
		t.Fatal("snapshot or rolling loss windows changed after restart")
	}
	// Preserve the 12-minute window on a restart after a gap, and never
	// manufacture attempts or timeouts during downtime.
	after := now.Add(30 * time.Second)
	restored = testCacheMonitor()
	if _, err := restored.LoadCache(path, time.Second, after); err != nil {
		t.Fatal(err)
	}
	want := m.history.snapshot(after)
	got := restored.history.snapshot(after)
	if !reflect.DeepEqual(got, want) ||
		restored.history.lastMinute(after) != m.history.lastMinute(after) {
		t.Fatal("restored chart or loss counts misaligned after downtime")
	}
	if got.Points[71] != nil || got.Points[70] != nil || restored.latest.RouterMS != nil {
		t.Fatal("downtime was not represented by gaps or a stale RTT was displayed")
	}
	// A fresh sample can be appended without double-counting or shifting time.
	at := after.Truncate(time.Second)
	restored.record(at, Snapshot{InternetMS: &rtt, MeasuredAt: after})
	m.record(at, Snapshot{InternetMS: &rtt, MeasuredAt: after})
	if !reflect.DeepEqual(restored.history.snapshot(after), m.history.snapshot(after)) ||
		restored.history.lastMinute(after) != m.history.lastMinute(after) {
		t.Fatal("new samples did not extend restored history")
	}
	// Old data ages out completely.
	restored = testCacheMonitor()
	if n, err := restored.LoadCache(path, time.Second, now.Add(12*time.Minute)); err != nil || n != 0 {
		t.Fatalf("restored expired cache: %d %v", n, err)
	}
}

func TestCacheInvalidAndIncompatible(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.json")
	m := testCacheMonitor()
	now := time.Now().UTC()
	rtt := 23.0
	m.record(now, Snapshot{InternetMS: &rtt, MeasuredAt: now})
	if _, err := m.LoadCache(path, time.Second, now); err != nil {
		t.Fatal("missing cache is normal", err)
	}
	if err := m.SaveCache(path, time.Second, now); err != nil {
		t.Fatal(err)
	}
	for _, different := range []*Monitor{
		NewMonitor(m.router, netip.MustParseAddr("8.8.8.8"), m.timeout, nil),
		NewMonitor(m.router, m.internet, time.Second, nil),
	} {
		if _, err := different.LoadCache(path, time.Second, now); err == nil {
			t.Fatal("loaded data from different network settings")
		}
	}
	if _, err := testCacheMonitor().LoadCache(path, 2*time.Second, now); err == nil {
		t.Fatal("loaded data from different measurement interval")
	}

	c := m.cacheSnapshot(time.Second, now)
	c.Points[0].Lost = c.Points[0].Probes + 1
	invalid, _ := json.Marshal(c)
	for _, data := range [][]byte{[]byte("{"), invalid} {
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		restored := testCacheMonitor()
		if _, err := restored.LoadCache(path, time.Second, now); err == nil ||
			restored.history.snapshot(now).counts().Probes != 0 {
			t.Fatal("corrupt cache was accepted")
		}
	}
	if err := m.SaveCache(path, time.Second, now); err != nil {
		t.Fatal(err)
	}
	if n, err := testCacheMonitor().LoadCache(path, time.Second, now); err != nil || n != 1 {
		t.Fatal("checkpoint did not replace corrupt file", n, err)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(entries) != 1 {
		t.Fatal("temporary files were left behind", entries, err)
	}
}

func TestCacheDropsFutureSamplesAfterClockAdjustment(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.json")
	m := testCacheMonitor()
	now := time.Now().UTC().Truncate(time.Second)
	rtt := 10.0
	m.record(now.Add(-time.Second), Snapshot{InternetMS: &rtt, MeasuredAt: now.Add(-time.Second)})
	m.record(now.Add(time.Second), Snapshot{InternetMS: &rtt, MeasuredAt: now.Add(time.Second)})
	if err := m.SaveCache(path, time.Second, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	restored := testCacheMonitor()
	n, err := restored.LoadCache(path, time.Second, now)
	if err != nil || n != 1 || restored.latest.InternetMS != nil {
		t.Fatalf("future sample was not discarded: %d %v", n, err)
	}
	restored.record(now, Snapshot{InternetMS: &rtt, MeasuredAt: now})
	if got := restored.history.snapshot(now).counts().Probes; got != 2 {
		t.Fatal("live samples could not extend restored history", got)
	}
}
