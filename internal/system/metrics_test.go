package system

import (
	"runtime"
	"testing"
)

func TestParseMemInfo(t *testing.T) {
	raw := []byte("MemTotal:        1000000 kB\nMemFree:          100000 kB\n" +
		"Buffers:           20000 kB\nCached:           130000 kB\nMemAvailable:     250000 kB\n")
	usage := parseMemInfo(raw)
	if usage.TotalBytes != 1024000000 || usage.UsedBytes != 768000000 || usage.Percent != 75 {
		t.Fatalf("memory usage = %+v", usage)
	}
}

func TestParseMemInfoFallback(t *testing.T) {
	raw := []byte("MemTotal: 1000 kB\nMemFree: 200 kB\nBuffers: 50 kB\nCached: 150 kB\n")
	usage := parseMemInfo(raw)
	if usage.TotalBytes != 1024000 || usage.UsedBytes != 614400 || usage.Percent != 60 {
		t.Fatalf("fallback memory usage = %+v", usage)
	}
}

func TestCPUPercent(t *testing.T) {
	before := cpuSample{total: 1000, idle: 600}
	after := cpuSample{total: 1100, idle: 650}
	if got := cpuPercent(before, after); got != 50 {
		t.Fatalf("cpu percent = %v, want 50", got)
	}
	if got := cpuPercent(after, before); got != 0 {
		t.Fatalf("counter reset = %v, want 0", got)
	}
}

func TestDiskUsageRoot(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux procfs is not available on this host")
	}
	total, used, err := diskUsage("/")
	if err != nil {
		t.Fatal(err)
	}
	if total == 0 || used > total {
		t.Fatalf("disk usage = %d/%d", used, total)
	}
}

func TestReadMetricsNeverReturnsOutOfRange(t *testing.T) {
	value := ReadMetrics()
	for _, percent := range []float64{value.CPUPercent, value.Memory.Percent, value.Disk.Percent} {
		if percent < 0 || percent > 100 {
			t.Fatalf("percent out of range: %+v", value)
		}
	}
}
