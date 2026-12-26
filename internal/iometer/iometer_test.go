package iometer

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func payload(registers string) string {
	return `{"meter":{"number":"TEST","reading":{"time":"2026-12-26T17:00:00Z","registers":[` + registers + `]}}}`
}

func TestDecodePower(t *testing.T) {
	for _, tc := range []struct {
		regs string
		want float64
	}{
		{`{"obis":"01-00:01.08.00*ff","value":1234567,"unit":"Wh"},{"obis":"01-00:10.07.00*ff","value":0,"unit":"W"}`, 0},
		{`{"obis":"01-00:10.07.00*ff","value":-123.4,"unit":"W"},{"obis":"01-00:24.07.00*ff","value":99,"unit":"W"}`, -123.4},
		{`{"obis":"01-00:24.07.00*ff","value":350,"unit":"W"}`, 350},
		{`{"obis":"01-00:24.07.00*ff","value":100,"unit":"W"},{"obis":"01-00:38.07.00*ff","value":200,"unit":"W"},{"obis":"01-00:4C.07.00*ff","value":300,"unit":"W"}`, 600},
	} {
		got, err := decodeReading(strings.NewReader(payload(tc.regs)))
		if err != nil || got.PowerW == nil || *got.PowerW != tc.want || got.At.IsZero() {
			t.Fatalf("decode: %+v, %v", got, err)
		}
	}
	for _, regs := range []string{
		`{"obis":"01-00:01.08.00*ff","value":1234567,"unit":"Wh"}`,
		`{"obis":"01-00:10.07.00*ff","value":100,"unit":"Wh"}`,
		`{"obis":"01-00:10.07.00*ff","value":null,"unit":"W"}`,
		`{"obis":"01-00:38.07.00*ff","value":100,"unit":"W"}`,
	} {
		if _, err := decodeReading(strings.NewReader(payload(regs))); !errors.Is(err, errNoPower) {
			t.Fatalf("accepted missing power: %v", err)
		}
	}
}

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestHTTPPoll(t *testing.T) {
	client := &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.URL.Path != "/v1/reading" || r.Header.Get("Accept") != "application/json" {
			t.Errorf("unexpected request: %v", r)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(payload(`{"obis":"01-00:10.07.00*ff","value":456,"unit":"W"}`)))}, nil
	})}
	r, err := poll(context.Background(), client, "http://192.168.1.12/v1/reading")
	if err != nil || r.PowerW == nil || *r.PowerW != 456 {
		t.Fatalf("poll: %+v, %v", r, err)
	}
}

func TestHistoryExactly72ColumnsAndAverage(t *testing.T) {
	now := time.Date(2026, 12, 26, 17, 0, 45, 0, time.UTC)
	start := windowStart(now)
	var h history
	for i := 0; i < columns; i++ {
		at := start.Add(time.Duration(i) * bucket)
		if !h.record(at, float64(i), now) {
			t.Fatal("missing sample")
		}
		if h.record(at, 100000, now) {
			t.Fatal("duplicate timestamp accepted")
		}
		h.record(at.Add(10*time.Second), float64(i+2), now)
	}
	graph := h.chart(now)
	if len(graph.Points) != 72 || graph.BucketSeconds != 1200 ||
		!graph.StartAt.Equal(start) || !start.Add(24*time.Hour).Equal(now.Truncate(time.Minute).Add(time.Minute)) {
		t.Fatalf("bad window: %+v", graph)
	}
	for i, p := range graph.Points {
		if p == nil || *p != float64(i+1) {
			t.Fatalf("wrong mean in column %d: %v", i, p)
		}
	}
	shifted := h.chart(now.Add(bucket))
	if shifted.Points[71] != nil || shifted.Points[0] == nil || *shifted.Points[0] != 2 {
		t.Fatal("history did not shift with time")
	}
}

func TestHistoryGapsAndExport(t *testing.T) {
	now := time.Date(2026, 12, 26, 17, 0, 0, 0, time.UTC)
	var h history
	h.record(now.Add(-time.Hour), 0, now)
	h.record(now, -200, now)
	p := h.chart(now).Points
	if p[71] == nil || *p[71] != 0 || p[70] != nil || p[68] == nil || *p[68] != 0 {
		t.Fatal("zero, export and missing data must be distinct")
	}
	if h.chart(now.Add(25 * time.Hour)).Points[0] != nil {
		t.Fatal("expired measurement")
	}
}

func TestCacheAndFreshness(t *testing.T) {
	cfg := Config{IP: "192.168.1.12", Interval: time.Minute}
	now := time.Date(2026, 12, 26, 17, 0, 0, 0, time.UTC)
	m := NewMonitor(cfg)
	w := 1234.0
	r := reading{At: now, Meter: "TEST", PowerW: &w}
	if !m.record(r, now) || m.record(r, now.Add(time.Minute)) {
		t.Fatal("duplicate history")
	}
	if live := m.snapshot(now); live.State != "online" || live.PowerW == nil || *live.PowerW != w {
		t.Fatal("live reading missing")
	}
	if stale := m.snapshot(now.Add(4 * time.Minute)); stale.State != "stale" || stale.PowerW != nil {
		t.Fatal("stale reading presented as live")
	}
	path := filepath.Join(t.TempDir(), CacheFile)
	if err := m.save(path); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("cache not private")
	}
	restored := NewMonitor(cfg)
	if err := restored.load(path, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	s := restored.snapshot(now.Add(time.Minute))
	if s.PowerW != nil || s.History.Points[71] == nil || *s.History.Points[71] != w {
		t.Fatal("incorrect cache restore")
	}
	if restored.record(r, now.Add(time.Minute)) {
		t.Fatal("cached duplicate accepted")
	}
	r.Meter = "OTHER"
	r.At = now.Add(time.Minute)
	r.PowerW = &[]float64{567}[0]
	if !restored.record(r, r.At) || len(restored.history.Samples) != 1 || math.Abs(restored.history.Samples[0].SumW-567) > 0.01 {
		t.Fatal("mixed meters")
	}
	rr := httptest.NewRecorder()
	restored.ServeHTTP(rr, httptest.NewRequest("GET", "/api/v1/electricity", nil))
	var raw map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &raw); err != nil || raw["configured"] != true || raw["total_kwh"] != nil || raw["month_kwh"] != nil {
		t.Fatal("incorrect response")
	}
	if strings.Contains(rr.Body.String(), "OTHER") {
		t.Fatal("meter number leaked")
	}
	if err := NewMonitor(Config{IP: "192.168.1.13", Interval: time.Minute}).load(path, now); err == nil {
		t.Fatal("accepted different device cache")
	}
}

func TestHTTPPollRejectsInvalidResponse(t *testing.T) {
	valid := payload(`{"obis":"01-00:10.07.00*ff","value":456,"unit":"W"}`)
	for _, body := range []string{
		valid + strings.Repeat(" ", 64*1024),
		valid + "{}",
	} {
		client := &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
		})}
		if _, err := poll(context.Background(), client, "http://192.168.1.12/v1/reading"); err == nil {
			t.Fatal("accepted invalid IOmeter response")
		}
	}
}
