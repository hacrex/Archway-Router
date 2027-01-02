// Package router picks a target for each request and falls back across
// targets, keys and retries. Fallback only happens before the first response
// byte reaches the client, so streams never get spliced.
package router

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/example/archway/internal/adapter"
	"github.com/example/archway/internal/auth"
	"github.com/example/archway/internal/budget"
	"github.com/example/archway/internal/config"
	"github.com/example/archway/internal/egress"
)

var ErrNoCombo = errors.New("unknown model or combo")
var ErrCapability = errors.New("unsupported model capability")

// Payload carries one client request through the router. Body holds the
// request in the format named by Kind. Anthropic optionally holds the same
// request in Anthropic Messages format, so a combo that mixes provider types
// can serve anthropic-type targets natively instead of skipping them.
type Payload struct {
	Kind      adapter.Kind // format of Body: openai, responses or anthropic
	Body      []byte       // request body in the format given by Kind
	Anthropic []byte       // optional Anthropic-format copy of the same request
	// SkipPriced drops every target that has a price entry. The budget layer
	// sets it when a cap is reached but an unpriced (free) target can serve.
	SkipPriced  bool
	Budget      *budget.Guard
	ClientKey   *auth.Key
	TrackStream bool // API consumer will report protocol completion
}

// AllFailedError means every target was tried (or skipped) without success.
type AllFailedError struct{ Reasons []string }

func (e *AllFailedError) Error() string {
	return "all targets failed: " + strings.Join(e.Reasons, "; ")
}

type Provider struct {
	ProtectedAdapter adapter.Adapter
	Name             string
	Execution        string
	BaseURL          string
	Kind             adapter.Kind // openai or anthropic
	Adapter          adapter.Adapter
	Keys             *KeyPool
	Limiter          *Limiter
	Quota            *Quota
}

type Combo struct {
	Name         string
	StrategyName string
	Targets      []config.Target
	Strategy     Strategy
	// TrimTokens is the maximum estimated input tokens per request on this
	// combo. 0 means no trimming.
	TrimTokens int
}

// Outcome is the winning upstream response. Close the body when done.
type Outcome struct {
	Resp   *http.Response
	Target config.Target
	Kind   adapter.Kind // actual upstream format, stable across config reload
	// Trail lists every target considered, in order, ending with the winner
	// ("groq/m: upstream 500", "deepseek/m: ok"). Length 1 means no fallback.
	Trail        []string
	Reservation  *budget.Reservation
	Protected    bool
	streamResult func(bool) bool
}

// FinishStream reports a protocol outcome once. Caller cancellation is neutral.
func (o *Outcome) FinishStream(success bool) {
	if o.streamResult != nil {
		o.streamResult(success)
	}
}

type Options struct {
	Now   func() time.Time
	Sleep func(time.Duration) // nil = cancellable backoff; tests pass a no-op
}

type Router struct {
	hmu                      sync.Mutex // guards health
	health                   map[string]*provHealth
	mu                       sync.RWMutex // guards providers, combos, retries, ttfb, pricing (swapped by Reload)
	now                      func() time.Time
	providers                map[string]*Provider
	combos                   map[string]*Combo
	breaker                  *Breaker
	locks                    *lockout
	retries                  int
	ttfb                     time.Duration
	idle                     time.Duration
	requestTimeout           time.Duration
	sleep                    func(time.Duration)
	pricing                  map[string]config.Price
	aliases                  []aliasRule
	lats                     *latencyTracker
	strictBudget             bool
	networkPolicy            string
	modelCapabilities        map[string]config.ModelCapabilities
	requireKnownCapabilities bool
}

func New(cfg *config.Config, opt Options) *Router {
	now := opt.Now
	if now == nil {
		now = time.Now
	}
	sleep := opt.Sleep
	// A nil sleep uses cancellable backoff; tests can inject a no-op.
	r := &Router{
		now:           now,
		health:        map[string]*provHealth{},
		providers:     map[string]*Provider{},
		combos:        map[string]*Combo{},
		breaker:       NewBreaker(cfg.Breaker.Threshold, time.Duration(cfg.Breaker.CooldownSec)*time.Second, now),
		locks:         newLockout(now),
		retries:       cfg.Retries,
		ttfb:          time.Duration(cfg.FirstByteTimeoutSec) * time.Second,
		sleep:         sleep,
		pricing:       cfg.Pricing,
		lats:          newLatencyTracker(),
		strictBudget:  cfg.StrictBudget,
		networkPolicy: cfg.NetworkPolicy,
	}
	r.Reload(cfg)
	return r
}

