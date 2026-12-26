package bambu

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"
)

func TestStateAndPartialReports(t *testing.T) {
	now := time.Now()
	m := NewMonitor(true)
	if s := m.snapshot(now); s.State != "offline" || s.Connected {
		t.Fatal(s)
	}
	m.setConnected(true)
	if s := m.snapshot(now); s.State != "waiting" || !s.Connected {
		t.Fatal(s)
	}
	m.accept([]byte(`{"print":{"command":"push_status","gcode_state":"IDLE","subtask_name":"old job","mc_percent":100}}`), now)
	if s := m.snapshot(now); s.State != "idle" || s.Model != "" || s.Progress != nil {
		t.Fatal(s)
	}
	m.accept([]byte(`{"print":{"command":"push_status","gcode_state":"PREPARE"}}`), now)
	if s := m.snapshot(now); s.State != "preparing" || s.Model != "" || s.Progress != nil {
		t.Fatal(s)
	}
	m.accept([]byte(`{"print":{"command":"push_status","gcode_state":"RUNNING","subtask_name":"Cable clip.3mf","mc_percent":42,"mc_remaining_time":83,"ams":{"tray_now":"2","ams":[{"id":"0","tray":[{"id":"2","tray_type":"PETG","state":27}]}]}}}`), now)
	m.accept([]byte(`{"print":{"command":"push_status","mc_percent":43}}`), now.Add(time.Second))
	s := m.snapshot(now.Add(time.Second))
	if s.State != "printing" || s.Model != "Cable clip.3mf" || s.Progress == nil || *s.Progress != 43 || s.RemainingMinutes == nil || *s.RemainingMinutes != 83 || s.Filament != "PETG" {
		t.Fatal(s)
	}
	m.accept([]byte(`{"print":{"command":"push_status","gcode_state":"PAUSE","print_error":83902465,"hms":[{"attr":1,"code":2}]}}`), now)
	if s := m.snapshot(now); s.State != "paused" || s.ErrorCode == "" || s.HMSCount != 1 {
		t.Fatal(s)
	}
	m.accept([]byte(`{"print":{"command":"push_status","gcode_state":"RUNNING","print_error":0,"hms":[]}}`), now)
	if s := m.snapshot(now); s.State != "printing" || s.ErrorCode != "" || s.HMSCount != 0 {
		t.Fatal(s)
	}
	m.accept([]byte(`{"print":{"command":"push_status","gcode_state":"FINISH"}}`), now)
	if s := m.snapshot(now); s.State != "finished" || s.RemainingMinutes != nil {
		t.Fatal(s)
	}
	m.setConnected(false)
	if s := m.snapshot(now); s.State != "offline" || s.Model != "" || s.UpdatedAt != nil {
		t.Fatal(s)
	}
	m.setConnected(true)
	if s := m.snapshot(now); s.State != "waiting" || s.Model != "" {
		t.Fatal(s)
	}
}

func TestDryingAndFreshness(t *testing.T) {
	now := time.Now()
	m := NewMonitor(true)
	m.setConnected(true)
	m.accept([]byte(`{"print":{"command":"push_status","gcode_state":"FINISH","ams":{"ams":[{"id":"0","temp":"54.7","dry_time":378,"dry_setting":{"dry_filament":"PETG","dry_temperature":55,"dry_duration":12}}]}}}`), now)
	s := m.snapshot(now)
	if s.State != "drying" || len(s.Drying) != 1 || s.Drying[0].RemainingMinutes != 378 || s.Drying[0].Filament != "PETG" {
		t.Fatal(s)
	}
	// Unrelated updates retain drying state until the printer explicitly
	// reports a changed AMS inventory or countdown.
	m.accept([]byte(`{"print":{"command":"push_status","wifi_signal":"-53dBm"}}`), now.Add(time.Second))
	if s := m.snapshot(now.Add(time.Second)); s.State != "drying" {
		t.Fatal(s)
	}
	m.accept([]byte(`{"print":{"command":"push_status","ams":{"ams":[{"id":"0","dry_time":0,"dry_setting":{"dry_filament":"PETG"}}]}}}`), now.Add(2*time.Second))
	if s := m.snapshot(now.Add(2 * time.Second)); s.State != "finished" || len(s.Drying) != 0 {
		t.Fatal(s)
	}
	m.accept([]byte(`{"print":{"command":"get_version","gcode_state":"RUNNING"}}`), now.Add(3*time.Minute))
	m.accept([]byte(`{"print":{"command":"push_status","sequence_id":"1"}}`), now.Add(3*time.Minute))
	if s := m.snapshot(now.Add(3 * time.Minute)); s.State != "stale" || !s.Connected || s.Progress != nil {
		t.Fatal(s)
	}
}

