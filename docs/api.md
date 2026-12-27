# HTTP API

All endpoints return JSON via GET. They are read-only and intended for the local LAN.

| Endpoint | Data |
| --- | --- |
| `/api/v1/latency` | Current router/internet RTT, 12-minute history and packet loss |
| `/api/v1/printer` | Normalized Bambu printer and AMS telemetry |
| `/api/v1/electricity` | Current active power and 24-hour history |

```sh
curl http://localhost:8080/api/v1/latency
curl http://localhost:8080/api/v1/printer
curl http://localhost:8080/api/v1/electricity
```

## Network

`router_ms` and `internet_ms` are RTTs in milliseconds (null on failure);
`measured_at` is the latest probe pair's completion time. Internet RTT includes
the local network. The server sends both probes in parallel every second by default.

`internet_history` contains `start_at`, `bucket_seconds` (10) and 72 `points`
(oldest first). Each non-null point contains:

- `ms`: maximum successful RTT, or null.
- `probes`, `lost`: completed and unsuccessful ICMP attempts.
- `timeout`: true if at least one attempt failed.

`internet_loss.last_minute` and `internet_loss.window` contain weighted
probe counts for the last minute and all displayed buckets. Missing samples
are not failures. ICMP rate limiting can produce apparent packet loss even
when application traffic works.

## Printer

`configured`, `connected`, `state` and `updated_at` describe connectivity.
Optional fields include `model`, `progress`, `remaining_minutes`, `filament`,
`ams`, `drying`, `error_code`, `hms_count`, `hms_codes` and `hms_notices`.

Available live states: idle, preparing, printing, paused, finished, failed,
drying, unknown. Other states: unconfigured, offline, waiting, stale.

Each AMS entry has an `id`, optional `temperature_c`, `humidity_percent`
and `humidity_level`. Drying entries identify the same unit via `ams_id`.
Humidity levels (1–5) are not relative humidity percentages.

Incremental MQTT reports are merged; arrays replace previous snapshots.
The server requests full status on connection and every five minutes and marks
telemetry stale after two minutes without a report. Retained FAILED states
without an active print error (including cancellation code 0300400C) are
normalized to idle or drying; the original `gcode_state` and `print_error`
remain available. MQTT credentials and raw reports are never returned.

## Electricity

`configured`, `state`, `updated_at` and `power_w` describe the latest reading.
The current value is signed net power in watts, or null when unavailable.

`history` contains `start_at`, `bucket_seconds` (1200) and 72 `points`.
Each column averages distinct grid-import power samples over 20 minutes.
Export contributes zero to the graph; missing samples are null. The window
advances every minute. This is sampled power, not billing-grade energy data.
The meter number and accumulated energy registers are not returned.

## Display scales

The 72×16-pixel overview has three columns (24, 23 and 19 pixels) with
three-pixel gaps. Internet RTT sits above a mini chart, 12-minute packet loss
sits above current power, and the device's local time sits above printer status.
The mini chart shows the latest 24 ten-second latency buckets (four minutes),
using the same color thresholds but an independent vertical scale based only
on the visible buckets (minimum upper bound 50ms). The cloud icon is green at up to
50ms, orange above 50ms and up to 100ms, and red above 100ms or on failure.
RTT and power are rounded further when needed to fit the smaller cells.
Printer status uses short labels (e.g. `IDLE`, `PAUSE`, `ERROR`). During printing
or drying, the remaining time is shown as `HH:MM` (blue or yellow,
respectively), capped at `99:59`. With multiple drying AMS units, the longest
remaining duration is shown. Errors and warnings take precedence; printer
status changes never switch the selected screen.
The overview uses the same three API endpoints as the detailed screens.

| Graph | Scale | Color |
| --- | --- | --- |
| Latency | Dynamic, minimum upper bound 50ms | Green ≤50ms, yellow ≤100ms, red above 100ms; failures are full-height red |
| Packet loss | 0–100% | Green at zero, yellow below 20%, red from 20% |
| Electricity | Dynamic, minimum upper bound 500W | Blue |

The detailed graphs use 72 one-pixel columns, with the newest data on the right.
A black gap indicates missing data; measured zero is a one-pixel baseline.
