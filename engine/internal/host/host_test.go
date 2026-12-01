package host

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func proc(t *testing.T, dir, stat string) {
	t.Helper()
	for name, body := range map[string]string{
		"stat":    stat,
		"loadavg": "0.50 1.25 2.00 1/100 4242\n",
		"meminfo": "MemTotal:       1000 kB\nMemFree:         100 kB\nMemAvailable:    400 kB\n",
		"uptime":  "86400.75 1000.00\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRead(t *testing.T) {
	dir := t.TempDir()
	proc(t, dir, "cpu  100 0 100 700 100 0 0 0 0 0\ncpu0 1 1\ncpu1 1 1\nintr 5\n")
	r := &Reader{Proc: dir, Disk: filepath.Join(dir, "not", "there", "yet")}
	s, err := r.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if s.CPUs != 2 || s.Load != [3]float64{0.5, 1.25, 2} || s.MemTotal != 1000*1024 || s.MemUsed != 600*1024 || s.Uptime != 86400 {
		t.Errorf("%+v", s)
	}
	if s.DiskTotal == 0 || s.DiskUsed == 0 || s.DiskUsed > s.DiskTotal {
		t.Errorf("disk %d of %d", s.DiskUsed, s.DiskTotal)
	}

	// 100 busy ticks of 400 since the last measurement.
	r.last, r.at = cpu{total: 1000, idle: 800}, time.Now().Add(-2*time.Second)
	proc(t, dir, "cpu  150 0 150 950 150 0 0 0 0 0\ncpu0 1 1\ncpu1 1 1\n")
	if s, err = r.Read(context.Background()); err != nil || s.CPUPercent != 25 {
		t.Errorf("cpu %v %v", s.CPUPercent, err)
	}
	// A second viewer right after gets the same measurement, not one over a few milliseconds.
	proc(t, dir, "cpu  999 0 150 950 150 0 0 0 0 0\ncpu0 1 1\ncpu1 1 1\n")
	if s, _ = r.Read(context.Background()); s.CPUPercent != 25 {
		t.Errorf("cpu right after: %v", s.CPUPercent)
	}
}

func TestReadReportsWhatItCannot(t *testing.T) {
	if _, err := (&Reader{Proc: t.TempDir(), Disk: "/"}).Read(context.Background()); err == nil {
		t.Error("no /proc, no error")
	}
}

// The real thing, as far as it can be checked anywhere.
func TestReadThisMachine(t *testing.T) {
	s, err := (&Reader{Disk: t.TempDir()}).Read(context.Background())
	if err != nil {
		t.Skip("no /proc here:", err)
	}
	if s.CPUs < 1 || s.CPUPercent < 0 || s.CPUPercent > 100 || s.MemUsed == 0 || s.MemUsed > s.MemTotal || s.Uptime <= 0 {
		t.Errorf("%+v", s)
	}
}