// Reload swaps in a new provider and combo set without dropping live state:
// breaker, model lockouts, key cooldowns, daily quota counts, in-flight
// concurrency and last-good choices all carry over for names that remain.
func (r *Router) Reload(cfg *config.Config) {
	r.mu.Lock()
	defer r.mu.Unlock()
	provs := map[string]*Provider{}
	for _, p := range cfg.Providers {
		kind := adapter.KindOpenAI
		if p.Type == "anthropic" {
			kind = adapter.KindAnthropic
		} else if p.Type == "gemini" {
			kind = adapter.KindGemini
		}
		np := &Provider{Name: p.Name, BaseURL: p.BaseURL, Kind: kind, Execution: p.Execution}
		if old := r.providers[p.Name]; old != nil {
			if old.BaseURL == p.BaseURL && old.Kind == kind && old.Execution == p.Execution {
				old.Keys.SetKeys(p.Keys())
				np.Keys = old.Keys
			} else {
				np.Keys = NewKeyPool(p.Keys(), r.now)
			}
			old.Limiter.SetLimits(p.RPM, p.MaxConcurrent)
			old.Quota.SetLimits(p.DailyRequests, p.DailyTokens)
			np.Limiter, np.Quota = old.Limiter, old.Quota
			if old.Kind == kind {
				np.Adapter = old.Adapter // keep connection pooling and state
			} else {
				np.Adapter = adapter.NewAdapter(kind) // provider type changed
			}
		} else {
			np.Adapter = adapter.NewAdapter(kind)
			np.Keys = NewKeyPool(p.Keys(), r.now)
			np.Limiter = NewLimiter(p.RPM, p.MaxConcurrent, r.now)
			np.Quota = NewQuota(p.DailyRequests, p.DailyTokens, r.now)
		}
		if old := r.providers[p.Name]; old != nil && old.BaseURL == p.BaseURL && old.Kind == kind && old.Execution == p.Execution {
			np.ProtectedAdapter = old.ProtectedAdapter
		} else {
			np.ProtectedAdapter, _ = adapter.NewProtectedAdapter(kind, p.Execution, p.BaseURL)
		}
		provs[p.Name] = np
	}
	combos := map[string]*Combo{}
	for _, c := range cfg.Combos {
		var prev Strategy
		if old := r.combos[c.Name]; old != nil && old.StrategyName == c.Strategy {
			prev = old.Strategy
		}
		s := r.newStrategy(c.Strategy, prev, cfg.Pricing)
		combos[c.Name] = &Combo{Name: c.Name, StrategyName: c.Strategy, Targets: c.Targets, Strategy: s, TrimTokens: c.TrimTokens}
	}
	r.providers, r.combos = provs, combos
	r.retries = cfg.Retries
	r.ttfb = time.Duration(cfg.FirstByteTimeoutSec) * time.Second
	r.idle = time.Duration(cfg.ResponseIdleTimeoutSec) * time.Second
	r.requestTimeout = time.Duration(cfg.RequestTimeoutSec) * time.Second
	if r.idle == 0 {
		r.idle = 120 * time.Second
	}
	r.pricing = cfg.Pricing
	r.aliases = buildAliases(cfg.Aliases)
	r.requireKnownCapabilities = cfg.RequireKnownCapabilities
	r.modelCapabilities = make(map[string]config.ModelCapabilities, len(cfg.ModelCapabilities))
	for k, m := range cfg.ModelCapabilities {
		features := make(map[string]string, len(m.Features))
		for f, v := range m.Features {
			features[f] = v
		}
		m.Features = features
		r.modelCapabilities[k] = m
	}
}

func (r *Router) prov(name string) *Provider {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.providers[name]
}

func (r *Router) settings() (int, time.Duration, time.Duration) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.retries, r.ttfb, r.idle
}

// SetAdapter swaps a provider's adapter (tests, future adapters). It takes the
// write lock, so it may be called while requests are in flight.
func (r *Router) SetAdapter(provider string, a adapter.Adapter) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if p := r.providers[provider]; p != nil {
		p.Adapter = a
	}
}

// adapterOf returns the provider's adapter. Callers must not read p.Adapter
// directly: SetAdapter replaces it under the write lock.
func (r *Router) adapterOf(p *Provider) adapter.Adapter {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return p.Adapter
}

func (r *Router) ComboNames() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.combos)+2)
	for n := range r.combos {
		out = append(out, n)
	}
	for _, n := range []string{"auto", "auto/cheap", "auto/fast", "auto/coding"} {
		if _, ok := r.autoCombo(n); ok && r.combos[n] == nil {
			out = append(out, n)
		}
	}
	return out
}

