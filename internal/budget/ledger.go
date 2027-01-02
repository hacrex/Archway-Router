// Strict budget ledger. Every accepted attempt is persisted and synced before
// dispatch. A crash or ambiguous provider failure leaves the reservation charged.
package budget

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/example/archway/internal/auth"
	"github.com/example/archway/internal/config"
	"github.com/example/archway/internal/store"
)

var ErrDenied = errors.New("strict budget denied")
var ErrLedger = errors.New("strict budget ledger unavailable")

const units = 1e9 // integer nano-USD; round charges up and limits down

type entry struct {
	ID        string    `json:"id"`
	At        time.Time `json:"at"`
	Key       string    `json:"key,omitempty"`
	Combo     string    `json:"combo"`
	Canonical string    `json:"canonical,omitempty"`
	Target    string    `json:"target,omitempty"`
	Amount    int64     `json:"nano_usd"`
}
type event struct {
	Type  string `json:"type"`
	Entry entry  `json:"entry"`
}
type Ledger struct {
	mu      sync.Mutex
	f       *os.File
	entries map[string]entry
	settled map[string]bool
	legacy  []entry
	failed  error
	closed  bool
}

// OpenLedger retains the existing request log and imports its unreserved
// records into the accounting view. The server owns the data-directory lock.
func OpenLedger(dir string, records []store.Record) (*Ledger, error) {
	path := filepath.Join(dir, "budget-ledger.jsonl")
	_, statErr := os.Stat(path)
	if os.IsNotExist(statErr) {
		for _, r := range records {
			if r.LedgerManaged {
				return nil, errors.New("strict ledger missing but managed history exists; restore journal before starting")
			}
		}
	} else if statErr != nil {
		return nil, statErr
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0600)
	if err != nil {
		return nil, err
	}
	l := &Ledger{f: f, entries: map[string]entry{}, settled: map[string]bool{}}
	fail := func(e error) (*Ledger, error) { f.Close(); return nil, e }
	if os.IsNotExist(statErr) {
		if err := syncDirectory(dir); err != nil {
			return fail(err)
		}
	}
	for _, r := range records {
		if r.LedgerManaged {
			continue
		}
		a, err := money(r.CostUSD, true)
		if err != nil {
			return fail(err)
		}
		if a > 0 {
			l.legacy = append(l.legacy, entry{At: r.TS, Key: r.KeyID, Combo: r.Combo, Amount: a})
		}
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 4096), 1<<20)
	for sc.Scan() {
		var e event
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			return fail(fmt.Errorf("invalid ledger journal: %w", err))
		}
		if err := l.apply(e); err != nil {
			return fail(err)
		}
	}
	if err := sc.Err(); err != nil {
		return fail(err)
	}
	// A crash may leave a partial final write. Even valid JSON without its
	// newline is ambiguous; refuse startup instead of appending to it.
	st, err := f.Stat()
	if err != nil {
		return fail(err)
	}
	if st.Size() == 0 {
		for _, r := range records {
			if r.LedgerManaged && r.CostUSD > 0 {
				return fail(errors.New("empty strict ledger but paid managed history exists; restore journal"))
			}
		}
	}
	if st.Size() > 0 {
		var b [1]byte
		if _, err := f.ReadAt(b[:], st.Size()-1); err != nil || b[0] != '\n' {
			return fail(errors.New("incomplete ledger journal tail; restore or reconcile before starting"))
		}
	}
	return l, nil
}

