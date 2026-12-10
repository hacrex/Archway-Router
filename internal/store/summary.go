package store

import (
	"sort"
	"time"
)

// Class says who an outcome is attributable to.
const (
	ClassOK       = "ok"
	ClassClient   = "client"   // bad request, unknown model, caller hung up
	ClassProvider = "provider" // 5xx, 429 with nowhere to fall back, broken stream
)

// Classify attributes a record. Client mistakes must not drag down the
// provider success rate.
func Classify(r Record) string {
	switch {
	case r.Status == 429 || r.Status >= 500:
		return ClassProvider
	case r.Status >= 400: // includes 499 client closed request
		return ClassClient
	case r.Err != "":
		return ClassProvider // 2xx whose stream broke midway
	}
	return ClassOK
}

// Row is an aggregate over request records for one target.
type Row struct {
	Target       string
	Requests     int
	Errors       int // provider failures
	ClientErrors int // caller mistakes (4xx)
	TokensIn     int64
	TokensOut    int64
	CostUSD      float64
	AvgLatency   int64 // ms
}

// Summarize groups records by target. Requests that never reached a target
// are grouped under their model name with a label that says why.
func Summarize(recs []Record) []Row {
	type acc struct {
		Row
		lat int64
	}
	m := map[string]*acc{}
	for _, r := range recs {
		k := r.Target
		if k == "" {
			if r.Status == 404 {
				k = "(unknown model) " + r.Combo
			} else {
				k = "(no target served) " + r.Combo
			}
		}
		a := m[k]
		if a == nil {
			a = &acc{Row: Row{Target: k}}
			m[k] = a
		}
		a.Requests++
		switch Classify(r) {
		case ClassProvider:
			a.Errors++
		case ClassClient:
			a.ClientErrors++
		}
		a.TokensIn += r.TokensIn
		a.TokensOut += r.TokensOut
		a.CostUSD += r.CostUSD
		a.lat += r.LatencyMS
	}
	rows := make([]Row, 0, len(m))
	for _, a := range m {
		a.AvgLatency = a.lat / int64(a.Requests)
		rows = append(rows, a.Row)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Requests != rows[j].Requests {
			return rows[i].Requests > rows[j].Requests
		}
		return rows[i].Target < rows[j].Target
	})
	return rows
}

// Bucket is one time slice of traffic for the overview chart.
type Bucket struct {
	Start    time.Time `json:"start"`
	Requests int       `json:"requests"`
	Tokens   int64     `json:"tokens"`
	Errors   int       `json:"errors"` // provider failures only
}

// Hourly returns n hourly buckets ending at the hour containing now, oldest first.
func Hourly(recs []Record, now time.Time, n int) []Bucket {
	end := now.UTC().Truncate(time.Hour)
	out := make([]Bucket, n)
	for i := range out {
		out[i].Start = end.Add(-time.Duration(n-1-i) * time.Hour)
	}
	for _, r := range recs {
		idx := n - 1 - int(end.Sub(r.TS.UTC().Truncate(time.Hour))/time.Hour)
		if idx < 0 || idx >= n {
			continue
		}
		out[idx].Requests++
		out[idx].Tokens += r.TokensIn + r.TokensOut
		if Classify(r) == ClassProvider {
			out[idx].Errors++
		}
	}
	return out
}

// KeyUsage aggregates traffic per client key.
type KeyUsage struct {
	KeyID    string    `json:"key_id"`
	Requests int       `json:"requests"`
	Tokens   int64     `json:"tokens"`
	CostUSD  float64   `json:"cost_usd"`
	Errors   int       `json:"errors"`
	Last     time.Time `json:"last_used"`
}

func ByKey(recs []Record) []KeyUsage {
	m := map[string]*KeyUsage{}
	for _, r := range recs {
		u := m[r.KeyID]
		if u == nil {
			u = &KeyUsage{KeyID: r.KeyID}
			m[r.KeyID] = u
		}
		u.Requests++
		u.Tokens += r.TokensIn + r.TokensOut
		u.CostUSD += r.CostUSD
		if Classify(r) == ClassProvider {
			u.Errors++
		}
		if r.TS.After(u.Last) {
			u.Last = r.TS
		}
	}
	out := make([]KeyUsage, 0, len(m))
	for _, u := range m {
		out = append(out, *u)
	}
	// Ties break on most recent use, then id, so the order never jumps between refreshes.
	sort.Slice(out, func(i, j int) bool {
		if out[i].Requests != out[j].Requests {
			return out[i].Requests > out[j].Requests
		}
		if !out[i].Last.Equal(out[j].Last) {
			return out[i].Last.After(out[j].Last)
		}
		return out[i].KeyID < out[j].KeyID
	})
	return out
}
