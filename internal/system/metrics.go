package system

import (
	"bufio"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	metricsTTL    = 2 * time.Second
	cpuSampleWait = 250 * time.Millisecond
)

// Usage is a total/used pair with a ready-to-display percentage.
type Usage struct {
	TotalBytes uint64  `json:"total_bytes"`
	UsedBytes  uint64  `json:"used_bytes"`
	Percent    float64 `json:"percent"`
}

// Metrics is the host resource usage shown on the dashboard.
type Metrics struct {
	CPUPercent float64 `json:"cpu_percent"`
	Memory     Usage   `json:"memory"`
	Disk       Usage   `json:"disk"`
}

// MetricsReader can be pointed at fixture files in tests.
type MetricsReader struct {
	StatPath    string
	MemInfoPath string
	DiskPath    string
	Interval    time.Duration
}

var metricsCache struct {
	mu    sync.Mutex
	at    time.Time
	value Metrics
}

// ReadMetrics returns a short-lived cached sample. CPU usage needs two /proc/stat
// snapshots, so uncached reads deliberately wait a short interval.
func ReadMetrics() Metrics {
	now := time.Now()
	metricsCache.mu.Lock()
	defer metricsCache.mu.Unlock()
	if !metricsCache.at.IsZero() && now.Sub(metricsCache.at) < metricsTTL {
		return metricsCache.value
	}
	value := (MetricsReader{Interval: cpuSampleWait}).Read()
	metricsCache.at = now
	metricsCache.value = value
	return value
}

// Read gathers CPU, memory and root-filesystem usage. Unavailable counters are
// returned as zero so the UI can hide them instead of failing the whole page.
func (r MetricsReader) Read() Metrics {
	value := Metrics{}
	statPath := r.StatPath
	if statPath == "" {
		statPath = "/proc/stat"
	}
	before, err := readCPUSample(statPath)
	if err == nil {
		if r.Interval > 0 {
			time.Sleep(r.Interval)
		}
		after, err := readCPUSample(statPath)
		if err == nil {
			value.CPUPercent = cpuPercent(before, after)
		}
	}

	memPath := r.MemInfoPath
	if memPath == "" {
		memPath = "/proc/meminfo"
	}
	if raw, err := os.ReadFile(memPath); err == nil {
		value.Memory = parseMemInfo(raw)
	}

	diskPath := r.DiskPath
	if diskPath == "" {
		diskPath = "/"
	}
	if total, used, err := diskUsage(diskPath); err == nil {
		value.Disk = Usage{TotalBytes: total, UsedBytes: used, Percent: percent(used, total)}
	}
	return value
}

type cpuSample struct {
	total uint64
	idle  uint64
}

func readCPUSample(path string) (cpuSample, error) {
	file, err := os.Open(path)
	if err != nil {
		return cpuSample{}, err
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "cpu ") {
			continue
		}
		fields := strings.Fields(line[4:])
		if len(fields) < 4 {
			return cpuSample{}, os.ErrInvalid
		}
		sample := cpuSample{}
		for i, field := range fields {
			value, err := strconv.ParseUint(field, 10, 64)
			if err != nil {
				return cpuSample{}, err
			}
			sample.total += value
			// Column 3 is idle, column 4 is iowait (0 index 4).
			if i == 3 || i == 4 {
				sample.idle += value
			}
		}
		return sample, nil
	}
	if err := scanner.Err(); err != nil {
		return cpuSample{}, err
	}
	return cpuSample{}, os.ErrNotExist
}

func cpuPercent(before, after cpuSample) float64 {
	total := after.total - before.total
	idle := after.idle - before.idle
	if total == 0 || idle > total {
		return 0
	}
	return percent(total-idle, total)
}

func parseMemInfo(raw []byte) Usage {
	values := make(map[string]uint64)
	scanner := bufio.NewScanner(strings.NewReader(string(raw)))
	for scanner.Scan() {
		line := scanner.Text()
		colon := strings.IndexByte(line, ':')
		if colon < 0 {
			continue
		}
		fields := strings.Fields(line[colon+1:])
		if len(fields) == 0 {
			continue
		}
		kb, err := strconv.ParseUint(fields[0], 10, 64)
		if err == nil {
			values[strings.TrimSpace(line[:colon])] = kb * 1024
		}
	}
	total := values["MemTotal"]
	if total == 0 {
		return Usage{}
	}
	available := values["MemAvailable"]
	if available == 0 {
		available = values["MemFree"] + values["Buffers"] + values["Cached"]
	}
	if available > total {
		available = total
	}
	used := total - available
	return Usage{TotalBytes: total, UsedBytes: used, Percent: percent(used, total)}
}

func diskUsage(path string) (uint64, uint64, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return 0, 0, err
	}
	blockSize := uint64(stat.Bsize)
	if blockSize == 0 {
		return 0, 0, os.ErrInvalid
	}
	total := uint64(stat.Blocks) * blockSize
	free := uint64(stat.Bavail) * blockSize
	if total == 0 || free > total {
		return 0, 0, os.ErrInvalid
	}
	return total, total - free, nil
}

func percent(used, total uint64) float64 {
	if total == 0 {
		return 0
	}
	value := math.Round(float64(used)/float64(total)*1000) / 10
	if value < 0 {
		return 0
	}
	if value > 100 {
		return 100
	}
	return value
}