func money(usd float64, roundUp bool) (int64, error) {
	v := usd * units
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 1e15 {
		return 0, errors.New("invalid or unsupported monetary value")
	}
	if roundUp {
		return int64(math.Ceil(v)), nil
	}
	return int64(math.Floor(v)), nil
}
func (l *Ledger) apply(e event) error {
	x := e.Entry
	if x.ID == "" || x.Amount < 0 || x.Amount > 1e15 {
		return errors.New("invalid ledger event")
	}
	switch e.Type {
	case "reserve":
		if _, ok := l.entries[x.ID]; ok || x.At.IsZero() || x.Combo == "" || x.Target == "" {
			return errors.New("invalid or duplicate reservation")
		}
		l.entries[x.ID] = x
	case "settle":
		prev, ok := l.entries[x.ID]
		if !ok || l.settled[x.ID] {
			return errors.New("unknown or duplicate settlement")
		}
		prev.Amount = x.Amount
		l.entries[x.ID] = prev
		l.settled[x.ID] = true
	default:
		return errors.New("unknown ledger event")
	}
	return nil
}

func (l *Ledger) append(e event) error {
	if l.closed || l.failed != nil {
		return ErrLedger
	}
	b, err := json.Marshal(e)
	if err == nil {
		_, err = l.f.Write(append(b, '\n'))
	}
	if err == nil {
		err = l.f.Sync()
	}
	if err != nil {
		l.failed = err
		return fmt.Errorf("%w: journal write failed", ErrLedger)
	}
	if err = l.apply(e); err != nil {
		l.failed = err
		return fmt.Errorf("%w: invalid journal transition", ErrLedger)
	}
	return nil
}

type totals struct{ day, month int64 }

func add(t totals, x entry, now time.Time) totals {
	at := x.At.UTC()
	if at.Year() == now.Year() && at.Month() == now.Month() {
		t.month = safeAdd(t.month, x.Amount)
		if at.Day() == now.Day() {
			t.day = safeAdd(t.day, x.Amount)
		}
	}
	return t
}
func safeAdd(a, b int64) int64 {
	if b > math.MaxInt64-a {
		return math.MaxInt64
	}
	return a + b
}
func (l *Ledger) totals(now time.Time, key string, combos ...string) (global, perKey totals, perCombo map[string]totals) {
	perCombo = map[string]totals{}
	now = now.UTC()
	visit := func(x entry) {
		global = add(global, x, now)
		if key != "" && x.Key == key {
			perKey = add(perKey, x, now)
		}
		for _, c := range combos {
			if c == x.Combo || c == x.Canonical {
				perCombo[c] = add(perCombo[c], x, now)
			}
		}
	}
	for _, x := range l.legacy {
		visit(x)
	}
	for _, x := range l.entries {
		visit(x)
	}
	return
}
func checkCap(name string, lim config.Limit, spent totals, amount int64) error {
	// A known free attempt consumes no money and remains permitted at cap.
	if amount == 0 {
		return nil
	}
	for _, v := range []struct {
		limit  float64
		used   int64
		period string
	}{{lim.DailyUSD, spent.day, "daily"}, {lim.MonthlyUSD, spent.month, "monthly"}} {
		if v.limit <= 0 {
			continue
		}
		cap, err := money(v.limit, false)
		if err != nil {
			return fmt.Errorf("%w: invalid cap", ErrLedger)
		}
		if v.used > cap || amount > cap-v.used {
			return fmt.Errorf("%w: %s %s budget would be exceeded", ErrDenied, name, v.period)
		}
	}
	return nil
}

// Reservation snapshots tariff and the aggregate provider-enforced token ceilings.
// An unsettled reservation is conservatively charged in full, even on restart.
type Reservation struct {
	ledger  *Ledger
	id      string
	price   config.Price
	ceiling int64
}

