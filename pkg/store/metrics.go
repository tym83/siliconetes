package store

import (
	"sync"
	"sync/atomic"
)

// Metrics records the cycle cost of every engine command, per opcode.
type Metrics struct {
	mu       sync.Mutex
	ops      [16]opStat
	slowPath atomic.Int64
}

type opStat struct {
	N, Cycles, Min, Max uint64
}

var opNames = [16]string{"nop", "get", "create", "update", "delete", "scan", "hist", "sub", "compact", "replay"}

func newMetrics() *Metrics { return &Metrics{} }

func (m *Metrics) observe(op uint8, cycles uint64) {
	m.mu.Lock()
	s := &m.ops[op&15]
	s.N++
	s.Cycles += cycles
	if s.Min == 0 || cycles < s.Min {
		s.Min = cycles
	}
	if cycles > s.Max {
		s.Max = cycles
	}
	m.mu.Unlock()
}

// Snapshot returns per-op statistics keyed by opcode name.
func (m *Metrics) Snapshot() map[string]opStat {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]opStat{}
	for i, s := range m.ops {
		if s.N > 0 {
			out[opNames[i]] = s
		}
	}
	return out
}

func (m *Metrics) SlowPath() int64 { return m.slowPath.Load() }