func TestActiveTrayAndExternalSpool(t *testing.T) {
	m := NewMonitor(true)
	m.setConnected(true)
	now := time.Now()
	m.accept([]byte(`{"print":{"gcode_state":"RUNNING","ams":{"tray_now":"1","ams":[{"id":"0","tray":[{"id":"1","tray_type":"PLA","state":11}]},{"id":"1","tray":[{"id":"1","tray_type":"PETG","state":27}]}]}}}`), now)
	if got := m.snapshot(now).Filament; got != "PETG" {
		t.Fatal(got)
	}
	m.accept([]byte(`{"print":{"ams":{"tray_now":"254"},"vt_tray":{"tray_type":"ABS"}}}`), now)
	if got := m.snapshot(now).Filament; got != "ABS" {
		t.Fatal(got)
	}
}

func TestUnconfiguredAPI(t *testing.T) {
	m := NewMonitor(false)
	w := httptest.NewRecorder()
	m.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/printer", nil))
	var s Status
	if err := json.Unmarshal(w.Body.Bytes(), &s); err != nil || s.Configured || s.State != "unconfigured" {
		t.Fatalf("%s: %v", w.Body.String(), err)
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(w.Header())
	}
}

func TestAMSEnvironmentByID(t *testing.T) {
	now := time.Now()
	m := NewMonitor(true)
	m.setConnected(true)
	// P2S may send the AMS list in either order; some fields are strings.
	m.accept([]byte(`{"print":{"gcode_state":"IDLE","ams":{"ams":[{"id":"1","temp":"25.2","humidity_raw":"12","humidity":"4","dry_time":0},{"id":"0","temp":24.5,"humidity_raw":28,"humidity":3,"dry_time":0}]}}}`), now)
	s := m.snapshot(now)
	if s.State != "idle" || len(s.AMS) != 2 || s.AMS[0].ID != "0" || s.AMS[1].ID != "1" {
		t.Fatal(s)
	}
	for i, want := range []struct{ temp, rh float64 }{{24.5, 28}, {25.2, 12}} {
		a := s.AMS[i]
		if a.TemperatureC == nil || *a.TemperatureC != want.temp || a.HumidityPercent == nil || *a.HumidityPercent != want.rh {
			t.Fatalf("AMS %s: %+v", a.ID, a)
		}
	}
	// A partial print-level report must not erase the two AMS readings.
	m.accept([]byte(`{"print":{"ams":{"tray_now":"255"}}}`), now.Add(time.Second))
	if s := m.snapshot(now.Add(time.Second)); len(s.AMS) != 2 {
		t.Fatal(s)
	}
	// The second AMS starts a cycle; keep its actual and not target temperature.
	m.accept([]byte(`{"print":{"ams":{"ams":[{"id":"1","temp":"54.7","humidity_raw":"10","dry_time":"378","dry_setting":{"dry_filament":"PETG","dry_temperature":55}},{"id":"0","temp":24.5,"humidity_raw":28,"dry_time":0}]}}}`), now.Add(2*time.Second))
	s = m.snapshot(now.Add(2 * time.Second))
	if s.State != "drying" || len(s.Drying) != 1 || s.Drying[0].AMSID != "1" || len(s.AMS) != 2 ||
		s.AMS[1].TemperatureC == nil || *s.AMS[1].TemperatureC != 54.7 || s.AMS[1].HumidityPercent == nil || *s.AMS[1].HumidityPercent != 10 {
		t.Fatal(s)
	}
	// Missing or stale data cannot masquerade as fresh readings.
	if s := m.snapshot(now.Add(staleAfter + 3*time.Second)); s.State != "stale" || len(s.AMS) != 0 {
		t.Fatal(s)
	}
	m.setConnected(false)
	if s := m.snapshot(now); len(s.AMS) != 0 {
		t.Fatal(s)
	}
}

func TestAMSEnvironmentMissingAndInvalidValues(t *testing.T) {
	now := time.Now()
	m := NewMonitor(true)
	m.setConnected(true)
	m.accept([]byte(`{"print":{"gcode_state":"IDLE","ams":{"ams":[{"id":"0","temp":"NaN","humidity_raw":255,"humidity":4},{"id":"1","temp":0,"humidity_raw":0,"humidity":0},{"temp":25.1,"humidity_raw":50}]}}}`), now)
	s := m.snapshot(now)
	if len(s.AMS) != 2 || s.AMS[0].TemperatureC != nil || s.AMS[0].HumidityPercent != nil ||
		s.AMS[0].HumidityLevel == nil || *s.AMS[0].HumidityLevel != 4 ||
		s.AMS[1].TemperatureC == nil || *s.AMS[1].TemperatureC != 0 ||
		s.AMS[1].HumidityPercent == nil || *s.AMS[1].HumidityPercent != 0 ||
		s.AMS[1].HumidityLevel != nil {
		t.Fatal(s)
	}
	// An explicit empty inventory removes detached AMS units.
	m.accept([]byte(`{"print":{"ams":{"ams":[]}}}`), now)
	if s := m.snapshot(now); len(s.AMS) != 0 {
		t.Fatal(s)
	}
}