func (g *Guard) Reserve(k *auth.Key, requested, canonical, target string, p config.Price, known bool, embedding bool) (*Reservation, error) {
	if g == nil || g.Ledger == nil {
		return nil, ErrLedger
	}
	state := p.State(known)
	if state == config.PriceUnknown {
		return nil, fmt.Errorf("%w: unknown price for %s", ErrDenied, target)
	}
	var maxIn, maxOut int64
	if state == config.PricePaid {
		maxIn = p.MaxInputTokens
		maxOut = p.MaxOutputTokens
		if embedding {
			maxOut = 0
		}
		if maxIn <= 0 || (!embedding && maxOut <= 0) {
			return nil, fmt.Errorf("%w: missing provider-enforced token ceilings for %s", ErrDenied, target)
		}
	}
	amount, err := money(p.Cost(maxIn, maxOut), true)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid reservation amount", ErrLedger)
	}
	// Lock caps and admission together so reload cannot interleave with checks.
	g.mu.Lock()
	defer g.mu.Unlock()
	l := g.Ledger
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.failed != nil {
		return nil, ErrLedger
	}
	now := g.now().UTC()
	keyID := ""
	if k != nil {
		keyID = k.ID
	}
	names := []string{requested}
	if canonical != requested {
		names = append(names, canonical)
	}
	global, perKey, perCombo := l.totals(now, keyID, names...)
	if err := checkCap("global", config.Limit{DailyUSD: g.Daily, MonthlyUSD: g.Monthly}, global, amount); err != nil {
		return nil, err
	}
	if k != nil {
		// Apply both ID and name limits if configured.
		if err := checkCap("client", g.KeyCaps[k.ID], perKey, amount); err != nil {
			return nil, err
		}
		if err := checkCap("client", g.KeyCaps[k.Name], perKey, amount); err != nil {
			return nil, err
		}
	}
	for _, name := range names {
		if err := checkCap("combo", g.ComboCaps[name], perCombo[name], amount); err != nil {
			return nil, err
		}
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return nil, ErrLedger
	}
	id := hex.EncodeToString(random[:])
	e := entry{ID: id, At: now, Key: keyID, Combo: requested, Canonical: canonical, Target: target, Amount: amount}
	if err := l.append(event{Type: "reserve", Entry: e}); err != nil {
		return nil, err
	}
	return &Reservation{ledger: l, id: id, price: p, ceiling: amount}, nil
}

// Settle is called only for a complete response with usable provider usage.
// It is idempotent; if reported charges exceed the ceiling they are recorded
// rather than discarded, and future requests see the overspend.
func (r *Reservation) Settle(in, out int64) error {
	if r == nil {
		return nil
	}
	if in < 0 || out < 0 {
		return ErrLedger
	}
	amount, err := money(r.price.Cost(in, out), true)
	if err != nil {
		return err
	}
	l := r.ledger
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.settled[r.id] {
		return nil
	}
	return l.append(event{Type: "settle", Entry: entry{ID: r.id, Amount: amount}})
}
func (r *Reservation) Cost(in, out int64) float64 { return r.price.Cost(in, out) }
func (r *Reservation) ReservedUSD() float64       { return float64(r.ceiling) / units }

func (l *Ledger) Spend(now time.Time) (float64, float64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	g, _, _ := l.totals(now, "")
	return float64(g.day) / units, float64(g.month) / units
}
func (l *Ledger) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil
	}
	l.closed = true
	return l.f.Close()
}

type Pending struct {
	ID          string    `json:"id"`
	At          time.Time `json:"at"`
	Target      string    `json:"target"`
	Combo       string    `json:"combo"`
	ReservedUSD float64   `json:"reserved_usd"`
}

func (l *Ledger) Pending() []Pending {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := []Pending{}
	for id, e := range l.entries {
		if !l.settled[id] {
			out = append(out, Pending{ID: id, At: e.At, Target: e.Target, Combo: e.Combo, ReservedUSD: float64(e.Amount) / units})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Reconcile is an offline operator action using a verified provider bill.
// Never infer zero cost from an HTTP error or elapsed time.
func (l *Ledger) Reconcile(id string, actualUSD float64) error {
	amount, err := money(actualUSD, true)
	if err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, ok := l.entries[id]; !ok || l.settled[id] {
		return errors.New("reservation absent or already settled")
	}
	return l.append(event{Type: "settle", Entry: entry{ID: id, Amount: amount}})
}
