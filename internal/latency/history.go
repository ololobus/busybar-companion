package latency

import "time"

const (
	historyBucket = 10 * time.Second
	historySize   = 72 // One ten-second bucket per BUSY Bar display column (12 minutes).
	lossWindow    = time.Minute
	// Store one-second aggregates so the short loss window can roll independently
	// of the ten-second chart columns, without retaining individual packets.
	sampleSize = historySize * int(historyBucket/time.Second)
)

type ProbeCounts struct {
	Probes int `json:"probes"`
	Lost   int `json:"lost"`
}

func (c *ProbeCounts) add(other ProbeCounts) {
	c.Probes += other.Probes
	c.Lost += other.Lost
}

// A nil point represents an unmeasured bucket. Keep the highest successful RTT,
// plus counts of all completed ICMP attempts and unsuccessful attempts.
type HistoryPoint struct {
	MS      *float64 `json:"ms"`
	Timeout bool     `json:"timeout,omitempty"`
	ProbeCounts
}

func (p *HistoryPoint) merge(other HistoryPoint) {
	p.ProbeCounts.add(other.ProbeCounts)
	p.Timeout = p.Timeout || other.Timeout
	if other.MS != nil && (p.MS == nil || *other.MS > *p.MS) {
		p.MS = other.MS
	}
}

type History struct {
	StartAt       time.Time       `json:"start_at"`
	BucketSeconds int             `json:"bucket_seconds"`
	Points        []*HistoryPoint `json:"points"`
}

func (h History) counts() ProbeCounts {
	var counts ProbeCounts
	for _, p := range h.Points {
		if p != nil {
			counts.add(p.ProbeCounts)
		}
	}
	return counts
}

type historySlot struct {
	start time.Time
	point HistoryPoint
}

type historyRing [sampleSize]historySlot

func historyIndex(start time.Time) int {
	n := start.Unix()
	size := int64(sampleSize)
	return int((n%size + size) % size)
}

func (h *historyRing) record(at time.Time, ms *float64) {
	start := at.UTC().Truncate(time.Second)
	slot := &h[historyIndex(start)]
	// A delayed result must not overwrite a newer sample after wraparound.
	if slot.start.After(start) {
		return
	}
	if !slot.start.Equal(start) {
		*slot = historySlot{start: start}
	}
	slot.point.Probes++
	if ms == nil {
		slot.point.Lost++
		slot.point.Timeout = true
	} else if slot.point.MS == nil || *ms > *slot.point.MS {
		slot.point.MS = ms
	}
}

func (h *historyRing) aggregate(start time.Time, seconds int) HistoryPoint {
	var point HistoryPoint
	for i := 0; i < seconds; i++ {
		at := start.Add(time.Duration(i) * time.Second)
		slot := h[historyIndex(at)]
		if slot.start.Equal(at) {
			point.merge(slot.point)
		}
	}
	return point
}

func windowStart(now time.Time) time.Time {
	return now.UTC().Truncate(historyBucket).Add(-(historySize - 1) * historyBucket)
}

func (h *historyRing) snapshot(now time.Time) History {
	start := windowStart(now)
	history := History{
		StartAt:       start,
		BucketSeconds: int(historyBucket / time.Second),
		Points:        make([]*HistoryPoint, historySize),
	}
	for i := range history.Points {
		at := start.Add(time.Duration(i) * historyBucket)
		point := h.aggregate(at, int(historyBucket/time.Second))
		if point.Probes > 0 {
			history.Points[i] = &point
		}
	}
	return history
}

func (h *historyRing) lastMinute(now time.Time) ProbeCounts {
	start := now.UTC().Truncate(time.Second).Add(-lossWindow + time.Second)
	return h.aggregate(start, int(lossWindow/time.Second)).ProbeCounts
}
