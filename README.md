<p align="center">
  <img src="examples/preview-overview.png" alt="BUSY Bar Companion overview screen" width="768">
</p>

# BUSY Bar Companion

Local network, printer and electricity monitoring for [BUSY Bar](https://busy.app/bar).

A native JavaScript app and a lightweight Go server for Linux. No cloud account,
database or third-party runtime dependencies.

## Screens

**Overview** (default screen)

Internet RTT with a four-minute mini chart, 12-minute packet loss, current
power, local time and printer status on a single screen. The cloud icon changes
from green to orange to red as internet latency increases. The mini chart shows
the latest 24 ten-second buckets from the detailed latency chart, with a scale
calculated only from those four minutes. Readings are compact; the detailed
screens retain their original precision. While printing or drying, the remaining
time is shown below the clock in blue or yellow, respectively.

| Network latency | Packet loss |
| :---: | :---: |
| ![Router and internet latency](examples/preview-latency.png) | ![ICMP packet loss](examples/preview-packet-loss.png) |
| Router and internet RTT · 12-minute history | Last minute and 12-minute loss |
| **Bambu Lab** | **Electricity** |
| ![Printer and AMS status](examples/preview-bambu.png) | ![Electricity monitor](examples/preview-iometer.png) |
| Print progress, AMS status and drying | Current power, clock and 24-hour history |

Switch screens with Start/Stop, OK or the encoder; Back exits. Printer state
changes do not switch screens automatically. The detailed electricity
screen appears when configured; its overview cell stays visible even when
the integration is not configured.

## Quick start

Prebuilt Linux binaries and the BUSY Bar app package are available on the
[GitHub Releases](https://github.com/ololobus/busybar-companion/releases) page.
Download the binary for your architecture (`amd64`, `arm64` or `armv7`),
make it executable with `chmod +x` and run it. The release also includes
`app.busybarcompanion.monitor.tgz` for direct installation on BUSY Bar
and `SHA256SUMS` to verify the downloads.

### 1. Build and run the server

Requirements: Linux at runtime, Go 1.22+ to build, and a BUSY Bar with JS app support.

```sh
make build
./dist/busybar-companion
```

On macOS, cross-compile for the target Linux host first:

```sh
GOARCH=amd64 make build         # x86-64
GOARCH=arm64 make build         # 64-bit ARM / Raspberry Pi
GOARCH=arm GOARM=7 make build   # 32-bit ARM / Raspberry Pi
```

Copy the resulting binary to the Linux host and run it without root. It listens
on port 8080 and automatically discovers the default IPv4 gateway. The first
launch creates `~/.busybar-companion/busy.conf`.

For automatic startup on Linux, see [running as a systemd user service](docs/systemd.md).

### 2. Install the BUSY Bar app

```sh
make app
```

1. Connect BUSY Bar via USB and open [10.0.4.20](http://10.0.4.20).
2. In Apps, add and install `dist/app.busybarcompanion.monitor.tgz`.
3. Set the **Server URL** to your Linux host, e.g. `http://192.168.1.10:8080`.
4. Connect BUSY Bar to the same LAN and launch **Companion**.

The app refreshes every five seconds. Restart it after changing the URL.
If upgrading from a pre-public build, install the new package, re-enter the URL
and remove the old app (the application ID has changed).

### 3. Optional integrations

- **Bambu Lab:** local MQTT over TLS with certificate pinning. P2S and AMS 2 Pro
  telemetry, with no printer control commands.
- **IOmeter:** active power from the Bridge's local HTTP API.

See [configuration](docs/configuration.md) for setup, ICMP permissions and
persistent history, and [HTTP API](docs/api.md) for endpoint details.

> **Local network only.** The server's read-only API has no authentication or
> TLS. Do not expose it to the Internet. Configuration and history files may
> contain sensitive information; keep them private.

## Development

```sh
mise install             # Optional: install the pinned Go and Node.js versions
mise exec -- make test vet
mise exec -- make build app
mise exec -- make release    # All Linux binaries, app package and SHA-256 checksums
```

Or run the make targets directly with Go, Node.js 24+, make and tar installed.
The Go tests include a Linux ICMP loopback test; JS tests mock the device API.
No npm install is required.

```text
cmd/busybar-companion/  Linux HTTP server
internal/               Configuration, latency, printer and electricity modules
busybar/                Device app, icons and JS tests
examples/               Device screenshots and systemd service example
docs/                   Configuration and API reference
```

See the [BUSY Bar developer documentation](https://developer.busy.app/javascript-applications.html)
for the JS app format and [device installation guide](https://docs.busy.app/bar/apps-and-integrations/manage-apps).

### Releases

GitHub Actions runs tests, race detection, vet and builds for all supported
Linux architectures on every push and pull request. Go tests also run on the
minimum supported version from `go.mod`. To build the complete release locally,
run `make release`; the files are written to `dist/release/`.

To publish a release, update the version in
`busybar/app.busybarcompanion.monitor/appmeta/manifest.json`, commit the change,
then create and push a matching version tag (for example, `v0.12.4`):

```sh
git tag -a v0.12.4 -m "v0.12.4"
git push origin v0.12.4
```

After all checks pass, the workflow creates a GitHub Release with the three
static Linux binaries, BUSY Bar app package and checksums, using GitHub-generated
release notes supplemented by the commit list since the previous version tag.
No personal access token is required.

## License

[MIT](LICENSE) for the companion software. Independent project, not affiliated
with BUSY Bar, Bambu Lab or IOmeter.

Device previews combine captured app screens with the BUSY Bar web interface's
device illustration. The manufacturer illustration is excluded from the software
license; see [image credits](examples/README.md).
