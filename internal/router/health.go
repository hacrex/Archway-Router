package router

import (
	"errors"
	"sync"
	"time"

	"github.com/example/archway/internal/config"
)

// ---- Circuit breaker (per provider) ----

type bstate struct {
	fails     int
	open      bool
	openUntil time.Time
	probing   bool
	probeAt   time.Time
}

// Breaker opens after Threshold consecutive failures (5xx, timeouts, broken
// streams). 429s never reach it. After Cooldown one probe is let through
// (half-open); success closes it, failure reopens it.
type Breaker struct {
	mu        sync.Mutex
	threshold int
	cooldown  time.Duration
	now       func() time.Time
	m         map[string]*bstate
}

func NewBreaker(threshold int, cooldown time.Duration, now func() time.Time) *Breaker {
	if now == nil {
		now = time.Now
	}
	return &Breaker{threshold: threshold, cooldown: cooldown, now: now, m: map[string]*bstate{}}
}

func (b *Breaker) st(name string) *bstate {
	s := b.m[name]
	if s == nil {
		s = &bstate{}
		b.m[name] = s
	}
	return s
}

// Allow reports whether a request may go to the provider. In half-open state
// it admits a single probe at a time.
func (b *Breaker) Allow(name string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.st(name)
	if !s.open {
		return true
	}
	now := b.now()
	if now.Before(s.openUntil) {
		return false
	}
	if s.probing && now.Sub(s.probeAt) < b.cooldown {
		return false
	}
	s.probing, s.probeAt = true, now
	return true
}

// Blocked is a non-consuming check used between retries.
func (b *Breaker) Blocked(name string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.st(name)
	return s.open && b.now().Before(s.openUntil)
}

func (b *Breaker) Success(name string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.st(name)
	s.fails, s.open, s.probing = 0, false, false
}

func (b *Breaker) Failure(name string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.st(name)
	s.fails++
	if s.open || s.fails >= b.threshold {
		s.open = true
		s.openUntil = b.now().Add(b.cooldown)
		s.probing = false
	}
}

// Neutral releases a half-open probe without changing counts (used for 429,
// auth errors and local rejections, which say nothing about provider health).
func (b *Breaker) Neutral(name string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.st(name).probing = false
}

// State returns "closed", "open" or "half-open".
func (b *Breaker) State(name string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.st(name)
	switch {
	case !s.open:
		return "closed"
	case b.now().Before(s.openUntil):
		return "open"
	default:
		return "half-open"
	}
}

// ---- Numbered key pool with cooldown ----

// KeyPool hands out keys in numbered order: key 1 until it is cooling down,
// then key 2, and so on.
type KeyPool struct {
	mu    sync.Mutex
	keys  []string
	until []time.Time
	now   func() time.Time
	info  map[string]RateInfo // last rate-limit headers seen per key
}

func NewKeyPool(keys []string, now func() time.Time) *KeyPool {
	if now == nil {
		now = time.Now
	}
	return &KeyPool{keys: keys, until: make([]time.Time, len(keys)), now: now}
}

func (k *KeyPool) Len() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return len(k.keys)
}

// SetKeys replaces the key list. A key that is still present keeps its
// cooldown, so editing a provider does not reset rate-limit state.
func (k *KeyPool) SetKeys(keys []string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	old := map[string]time.Time{}
	for i, key := range k.keys {
		old[key] = k.until[i]
	}
	until := make([]time.Time, len(keys))
	for i, key := range keys {
		until[i] = old[key]
	}
	k.keys, k.until = keys, until
	for key := range k.info {
		if _, still := old[key]; !still {
			delete(k.info, key)
		}
	}
}

// Cooling returns how many keys are currently cooling down.
func (k *KeyPool) Cooling() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	now, n := k.now(), 0
	for _, u := range k.until {
		if now.Before(u) {
			n++
		}
	}
	return n
}

func (k *KeyPool) Pick() (int, string, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	now := k.now()
	for i := range k.keys {
		if !now.Before(k.until[i]) {
			return i, k.keys[i], true
		}
	}
	return 0, "", false
}

func (k *KeyPool) Cooldown(idx int, d time.Duration) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if idx >= 0 && idx < len(k.until) {
		k.until[idx] = k.now().Add(d)
	}
}

// ---- Rate and concurrency limiter (per provider) ----

var (
	ErrRateLimited = errors.New("provider rpm limit reached")
	ErrBusy        = errors.New("provider concurrency limit reached")
)

