package main

import (
	"strings"
	"testing"
)

func TestCPUDeltaExcludesGuestTicksAndIncludesIOWaitAsIdle(t *testing.T) {
	first, err := readCPU(strings.NewReader("cpu  100 0 25 100 0 0 0 0 40 0\n"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := readCPU(strings.NewReader("cpu  125 0 25 150 25 0 0 0 50 0\n"))
	if err != nil {
		t.Fatal(err)
	}
	ratio := cpuUsage(first, second)
	if ratio == nil || *ratio != 0.25 {
		t.Fatalf("expected a 0.25 CPU ratio, got %v", ratio)
	}
	if got := cpuUsage(second, first); got != nil {
		t.Fatalf("expected no sample across a counter reset, got %f", *got)
	}
}

func TestMemoryRatioDistinguishesZeroAvailableAndMissingMetric(t *testing.T) {
	for _, test := range []struct {
		input string
		ratio *float64
	}{
		{"MemTotal: 400 kB\nMemAvailable: 100 kB\n", pointer(0.75)},
		{"MemTotal: 400 kB\nMemAvailable: 0 kB\n", pointer(1)},
		{"MemTotal: 400 kB\nMemFree: 100 kB\n", nil},
		{"MemTotal: 400 kB\nMemAvailable: invalid kB\n", nil},
		{"MemTotal: 400 kB\nMemAvailable: 401 kB\n", nil},
	} {
		got := readMemory(strings.NewReader(test.input))
		if (test.ratio == nil && got != nil) || (test.ratio != nil && (got == nil || *got != *test.ratio)) {
			t.Errorf("unexpected memory ratio for %q: %v", test.input, got)
		}
	}
}

func pointer(value float64) *float64 { return &value }
