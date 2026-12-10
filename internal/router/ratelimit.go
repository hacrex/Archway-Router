package router

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

// RateInfo is what a provider told us about its rate limits in response
// headers (the x-ratelimit-* family used by OpenAI, Groq and others).
type RateInfo struct {
	RemReq, RemTok     int64     // -1 = not reported
	ResetReq, ResetTok time.Time // zero = not reported
	Seen               time.Time
}

func parseReset(v string, now time.Time) (time.Time, bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return time.Time{}, false
	}
	if d, err := time.ParseDuration(v); err == nil && d >= 0 { // "1s", "6m0s", "7.66s", "20ms"
		return now.Add(d), true
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || f < 0 {
		return time.Time{}, false
	}
	switch {
	case f > 1e12: // epoch milliseconds
		return time.UnixMilli(int64(f)), true
	case f > 1e9: // epoch seconds
		return time.Unix(int64(f), 0), true
	default: // plain seconds from now
		return now.Add(time.Duration(f * float64(time.Second))), true
	}
}

func parseRem(v string) int64 {
	f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil || f < 0 {
		return -1
	}
	return int64(f)
}

func firstHeader(h http.Header, names ...string) string {
	for _, n := range names {
		if v := h.Get(n); v != "" {
			return v
		}
	}
	return ""
}

// ParseRate extracts rate-limit info; ok is false when the provider sent none.
func ParseRate(h http.Header, now time.Time) (RateInfo, bool) {
	ri := RateInfo{RemReq: -1, RemTok: -1, Seen: now}
	if v := firstHeader(h, "x-ratelimit-remaining-requests", "x-ratelimit-remaining"); v != "" {
		ri.RemReq = parseRem(v)
	}
	if v := firstHeader(h, "x-ratelimit-remaining-tokens"); v != "" {
		ri.RemTok = parseRem(v)
	}
	if t, ok := parseReset(firstHeader(h, "x-ratelimit-reset-requests", "x-ratelimit-reset"), now); ok {
		ri.ResetReq = t
	}
	if t, ok := parseReset(firstHeader(h, "x-ratelimit-reset-tokens"), now); ok {
		ri.ResetTok = t
	}
	return ri, ri.RemReq >= 0 || ri.RemTok >= 0
}

// valid reports whether the info is still worth showing or acting on.
func (ri RateInfo) valid(now time.Time) bool {
	end := ri.ResetReq
	if ri.ResetTok.After(end) {
		end = ri.ResetTok
	}
	if end.IsZero() {
		return now.Sub(ri.Seen) < 10*time.Minute
	}
	return now.Before(end)
}

// Observe records headers seen on a response for this key. A key that reports
// zero remaining requests or tokens is cooled until its reset time, so the
// router stops spending a request on a certain 429.
func (k *KeyPool) Observe(key string, ri RateInfo) {
	k.mu.Lock()
	defer k.mu.Unlock()
	idx := -1
	for i, kk := range k.keys {
		if kk == key {
			idx = i
		}
	}
	if idx < 0 {
		return
	}
	if k.info == nil {
		k.info = map[string]RateInfo{}
	}
	k.info[key] = ri
	var until time.Time
	if ri.RemReq == 0 && !ri.ResetReq.IsZero() {
		until = ri.ResetReq
	}
	if ri.RemTok == 0 && ri.ResetTok.After(until) {
		until = ri.ResetTok
	}
	now := k.now()
	if max := now.Add(time.Hour); until.After(max) {
		until = max
	}
	if until.After(now) && until.After(k.until[idx]) {
		k.until[idx] = until
	}
}

// Headroom returns the most recent still-valid observation and its key number.
func (k *KeyPool) Headroom() (RateInfo, int, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	now := k.now()
	var best RateInfo
	bestIdx, ok := 0, false
	for i, key := range k.keys {
		ri, seen := k.info[key]
		if !seen || !ri.valid(now) {
			continue
		}
		if !ok || ri.Seen.After(best.Seen) {
			best, bestIdx, ok = ri, i+1, true
		}
	}
	return best, bestIdx, ok
}