func TestCancelledP2SJobDoesNotMaskDrying(t *testing.T) {
	now := time.Now()
	m := NewMonitor(true)
	m.setConnected(true)
	// A P2S can retain the result of the user's previous stopped print.
	// Reproduce the reported two-AMS case with the exact HMS notice.
	m.accept([]byte(`{"print":{"gcode_state":"FAILED","print_error":0,"subtask_name":"Simple Overhang Test","mc_percent":0,"ams":{"ams":[{"id":"0","temp":22,"humidity_raw":15,"humidity":5,"dry_time":0},{"id":"1","temp":32.7,"humidity_raw":19,"humidity":5,"dry_time":718,"dry_setting":{"dry_filament":"PLA"}}]},"hms":[{"attr":83886592,"code":196618}]}}`), now)
	s := m.snapshot(now)
	if s.State != "drying" || s.GCodeState != "FAILED" || s.PrintError == nil || *s.PrintError != 0 ||
		s.ErrorCode != "" || s.HMSCount != 0 || len(s.HMSCodes) != 0 ||
		len(s.HMSNotices) != 1 || s.HMSNotices[0] != p2sInformationalNotice ||
		len(s.Drying) != 1 || s.Drying[0].AMSID != "1" || s.Drying[0].RemainingMinutes != 718 ||
		len(s.AMS) != 2 || s.AMS[1].TemperatureC == nil || *s.AMS[1].TemperatureC != 32.7 {
		t.Fatalf("cancelled print masked drying: %+v", s)
	}
	// The same terminal state can retain the explicit user-cancellation code.
	m.accept([]byte(`{"print":{"print_error":50348044}}`), now)
	s = m.snapshot(now)
	if s.State != "drying" || s.ErrorCode != "" || s.PrintError == nil || *s.PrintError != userCancelled {
		t.Fatal(s)
	}
	// Once drying stops, show both AMS readings rather than a stale job failure.
	m.accept([]byte(`{"print":{"ams":{"ams":[{"id":"0","temp":22,"humidity_raw":15,"dry_time":0},{"id":"1","temp":25,"humidity_raw":19,"dry_time":0}]}}}`), now)
	s = m.snapshot(now)
	if s.State != "idle" || len(s.Drying) != 0 || len(s.AMS) != 2 || s.GCodeState != "FAILED" || s.Model != "" {
		t.Fatal(s)
	}
	// A genuine new print is not blocked by the old cancellation state.
	m.accept([]byte(`{"print":{"gcode_state":"RUNNING","subtask_name":"New job","mc_percent":1}}`), now)
	s = m.snapshot(now)
	if s.State != "printing" || s.ErrorCode != "" || s.Model != "New job" {
		t.Fatal(s)
	}
}

func TestActualErrorsAndUnknownHMSRemainVisible(t *testing.T) {
	now := time.Now()
	m := NewMonitor(true)
	m.setConnected(true)
	m.accept([]byte(`{"print":{"gcode_state":"FAILED","print_error":83902465,"hms":[{"attr":83886592,"code":196618},{"attr":1,"code":2}]}}`), now)
	s := m.snapshot(now)
	if s.State != "failed" || s.ErrorCode != "05004001" || s.HMSCount != 1 ||
		len(s.HMSCodes) != 1 || s.HMSCodes[0] != "00000001-00000002" || len(s.HMSNotices) != 1 {
		t.Fatalf("genuine error was hidden: %+v", s)
	}
	m.accept([]byte(`{"print":{"print_error":0}}`), now)
	s = m.snapshot(now)
	if s.State != "idle" || s.ErrorCode != "" || s.HMSCount != 1 {
		t.Fatal(s)
	}
}

func TestFailedWithoutPrintErrorIsLastJobState(t *testing.T) {
	now := time.Now()
	m := NewMonitor(true)
	m.setConnected(true)
	m.accept([]byte(`{"print":{"gcode_state":"FAILED","ams":{"ams":[{"id":"1","dry_time":42}]}}}`), now)
	if s := m.snapshot(now); s.State != "drying" || s.PrintError != nil || s.GCodeState != "FAILED" {
		t.Fatal(s)
	}
}
