// Package budget stops spending once a daily or monthly USD cap is reached.
// Spend is computed from the request log (cost per request comes from the
// pricing table), so it survives restarts and needs no extra state.
// Caps can be global, per client key and per combo. When a cap is reached but
// an unpriced (free) target can serve, the router falls back to it instead of
// refusing: the api layer asks HasFreeTarget and sets SkipPriced.
package budget

import (
	"fmt"
	"sync"
	"time"

	"github.com/example/archway/internal/auth"
	"github.com/example/archway/internal/config"
	"github.com/example/archway/internal/store"
)

type Guard struct {
	Ledger  *Ledger // non-nil in strict mode; immutable after startup
	Store   store.Store
	Daily   float64 // USD per UTC day, 0 = no cap
	Monthly float64 // USD per UTC month, 0 = no cap
	// KeyCaps and ComboCaps hold per-key and per-combo caps. KeyCaps is keyed
	// by key id or key name; ComboCaps by the combo name the client sent.
	KeyCaps   map[string]config.Limit
	ComboCaps map[string]config.Limit
	// WarningPct is the share of a cap at which the Overview shows a warning.
	WarningPct float64
	Now        func() time.Time

	mu     sync.Mutex
	at     time.Time
	day    float64
	month  float64
	perKey map[string]config.Limit // aggregate spend per key id
	perCmb map[string]config.Limit // aggregate spend per combo name
	loaded bool
}

func (g *Guard) now() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

// Enabled reports whether any cap is set.
func (g *Guard) Enabled() bool {
	if g == nil {
		return false
	}
	c := g.Caps()
	return g.Ledger != nil || c.DailyUSD > 0 || c.MonthlyUSD > 0 || len(c.Keys) > 0 || len(c.Combos) > 0
}

