package budget

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/example/archway/internal/auth"
	"github.com/example/archway/internal/config"
	"github.com/example/archway/internal/store"
)

var tariff = config.Price{In: 1, Out: 1, MaxInputTokens: 500000, MaxOutputTokens: 500000}

func TestStrictConcurrentReservationsAndRecovery(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	history := []store.Record{{TS: now, CostUSD: 1, KeyID: "k", Combo: "c"}}
	l, err := OpenLedger(dir, history)
	if err != nil {
		t.Fatal(err)
	}
	g := &Guard{Ledger: l, Daily: 3, Now: func() time.Time { return now }}
	var wg sync.WaitGroup
	var allowed atomic.Int32
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := g.Reserve(&auth.Key{ID: "k"}, "c", "c", "p/m", tariff, true, false)
			if err == nil {
				allowed.Add(1)
			} else if !errors.Is(err, ErrDenied) {
				t.Errorf("reserve: %v", err)
			}
		}()
	}
	wg.Wait()
	if allowed.Load() != 2 {
		t.Fatalf("accepted %d attempts; expected 2", allowed.Load())
	}
	if d, _ := g.Spend(); d != 3 {
		t.Fatalf("spent %v", d)
	}
	pending := l.Pending()
	if len(pending) != 2 {
		t.Fatalf("pending=%+v", pending)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	history = append(history, store.Record{TS: now, CostUSD: 99, LedgerManaged: true})
	l, err = OpenLedger(dir, history)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	g.Ledger = l
	if _, err := g.Reserve(&auth.Key{ID: "k"}, "c", "c", "p/m", tariff, true, false); !errors.Is(err, ErrDenied) {
		t.Fatalf("restart lost hold: %v", err)
	}
	if err := l.Reconcile(pending[0].ID, 0.25); err != nil {
		t.Fatal(err)
	}
	if d, _ := g.Spend(); d != 2.25 {
		t.Fatalf("reconciled spend=%v", d)
	}
	if err := l.Reconcile(pending[0].ID, 0); err == nil {
		t.Fatal("duplicate reconciliation accepted")
	}
}
func TestStrictPricingAndAliasCaps(t *testing.T) {
	l, err := OpenLedger(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	g := &Guard{Ledger: l, ComboCaps: map[string]config.Limit{"canonical": {DailyUSD: 1}}, KeyCaps: map[string]config.Limit{"name": {DailyUSD: 1}}}
	k := &auth.Key{ID: "id", Name: "name"}
	if _, err := g.Reserve(k, "alias", "canonical", "p/unknown", config.Price{}, false, false); !errors.Is(err, ErrDenied) {
		t.Fatal(err)
	}
	if _, err := g.Reserve(k, "alias", "canonical", "p/unknown", config.Price{}, true, false); !errors.Is(err, ErrDenied) {
		t.Fatal("zero without explicit free accepted", err)
	}
	if _, err := g.Reserve(k, "alias", "canonical", "p/paid", config.Price{In: 1}, true, false); !errors.Is(err, ErrDenied) {
		t.Fatal("paid without ceilings accepted", err)
	}
	r, err := g.Reserve(k, "alias", "canonical", "p/m", tariff, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Reserve(k, "other-alias", "canonical", "p/m", tariff, true, false); !errors.Is(err, ErrDenied) {
		t.Fatal("alias bypass", err)
	}
	if _, err := g.Reserve(k, "other", "other", "p/free", config.Price{Free: true}, true, false); err != nil {
		t.Fatal("free refused", err)
	}
	if err := r.Settle(100000, 200000); err != nil {
		t.Fatal(err)
	}
	if err := r.Settle(0, 0); err != nil {
		t.Fatal(err)
	}
	if d, _ := g.Spend(); d < 0.3 || d > 0.300000001 {
		t.Fatalf("spent=%v", d)
	}
}
func TestLedgerCorruptionFailsClosed(t *testing.T) {
	dir := t.TempDir()
	if _, err := OpenLedger(dir, []store.Record{{LedgerManaged: true}}); err == nil {
		t.Fatal("missing journal accepted")
	}
	path := filepath.Join(dir, "budget-ledger.jsonl")
	if err := os.WriteFile(path, []byte("{broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenLedger(dir, nil); err == nil {
		t.Fatal("corrupt journal accepted")
	}
}
func TestDataDirectoryLock(t *testing.T) {
	dir := t.TempDir()
	lock, err := LockDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	if other, err := LockDirectory(dir); err == nil {
		other.Close()
		lock.Close()
		t.Fatal("second writer admitted")
	}
	lock.Close()
	other, err := LockDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	other.Close()
}
func TestLedgerWriteFailureRefusesAdmission(t *testing.T) {
	l, err := OpenLedger(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	l.f.Close()
	g := &Guard{Ledger: l}
	if _, err := g.Reserve(&auth.Key{ID: "k"}, "c", "c", "p/m", tariff, true, false); !errors.Is(err, ErrLedger) {
		t.Fatalf("write failure=%v", err)
	}
	if _, err := g.Reserve(&auth.Key{ID: "k"}, "c", "c", "p/m", tariff, true, false); !errors.Is(err, ErrLedger) {
		t.Fatalf("poisoned ledger=%v", err)
	}
}