// AddTokens records tokens used by a finished request against the provider's
// daily quota. Request counts are added by Dispatch itself.
func (r *Router) AddTokens(provider string, n int64) {
	if p := r.prov(provider); p != nil {
		p.Quota.Add(0, n)
	}
}

// Seed loads today's usage after a restart.
func (r *Router) Seed(provider string, req int, tok int64) {
	if p := r.prov(provider); p != nil {
		p.Quota.Add(req, tok)
	}
}

// Cost returns the USD cost of a request on a target (0 when unpriced).
func (r *Router) StrictBudget() bool { return r.strictBudget }
func (r *Router) Price(t config.Target) (config.Price, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.pricing[t.String()]
	return p, ok
}
func (r *Router) Cost(t config.Target, in, out int64) float64 {
	r.mu.RLock()
	pr := r.pricing[t.Provider+"/"+t.Model]
	r.mu.RUnlock()
	return (float64(in)*pr.In + float64(out)*pr.Out) / 1e6
}

// Priced reports whether a target has a nonzero price entry.
func (r *Router) Priced(t config.Target) bool {
	r.mu.RLock()
	pr := r.pricing[t.Provider+"/"+t.Model]
	r.mu.RUnlock()
	return pr.In > 0 || pr.Out > 0
}

// HasFreeTarget reports whether any target of the named combo is unpriced,
// so a budget cap can still be served for free.
func (r *Router) HasFreeTarget(name string) bool {
	combo, ok := r.Resolve(name)
	if !ok {
		return false
	}
	for _, t := range combo.Targets {
		if !r.Priced(t) {
			return true
		}
	}
	return false
}

// AcceptsKind reports whether any target of the named combo runs on a
// provider of the given kind (adapter.KindAnthropic and so on).
func (r *Router) AcceptsKind(name string, kind adapter.Kind) bool {
	combo, ok := r.Resolve(name)
	if !ok {
		return false
	}
	for _, t := range combo.Targets {
		if p := r.prov(t.Provider); p != nil && p.Kind == kind {
			return true
		}
	}
	return false
}

// TrimTokens returns the configured max estimated input tokens for the named
// combo, and whether trimming is enabled.
func (r *Router) TrimTokens(name string) (int, bool) {
	if c, ok := r.Resolve(name); ok && c.TrimTokens > 0 {
		return c.TrimTokens, true
	}
	return 0, false
}

// TargetKind reports which API shape the provider serving a target speaks, so
// callers can pass a native response through instead of converting it.
func (r *Router) TargetKind(t config.Target) adapter.Kind {
	if p := r.prov(t.Provider); p != nil {
		return p.Kind
	}
	return adapter.KindOpenAI
}

func (r *Router) BreakerState(provider string) string { return r.breaker.State(provider) }

// latencyOf returns the rolling average request latency for a target.
func (r *Router) latencyOf(t config.Target) (time.Duration, bool) {
	return r.lats.get(t)
}

// isCoding reports whether a target is tagged or named as a coding model.
func (r *Router) isCoding(t config.Target) bool {
	tags := "," + strings.ToLower(strings.ReplaceAll(t.Tags, " ", "")) + ","
	if strings.Contains(tags, ",coding,") || strings.Contains(tags, ",code,") {
		return true
	}
	if strings.Contains(tags, ",nocoding,") || strings.Contains(tags, ",notcoding,") {
		return false
	}
	m := strings.ToLower(t.Model)
	return strings.Contains(m, "code") // qwen-coder, deepseek-coder, glyph, ...
}

// Resolve maps a model name to a combo. Order: a combo by that name, the
// built-in auto combos, "provider/model" as an ad hoc single target, then
// aliases (exact names first, then patterns such as "claude-opus-*").
func (r *Router) Resolve(name string) (*Combo, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if c, ok := r.resolve(name); ok {
		return c, true
	}
	for _, a := range r.aliases {
		if matchAlias(a.pat, name) {
			if c, ok := r.resolve(a.target); ok {
				return c, true
			}
		}
	}
	return nil, false
}

func (r *Router) resolve(name string) (*Combo, bool) {
	if c, ok := r.combos[name]; ok {
		return c, true
	}
	if c, ok := r.autoCombo(name); ok {
		return c, true
	}
	if i := strings.Index(name, "/"); i > 0 {
		prov, model := name[:i], name[i+1:]
		if _, ok := r.providers[prov]; ok && model != "" {
			return &Combo{Name: name, Targets: []config.Target{{Provider: prov, Model: model}}, Strategy: Priority{}}, true
		}
	}
	return nil, false
}

