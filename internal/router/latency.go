package router

import (
	"sort"
	"sync"
	"time"

	"github.com/example/archway/internal/config"
)

// latencyTracker keeps a rolling average of request latency per target, used
// by the fast strategy and the auto/fast combo. State lives on the Router, so
// it survives config reloads.
type latencyTracker struct {
	mu sync.Mutex
	m  map[string]latStat
}

type latStat struct {
	sum time.Duration
	n   int
}

const latSamples = 20 // rolling window per target

func newLatencyTracker() *latencyTracker {
	return &latencyTracker{m: map[string]latStat{}}
}

func (l *latencyTracker) record(t config.Target, d time.Duration) {
	if d <= 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	k := t.String()
	s := l.m[k]
	s.sum += d
	s.n++
	if s.n > latSamples { // drop the oldest half to follow changing conditions
		s.sum /= 2
		s.n /= 2
	}
	l.m[k] = s
}

func (l *latencyTracker) get(t config.Target) (time.Duration, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	s, ok := l.m[t.String()]
	if !ok || s.n == 0 {
		return 0, false
	}
	return s.sum / time.Duration(s.n), true
}

// Fast tries the target with the best recent request latency first. Targets
// with no measurement yet keep their configured order after the measured ones.
type Fast struct {
	Lat func(config.Target) (time.Duration, bool)
}

func (s Fast) Order(ts []config.Target) []config.Target {
	var known, unknown []config.Target
	for _, t := range ts {
		if _, ok := s.Lat(t); ok {
			known = append(known, t)
		} else {
			unknown = append(unknown, t)
		}
	}
	sort.SliceStable(known, func(i, j int) bool {
		a, _ := s.Lat(known[i])
		b, _ := s.Lat(known[j])
		return a < b
	})
	return append(known, unknown...)
}
func (Fast) Success(config.Target) {}

// Coding puts coding-capable targets first (tag "coding": "true", or a model
// name that contains "code"), then the rest in configured order.
type Coding struct {
	Is func(config.Target) bool
}

func (s Coding) Order(ts []config.Target) []config.Target {
	var code, rest []config.Target
	for _, t := range ts {
		if s.Is(t) {
			code = append(code, t)
		} else {
			rest = append(rest, t)
		}
	}
	return append(code, rest...)
}
func (Coding) Success(config.Target) {}
