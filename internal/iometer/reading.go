// Package iometer reads the IOmeter Bridge's local, read-only HTTP API.
package iometer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"
)

type Config struct {
	IP       string
	Interval time.Duration
}

func (c Config) Enabled() bool { return c.IP != "" }

func (c Config) Validate() error {
	if !c.Enabled() {
		return nil
	}
	ip, err := netip.ParseAddr(c.IP)
	if err != nil || !ip.Is4() || !ip.IsPrivate() {
		return errors.New("iometer-ip must be a private IPv4 address")
	}
	if c.Interval < 10*time.Second || c.Interval > 15*time.Minute {
		return errors.New("iometer-interval must be between 10s and 15m")
	}
	return nil
}

type reading struct {
	At     time.Time
	Meter  string
	PowerW *float64
}

var errNoPower = errors.New("no timestamped active power reading")

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// /v1/reading includes the source timestamp, unlike the simple /v1/json
// endpoint. Repeated polls must never manufacture new historical samples.
func decodeReading(r io.Reader) (reading, error) {
	var response struct {
		Meter struct {
			Number  string
			Reading struct {
				Time      time.Time
				Registers []struct {
					OBIS  string
					Value *float64
					Unit  string
				}
			}
		}
	}
	decoder := json.NewDecoder(r)
	if err := decoder.Decode(&response); err != nil {
		return reading{}, err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return reading{}, errors.New("unexpected data after IOmeter reading")
	}
	out := reading{At: response.Meter.Reading.Time.UTC(), Meter: response.Meter.Number}
	var phases [3]*float64
	for _, reg := range response.Meter.Reading.Registers {
		if reg.Value == nil || !finite(*reg.Value) {
			continue
		}
		switch strings.ToLower(reg.OBIS) {
		case "01-00:10.07.00*ff":
			if reg.Unit == "W" {
				out.PowerW = reg.Value
			}
		case "01-00:24.07.00*ff":
			if reg.Unit == "W" {
				phases[0] = reg.Value
			}
		case "01-00:38.07.00*ff":
			if reg.Unit == "W" {
				phases[1] = reg.Value
			}
		case "01-00:4c.07.00*ff":
			if reg.Unit == "W" {
				phases[2] = reg.Value
			}
		}
	}
	// Some older meters use L1 for net power. Otherwise only fall back to
	// phase totals if all three are present (never report an isolated L2/L3).
	if out.PowerW == nil && phases[0] != nil {
		if phases[1] == nil && phases[2] == nil {
			out.PowerW = phases[0]
		} else if phases[1] != nil && phases[2] != nil {
			sum := *phases[0] + *phases[1] + *phases[2]
			if finite(sum) {
				out.PowerW = &sum
			}
		}
	}
	if out.At.IsZero() || out.PowerW == nil {
		return reading{}, errNoPower
	}
	return out, nil
}

func newClient() *http.Client {
	return &http.Client{
		Timeout: 15 * time.Second,
		Transport: &http.Transport{
			DialContext:           (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
			DisableKeepAlives:     true,
			ResponseHeaderTimeout: 10 * time.Second,
		},
		// No proxy or redirects: request only the configured LAN device.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func poll(ctx context.Context, client *http.Client, url string) (reading, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return reading{}, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return reading{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return reading{}, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	const maxReadingSize = 64 * 1024
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxReadingSize+1))
	if err != nil {
		return reading{}, err
	}
	if len(data) > maxReadingSize {
		return reading{}, errors.New("IOmeter response exceeds size limit")
	}
	return decodeReading(bytes.NewReader(data))
}
