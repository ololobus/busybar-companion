// Package config loads the companion's local, private configuration.
package config

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"busybar-companion/internal/bambu"
	"busybar-companion/internal/iometer"
)

const (
	Directory = ".busybar-companion"
	Filename  = "busy.conf"
	CacheFile = "history.json"
)

const template = `# BUSY Bar Companion configuration
# One key = value per line. Comments begin with # on their own line.
# Restart the server after changing this file.

listen = :8080
# Leave router empty to auto-detect the default IPv4 gateway.
router =
internet = 1.1.1.1
interval = 1s
timeout = 2s

# Optional Bambu Lab printer. Leave all four fields empty to disable it.
bambu-ip =
bambu-serial =
bambu-access-code =
bambu-cert-sha256 =

# Optional IOmeter Bridge. Match the interval to the device reading frequency.
iometer-ip =
iometer-interval = 1m
`

type Config struct {
	Listen, Router, Internet string
	Interval, Timeout        time.Duration
	Bambu                    bambu.Config
	IOmeter                  iometer.Config
}

func defaults() Config {
	return Config{Listen: ":8080", Internet: "1.1.1.1",
		Interval: time.Second, Timeout: 2 * time.Second, IOmeter: iometer.Config{Interval: time.Minute}}
}

// Load creates the dedicated directory and a template on first use. Both
// remain private because busy.conf may contain the printer's access code.
// Never overwrite a user's existing configuration.
func Load(dir string) (Config, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return Config{}, err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return Config{}, err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return Config{}, fmt.Errorf("%s must be a private directory (chmod 700)", dir)
	}
	path := filepath.Join(dir, Filename)
	if err := createTemplate(path); err != nil {
		return Config{}, err
	}
	info, err = os.Lstat(path)
	if err != nil {
		return Config{}, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return Config{}, fmt.Errorf("%s must be a private regular file (chmod 600)", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return Config{}, err
	}
	defer f.Close()
	c, err := parse(f)
	if err != nil {
		return Config{}, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

func createTemplate(path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = io.WriteString(f, template)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(path)
	}
	return err
}

func parse(r io.Reader) (Config, error) {
	c := defaults()
	seen := map[string]bool{}
	scanner := bufio.NewScanner(r)
	for line := 1; scanner.Scan(); line++ {
		s := strings.TrimSpace(scanner.Text())
		if s == "" || strings.HasPrefix(s, "#") {
			continue
		}
		key, value, ok := strings.Cut(s, "=")
		if !ok {
			return Config{}, fmt.Errorf("line %d: expected key = value", line)
		}
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if seen[key] {
			return Config{}, fmt.Errorf("line %d: duplicate configuration key", line)
		}
		seen[key] = true
		switch key {
		case "listen":
			c.Listen = value
		case "router":
			c.Router = value
		case "internet":
			c.Internet = value
		case "interval", "timeout", "iometer-interval":
			d, err := time.ParseDuration(value)
			if err != nil {
				return Config{}, fmt.Errorf("line %d: invalid duration for %s", line, key)
			}
			if key == "interval" {
				c.Interval = d
			} else if key == "iometer-interval" {
				c.IOmeter.Interval = d
			} else {
				c.Timeout = d
			}
		case "iometer-ip":
			c.IOmeter.IP = value
		case "bambu-ip":
			c.Bambu.IP = value
		case "bambu-serial":
			c.Bambu.Serial = value
		case "bambu-access-code":
			c.Bambu.AccessCode = value
		case "bambu-cert-sha256":
			c.Bambu.CertSHA256 = value
		default:
			// Don't quote file contents in errors; a mistyped line may be a secret.
			return Config{}, fmt.Errorf("line %d: unknown configuration key", line)
		}
	}
	return c, scanner.Err()
}
