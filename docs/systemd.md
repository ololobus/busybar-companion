# Running as a systemd user service

The [example unit](../examples/systemd/busybar-companion.service) runs the
companion under your normal Linux account, using its existing configuration
and history files in `~/.busybar-companion/`. No root privileges are required
by the server process.

## 1. Prepare the binary and configuration

The example assumes the executable is at `~/busybar-companion`. Make sure it
is executable:

```sh
chmod +x "$HOME/busybar-companion"
```

If you installed it somewhere else, adjust `ExecStart` in the unit.
Keep your existing `~/.busybar-companion/busy.conf`; it should be a private
regular file with mode 0600, in a directory with mode 0700.

## 2. Bambu Lab access code (optional)

The simplest option is to keep `bambu-access-code` in the existing private
`busy.conf`. The service will use it without additional setup.

If you prefer an environment variable, leave `bambu-access-code =` empty in
`busy.conf` and create a private environment file:

```sh
install -d -m 700 "$HOME/.busybar-companion"
(umask 077; touch "$HOME/.busybar-companion/.env")
chmod 600 "$HOME/.busybar-companion/.env"
nano "$HOME/.busybar-companion/.env"
```

Add your actual LAN access code in that file:

```ini
BAMBU_ACCESS_CODE=your-lan-access-code
```

The unit reads this file via `EnvironmentFile` on each start. The leading
`-` makes it optional. A nonempty access code in `busy.conf` takes precedence
over the environment variable. The printer IP, serial and certificate
fingerprint still belong in `busy.conf`.

Do not put the real code in the service unit, command line or repository.
Environment variables are not a dedicated secret-storage mechanism; the
private configuration file is preferable if you do not specifically need
an environment variable. See [systemd.exec(5)](https://www.freedesktop.org/software/systemd/man/latest/systemd.exec.html).

## 3. Install and start at boot

Stop any manually running companion process first to avoid two instances
using the same port and history files.

On the Linux server, as the user that owns the binary and configuration,
run the following from the project checkout:

```sh
install -Dm 644 examples/systemd/busybar-companion.service \
  "${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user/busybar-companion.service"

sudo loginctl enable-linger "$(id -un)"
systemctl --user daemon-reload
systemctl --user enable --now busybar-companion.service
```

If you copied just the example service file to the server, use its local
path instead of `examples/systemd/busybar-companion.service` above.
Lingering starts the user service manager at boot and keeps it running
after logout, so no interactive login is necessary. It is not necessary to
run the companion as root. See [loginctl(1)](https://www.freedesktop.org/software/systemd/man/latest/loginctl.html).

The service restarts after failures, including when the default route is not
available yet at boot. It allows up to 30 seconds for graceful shutdown and
history saving.

## 4. Check, update and stop

```sh
systemctl --user status busybar-companion.service
journalctl --user -u busybar-companion.service -f
```

Check the API using the port in your configuration (8080 by default):

```sh
curl -fsS http://127.0.0.1:8080/api/v1/latency
```

After replacing the binary or editing the configuration or environment file:

```sh
systemctl --user restart busybar-companion.service
```

After editing the service unit itself, run `systemctl --user daemon-reload`
before restarting it. To stop the service and disable its autostart:

```sh
systemctl --user disable --now busybar-companion.service
```

See [ICMP troubleshooting](configuration.md#troubleshooting-icmp) if the
service cannot open a ping socket. Do not expose its unauthenticated API to
the public Internet.
