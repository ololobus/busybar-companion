package latency

import (
	"testing"
	"time"
)

func TestHistoryRing(t *testing.T) {
	var ring historyRing
	start := time.Date(2026, 12, 25, 20, 0, 0, 0, time.UTC)
	low, high := 20.0, 42.0
	ring.record(start, &low)
	ring.record(start.Add(5*time.Second), &high)
	ring.record(start.Add(7*time.Second), nil)
	ring.record(start.Add(20*time.Second), &low)

	history := ring.snapshot(start.Add(22 * time.Second))
	if len(history.Points) != 72 || history.BucketSeconds != 10 {
		t.Fatalf("unexpected history size: %+v", history)
	}
	// Three newest buckets: a high RTT plus timeout, no sample, then low RTT.
	point := history.Points[69]
	if point == nil || point.MS == nil || *point.MS != high || !point.Timeout {
		t.Fatalf("expected max RTT and timeout, got %+v", point)
	}
	if history.Points[70] != nil || history.Points[71] == nil || *history.Points[71].MS != low {
		t.Fatal("history must contain gaps and align the newest sample on the right")
	}

	// The full 72-column window includes its oldest bucket until the next boundary.
	history = ring.snapshot(start.Add(739 * time.Second))
	if !history.StartAt.Equal(start.Add(20*time.Second)) || history.Points[0] == nil || *history.Points[0].MS != low {
		t.Fatal("last recorded bucket must be retained for the full 72-bucket window")
	}

	// Advancing by twelve minutes must discard old samples even without new probes.
	history = ring.snapshot(start.Add(740 * time.Second))
	for i, point := range history.Points {
		if point != nil {
			t.Fatalf("expired bucket at %d: %+v", i, point)
		}
	}
	// Ring wraparound reuses the storage without retaining the old timeout/peak.
	ring.record(start.Add(720*time.Second), &low)
	point = ring.snapshot(start.Add(720 * time.Second)).Points[71]
	if point == nil || point.MS == nil || *point.MS != low || point.Timeout {
		t.Fatalf("stale data after wraparound: %+v", point)
	}
}

func TestHistoryBucketBoundary(t *testing.T) {
	var ring historyRing
	start := time.Date(2026, 12, 25, 20, 0, 0, 0, time.UTC)
	low, high := 10.0, 30.0
	ring.record(start, &low)
	ring.record(start.Add(5*time.Second), &high)
	before := ring.snapshot(start.Add(9 * time.Second))
	after := ring.snapshot(start.Add(10 * time.Second))
	if after.StartAt.Sub(before.StartAt) != 10*time.Second {
		t.Fatal("history must advance by exactly one bucket")
	}
	if before.Points[71] == nil || *before.Points[71].MS != high ||
		after.Points[70] == nil || *after.Points[70].MS != high || after.Points[71] != nil {
		t.Fatal("peak must move left by exactly one bucket at the boundary")
	}
}

func TestLossWindows(t *testing.T) {
	var ring historyRing
	start := time.Date(2026, 12, 25, 20, 0, 0, 0, time.UTC)
	rtt := 20.0

	// 720 attempts, one failure every ten seconds.
	for i := 0; i < 720; i++ {
		ms := &rtt
		if i%10 == 0 {
			ms = nil
		}
		ring.record(start.Add(time.Duration(i)*time.Second), ms)
	}
	now := start.Add(719 * time.Second)
	history := ring.snapshot(now)
	if history.counts() != (ProbeCounts{Probes: 720, Lost: 72}) {
		t.Fatal("twelve-minute window must count all attempts, not average percentages")
	}
	if ring.lastMinute(now) != (ProbeCounts{Probes: 60, Lost: 6}) {
		t.Fatal("last minute must contain sixty one-second samples")
	}
	for _, p := range history.Points {
		if p.ProbeCounts != (ProbeCounts{Probes: 10, Lost: 1}) || !p.Timeout {
			t.Fatalf("unexpected chart bucket: %+v", p)
		}
	}
	// The short window rolls at one-second boundaries, not at chart boundaries.
	ring.record(start.Add(720*time.Second), &rtt)
	if ring.lastMinute(start.Add(720*time.Second)) != (ProbeCounts{Probes: 60, Lost: 5}) {
		t.Fatal("expired failure should leave the one-minute window")
	}
	// No replies measured is different from zero percent loss.
	if ring.lastMinute(start.Add(800*time.Second)) != (ProbeCounts{}) {
		t.Fatal("expired attempts must not live in the short window")
	}
}
