// Package bambu consumes local Bambu Lab MQTT telemetry without controlling the printer.
package bambu

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	staleAfter = 2 * time.Minute
	// P2S reports user-cancelled jobs as FAILED, sometimes retaining this
	// cancellation code until the next print. It is not a hardware fault.
	userCancelled = 0x0300400C
	// This exact P2S HMS entry has independently been observed during
	// normal operation, without an alarm on the printer. Keep it in the API
	// as an informational notice rather than perpetually masking activity.
	p2sInformationalNotice = "05000200-0003000A"
)

type Drying struct {
	AMSID            string `json:"ams_id"`
	RemainingMinutes int    `json:"remaining_minutes"`
	Filament         string `json:"filament,omitempty"`
}

// AMSStatus describes the current environment inside one identified AMS.
// Missing or invalid readings remain nil rather than becoming false zeroes.
type AMSStatus struct {
	ID              string   `json:"id"`
	TemperatureC    *float64 `json:"temperature_c,omitempty"`
	HumidityPercent *float64 `json:"humidity_percent,omitempty"`
	HumidityLevel   *int     `json:"humidity_level,omitempty"`
}

// Status contains only normalized telemetry, never MQTT credentials or raw reports.
type Status struct {
	Configured       bool        `json:"configured"`
	Connected        bool        `json:"connected"`
	State            string      `json:"state"`
	GCodeState       string      `json:"gcode_state,omitempty"`
	PrintError       *uint32     `json:"print_error,omitempty"`
	UpdatedAt        *time.Time  `json:"updated_at,omitempty"`
	Model            string      `json:"model,omitempty"`
	Progress         *int        `json:"progress,omitempty"`
	RemainingMinutes *int        `json:"remaining_minutes,omitempty"`
	Filament         string      `json:"filament,omitempty"`
	AMS              []AMSStatus `json:"ams,omitempty"`
	Drying           []Drying    `json:"drying,omitempty"`
	ErrorCode        string      `json:"error_code,omitempty"`
	HMSCount         int         `json:"hms_count,omitempty"`
	HMSCodes         []string    `json:"hms_codes,omitempty"`
	HMSNotices       []string    `json:"hms_notices,omitempty"`
}

type object = map[string]any

type Monitor struct {
	configured bool
	mu         sync.RWMutex
	connected  bool
	updated    time.Time
	report     object
}

func NewMonitor(configured bool) *Monitor {
	return &Monitor{configured: configured}
}

func (m *Monitor) setConnected(connected bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.connected = connected
	// A new MQTT session must not inherit stale fields from the former session.
	m.report = nil
	m.updated = time.Time{}
}

func (m *Monitor) accept(payload []byte, now time.Time) {
	var envelope object
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return
	}
	p := asObject(envelope["print"])
	if cmd := str(p["command"]); (cmd != "" && cmd != "push_status") || len(p) == 0 {
		return
	}
	// Ignore acknowledgements containing no telemetry.
	useful := false
	for _, key := range []string{"gcode_state", "mc_percent", "mc_remaining_time", "subtask_name", "ams", "print_error", "hms", "nozzle_temper", "bed_temper", "wifi_signal", "layer_num", "vt_tray"} {
		if _, ok := p[key]; ok {
			useful = true
			break
		}
	}
	if !useful {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.connected {
		return
	}
	if m.report == nil {
		m.report = object{}
	}
	oldState := str(m.report["gcode_state"])
	newState := str(p["gcode_state"])
	oldTask, newTask := str(m.report["subtask_id"]), str(p["subtask_id"])
	if (newState != "" && active(newState) && !active(oldState)) ||
		(oldTask != "" && newTask != "" && oldTask != newTask) {
		for _, k := range []string{"subtask_name", "gcode_file", "mc_percent", "mc_remaining_time", "print_error"} {
			delete(m.report, k)
		}
	}
	merge(m.report, p)
	m.updated = now
}

// Reports may be incremental. Merge objects recursively; arrays (including
// tray inventory and HMS errors) are snapshots and must replace old arrays.
func merge(dst, src object) {
	for k, v := range src {
		if incoming, ok := v.(object); ok {
			old := asObject(dst[k])
			if old == nil {
				old = object{}
				dst[k] = old
			}
			merge(old, incoming)
		} else {
			dst[k] = v
		}
	}
}

func asObject(v any) object { o, _ := v.(object); return o }
func array(v any) []any     { a, _ := v.([]any); return a }

