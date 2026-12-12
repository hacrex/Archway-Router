package budget

import (
	"strings"
	"testing"
	"time"

	"github.com/example/archway/internal/auth"
	"github.com/example/archway/internal/config"
	"github.com/example/archway/internal/store"
)

type fakeStore struct{ recs []store.Record }

func (f *fakeStore) LogRequest(store.Record) error      { return nil }
func (f *fakeStore) Recent(int) ([]store.Record, error) { return f.recs, nil }
func (f *fakeStore) Close() error                       { return nil }
func (f *fakeStore) Since(t time.Time) ([]store.Record, error) {
	var out []store.Record
	for _, r := range f.recs {
		if !r.TS.Before(t) {
			out = append(out, r)
		}
	}
	return out, nil
}

func TestDailyAndMonthlyCaps(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	fs := &fakeStore{recs: []store.Record{
		{TS: time.Date(2026, 11, 30, 23, 0, 0, 0, time.UTC), CostUSD: 100}, // last month, ignored
		{TS: time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC), CostUSD: 4},
		{TS: time.Date(2026, 12, 10, 1, 0, 0, 0, time.UTC), CostUSD: 1.5},
	}}
	g := &Guard{Store: fs, Daily: 2, Monthly: 10, Now: func() time.Time { return now }}
	if d, m := g.Spend(); d != 1.5 || m != 5.5 {
		t.Fatalf("spend = %v %v", d, m)
	}
	if msg := g.Check(); msg != "" {
		t.Fatalf("under both caps, got %q", msg)
	}
	g.Daily = 1.5
	if g.Check() == "" {
		t.Fatal("daily cap reached must refuse")
	}
	g.Daily, g.Monthly = 0, 5.5
	if g.Check() == "" {
		t.Fatal("monthly cap reached must refuse")
	}
	if (&Guard{Store: fs}).Check() != "" || (*Guard)(nil).Enabled() {
		t.Fatal("no caps means no limit")
	}
}

func TestCacheExpiresAndNewDayResets(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	fs := &fakeStore{}
	g := &Guard{Store: fs, Daily: 1, Now: func() time.Time { return now }}
	g.Spend()
	fs.recs = append(fs.recs, store.Record{TS: now, CostUSD: 2})
	if g.Check() != "" {
		t.Fatal("within the 5s cache window the old figure is used")
	}
	now = now.Add(6 * time.Second)
	if g.Check() == "" {
		t.Fatal("after the cache expires the new spend must count")
	}
	now = time.Date(2026, 12, 11, 0, 0, 1, 0, time.UTC)
	if g.Check() != "" {
		t.Fatal("a new UTC day starts at zero")
	}
}

func TestPerKeyAndPerComboCaps(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	fs := &fakeStore{recs: []store.Record{
		{TS: now, KeyID: "k1", Combo: "paid", CostUSD: 2},
		{TS: now, KeyID: "k1", Combo: "paid", CostUSD: 2},
		{TS: now, KeyID: "k2", Combo: "free", CostUSD: 0},
	}}
	g := &Guard{Store: fs, Now: func() time.Time { return now },
		KeyCaps:   map[string]config.Limit{"k1": {DailyUSD: 3}},
		ComboCaps: map[string]config.Limit{"paid": {DailyUSD: 3}}}
	_, _, perKey, perCmb := g.spendAll()
	if perKey["k1"].DailyUSD != 4 || perCmb["paid"].DailyUSD != 4 {
		t.Fatalf("per-key/per-combo spend: %+v %+v", perKey, perCmb)
	}
	if msg := g.CheckKey(&auth.Key{ID: "k1"}); msg == "" {
		t.Fatal("key cap reached must refuse")
	}
	if msg := g.CheckCombo("paid"); msg == "" {
		t.Fatal("combo cap reached must refuse")
	}
	if g.CheckKey(&auth.Key{ID: "k2"}) != "" {
		t.Fatal("uncapped key must be allowed")
	}
	if g.CheckCombo("free") != "" {
		t.Fatal("uncapped combo must be allowed")
	}
	// zero means "no cap" in this codebase, so it does not refuse
}

func TestWarningAt80Percent(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	fs := &fakeStore{recs: []store.Record{
		{TS: now, CostUSD: 8}, // exactly 80% of a 10 daily cap
	}}
	g := &Guard{Store: fs, Daily: 10, WarningPct: 80, Now: func() time.Time { return now }}
	if msg := g.Warning(); msg == "" || !strings.Contains(msg, "80%") {
		t.Fatalf("expected an 80%% warning, got %q", msg)
	}
	fs.recs = []store.Record{{TS: now, CostUSD: 7.9}}
	now = now.Add(6 * time.Second) // past the 5s spend cache
	if g.Warning() != "" {
		t.Fatal("below 80% must not warn")
	}
	g.WarningPct = 0 // defaults back to 80
	fs.recs = []store.Record{{TS: now, CostUSD: 8}}
	now = now.Add(6 * time.Second) // past the 5s spend cache so the new pct is applied
	if g.Warning() == "" {
		t.Fatal("default warning_pct is 80")
	}
	g.Monthly = 100
	fs.recs = []store.Record{{TS: time.Date(2026, 11, 30, 23, 0, 0, 0, time.UTC), CostUSD: 90}}
	if g.Warning() == "" {
		t.Fatal("monthly cap at 90% must warn")
	}
}
