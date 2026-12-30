package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAvailabilityIncidentAndRecoveryFromRealHTTP(t *testing.T) {
	var status atomic.Int32
	status.Store(200)
	targetServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(int(status.Load()))
	}))
	defer targetServer.Close()
	target, err := localTarget(targetServer.URL)
	if err != nil {
		t.Fatal(err)
	}

	current := newMonitor(2)
	api := httptest.NewServer(current.routes())
	defer api.Close()
	client := newProbeClient()
	defer client.CloseIdleConnections()

	now := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
	sample := func() {
		result, code := probe(context.Background(), client, target)
		current.record(Sample{ObservedAt: now, Probe: result, HTTPStatus: code})
		now = now.Add(time.Second)
	}
	snapshot := func() Snapshot {
		t.Helper()
		response, err := api.Client().Get(api.URL + "/api/v1/status")
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if response.StatusCode != 200 {
			t.Fatalf("status endpoint returned %d", response.StatusCode)
		}
		var result Snapshot
		if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
			t.Fatal(err)
		}
		return result
	}

	if got := snapshot(); got.Latest.Probe != "unknown" || len(got.Incidents) != 0 {
		t.Fatalf("unexpected initial state: %+v", got)
	}
	sample()
	if got := snapshot(); got.Latest.Probe != "up" || got.Latest.HTTPStatus != 200 {
		t.Fatalf("expected a successful HTTP sample: %+v", got)
	}
	status.Store(503)
	sample()
	if got := snapshot(); len(got.Incidents) != 0 {
		t.Fatalf("single transient failure opened an incident: %+v", got)
	}
	openedAt := now
	sample()
	sample()
	got := snapshot()
	if got.Latest.HTTPStatus != 503 || len(got.Incidents) != 1 ||
		got.Incidents[0].Cause != "unexpected_status" ||
		!got.Incidents[0].OpenedAt.Equal(openedAt) || got.Incidents[0].ResolvedAt != nil {
		t.Fatalf("expected one open incident: %+v", got)
	}

	status.Store(200)
	recoveredAt := now
	sample()
	got = snapshot()
	if got.Latest.Probe != "up" || len(got.Incidents) != 1 ||
		got.Incidents[0].ResolvedAt == nil || !got.Incidents[0].ResolvedAt.Equal(recoveredAt) {
		t.Fatalf("expected the recorded incident to resolve: %+v", got)
	}

	targetServer.Close()
	sample()
	sample()
	got = snapshot()
	if got.Latest.Probe != "unreachable" || len(got.Incidents) != 2 || got.Incidents[1].ID != 2 {
		t.Fatalf("expected a new availability episode: %+v", got)
	}
}

func TestProbeRejectsRemoteTargetsAndDoesNotRedirect(t *testing.T) {
	for _, raw := range []string{
		"https://127.0.0.1/", "http://example.invalid/", "http://localhost/",
		"http://0.0.0.0/", "http://[::]/", "http://127.0.0.1@192.0.2.1/",
		"http://127.0.0.1/?secret=value", "http://127.0.0.1/#",
	} {
		if _, err := localTarget(raw); err == nil {
			t.Errorf("accepted disallowed URL %q", raw)
		}
	}
	var redirectCalls atomic.Int32
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		redirectCalls.Add(1)
		w.WriteHeader(200)
	}))
	defer destination.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destination.URL, http.StatusFound)
	}))
	defer redirect.Close()
	target, err := localTarget(redirect.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := newProbeClient()
	defer client.CloseIdleConnections()
	result, code := probe(context.Background(), client, target)
	if result != "unexpected_status" || code != 302 || redirectCalls.Load() != 0 {
		t.Fatalf("expected the redirect response without a follow-up, got %s %d", result, code)
	}
}

func TestAPIRejectsNonLoopbackHostAndOmitsUnknownMetrics(t *testing.T) {
	current := newMonitor(2)
	handler := current.routes()
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest("GET", "http://foreign.invalid/api/v1/status", nil))
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("foreign Host returned %d", recorder.Code)
	}
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest("GET", "http://127.0.0.1/metrics", nil))
	if recorder.Code != 200 || strings.Contains(recorder.Body.String(), "infrawatch_target_up") ||
		strings.Contains(recorder.Body.String(), "linux_cpu_usage_ratio") {
		t.Fatalf("unexpected scrape: %d %s", recorder.Code, recorder.Body.String())
	}
	cpu, memory := 0.25, 0.5
	current.record(Sample{ObservedAt: time.Now().UTC(), Probe: "up", CPUUsageRatio: &cpu, MemoryUsageRatio: &memory})
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest("GET", "http://127.0.0.1/metrics", nil))
	for _, expected := range []string{
		"infrawatch_target_up 1",
		"infrawatch_incident_open 0",
		"infrawatch_linux_cpu_usage_ratio 0.25",
		"infrawatch_linux_memory_usage_ratio 0.5",
	} {
		if !strings.Contains(recorder.Body.String(), expected) {
			t.Errorf("expected scrape to contain %q", expected)
		}
	}
}

func TestIncidentHistoryIsBounded(t *testing.T) {
	current := newMonitor(1)
	now := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
	for index := 0; index < incidentHistoryLimit+4; index++ {
		current.record(Sample{ObservedAt: now, Probe: "unreachable"})
		now = now.Add(time.Second)
		current.record(Sample{ObservedAt: now, Probe: "up"})
	}
	incidents := current.status().Incidents
	if len(incidents) != incidentHistoryLimit || incidents[0].ID != 5 || incidents[len(incidents)-1].ID != uint64(incidentHistoryLimit+4) {
		t.Fatalf("expected the most recent incidents, got %+v", incidents)
	}
}
