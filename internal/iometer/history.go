package iometer

import (
	"sort"
	"time"
)

const (
	bucket    = 20 * time.Minute
	columns   = 72
	retention = columns * bucket
)

// Keep one aggregate per minute instead of storing individual HTTP polls.
type minuteSample struct {
	At    time.Time `json:"at"`
	SumW  float64   `json:"sum_w"`
	Count int       `json:"count"`
}

type history struct {
	LastAt  time.Time      `json:"last_at"`
	Samples []minuteSample `json:"samples"`
}

func windowStart(now time.Time) time.Time {
	return now.UTC().Truncate(time.Minute).Add(time.Minute - retention)
}

func (h *history) prune(now time.Time) {
	start := windowStart(now)
	n := sort.Search(len(h.Samples), func(i int) bool { return !h.Samples[i].At.Before(start) })
	if n > 0 {
		h.Samples = h.Samples[n:]
	}
}

func (h *history) record(at time.Time, power float64, now time.Time) bool {
	at = at.UTC()
	if !at.After(h.LastAt) || at.Before(windowStart(now)) {
		return false
	}
	minute := at.Truncate(time.Minute)
	// The graph shows imported power; negative net power is export, not
	// positive consumption. Keep the signed value in the live reading.
	w := max(0, power)
	if n := len(h.Samples); n > 0 && h.Samples[n-1].At.Equal(minute) {
		s := &h.Samples[n-1]
		s.SumW += w
		s.Count++
	} else {
		h.Samples = append(h.Samples, minuteSample{minute, w, 1})
	}
	h.LastAt = at
	h.prune(now)
	return true
}

type chartHistory struct {
	StartAt       time.Time `json:"start_at"`
	BucketSeconds int       `json:"bucket_seconds"`
	// Each point is the mean of the available imported-power readings
	// in that bucket. Null means no measurement, not zero consumption.
	Points []*float64 `json:"points"`
}

func (h history) chart(now time.Time) chartHistory {
	start := windowStart(now)
	result := chartHistory{start, int(bucket / time.Second), make([]*float64, columns)}
	var sums [columns]float64
	var counts [columns]int
	for _, s := range h.Samples {
		if s.At.Before(start) || s.At.After(now) {
			continue
		}
		i := int(s.At.Sub(start) / bucket)
		if i >= columns {
			continue
		}
		sums[i] += s.SumW
		counts[i] += s.Count
	}
	for i, n := range counts {
		if n > 0 {
			w := sums[i] / float64(n)
			if finite(w) {
				result.Points[i] = &w
			}
		}
	}
	return result
}
