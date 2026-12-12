package router

import (
	"path"
	"sort"
	"strings"
	"sync"

	"github.com/example/archway/internal/config"
)

// StrategyNames lists every strategy a combo can use.
var StrategyNames = []string{"priority", "last-good", "round-robin", "weighted", "cost-optimized", "headroom", "fast", "coding"}

func sameTarget(a, b config.Target) bool { return a.Provider == b.Provider && a.Model == b.Model }

// RoundRobin spreads load: each request starts one target after the one that
// served the last request. Targets that fail are skipped as usual.
type RoundRobin struct {
	mu   sync.Mutex
	last config.Target
	set  bool
}

func (s *RoundRobin) Order(ts []config.Target) []config.Target {
	n := len(ts)
	out := make([]config.Target, 0, n)
	if n == 0 {
		return out
	}
	start := 0
	s.mu.Lock()
	if s.set {
		for i, t := range ts {
			if sameTarget(t, s.last) {
				start = (i + 1) % n
				break
			}
		}
	}
	s.mu.Unlock()
	out = append(out, ts[start:]...)
	return append(out, ts[:start]...)
}

func (s *RoundRobin) Success(t config.Target) {
	s.mu.Lock()
	s.last, s.set = t, true
	s.mu.Unlock()
}

// Weighted shares traffic in proportion to each target's weight (default 1):
// the target that has served the least relative to its weight goes first.
type Weighted struct {
	mu     sync.Mutex
	served map[string]float64
}

func weightOf(t config.Target) float64 {
	if t.Weight <= 0 {
		return 1
	}
	return float64(t.Weight)
}

func (s *Weighted) Order(ts []config.Target) []config.Target {
	out := append([]config.Target(nil), ts...)
	s.mu.Lock()
	defer s.mu.Unlock()
	sort.SliceStable(out, func(i, j int) bool {
		return s.served[out[i].String()]/weightOf(out[i]) < s.served[out[j].String()]/weightOf(out[j])
	})
	return out
}

func (s *Weighted) Success(t config.Target) {
	s.mu.Lock()
	if s.served == nil {
		s.served = map[string]float64{}
	}
	s.served[t.String()]++
	s.mu.Unlock()
}

// CostOptimized tries the cheapest target first (input plus output price per
// million tokens from the pricing table). A target with no price entry counts
// as free, the same as cost reporting does, so free tiers lead.
type CostOptimized struct{ Price map[string]config.Price }

func (s CostOptimized) Order(ts []config.Target) []config.Target {
	out := append([]config.Target(nil), ts...)
	cost := func(t config.Target) float64 { p := s.Price[t.String()]; return p.In + p.Out }
	sort.SliceStable(out, func(i, j int) bool { return cost(out[i]) < cost(out[j]) })
	return out
}
func (CostOptimized) Success(config.Target) {}

// Headroom tries the provider with the most requests left first, using the
// provider's own rate-limit headers. Providers that report nothing keep their
// configured order after the ones with headroom; exhausted ones go last.
type Headroom struct {
	Rem func(config.Target) (int64, bool)
}

func (s Headroom) Order(ts []config.Target) []config.Target {
	var known, unknown, empty []config.Target
	for _, t := range ts {
		rem, ok := s.Rem(t)
		switch {
		case !ok:
			unknown = append(unknown, t)
		case rem <= 0:
			empty = append(empty, t)
		default:
			known = append(known, t)
		}
	}
	sort.SliceStable(known, func(i, j int) bool {
		a, _ := s.Rem(known[i])
		b, _ := s.Rem(known[j])
		return a > b
	})
	out := append(known, unknown...)
	return append(out, empty...)
}
func (Headroom) Success(config.Target) {}

func (r *Router) headroomOf(t config.Target) (int64, bool) {
	p := r.prov(t.Provider)
	if p == nil {
		return 0, false
	}
	ri, _, ok := p.Keys.Headroom()
	if !ok {
		return 0, false
	}
	if ri.RemReq >= 0 {
		return ri.RemReq, true
	}
	if ri.RemTok >= 0 {
		return ri.RemTok, true
	}
	return 0, false
}

// newStrategy builds a combo's strategy. Strategies that remember something
// (last served, share counts) keep their state across reloads.
func (r *Router) newStrategy(name string, old Strategy, pricing map[string]config.Price) Strategy {
	switch name {
	case "last-good":
		if s, ok := old.(*LastGood); ok {
			return s
		}
		return &LastGood{}
	case "round-robin":
		if s, ok := old.(*RoundRobin); ok {
			return s
		}
		return &RoundRobin{}
	case "weighted":
		if s, ok := old.(*Weighted); ok {
			return s
		}
		return &Weighted{}
	case "cost-optimized":
		return CostOptimized{Price: pricing}
	case "headroom":
		return Headroom{Rem: r.headroomOf}
	case "fast":
		return Fast{Lat: r.latencyOf}
	case "coding":
		return Coding{Is: r.isCoding}
	}
	return Priority{}
}

// ---- aliases and auto combos ----

type aliasRule struct{ pat, target string }

func buildAliases(m map[string]string) []aliasRule {
	out := make([]aliasRule, 0, len(m))
	for p, t := range m {
		out = append(out, aliasRule{p, t})
	}
	// Exact names beat patterns, then longer (more specific) patterns first.
	sort.Slice(out, func(i, j int) bool {
		ei, ej := !strings.ContainsAny(out[i].pat, "*?["), !strings.ContainsAny(out[j].pat, "*?[")
		if ei != ej {
			return ei
		}
		if len(out[i].pat) != len(out[j].pat) {
			return len(out[i].pat) > len(out[j].pat)
		}
		return out[i].pat < out[j].pat
	})
	return out
}

func matchAlias(pat, name string) bool { ok, _ := path.Match(pat, name); return ok }

// autoCombo builds "auto" (most headroom first) and "auto/cheap" (cheapest
// first) from every target that any configured combo uses. Caller holds r.mu.
func (r *Router) autoCombo(name string) (*Combo, bool) {
	switch name {
	case "auto", "auto/cheap", "auto/fast", "auto/coding":
	default:
		return nil, false
	}
	names := make([]string, 0, len(r.combos))
	for n := range r.combos {
		names = append(names, n)
	}
	sort.Strings(names)
	seen := map[string]bool{}
	var ts []config.Target
	for _, n := range names {
		for _, t := range r.combos[n].Targets {
			if k := t.String(); !seen[k] && r.providers[t.Provider] != nil {
				seen[k] = true
				ts = append(ts, config.Target{Provider: t.Provider, Model: t.Model})
			}
		}
	}
	if len(ts) == 0 {
		return nil, false
	}
	switch name {
	case "auto/cheap":
		return &Combo{Name: name, StrategyName: "cost-optimized", Targets: ts, Strategy: CostOptimized{Price: r.pricing}}, true
	case "auto/fast":
		return &Combo{Name: name, StrategyName: "fast", Targets: ts, Strategy: Fast{Lat: r.latencyOf}}, true
	case "auto/coding":
		return &Combo{Name: name, StrategyName: "coding", Targets: ts, Strategy: Coding{Is: r.isCoding}}, true
	}
	return &Combo{Name: name, StrategyName: "headroom", Targets: ts, Strategy: Headroom{Rem: r.headroomOf}}, true
}