// Dispatch sends an OpenAI chat completions body. It is the compatibility
// wrapper around DispatchPayload used by ping, the admin test button and tests.
func (r *Router) Dispatch(ctx context.Context, name string, body []byte) (*Outcome, error) {
	return r.DispatchPayload(ctx, name, Payload{Kind: adapter.KindOpenAI, Body: body})
}

// DispatchPayload picks a target for the request and falls back across
// targets, keys and retries. Fallback only happens before the first response
// byte reaches the client, so streams never get spliced.
func (r *Router) DispatchPayload(ctx context.Context, name string, pl Payload) (*Outcome, error) {
	r.mu.RLock()
	timeout := r.requestTimeout
	r.mu.RUnlock()
	if timeout <= 0 {
		return r.dispatchPayload(ctx, name, pl)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	out, err := r.dispatchPayload(ctx, name, pl)
	if err != nil {
		cancel()
		return nil, err
	}
	// Keep the deadline alive until the caller closes the winning response.
	out.Resp.Body = &respBody{ReadCloser: out.Resp.Body, after: []func(){cancel}}
	return out, nil
}

func (r *Router) dispatchPayload(ctx context.Context, name string, pl Payload) (*Outcome, error) {
	if pl.Kind == "" {
		pl.Kind = adapter.KindOpenAI
	}
	combo, ok := r.Resolve(name)
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrNoCombo, name)
	}
	if r.strictBudget && (pl.Budget == nil || pl.Budget.Ledger == nil || pl.ClientKey == nil) {
		return nil, budget.ErrLedger
	}
	var reasons []string
	var denied error
	capabilitySkips := 0
	policySkips := 0
	protected := r.Protected(pl.ClientKey)
	ordered := combo.Strategy.Order(combo.Targets)
	for _, t := range ordered {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		p := r.prov(t.Provider)
		if p == nil {
			reasons = append(reasons, t.String()+": provider removed")
			continue
		}
		if !r.AllowsProvider(p, pl.ClientKey) {
			policySkips++
			reasons = append(reasons, t.String()+": network policy denied")
			continue
		}
		if r.locks.Locked(t) {
			reasons = append(reasons, t.String()+": model locked out")
			continue
		}
		if p.Quota.Exhausted() {
			reasons = append(reasons, t.String()+": daily quota exhausted")
			continue
		}
		if pl.SkipPriced && r.Priced(t) {
			reasons = append(reasons, t.String()+": paid target skipped (budget cap reached)")
			continue
		}
		body, kind := pl.Body, pl.Kind
		switch {
		case p.Kind == adapter.KindAnthropic:
			if pl.Anthropic != nil {
				body, kind = pl.Anthropic, adapter.KindAnthropic
			} else {
				capabilitySkips++
				reasons = append(reasons, t.String()+": provider needs the Anthropic format")
				continue
			}
		case pl.Kind == adapter.KindAnthropic:
			capabilitySkips++
			reasons = append(reasons, t.String()+": provider does not accept the Anthropic format")
			continue
		}
		if err := r.checkCapability(p, t, kind, body); err != nil {
			capabilitySkips++
			reasons = append(reasons, t.String()+": "+err.Error())
			continue
		}
		if p.Kind == adapter.KindGemini {
			if err := adapter.GeminiCapability(kind, body); err != nil {
				capabilitySkips++
				reasons = append(reasons, t.String()+": "+err.Error())
				continue
			}
		}
		if !r.breaker.Allow(p.Name) {
			reasons = append(reasons, t.String()+": circuit open")
			continue
		}
		b, err := rewriteModel(body, t.Model)
		if err != nil {
			r.breaker.Neutral(p.Name)
			return nil, err
		}
		start := r.now()
		out, err := r.tryTarget(ctx, p, t, b, kind, t.ReasoningEffort, pl, name, combo.Name, protected)
		if err == nil {
			if out.streamResult == nil {
				combo.Strategy.Success(t)
			} else {
				report := out.streamResult
				out.streamResult = func(success bool) bool {
					ok := report(success)
					if ok && success {
						combo.Strategy.Success(t)
					}
					return ok
				}
			}
			r.lats.record(t, r.now().Sub(start))
			out.Trail = append(reasons, t.String()+": ok")
			return out, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, budget.ErrLedger) {
			return nil, err
		}
		if errors.Is(err, egress.ErrDenied) {
			policySkips++
		}
		if errors.Is(err, budget.ErrDenied) {
			denied = err
		}
		reasons = append(reasons, fmt.Sprintf("%s: %v", t, err))
	}
	if denied != nil {
		return nil, denied
	}
	if policySkips == len(ordered) && policySkips > 0 {
		return nil, egress.ErrDenied
	}
	if capabilitySkips == len(ordered) && capabilitySkips > 0 {
		return nil, fmt.Errorf("%w: %s", ErrCapability, strings.Join(reasons, "; "))
	}
	return nil, &AllFailedError{Reasons: reasons}
}