func str(v any) string {
	switch v := v.(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return ""
}

func number(v any, min, max int) *int {
	i, err := strconv.Atoi(str(v))
	if err != nil || i < min || i > max {
		return nil
	}
	return &i
}

func decimal(v any, min, max float64) *float64 {
	n, err := strconv.ParseFloat(str(v), 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || n < min || n > max {
		return nil
	}
	return &n
}

func active(state string) bool {
	switch state {
	case "RUNNING", "PREPARE", "PAUSE", "SLICING", "INIT":
		return true
	}
	return false
}

func (m *Monitor) snapshot(now time.Time) Status {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s := Status{Configured: m.configured, Connected: m.connected, State: "unconfigured"}
	if !m.configured {
		return s
	}
	s.State = "offline"
	if !m.connected {
		return s
	}
	s.State = "waiting"
	if m.updated.IsZero() {
		return s
	}
	t := m.updated.UTC()
	s.UpdatedAt = &t
	if now.Sub(m.updated) > staleAfter {
		s.State = "stale"
		return s
	}
	p := m.report
	rawState := str(p["gcode_state"])
	s.GCodeState = rawState
	if code, err := strconv.ParseUint(str(p["print_error"]), 10, 32); err == nil {
		rawCode := uint32(code)
		s.PrintError = &rawCode
		if code != 0 && !(rawState == "FAILED" && code == userCancelled) {
			s.ErrorCode = fmt.Sprintf("%08X", code)
		}
	}
	switch rawState {
	case "IDLE":
		s.State = "idle"
	case "RUNNING":
		s.State = "printing"
	case "PREPARE", "SLICING", "INIT":
		s.State = "preparing"
	case "PAUSE":
		s.State = "paused"
	case "FINISH":
		s.State = "finished"
	case "FAILED":
		// FAILED describes the last print job, not necessarily a current
		// printer fault. When no actual print error is reported (or the job
		// was explicitly cancelled), the printer is available for other
		// activities such as AMS drying. Preserve the raw status above.
		if s.ErrorCode == "" {
			s.State = "idle"
		} else {
			s.State = "failed"
		}
	default:
		s.State = "unknown"
	}
	ams := asObject(p["ams"])
	units := array(ams["ams"])
	for _, unit := range units {
		u := asObject(unit)
		id := str(u["id"])
		if number(id, 0, 255) == nil {
			continue
		}
		s.AMS = append(s.AMS, AMSStatus{
			ID:           id,
			TemperatureC: decimal(u["temp"], -40, 100),
			// humidity_raw is relative humidity; humidity is only Bambu's
			// five-level dryness indicator, never a percentage.
			HumidityPercent: decimal(u["humidity_raw"], 0, 100),
			HumidityLevel:   number(u["humidity"], 1, 5),
		})
		// AMS 2 Pro reports remaining minutes here, with the selected
		// material in dry_setting (not the currently loaded print tray).
		if remaining := number(u["dry_time"], 1, 7*24*60); remaining != nil {
			s.Drying = append(s.Drying, Drying{
				AMSID: id, RemainingMinutes: *remaining,
				Filament: str(asObject(u["dry_setting"])["dry_filament"]),
			})
		}
	}
	// Stable visual order independent of the order in MQTT reports.
	sort.Slice(s.AMS, func(i, j int) bool {
		a, _ := strconv.Atoi(s.AMS[i].ID)
		b, _ := strconv.Atoi(s.AMS[j].ID)
		return a < b
	})
	sort.Slice(s.Drying, func(i, j int) bool {
		a, _ := strconv.Atoi(s.Drying[i].AMSID)
		b, _ := strconv.Atoi(s.Drying[j].AMSID)
		return a < b
	})
	if (s.State == "idle" || s.State == "finished" || s.State == "unknown") && len(s.Drying) > 0 {
		s.State = "drying"
	}
	if active(rawState) || s.State == "finished" || s.State == "failed" {
		s.Model = str(p["subtask_name"])
		if s.Model == "" {
			if file := str(p["gcode_file"]); file != "" {
				s.Model = path.Base(file)
			}
		}
		s.Progress = number(p["mc_percent"], 0, 100)
		if active(rawState) {
			s.RemainingMinutes = number(p["mc_remaining_time"], 0, 365*24*60)
			s.Filament = activeFilament(p, ams, units)
		}
	}
	hms := array(p["hms"])
	for _, item := range hms {
		h := asObject(item)
		attr, aerr := strconv.ParseUint(str(h["attr"]), 10, 32)
		code, cerr := strconv.ParseUint(str(h["code"]), 10, 32)
		if aerr == nil && cerr == nil {
			hmsCode := fmt.Sprintf("%08X-%08X", attr, code)
			if hmsCode == p2sInformationalNotice {
				s.HMSNotices = append(s.HMSNotices, hmsCode)
				continue
			}
			s.HMSCodes = append(s.HMSCodes, hmsCode)
		}
		// Unknown and malformed HMS entries still count as warnings.
		s.HMSCount++
	}
	return s
}

// P2S tray_now can be local to an AMS; prefer its observed active-tray
// state (27). Only use tray_now as a fallback for a single regular AMS.
func activeFilament(p, ams object, units []any) string {
	if str(ams["tray_now"]) == "254" {
		return str(asObject(p["vt_tray"])["tray_type"])
	}
	var selected string
	count := 0
	for _, item := range units {
		for _, tray := range array(asObject(item)["tray"]) {
			t := asObject(tray)
			if str(t["state"]) == "27" {
				selected = str(t["tray_type"])
				count++
			}
		}
	}
	if count == 1 {
		return selected
	}
	if count != 0 || len(units) != 1 {
		return ""
	}
	u := asObject(units[0])
	if str(u["id"]) != "0" {
		return ""
	}
	id := str(ams["tray_now"])
	if id == "" || id == "255" {
		return ""
	}
	for _, tray := range array(u["tray"]) {
		t := asObject(tray)
		if str(t["id"]) == id {
			return str(t["tray_type"])
		}
	}
	return ""
}

func (m *Monitor) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(m.snapshot(time.Now()))
}
