package agent

import (
	"testing"

	"github.com/moby/moby/api/types/container"
)

func TestSampleOf(t *testing.T) {
	var s container.StatsResponse
	s.CPUStats.CPUUsage.TotalUsage, s.PreCPUStats.CPUUsage.TotalUsage = 300, 100
	s.CPUStats.SystemUsage, s.PreCPUStats.SystemUsage, s.CPUStats.OnlineCPUs = 2000, 1000, 4
	s.MemoryStats.Usage, s.MemoryStats.Limit, s.MemoryStats.Stats = 1000, 4000, map[string]uint64{"inactive_file": 250}
	s.Networks = map[string]container.NetworkStats{"eth0": {RxBytes: 5, TxBytes: 7}, "eth1": {RxBytes: 1, TxBytes: 1}}
	if got := sampleOf(&s); got != (sample{CPU: 80, Memory: 750, MemLimit: 4000, Rx: 6, Tx: 8}) {
		t.Errorf("%+v", got)
	}
	s.PreCPUStats = container.CPUStats{} // the first message has nothing to compare with
	if got := sampleOf(&s); got.CPU != 0 {
		t.Errorf("first sample: %+v", got)
	}
}