// Caps returns an independent snapshot safe for concurrent reload and admin reads.
func (g *Guard) Caps() config.Budget {
	if g == nil {
		return config.Budget{}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return config.Budget{DailyUSD: g.Daily, MonthlyUSD: g.Monthly, WarningPct: g.WarningPct, Keys: cloneLimits(g.KeyCaps), Combos: cloneLimits(g.ComboCaps)}
}

func cloneLimits(src map[string]config.Limit) map[string]config.Limit {
	if src == nil {
		return nil
	}
	out := make(map[string]config.Limit, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

// Spend returns USD spent today and this month (UTC), plus per-key and
// per-combo month spend. Results are cached for a few seconds so a busy
// router does not rescan the log on every request.
func (g *Guard) Spend() (day, month float64) {
	if g.Ledger != nil {
		return g.Ledger.Spend(g.now())
	}
	d, m, _, _ := g.spendAll()
	return d, m
}

func (g *Guard) spendAll() (day, month float64, perKey, perCmb map[string]config.Limit) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now().UTC()
	if g.loaded && now.Sub(g.at) < 5*time.Second && now.Sub(g.at) >= 0 {
		return g.day, g.month, g.perKey, g.perCmb
	}
	startMonth := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	startDay := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	recs, err := g.Store.Since(startMonth)
	if err != nil {
		return g.day, g.month, g.perKey, g.perCmb // keep the last known figures if the log is unreadable
	}
	var d, m float64
	keys := map[string]config.Limit{}
	combos := map[string]config.Limit{}
	for _, r := range recs {
		m += r.CostUSD
		if !r.TS.Before(startDay) {
			d += r.CostUSD
		}
		if r.KeyID != "" && r.CostUSD > 0 {
			k := keys[r.KeyID]
			k.MonthlyUSD += r.CostUSD
			if !r.TS.Before(startDay) {
				k.DailyUSD += r.CostUSD
			}
			keys[r.KeyID] = k
		}
		if r.Combo != "" && r.CostUSD > 0 {
			c := combos[r.Combo]
			c.MonthlyUSD += r.CostUSD
			if !r.TS.Before(startDay) {
				c.DailyUSD += r.CostUSD
			}
			combos[r.Combo] = c
		}
	}
	g.at, g.day, g.month, g.perKey, g.perCmb, g.loaded = now, d, m, keys, combos, true
	return d, m, keys, combos
}

// SetCaps swaps in new caps from a config reload. Spend figures and their
// cache stay: only the limits change.
func (g *Guard) SetCaps(b config.Budget) {
	g.mu.Lock()
	g.Daily, g.Monthly = b.DailyUSD, b.MonthlyUSD
	g.KeyCaps, g.ComboCaps = cloneLimits(b.Keys), cloneLimits(b.Combos)
	g.WarningPct = b.WarningPct
	g.mu.Unlock()
}

// Check returns a message when a global cap has been reached, or "" when
// requests may go ahead. It says nothing about per-key or per-combo caps.
func (g *Guard) Check() string {
	c := g.Caps()
	if g == nil || (c.DailyUSD <= 0 && c.MonthlyUSD <= 0) {
		return ""
	}
	d, m := g.Spend()
	switch {
	case c.DailyUSD > 0 && d >= c.DailyUSD:
		return fmt.Sprintf("daily budget of $%.2f reached ($%.2f spent today). It resets at 00:00 UTC.", c.DailyUSD, d)
	case c.MonthlyUSD > 0 && m >= c.MonthlyUSD:
		return fmt.Sprintf("monthly budget of $%.2f reached ($%.2f spent this month). It resets on the 1st at 00:00 UTC.", c.MonthlyUSD, m)
	}
	return ""
}

// capBreached compares one cap against the spend recorded for it.
func capBreached(l config.Limit, spent config.Limit) string {
	switch {
	case l.DailyUSD > 0 && spent.DailyUSD >= l.DailyUSD:
		return fmt.Sprintf("daily budget of $%.2f for this key reached ($%.2f spent today). It resets at 00:00 UTC.", l.DailyUSD, spent.DailyUSD)
	case l.MonthlyUSD > 0 && spent.MonthlyUSD >= l.MonthlyUSD:
		return fmt.Sprintf("monthly budget of $%.2f for this key reached ($%.2f spent this month). It resets on the 1st at 00:00 UTC.", l.MonthlyUSD, spent.MonthlyUSD)
	}
	return ""
}

// CheckKey returns a message when the client key's own cap is reached.
func (g *Guard) CheckKey(k *auth.Key) string {
	c := g.Caps()
	if g == nil || k == nil || len(c.Keys) == 0 {
		return ""
	}
	_, _, perKey, _ := g.spendAll()
	l, ok := c.Keys[k.ID]
	if !ok {
		l, ok = c.Keys[k.Name]
	}
	if !ok {
		return ""
	}
	return capBreached(l, perKey[k.ID])
}

// CheckCombo returns a message when the combo's own cap is reached.
func (g *Guard) CheckCombo(name string) string {
	c := g.Caps()
	if g == nil || name == "" || len(c.Combos) == 0 {
		return ""
	}
	_, _, _, perCmb := g.spendAll()
	l, ok := c.Combos[name]
	if !ok {
		return ""
	}
	return capBreached(l, perCmb[name])
}

// Warning returns a human-readable message when any cap is at or past the
// warning share of its limit, or "" otherwise. It never blocks a request.
func (g *Guard) Warning() string {
	if g == nil || !g.Enabled() {
		return ""
	}
	c := g.Caps()
	pct := c.WarningPct
	if pct < 0 {
		return ""
	}
	if pct == 0 {
		pct = 80
	}
	var d, m float64
	var perKey, perCmb map[string]config.Limit
	if g.Ledger != nil {
		l := g.Ledger
		l.mu.Lock()
		now := g.now()
		glob, _, _ := l.totals(now, "")
		d, m = float64(glob.day)/units, float64(glob.month)/units
		perKey, perCmb = map[string]config.Limit{}, map[string]config.Limit{}
		for id := range c.Keys {
			_, k, _ := l.totals(now, id)
			perKey[id] = config.Limit{DailyUSD: float64(k.day) / units, MonthlyUSD: float64(k.month) / units}
		}
		for name := range c.Combos {
			_, _, cs := l.totals(now, "", name)
			v := cs[name]
			perCmb[name] = config.Limit{DailyUSD: float64(v.day) / units, MonthlyUSD: float64(v.month) / units}
		}
		l.mu.Unlock()
	} else {
		d, m, perKey, perCmb = g.spendAll()
	}
	over := func(limit, spent float64, what string) string {
		if limit > 0 && spent >= limit*pct/100 {
			return fmt.Sprintf("%s is at %.0f%% of its $%.2f cap ($%.2f spent)", what, spent/limit*100, limit, spent)
		}
		return ""
	}
	if msg := over(c.DailyUSD, d, "the daily budget"); msg != "" {
		return msg
	}
	if msg := over(c.MonthlyUSD, m, "the monthly budget"); msg != "" {
		return msg
	}
	for id, l := range c.Keys {
		spent := perKey[id]
		if msg := over(l.DailyUSD, spent.DailyUSD, "key "+id+" daily budget"); msg != "" {
			return msg
		}
		if msg := over(l.MonthlyUSD, spent.MonthlyUSD, "key "+id+" monthly budget"); msg != "" {
			return msg
		}
	}
	for name, l := range c.Combos {
		spent := perCmb[name]
		if msg := over(l.DailyUSD, spent.DailyUSD, "combo "+name+" daily budget"); msg != "" {
			return msg
		}
		if msg := over(l.MonthlyUSD, spent.MonthlyUSD, "combo "+name+" monthly budget"); msg != "" {
			return msg
		}
	}
	return ""
}
