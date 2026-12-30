package main

import (
	"context"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"
)

const incidentHistoryLimit = 32

type Sample struct {
	ObservedAt       time.Time `json:"observedAt"`
	Probe            string    `json:"probe"`
	HTTPStatus       int       `json:"httpStatus,omitempty"`
	CPUUsageRatio    *float64  `json:"cpuUsageRatio"`
	MemoryUsageRatio *float64  `json:"memoryUsageRatio"`
}

type Incident struct {
	ID         uint64     `json:"id"`
	Cause      string     `json:"cause"`
	OpenedAt   time.Time  `json:"openedAt"`
	ResolvedAt *time.Time `json:"resolvedAt,omitempty"`
}

type Snapshot struct {
	Latest    Sample     `json:"latest"`
	Incidents []Incident `json:"incidents"`
}

type monitor struct {
	mu        sync.RWMutex
	snapshot  Snapshot
	threshold int
	streak    int
	nextID    uint64
}

func newMonitor(threshold int) *monitor {
	return &monitor{
		snapshot: Snapshot{
			Latest:    Sample{Probe: "unknown"},
			Incidents: make([]Incident, 0, incidentHistoryLimit),
		},
		threshold: threshold,
	}
}

func (m *monitor) record(sample Sample) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.snapshot.Latest = sample

	incidents := m.snapshot.Incidents
	if sample.Probe == "up" {
		m.streak = 0
		if len(incidents) > 0 && incidents[len(incidents)-1].ResolvedAt == nil {
			incidents[len(incidents)-1].ResolvedAt = &sample.ObservedAt
		}
		return
	}
	if m.streak >= m.threshold {
		return
	}
	m.streak++
	if m.streak < m.threshold {
		return
	}

	m.nextID++
	if len(incidents) == incidentHistoryLimit {
		copy(incidents, incidents[1:])
		incidents = incidents[:len(incidents)-1]
	}
	m.snapshot.Incidents = append(incidents, Incident{
		ID: m.nextID, Cause: sample.Probe, OpenedAt: sample.ObservedAt,
	})
}

func (m *monitor) status() Snapshot {
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := m.snapshot
	result.Incidents = make([]Incident, len(m.snapshot.Incidents))
	copy(result.Incidents, m.snapshot.Incidents)
	return result
}

// The first slice accepts an explicit IP literal so DNS cannot redirect probes.
func localTarget(raw string) (*url.URL, error) {
	target, err := url.Parse(raw)
	if err != nil || target.Scheme != "http" || target.User != nil ||
		target.ForceQuery || target.RawQuery != "" || strings.Contains(raw, "#") {
		return nil, fmt.Errorf("target must be an HTTP loopback URL without credentials, query, or fragment")
	}
	host, err := netip.ParseAddr(target.Hostname())
	if err != nil || !host.IsLoopback() {
		return nil, fmt.Errorf("target host must be a loopback IP literal")
	}
	return target, nil
}

func newProbeClient() *http.Client {
	return &http.Client{
		Timeout: 750 * time.Millisecond,
		Transport: &http.Transport{
			// A laboratory target must be reached directly, including in proxy-enabled environments.
			Proxy:                  nil,
			DisableKeepAlives:      true,
			MaxResponseHeaderBytes: 16 << 10,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func probe(ctx context.Context, client *http.Client, target *url.URL) (string, int) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return "unreachable", 0
	}
	response, err := client.Do(request)
	if err != nil {
		return "unreachable", 0
	}
	defer response.Body.Close()
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		return "up", response.StatusCode
	}
	return "unexpected_status", response.StatusCode
}
