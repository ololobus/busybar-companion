package latency

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"
)

func TestMonitor(t *testing.T) {
	router := netip.MustParseAddr("192.168.1.1")
	internet := netip.MustParseAddr("1.1.1.1")

	m := NewMonitor(router, internet, time.Second, func(target netip.Addr, timeout time.Duration) (time.Duration, error) {
		if target == router {
			return 650 * time.Microsecond, nil
		}
		return 0, errors.New("timeout")
	})
	m.sampleAt(time.Now().UTC())

	w := httptest.NewRecorder()
	m.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/latency", nil))

	var result Snapshot
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.RouterMS == nil || *result.RouterMS != 0.65 || result.InternetMS != nil || result.MeasuredAt.IsZero() {
		t.Fatalf("unexpected snapshot: %s", w.Body.String())
	}
	// The initial failed public probe is retained as a timeout, not a zero RTT.
	if len(result.InternetHistory.Points) != 72 {
		t.Fatalf("unexpected history length: %d", len(result.InternetHistory.Points))
	}
	foundTimeout := false
	for _, point := range result.InternetHistory.Points {
		if point != nil && point.Timeout && point.MS == nil {
			foundTimeout = true
		}
	}
	if result.InternetLoss.LastMinute != (ProbeCounts{Probes: 1, Lost: 1}) || result.InternetLoss.Window != (ProbeCounts{Probes: 1, Lost: 1}) {
		t.Fatal("failed probe must be counted in both loss windows")
	}
	if !foundTimeout {
		t.Fatal("internet timeout must be present in history")
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("snapshot must not be cached")
	}

	// A later failure must replace the old successful sample, not retain it.
	m.probe = func(netip.Addr, time.Duration) (time.Duration, error) {
		return 0, errors.New("timeout")
	}
	m.sampleAt(time.Now().UTC())
	if m.latest.RouterMS != nil || m.latest.InternetMS != nil {
		t.Fatal("failed measurements should be null")
	}
}

func TestDelayedProbeDoesNotReplaceNewerReading(t *testing.T) {
	m := NewMonitor(netip.Addr{}, netip.Addr{}, time.Second, nil)
	start := time.Date(2026, 12, 25, 20, 0, 0, 0, time.UTC)
	rtt := 20.0
	m.record(start.Add(time.Second), Snapshot{InternetMS: &rtt})
	m.record(start, Snapshot{})
	if m.latest.InternetMS == nil || *m.latest.InternetMS != rtt {
		t.Fatal("older timeout must not replace a more recent successful probe")
	}
	if m.history.snapshot(start.Add(time.Second)).counts() != (ProbeCounts{Probes: 2, Lost: 1}) {
		t.Fatal("both completed probes must still count in history")
	}
}

func TestRunStartsNextProbeWhilePreviousIsPending(t *testing.T) {
	router := netip.MustParseAddr("192.168.1.1")
	internet := netip.MustParseAddr("1.1.1.1")
	started := make(chan struct{}, 4)
	release := make(chan struct{})
	m := NewMonitor(router, internet, 2*time.Second, func(target netip.Addr, _ time.Duration) (time.Duration, error) {
		if target == internet {
			started <- struct{}{}
			<-release
		}
		return time.Millisecond, nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		m.Run(ctx, 10*time.Millisecond)
	}()
	defer func() {
		cancel()
		close(release)
		<-done
	}()
	for i := 0; i < 2; i++ {
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("sampling stalled waiting for the earlier probe")
		}
	}
}
