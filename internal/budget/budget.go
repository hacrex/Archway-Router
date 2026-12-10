// Package budget stops spending once a daily or monthly USD cap is reached.
// Spend is computed from the request log (cost per request comes from the
// pricing table), so it survives restarts and needs no extra state.
package budget

import (
	"fmt"
	"sync"
	"time"

	"github.com/example/archway/internal/store"
)

type Guard struct {
	Store   store.Store
	Daily   float64 // USD per UTC day, 0 = no cap
	Monthly float64 // USD per UTC month, 0 = no cap
	Now     func() time.Time

	mu     sync.Mutex
	at     time.Time
	day    float64
	month  float64
	loaded bool
}

func (g *Guard) now() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

// Enabled reports whether any cap is set.
func (g *Guard) Enabled() bool { return g != nil && (g.Daily > 0 || g.Monthly > 0) }

// Spend returns USD spent today and this month (UTC). Results are cached for a
// few seconds so a busy router does not rescan the log on every request.
func (g *Guard) Spend() (day, month float64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now().UTC()
	if g.loaded && now.Sub(g.at) < 5*time.Second && now.Sub(g.at) >= 0 {
		return g.day, g.month
	}
	startMonth := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	startDay := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	recs, err := g.Store.Since(startMonth)
	if err != nil {
		return g.day, g.month // keep the last known figures if the log is unreadable
	}
	var d, m float64
	for _, r := range recs {
		m += r.CostUSD
		if !r.TS.Before(startDay) {
			d += r.CostUSD
		}
	}
	g.at, g.day, g.month, g.loaded = now, d, m, true
	return d, m
}

// Check returns a message when a cap has been reached, or "" when requests may go ahead.
func (g *Guard) Check() string {
	if !g.Enabled() {
		return ""
	}
	d, m := g.Spend()
	switch {
	case g.Daily > 0 && d >= g.Daily:
		return fmt.Sprintf("daily budget of $%.2f reached ($%.2f spent today). It resets at 00:00 UTC.", g.Daily, d)
	case g.Monthly > 0 && m >= g.Monthly:
		return fmt.Sprintf("monthly budget of $%.2f reached ($%.2f spent this month). It resets on the 1st at 00:00 UTC.", g.Monthly, m)
	}
	return ""
}
