# Configuration

On first launch the server creates `~/.busybar-companion/busy.conf`.
Edit it and restart the server:

```ini
listen = :8080
router =
internet = 1.1.1.1
interval = 1s
timeout = 2s

bambu-ip =
bambu-serial =
bambu-access-code =
bambu-cert-sha256 =

iometer-ip =
iometer-interval = 1m
```

Omitted keys use defaults. An empty router selects the Linux IPv4 default gateway.
Use one server instance per home directory. The timeout must be shorter than
three measurement intervals. Existing CLI options can override the file;
`BAMBU_ACCESS_CODE` is supported when the configured access code is empty.

To run the companion automatically at system startup, see the
[systemd service setup](systemd.md), including the optional environment file
for the printer access code.

## Bambu Lab (optional)

Supports P2S and up to two AMS 2 Pro units. Local MQTT telemetry is
community-documented and may change with firmware.

1. Find the printer's private IPv4 address, serial number and LAN access code.
2. On the trusted LAN, verify the printer's identity and obtain the SHA-256
   fingerprint of its MQTT leaf certificate:

   ```sh
   PRINTER_IP=192.168.1.42 # replace with your printer's IP
   openssl s_client -connect "$PRINTER_IP:8883" </dev/null 2>/dev/null \
     | openssl x509 -noout -fingerprint -sha256
   ```

3. Set `bambu-ip`, `bambu-serial`, `bambu-access-code` and
   `bambu-cert-sha256` (the fingerprint after the equals sign).
4. Restart the server. Leave all four fields blank to disable printer monitoring.

The connection pins the exact certificate; verify a changed certificate manually.
The only MQTT command is a full status request (`pushall`); no printer controls
are exposed. Try the current printer network mode before enabling Developer Mode.
Drying is inferred from the AMS remaining time, which may also indicate a scheduled
cycle on some firmware.

See [OpenBambuAPI](https://github.com/Doridian/OpenBambuAPI/blob/main/mqtt.md)
and [ha-bambulab](https://github.com/greghesp/ha-bambulab).

## IOmeter (optional)

1. Enable the local API in the IOmeter app (Settings → Device settings).
2. Set `iometer-ip` to the Bridge's private IPv4 address.
3. Match `iometer-interval` to its reading interval (10s–15m; default 1m).
4. Restart the server. The electricity screen appears automatically.

Check the device directly with `curl -fsS --max-time 10 http://192.168.1.30/v1/reading`
(replace the IP). The meter must report timestamped active power in watts.
The local API cannot backfill history. See the [IOmeter LAN API](https://iometer.de/pages/integration-guide-lan).

## Local files and privacy

The directory is private (0700), the configuration and history files are private
(0600). Never commit or share the directory:

| File | Contents |
| --- | --- |
| `busy.conf` | Settings, printer credentials |
| `history.json` | Network targets and recent RTT/loss history; saved every 30s |
| `electricity.json` | Power history and meter identity; saved every 5m |

History is restored after restart and saved on graceful shutdown. A sudden stop
can lose recent samples. Printer telemetry is not written to disk.

The companion API is read-only but unauthenticated and unencrypted. It exposes
network measurements, printer job names and electricity usage to clients on the
LAN. Do not expose port 8080 to the Internet. Bind to a specific LAN address or
restrict access with a firewall. Network probes target `1.1.1.1` by default;
there is no analytics or cloud account integration.

## Troubleshooting ICMP

The server runs without root or CAP_NET_RAW on Linux using datagram ICMP sockets.
If it reports a permission error, check:

```sh
sysctl net.ipv4.ping_group_range
id -G
```

At least one group of the service user must be inside the permitted range.
Configure it through your usual system administration process; see the
[Linux kernel documentation](https://docs.kernel.org/networking/ip-sysctl.html#ping-group-range-2-integers).

If auto-detection selects the wrong gateway (VPN or multiple networks), set
`router` explicitly. Run the server as the same unprivileged user on each restart.