func (r *Router) tryTarget(ctx context.Context, p *Provider, t config.Target, body []byte, kind adapter.Kind, reasoningEffort string, pl Payload, requested, canonical string, protected bool) (*Outcome, error) {
	retries, ttfb, idle := r.settings()
	attempts := p.Keys.Len() + retries
	if attempts < 1 {
		attempts = 1
	}
	var last error = errors.New("no attempt made")
	for i := 0; i < attempts; i++ {
		if ctx.Err() != nil {
			r.breaker.Neutral(p.Name)
			return nil, ctx.Err()
		}
		if i > 0 && r.breaker.Blocked(p.Name) {
			return nil, fmt.Errorf("circuit opened (%v)", last)
		}
		idx, key, ok := p.Keys.Pick()
		if !ok {
			r.breaker.Neutral(p.Name)
			return nil, errors.New("all keys cooling down")
		}
		release, err := p.Limiter.Acquire()
		if err != nil {
			r.breaker.Neutral(p.Name)
			return nil, err
		}
		var reservation *budget.Reservation
		if r.strictBudget {
			price, known := r.Price(t)
			if err := strictRequestBounds(body, kind, price); err != nil {
				release()
				r.breaker.Neutral(p.Name)
				return nil, err
			}
			reservation, err = pl.Budget.Reserve(pl.ClientKey, requested, canonical, t.String(), price, known, kind == adapter.KindEmbeddings)
			if err != nil {
				release()
				r.breaker.Neutral(p.Name)
				return nil, err
			}
		}
		resp, cancel, err := r.attempt(ctx, p, key, body, ttfb, idle, kind, reasoningEffort, protected)
		if err != nil {
			release()
			if ctx.Err() != nil {
				r.breaker.Neutral(p.Name)
				return nil, ctx.Err()
			}
			if errors.Is(err, egress.ErrDenied) {
				r.breaker.Neutral(p.Name)
				return nil, egress.ErrDenied
			}
			if protected {
				err = errors.New("protected upstream connection failed")
			}
			r.breaker.Failure(p.Name)
			r.noteErr(p.Name, err.Error())
			last = err
			r.backoff(ctx, i)
			continue
		}
		now := r.now()
		if ri, ok := ParseRate(resp.Header, now); ok {
			p.Keys.Observe(key, ri)
		}
		code := resp.StatusCode
		switch {
		case code >= 200 && code < 300:
			p.Quota.Add(1, 0)
			var finishOnce sync.Once
			finish := func(success, neutral bool, msg string) bool {
				reported := false
				finishOnce.Do(func() {
					if neutral || ctx.Err() != nil {
						r.breaker.Neutral(p.Name)
						return
					}
					reported = true
					if success {
						r.breaker.Success(p.Name)
						r.noteOK(p.Name)
					} else {
						r.breaker.Failure(p.Name)
						r.noteErr(p.Name, msg)
					}
				})
				return reported
			}
			out := &Outcome{Resp: resp, Target: t, Kind: kind, Reservation: reservation, Protected: protected}
			after := []func(){cancel, release}
			if pl.TrackStream {
				out.streamResult = func(success bool) bool {
					return finish(success, false, "upstream SSE stream incomplete or invalid")
				}
				after = append(after, func() { finish(false, true, "") })
			} else {
				r.breaker.Success(p.Name)
				r.noteOK(p.Name)
			}
			resp.Body = &respBody{ReadCloser: resp.Body, after: after, onReadError: func(err error) {
				msg := err.Error()
				if protected {
					msg = "protected upstream read failed"
				}
				finish(false, false, msg)
			}}
			return out, nil
		case code == http.StatusTooManyRequests:
			p.Keys.Cooldown(idx, retryAfter(resp, now))
			r.breaker.Neutral(p.Name)
			last = fmt.Errorf("key %d rate limited (429)", idx+1)
			r.noteIssue(p.Name, last.Error())
		case code == http.StatusUnauthorized || code == http.StatusForbidden:
			p.Keys.Cooldown(idx, 10*time.Minute)
			r.breaker.Neutral(p.Name)
			last = fmt.Errorf("key %d rejected (%d)", idx+1, code)
			r.noteIssue(p.Name, last.Error())
		case code == http.StatusNotFound:
			r.locks.Lock(t, 5*time.Minute)
			r.breaker.Neutral(p.Name)
			cancel()
			resp.Body.Close()
			release()
			return nil, errors.New("model not found upstream (locked out 5m)")
		case code >= 500:
			r.breaker.Failure(p.Name)
			last = fmt.Errorf("upstream %d", code)
			r.noteErr(p.Name, last.Error())
			cancel()
			resp.Body.Close()
			release()
			r.backoff(ctx, i)
			continue
		default:
			if protected {
				cancel()
				resp.Body.Close()
				resp.Body = io.NopCloser(strings.NewReader(`{"error":{"message":"upstream request rejected","type":"upstream_error"}}`))
				resp.Header = http.Header{"Content-Type": []string{"application/json"}}
				resp.ContentLength = -1
			}
			// Other 4xx are the client's problem: pass them through unchanged in legacy mode.
			r.breaker.Success(p.Name)
			resp.Body = &respBody{ReadCloser: resp.Body, after: []func(){cancel, release}}
			return &Outcome{Resp: resp, Target: t, Kind: kind, Reservation: reservation, Protected: protected}, nil
		}
		cancel()
		resp.Body.Close()
		release()
	}
	return nil, last
}