type Limiter struct {
	mu       sync.Mutex
	rpm      int
	maxConc  int
	inflight int
	stamps   []time.Time
	now      func() time.Time
}

func NewLimiter(rpm, maxConc int, now func() time.Time) *Limiter {
	if now == nil {
		now = time.Now
	}
	return &Limiter{rpm: rpm, maxConc: maxConc, now: now}
}

// Acquire is non-blocking: when a limit is hit the router moves to the next
// target instead of queueing. The returned func releases the slot once.
func (l *Limiter) Acquire() (func(), error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.maxConc > 0 && l.inflight >= l.maxConc {
		return nil, ErrBusy
	}
	now := l.now()
	if l.rpm > 0 {
		cut := now.Add(-time.Minute)
		i := 0
		for i < len(l.stamps) && l.stamps[i].Before(cut) {
			i++
		}
		l.stamps = l.stamps[i:]
		if len(l.stamps) >= l.rpm {
			return nil, ErrRateLimited
		}
		l.stamps = append(l.stamps, now)
	}
	l.inflight++
	var once sync.Once
	return func() {
		once.Do(func() {
			l.mu.Lock()
			l.inflight--
			l.mu.Unlock()
		})
	}, nil
}

// ---- Model lockout (404 model-not-found) ----

type lockout struct {
	mu  sync.Mutex
	m   map[config.Target]time.Time
	now func() time.Time
}

func newLockout(now func() time.Time) *lockout {
	return &lockout{m: map[config.Target]time.Time{}, now: now}
}

func (l *lockout) Lock(t config.Target, d time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.m[t] = l.now().Add(d)
}

func (l *lockout) Locked(t config.Target) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.now().Before(l.m[t])
}

// ---- Strategies ----

type Strategy interface {
	Order([]config.Target) []config.Target
	Success(config.Target)
}

// Priority always tries targets in the configured order.
type Priority struct{}

func (Priority) Order(ts []config.Target) []config.Target { return append([]config.Target(nil), ts...) }
func (Priority) Success(config.Target)                    {}

// LastGood starts with the target that last succeeded, then the rest in order.
type LastGood struct {
	mu   sync.Mutex
	last config.Target
	set  bool
}

func (s *LastGood) Order(ts []config.Target) []config.Target {
	out := append([]config.Target(nil), ts...)
	s.mu.Lock()
	last, set := s.last, s.set
	s.mu.Unlock()
	if !set {
		return out
	}
	for i, t := range out {
		if t == last {
			copy(out[1:i+1], out[:i])
			out[0] = last
			break
		}
	}
	return out
}

func (s *LastGood) Success(t config.Target) {
	s.mu.Lock()
	s.last, s.set = t, true
	s.mu.Unlock()
}

// ---- Daily quota (per provider, UTC day) ----

type Quota struct {
	mu     sync.Mutex
	maxReq int
	maxTok int64
	day    string
	req    int
	tok    int64
	now    func() time.Time
}

func NewQuota(maxReq int, maxTok int64, now func() time.Time) *Quota {
	if now == nil {
		now = time.Now
	}
	return &Quota{maxReq: maxReq, maxTok: maxTok, now: now}
}

func (q *Quota) roll() {
	if d := q.now().UTC().Format("2006-01-02"); d != q.day {
		q.day, q.req, q.tok = d, 0, 0
	}
}

// Exhausted reports whether today's request or token budget is used up.
func (q *Quota) Exhausted() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.roll()
	return (q.maxReq > 0 && q.req >= q.maxReq) || (q.maxTok > 0 && q.tok >= q.maxTok)
}

func (q *Quota) Add(req int, tok int64) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.roll()
	q.req += req
	q.tok += tok
}

// Usage returns today's counts.
func (q *Quota) Usage() (int, int64) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.roll()
	return q.req, q.tok
}

// Limits returns the configured daily limits (0 = unlimited).
func (q *Quota) Limits() (int, int64) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.maxReq, q.maxTok
}

// Inflight returns the number of requests currently using the provider.
func (l *Limiter) Inflight() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.inflight
}

func (q *Quota) SetLimits(maxReq int, maxTok int64) {
	q.mu.Lock()
	q.maxReq, q.maxTok = maxReq, maxTok
	q.mu.Unlock()
}

func (l *Limiter) SetLimits(rpm, maxConc int) {
	l.mu.Lock()
	l.rpm, l.maxConc = rpm, maxConc
	l.mu.Unlock()
}
