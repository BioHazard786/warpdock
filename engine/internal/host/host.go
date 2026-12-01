// Package host reads how busy the machine the agent runs on is. In a container /proc still shows
// the host's CPU, memory and uptime, and the stacks directory is a mount of the host's disk.
package host

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Info is what does not change while the agent runs.
type Info struct {
	Name string `json:"name"`
	OS   string `json:"os"`
	Arch string `json:"arch"`
}

type Stats struct {
	CPUs       int        `json:"cpus"`
	CPUPercent float64    `json:"cpuPercent"`
	Load       [3]float64 `json:"load"` // 1, 5 and 15 minutes
	MemTotal   uint64     `json:"memTotal"`
	MemUsed    uint64     `json:"memUsed"`
	DiskTotal  uint64     `json:"diskTotal"` // the disk the stacks are on
	DiskUsed   uint64     `json:"diskUsed"`
	Uptime     int64      `json:"uptime"` // seconds
}

// Reader measures CPU use between calls, so it is kept between them.
type Reader struct {
	Disk string // a path on the disk to report
	Proc string // default /proc

	mu      sync.Mutex
	last    cpu
	at      time.Time
	percent float64
}

type cpu struct {
	total, idle uint64
	count       int
}

const (
	settle   = 250 * time.Millisecond // between the two samples of a first call
	minAge   = time.Second            // calls closer together share a measurement
	maxStale = time.Minute            // older than this says nothing about now
)

func (r *Reader) Read(ctx context.Context) (*Stats, error) {
	s := &Stats{}
	return s, errors.Join(r.cpu(ctx, s), r.load(s), r.memory(s), r.uptime(s), r.disk(s))
}

func (r *Reader) file(name string) (string, error) {
	proc := r.Proc
	if proc == "" {
		proc = "/proc"
	}
	b, err := os.ReadFile(filepath.Join(proc, name))
	return string(b), err
}

func (r *Reader) sample() (cpu, error) {
	text, err := r.file("stat")
	if err != nil {
		return cpu{}, err
	}
	var c cpu
	for line := range strings.Lines(text) {
		f := strings.Fields(line)
		if len(f) == 0 || !strings.HasPrefix(f[0], "cpu") {
			continue
		}
		if f[0] != "cpu" {
			c.count++
			continue
		}
		// user nice system idle iowait irq softirq steal; guest time is already part of user.
		for i, v := range f[1:min(len(f), 9)] {
			n, err := strconv.ParseUint(v, 10, 64)
			if err != nil {
				return cpu{}, fmt.Errorf("stat: %w", err)
			}
			c.total += n
			if i == 3 || i == 4 {
				c.idle += n
			}
		}
	}
	if c.total == 0 {
		return cpu{}, errors.New("stat: no cpu line")
	}
	return c, nil
}

func (r *Reader) cpu(ctx context.Context, s *Stats) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cur, err := r.sample()
	if err != nil {
		return err
	}
	if time.Since(r.at) > maxStale {
		r.last = cur
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(settle):
		}
		if cur, err = r.sample(); err != nil {
			return err
		}
		r.at = time.Time{}
	}
	// The counters can step back a little (iowait does); skip such a measurement.
	if time.Since(r.at) >= minAge && cur.total > r.last.total && cur.idle >= r.last.idle {
		busy := 1 - float64(cur.idle-r.last.idle)/float64(cur.total-r.last.total)
		r.percent, r.last, r.at = 100*max(busy, 0), cur, time.Now()
	}
	s.CPUs, s.CPUPercent = cur.count, r.percent
	return nil
}

func (r *Reader) load(s *Stats) error {
	text, err := r.file("loadavg")
	if err != nil {
		return err
	}
	_, err = fmt.Sscan(text, &s.Load[0], &s.Load[1], &s.Load[2])
	return err
}

func (r *Reader) memory(s *Stats) error {
	text, err := r.file("meminfo")
	if err != nil {
		return err
	}
	kb := map[string]uint64{}
	for line := range strings.Lines(text) {
		if f := strings.Fields(line); len(f) >= 2 {
			kb[strings.TrimSuffix(f[0], ":")], _ = strconv.ParseUint(f[1], 10, 64)
		}
	}
	total, available := kb["MemTotal"]*1024, kb["MemAvailable"]*1024
	s.MemTotal, s.MemUsed = total, total-min(available, total)
	return nil
}

func (r *Reader) uptime(s *Stats) error {
	text, err := r.file("uptime")
	if err != nil {
		return err
	}
	var seconds float64
	_, err = fmt.Sscan(text, &seconds)
	s.Uptime = int64(seconds)
	return err
}

func (r *Reader) disk(s *Stats) error {
	path := r.Disk
	for { // the directory may not exist before the first deploy
		var fs syscall.Statfs_t
		err := syscall.Statfs(path, &fs)
		if errors.Is(err, syscall.ENOENT) && path != filepath.Dir(path) {
			path = filepath.Dir(path)
			continue
		}
		if err != nil {
			return fmt.Errorf("disk %s: %w", path, err)
		}
		// Like df: what only root may use counts as used.
		s.DiskTotal = fs.Blocks * uint64(fs.Bsize)
		s.DiskUsed = s.DiskTotal - fs.Bavail*uint64(fs.Bsize)
		return nil
	}
}
