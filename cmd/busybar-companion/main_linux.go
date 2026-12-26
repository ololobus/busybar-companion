package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"busybar-companion/internal/bambu"
	"busybar-companion/internal/config"
	"busybar-companion/internal/iometer"
	"busybar-companion/internal/latency"
)

func main() {
	home, err := os.UserHomeDir()
	if err != nil {
		log.Fatalf("locate home directory: %v", err)
	}
	dir := filepath.Join(home, config.Directory)
	cfg, err := config.Load(dir)
	if err != nil {
		log.Fatalf("load configuration: %v", err)
	}

	// Existing command-line flags remain optional overrides to ease migration.
	flag.StringVar(&cfg.Listen, "listen", cfg.Listen, "HTTP listen address")
	flag.StringVar(&cfg.Router, "router", cfg.Router, "Router IPv4 address (default: auto-detect gateway)")
	flag.StringVar(&cfg.Internet, "internet", cfg.Internet, "Public IPv4 address to ping")
	flag.DurationVar(&cfg.Interval, "interval", cfg.Interval, "Measurement interval")
	flag.DurationVar(&cfg.Timeout, "timeout", cfg.Timeout, "ICMP timeout")
	flag.StringVar(&cfg.Bambu.IP, "bambu-ip", cfg.Bambu.IP, "Bambu Lab printer LAN IPv4 address")
	flag.Func("bambu-serial", "Bambu Lab printer serial number", func(value string) error {
		cfg.Bambu.Serial = value
		return nil
	})
	flag.Func("bambu-cert-sha256", "Printer MQTT TLS leaf certificate fingerprint", func(value string) error {
		cfg.Bambu.CertSHA256 = value
		return nil
	})
	flag.StringVar(&cfg.IOmeter.IP, "iometer-ip", cfg.IOmeter.IP, "IOmeter Bridge LAN IPv4 address")
	flag.DurationVar(&cfg.IOmeter.Interval, "iometer-interval", cfg.IOmeter.Interval, "IOmeter polling interval")
	flag.Parse()

	// The access code is deliberately not a CLI flag. For existing deployments,
	// retain the environment fallback when the file does not specify a code.
	if cfg.Bambu.AccessCode == "" && cfg.Bambu.Enabled() {
		cfg.Bambu.AccessCode = os.Getenv("BAMBU_ACCESS_CODE")
	}
	if err := cfg.Bambu.Validate(); err != nil {
		log.Fatalf("Bambu configuration: %v", err)
	}
	if err := cfg.IOmeter.Validate(); err != nil {
		log.Fatalf("IOmeter configuration: %v", err)
	}
	if cfg.Listen == "" {
		log.Fatal("listen address cannot be empty")
	}
	if cfg.Interval <= 0 || cfg.Timeout <= 0 || cfg.Timeout/3 >= cfg.Interval {
		log.Fatal("require positive interval and timeout, with timeout shorter than 3 intervals")
	}

	if cfg.Router == "" {
		gateway, err := latency.DefaultGateway()
		if err != nil {
			log.Fatalf("detect gateway: %v; specify router in busy.conf", err)
		}
		cfg.Router = gateway.String()
	}
	router := parseIPv4("router", cfg.Router)
	internet := parseIPv4("internet", cfg.Internet)

	if err := latency.CheckPingPermission(); err != nil {
		log.Fatalf("open ICMP socket: %v; check net.ipv4.ping_group_range (see README)", err)
	}

	monitor := latency.NewMonitor(router, internet, cfg.Timeout, latency.Ping)
	cachePath := filepath.Join(dir, config.CacheFile)
	if count, err := monitor.LoadCache(cachePath, cfg.Interval, time.Now()); err != nil {
		log.Printf("ignoring history cache: %v", err)
	} else if count > 0 {
		log.Printf("restored %d seconds of recent history", count)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	samplingDone := make(chan struct{})
	go func() {
		defer close(samplingDone)
		monitor.Run(ctx, cfg.Interval)
	}()
	cacheDone := make(chan struct{})
	go func() {
		defer close(cacheDone)
		monitor.RunCache(ctx, cachePath, cfg.Interval, func(err error) {
			log.Printf("save history cache: %v", err)
		})
	}()

	printer := bambu.NewMonitor(cfg.Bambu.Enabled())
	printerDone := make(chan struct{})
	go func() {
		defer close(printerDone)
		printer.Run(ctx, cfg.Bambu)
	}()

	electricity := iometer.NewMonitor(cfg.IOmeter)
	electricityDone := make(chan struct{})
	go func() {
		defer close(electricityDone)
		electricity.Run(ctx, filepath.Join(dir, iometer.CacheFile), func(err error) { log.Printf("IOmeter history: %v", err) })
	}()

	mux := http.NewServeMux()
	mux.Handle("GET /api/v1/latency", monitor)
	mux.Handle("GET /api/v1/printer", printer)
	mux.Handle("GET /api/v1/electricity", electricity)

	server := &http.Server{
		Addr:              cfg.Listen,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       5 * time.Second,
		MaxHeaderBytes:    16 * 1024,
		WriteTimeout:      5 * time.Second,
		IdleTimeout:       30 * time.Second,
	}

	log.Printf("server starting; probe interval %s", cfg.Interval)

	serveErrors := make(chan error, 1)
	go func() { serveErrors <- server.ListenAndServe() }()
	select {
	case <-ctx.Done():
		// Normal SIGINT/SIGTERM (including systemd restart).
	case err = <-serveErrors:
	}
	stop()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	if shutdownErr := server.Shutdown(shutdownCtx); shutdownErr != nil {
		log.Printf("HTTP shutdown: %v", shutdownErr)
		server.Close()
	}
	cancel()

	// Stop both background writers, then save every completed measurement,
	// including probes that were in flight when shutdown began.
	<-samplingDone
	<-cacheDone
	<-electricityDone
	<-printerDone
	if cacheErr := monitor.SaveCache(cachePath, cfg.Interval, time.Now()); cacheErr != nil {
		log.Printf("final history cache save: %v", cacheErr)
	}
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}

func parseIPv4(name, value string) netip.Addr {
	addr, err := netip.ParseAddr(value)
	if err != nil || !addr.Is4() || addr.IsUnspecified() || addr.IsMulticast() {
		log.Fatalf("%s must be a unicast IPv4 address", name)
	}
	return addr
}
