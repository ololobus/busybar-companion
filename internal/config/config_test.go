package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadCreatesPrivateTemplateAndPreservesEdits(t *testing.T) {
	dir := filepath.Join(t.TempDir(), Directory)
	c, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if c.Listen != ":8080" || c.Router != "" || c.Internet != "1.1.1.1" ||
		c.Interval != time.Second || c.Timeout != 2*time.Second || c.Bambu.Enabled() || c.IOmeter.Enabled() || c.IOmeter.Interval != time.Minute {
		t.Fatal("unexpected defaults")
	}
	path := filepath.Join(dir, Filename)
	for p, want := range map[string]os.FileMode{dir: 0700, path: 0600} {
		info, err := os.Stat(p)
		if err != nil || info.Mode().Perm() != want {
			t.Fatalf("incorrect permissions for %s: %v", p, err)
		}
	}
	edited := "# local config\nlisten = 192.168.1.10:8081\nrouter = 192.168.1.1\ninternet=8.8.8.8\ninterval=2s\ntimeout=3s\nbambu-ip=192.168.1.100\nbambu-serial=ABC123\nbambu-access-code=secret=123#\nbambu-cert-sha256=" + strings.Repeat("a", 64) + "\n"
	if err := os.WriteFile(path, []byte(edited), 0600); err != nil {
		t.Fatal(err)
	}
	c, err = Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if c.Listen != "192.168.1.10:8081" || c.Router != "192.168.1.1" ||
		c.Internet != "8.8.8.8" || c.Interval != 2*time.Second || c.Timeout != 3*time.Second ||
		c.Bambu.IP != "192.168.1.100" || c.Bambu.Serial != "ABC123" ||
		c.Bambu.AccessCode != "secret=123#" || c.Bambu.Validate() != nil {
		t.Fatal("configuration did not load correctly")
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != edited {
		t.Fatal("existing configuration was overwritten")
	}
}

func TestParsePartialConfigurationAndErrors(t *testing.T) {
	c, err := parse(strings.NewReader("# empty lines are allowed\n\ninterval=500ms\niometer-ip=192.168.1.30\niometer-interval=10s\n"))
	if err != nil || c.Interval != 500*time.Millisecond || c.Listen != ":8080" || c.IOmeter.IP != "192.168.1.30" || c.IOmeter.Interval != 10*time.Second || c.IOmeter.Validate() != nil {
		t.Fatal("defaults were not applied")
	}
	for _, bad := range []string{
		"invalid line containing secret",
		"unknown-key=secret",
		"interval secret",
		"interval=secret",
		"listen=:8080\nlisten=:8081",
	} {
		_, err := parse(strings.NewReader(bad))
		if err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatalf("invalid input was accepted or error exposed secret: %v", err)
		}
	}
}

func TestLoadRejectsInsecurePermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), Directory)
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err == nil {
		t.Fatal("accepted public configuration directory")
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, Filename), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err == nil {
		t.Fatal("accepted public configuration file")
	}
}
