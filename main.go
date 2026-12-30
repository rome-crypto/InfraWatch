package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

func (m *monitor) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health/live", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /api/v1/status", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if err := json.NewEncoder(w).Encode(m.status()); err != nil {
			log.Printf("write status: %v", err)
		}
	})
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		snapshot := m.status()
		if snapshot.Latest.Probe != "unknown" {
			fmt.Fprintf(w, "# TYPE infrawatch_target_up gauge\ninfrawatch_target_up %d\n", boolGauge(snapshot.Latest.Probe == "up"))
		}
		incidents := snapshot.Incidents
		active := len(incidents) > 0 && incidents[len(incidents)-1].ResolvedAt == nil
		fmt.Fprintf(w, "# TYPE infrawatch_incident_open gauge\ninfrawatch_incident_open %d\n", boolGauge(active))
		if value := snapshot.Latest.CPUUsageRatio; value != nil {
			fmt.Fprintf(w, "# TYPE infrawatch_linux_cpu_usage_ratio gauge\ninfrawatch_linux_cpu_usage_ratio %g\n", *value)
		}
		if value := snapshot.Latest.MemoryUsageRatio; value != nil {
			fmt.Fprintf(w, "# TYPE infrawatch_linux_memory_usage_ratio gauge\ninfrawatch_linux_memory_usage_ratio %g\n", *value)
		}
	})
	return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		host := request.Host
		if address, _, err := net.SplitHostPort(host); err == nil {
			host = address
		}
		address, err := netip.ParseAddr(strings.Trim(host, "[]"))
		if err != nil || !address.IsLoopback() {
			http.Error(w, "loopback Host required", http.StatusBadRequest)
			return
		}
		mux.ServeHTTP(w, request)
	})
}

func boolGauge(value bool) int {
	if value {
		return 1
	}
	return 0
}

func run() error {
	listen := flag.String("listen", "127.0.0.1:8787", "loopback address for the local API")
	rawTarget := flag.String("target", "", "loopback HTTP URL of an owned lab service")
	interval := flag.Duration("interval", time.Second, "time between sample starts")
	threshold := flag.Int("failures", 2, "consecutive failed checks needed to open an incident")
	flag.Parse()

	host, _, err := net.SplitHostPort(*listen)
	if err != nil {
		return fmt.Errorf("invalid listen address: %w", err)
	}
	address, err := netip.ParseAddr(host)
	if err != nil || !address.IsLoopback() {
		return fmt.Errorf("listen host must be a loopback IP literal")
	}
	if *rawTarget == "" {
		return fmt.Errorf("-target is required")
	}
	target, err := localTarget(*rawTarget)
	if err != nil {
		return err
	}
	if *interval < 100*time.Millisecond || *threshold < 1 {
		return fmt.Errorf("interval must be at least 100ms and failures must be positive")
	}

	listener, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	current := newMonitor(*threshold)
	server := &http.Server{
		Handler:           current.routes(),
		ReadHeaderTimeout: 2 * time.Second,
		ReadTimeout:       2 * time.Second,
		WriteTimeout:      2 * time.Second,
		IdleTimeout:       15 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}

	client := newProbeClient()
	defer client.CloseIdleConnections()
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		ticker := time.NewTicker(*interval)
		defer ticker.Stop()
		reader := linuxReader{}
		for {
			result, code := probe(ctx, client, target)
			if ctx.Err() != nil {
				return
			}
			sample := Sample{ObservedAt: time.Now().UTC(), Probe: result, HTTPStatus: code}
			reader.collect(&sample)
			current.record(sample)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()

	serverErr := make(chan error, 1)
	go func() {
		log.Printf("InfraWatch listening on %s", listener.Addr())
		serverErr <- server.Serve(listener)
	}()

	select {
	case err := <-serverErr:
		cancel()
		<-stopped
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
		shutdown, stop := context.WithTimeout(context.Background(), 3*time.Second)
		defer stop()
		err := server.Shutdown(shutdown)
		<-stopped
		return err
	}
	return nil
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