// attempt performs one upstream call. For 2xx it waits for the first body
// byte (bounded by the first-byte timeout) so a dead stream can still fall
// back. The returned cancel must be called when the body is finished.
func (r *Router) attempt(ctx context.Context, p *Provider, key string, body []byte, ttfb, idle time.Duration, kind adapter.Kind, reasoningEffort string, protected bool) (*http.Response, context.CancelFunc, error) {
	if r.strictBudget {
		ctx = adapter.NoRedirects(ctx)
	}
	actx, cancel := context.WithCancel(ctx)
	timer := time.AfterFunc(ttfb, cancel)
	a := r.adapterOf(p)
	if protected {
		a = p.ProtectedAdapter
		if a == nil {
			timer.Stop()
			cancel()
			return nil, nil, egress.ErrDenied
		}
	}
	resp, err := a.Do(actx, adapter.Request{BaseURL: p.BaseURL, Key: key, Body: body, Kind: kind, ReasoningEffort: reasoningEffort})
	if err != nil {
		timer.Stop()
		cancel()
		return nil, nil, err
	}
	if resp.StatusCode/100 == 2 {
		br := bufio.NewReader(resp.Body)
		if _, perr := br.Peek(1); perr != nil {
			timer.Stop()
			resp.Body.Close()
			cancel()
			return nil, nil, fmt.Errorf("no response bytes: %w", perr)
		}
		resp.Body = struct {
			io.Reader
			io.Closer
		}{br, resp.Body}
	}
	if !timer.Stop() {
		cancel()
		resp.Body.Close()
		return nil, nil, context.DeadlineExceeded
	}
	resp.Body = &idleBody{ReadCloser: resp.Body, idle: idle, cancel: cancel}
	return resp, cancel, nil
}

func (r *Router) backoff(ctx context.Context, i int) {
	d := 2 * time.Second
	if i < 5 {
		d = 100 * time.Millisecond << uint(i)
	}
	if r.sleep != nil {
		r.sleep(d)
		return
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
	}
}

// idleBody bounds each blocked upstream network read without imposing a
// total duration on healthy streams. Cancellation propagates to the transport.
type idleBody struct {
	io.ReadCloser
	idle   time.Duration
	cancel context.CancelFunc
}

func (b *idleBody) Read(p []byte) (int, error) {
	if b.idle <= 0 {
		return b.ReadCloser.Read(p)
	}
	fired := make(chan struct{})
	timer := time.AfterFunc(b.idle, func() { b.cancel(); close(fired) })
	n, err := b.ReadCloser.Read(p)
	if !timer.Stop() {
		<-fired
		return n, context.DeadlineExceeded
	}
	return n, err
}

// retryAfter picks how long to cool a rate-limited key: the Retry-After
// header, else the provider's x-ratelimit reset header, else 30 seconds.
func retryAfter(resp *http.Response, now time.Time) time.Duration {
	if v := resp.Header.Get("Retry-After"); v != "" {
		if s, err := strconv.Atoi(v); err == nil && s > 0 && s <= 3600 {
			return time.Duration(s) * time.Second
		}
	}
	if ri, _ := ParseRate(resp.Header, now); !ri.ResetReq.IsZero() || !ri.ResetTok.IsZero() {
		end := ri.ResetReq
		if ri.ResetTok.After(end) {
			end = ri.ResetTok
		}
		if d := end.Sub(now); d > 0 && d <= time.Hour {
			return d + time.Second
		}
	}
	return 30 * time.Second
}

