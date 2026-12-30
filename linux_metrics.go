package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

type cpuTicks struct {
	total uint64
	idle  uint64
}

func readCPU(input io.Reader) (cpuTicks, error) {
	lines := bufio.NewScanner(input)
	if !lines.Scan() {
		return cpuTicks{}, fmt.Errorf("missing /proc/stat CPU counters")
	}
	fields := strings.Fields(lines.Text())
	if len(fields) < 9 || fields[0] != "cpu" {
		return cpuTicks{}, fmt.Errorf("invalid /proc/stat CPU counters")
	}
	var result cpuTicks
	// Guest ticks are included in user and nice. Sum only the first eight counters.
	for index, field := range fields[1:9] {
		ticks, err := strconv.ParseUint(field, 10, 64)
		if err != nil {
			return cpuTicks{}, fmt.Errorf("invalid /proc/stat CPU counter: %w", err)
		}
		result.total += ticks
		if index == 3 || index == 4 {
			result.idle += ticks
		}
	}
	return result, nil
}

func cpuUsage(previous, current cpuTicks) *float64 {
	if current.total <= previous.total || current.idle < previous.idle {
		return nil
	}
	total := current.total - previous.total
	idle := current.idle - previous.idle
	if idle > total {
		return nil
	}
	usage := float64(total-idle) / float64(total)
	return &usage
}

func readMemory(input io.Reader) *float64 {
	var total, available uint64
	var haveAvailable bool
	lines := bufio.NewScanner(input)
	for lines.Scan() {
		fields := strings.Fields(lines.Text())
		if len(fields) != 3 || fields[2] != "kB" {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			total, _ = strconv.ParseUint(fields[1], 10, 64)
		case "MemAvailable:":
			value, err := strconv.ParseUint(fields[1], 10, 64)
			available, haveAvailable = value, err == nil
		}
	}
	if lines.Err() != nil || total == 0 || !haveAvailable || available > total {
		return nil
	}
	usage := float64(total-available) / float64(total)
	return &usage
}

type linuxReader struct {
	previous *cpuTicks
}

func (reader *linuxReader) collect(sample *Sample) {
	stat, err := os.Open("/proc/stat")
	if err == nil {
		current, err := readCPU(stat)
		_ = stat.Close()
		if err == nil {
			if reader.previous != nil {
				sample.CPUUsageRatio = cpuUsage(*reader.previous, current)
			}
			reader.previous = &current
		} else {
			reader.previous = nil
		}
	} else {
		reader.previous = nil
	}

	memory, err := os.Open("/proc/meminfo")
	if err == nil {
		sample.MemoryUsageRatio = readMemory(memory)
		_ = memory.Close()
	}
}