type respBody struct {
	io.ReadCloser
	after       []func()
	once        sync.Once
	readErrOnce sync.Once
	onReadError func(error)
}

func (b *respBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil && err != io.EOF && b.onReadError != nil {
		b.readErrOnce.Do(func() { b.onReadError(err) })
	}
	return n, err
}

func (b *respBody) Close() error {
	var err error
	b.once.Do(func() {
		err = b.ReadCloser.Close()
		for _, f := range b.after {
			f()
		}
	})
	return err
}

func rewriteModel(body []byte, model string) ([]byte, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, fmt.Errorf("invalid JSON body: %w", err)
	}
	mb, _ := json.Marshal(model)
	m["model"] = mb
	return json.Marshal(m)
}

// ---- Read-only status for the admin UI ----

type ProviderStatus struct {
	Name          string `json:"name"`
	BaseURL       string `json:"base_url"`
	Breaker       string `json:"breaker"`
	Keys          int    `json:"keys"`
	KeysCooling   int    `json:"keys_cooling"`
	Inflight      int    `json:"inflight"`
	TodayRequests int    `json:"today_requests"`
	TodayTokens   int64  `json:"today_tokens"`
	DailyRequests int    `json:"daily_requests"`
	DailyTokens   int64  `json:"daily_tokens"`
	// Headroom comes from the provider's own rate-limit headers (-1 = not reported).
	HasHeadroom bool  `json:"has_headroom"`
	RemRequests int64 `json:"rem_requests"`
	RemTokens   int64 `json:"rem_tokens"`
	ResetInSec  int   `json:"reset_in_sec"`
	HeadroomKey int   `json:"headroom_key"`
	// State is untested, healthy, degraded, limited, open or probing.
	State       string `json:"state"`
	LastOK      string `json:"last_ok"`
	LastIssue   string `json:"last_issue"`
	LastIssueAt string `json:"last_issue_at"`
}

type TargetStatus struct {
	State          string `json:"state"`
	Target         string `json:"target"`
	Breaker        string `json:"breaker"`
	LockedOut      bool   `json:"locked_out"`
	QuotaExhausted bool   `json:"quota_exhausted"`
	NoKeys         bool   `json:"no_keys"`
}

type ComboStatus struct {
	Name     string         `json:"name"`
	Strategy string         `json:"strategy"`
	Targets  []TargetStatus `json:"targets"`
}

func (r *Router) Providers() []ProviderStatus {
	r.mu.RLock()
	snap := make([]*Provider, 0, len(r.providers))
	for _, p := range r.providers {
		snap = append(snap, p)
	}
	r.mu.RUnlock()
	out := []ProviderStatus{}
	for _, p := range snap {
		req, tok := p.Quota.Usage()
		mr, mt := p.Quota.Limits()
		ps := ProviderStatus{
			Name: p.Name, BaseURL: p.BaseURL, Breaker: r.breaker.State(p.Name),
			Keys: p.Keys.Len(), KeysCooling: p.Keys.Cooling(), Inflight: p.Limiter.Inflight(),
			TodayRequests: req, TodayTokens: tok, DailyRequests: mr, DailyTokens: mt,
			RemRequests: -1, RemTokens: -1,
		}
		ps.State, ps.LastOK, ps.LastIssue, ps.LastIssueAt = r.providerState(p.Name)
		if ri, key, ok := p.Keys.Headroom(); ok {
			ps.HasHeadroom, ps.RemRequests, ps.RemTokens, ps.HeadroomKey = true, ri.RemReq, ri.RemTok, key
			end := ri.ResetReq
			if ri.ResetTok.After(end) {
				end = ri.ResetTok
			}
			if d := end.Sub(r.now()); d > 0 {
				ps.ResetInSec = int(d.Seconds()) + 1
			}
		}
		out = append(out, ps)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (r *Router) Combos() []ComboStatus {
	r.mu.RLock()
	csnap := make([]*Combo, 0, len(r.combos))
	for _, c := range r.combos {
		csnap = append(csnap, c)
	}
	r.mu.RUnlock()
	out := []ComboStatus{}
	for _, c := range csnap {
		cs := ComboStatus{Name: c.Name, Strategy: c.StrategyName, Targets: []TargetStatus{}}
		for _, t := range c.Strategy.Order(c.Targets) { // shown in the order they would be tried now
			p := r.prov(t.Provider)
			st, _, _, _ := r.providerState(t.Provider)
			ts := TargetStatus{State: st, Target: t.String(), Breaker: r.breaker.State(t.Provider), LockedOut: r.locks.Locked(t)}
			if p != nil {
				ts.QuotaExhausted, ts.NoKeys = p.Quota.Exhausted(), p.Keys.Len() == 0
			}
			cs.Targets = append(cs.Targets, ts)
		}
		out = append(out, cs)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// ---- Provider health memory (what the UI shows as status) ----

type provHealth struct {
	okAt, errAt, issueAt time.Time
	errMsg, issueMsg     string
}

func (r *Router) h(name string) *provHealth {
	if r.health[name] == nil {
		r.health[name] = &provHealth{}
	}
	return r.health[name]
}

func (r *Router) noteOK(name string) {
	r.hmu.Lock()
	r.h(name).okAt = r.now()
	r.hmu.Unlock()
}

// noteErr records a real failure (5xx, timeout, broken stream).
func (r *Router) noteErr(name, msg string) {
	r.hmu.Lock()
	x := r.h(name)
	x.errAt, x.errMsg = r.now(), msg
	r.hmu.Unlock()
}

// noteIssue records a limit or key problem (429, 401, 403): worth showing,
// but not a sign the provider itself is unhealthy.
func (r *Router) noteIssue(name, msg string) {
	r.hmu.Lock()
	x := r.h(name)
	x.issueAt, x.issueMsg = r.now(), msg
	r.hmu.Unlock()
}

// SeedOK restores the last-success time after a restart from the request log.
func (r *Router) SeedOK(name string, t time.Time) {
	r.hmu.Lock()
	if x := r.h(name); t.After(x.okAt) {
		x.okAt = t
	}
	r.hmu.Unlock()
}

// providerState is one of: untested, healthy, degraded, limited, open, probing.
func (r *Router) providerState(name string) (state, lastOK, lastIssue, lastIssueAt string) {
	r.hmu.Lock()
	x := *r.h(name)
	r.hmu.Unlock()
	ts := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.UTC().Format(time.RFC3339)
	}
	lastOK = ts(x.okAt)
	msg, at := x.errMsg, x.errAt
	if x.issueAt.After(at) {
		msg, at = x.issueMsg, x.issueAt
	}
	lastIssue, lastIssueAt = msg, ts(at)
	switch b := r.breaker.State(name); {
	case b == "open":
		return "open", lastOK, lastIssue, lastIssueAt
	case b == "half-open":
		return "probing", lastOK, lastIssue, lastIssueAt
	}
	latest := x.okAt
	state = "healthy"
	if x.errAt.After(latest) {
		latest, state = x.errAt, "degraded"
	}
	if x.issueAt.After(latest) {
		latest, state = x.issueAt, "limited"
	}
	if latest.IsZero() {
		state = "untested"
	}
	return state, lastOK, lastIssue, lastIssueAt
}

// strictRequestBounds rejects explicit output requests outside the trusted aggregate
// provider ceiling and hosted tools that may carry non-token charges.
func strictRequestBounds(body []byte, kind adapter.Kind, p config.Price) error {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(body, &m); err != nil {
		return fmt.Errorf("%w: invalid request", budget.ErrDenied)
	}
	for _, key := range []string{"max_tokens", "max_completion_tokens", "max_output_tokens"} {
		if v, ok := m[key]; ok && string(v) != "null" {
			var n int64
			if err := json.Unmarshal(v, &n); err != nil || n < 0 || (p.MaxOutputTokens > 0 && n > p.MaxOutputTokens) {
				return fmt.Errorf("%w: output token limit outside configured ceiling", budget.ErrDenied)
			}
		}
	}
	for _, key := range []string{"n", "best_of"} {
		if v, ok := m[key]; ok && string(v) != "null" {
			var n int64
			if err := json.Unmarshal(v, &n); err != nil || n != 1 {
				return fmt.Errorf("%w: multiple completions unsupported in strict budget mode", budget.ErrDenied)
			}
		}
	}
	if kind == adapter.KindResponses {
		var tools []struct {
			Type string `json:"type"`
		}
		if v, ok := m["tools"]; ok {
			if err := json.Unmarshal(v, &tools); err != nil {
				return fmt.Errorf("%w: invalid tools", budget.ErrDenied)
			}
			for _, t := range tools {
				if t.Type != "function" {
					return fmt.Errorf("%w: hosted tools may have non-token fees", budget.ErrDenied)
				}
			}
		}
	}
	return nil
}
