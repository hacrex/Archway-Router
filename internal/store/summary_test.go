package store

import (
	"testing"
	"time"
)

func TestClassify(t *testing.T) {
	cases := []struct {
		r    Record
		want string
	}{
		{Record{Status: 200}, ClassOK},
		{Record{Status: 200, Err: "stream interrupted"}, ClassProvider},
		{Record{Status: 500}, ClassProvider},
		{Record{Status: 503}, ClassProvider},
		{Record{Status: 429}, ClassProvider},
		{Record{Status: 404}, ClassClient},
		{Record{Status: 400}, ClassClient},
		{Record{Status: 499}, ClassClient},
	}
	for _, c := range cases {
		if got := Classify(c.r); got != c.want {
			t.Errorf("status %d err %q: %s, want %s", c.r.Status, c.r.Err, got, c.want)
		}
	}
}

func TestSummarizeSplitsErrorsAndLabelsUnrouted(t *testing.T) {
	rows := Summarize([]Record{
		{Target: "a/m", Status: 200, TokensIn: 10, TokensOut: 5, CostUSD: 0.5, LatencyMS: 100},
		{Target: "a/m", Status: 200, TokensIn: 10, TokensOut: 5, CostUSD: 0.5, LatencyMS: 300},
		{Target: "a/m", Status: 500, LatencyMS: 200},
		{Target: "a/m", Status: 400},
		{Combo: "hermes", Status: 503, Err: "all failed"},
		{Combo: "nope", Status: 404, Err: "unknown model"},
	})
	by := map[string]Row{}
	for _, r := range rows {
		by[r.Target] = r
	}
	a := by["a/m"]
	if a.Requests != 4 || a.Errors != 1 || a.ClientErrors != 1 || a.TokensIn != 20 {
		t.Fatalf("%+v", a)
	}
	if by["(no target served) hermes"].Errors != 1 || by["(unknown model) nope"].ClientErrors != 1 {
		t.Fatalf("labels: %+v", by)
	}
}

func TestHourlyAndByKey(t *testing.T) {
	now := time.Date(2026, 12, 8, 10, 30, 0, 0, time.UTC)
	recs := []Record{
		{TS: now.Add(-10 * time.Minute), KeyID: "k1", Status: 200, TokensIn: 5, TokensOut: 5},
		{TS: now.Add(-70 * time.Minute), KeyID: "k1", Status: 500},
		{TS: now.Add(-70 * time.Minute), KeyID: "k2", Status: 404},
		{TS: now.Add(-30 * time.Hour), KeyID: "k2", Status: 200}, // outside the window
	}
	b := Hourly(recs, now, 24)
	if len(b) != 24 || b[23].Requests != 1 || b[23].Tokens != 10 || b[22].Requests != 2 || b[22].Errors != 1 {
		t.Fatalf("buckets: last=%+v prev=%+v", b[23], b[22])
	}
	if b[23].Start != time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC) {
		t.Fatalf("start = %v", b[23].Start)
	}
	u := ByKey(recs)
	if u[0].KeyID != "k1" || u[0].Requests != 2 || u[0].Errors != 1 || u[1].KeyID != "k2" {
		t.Fatalf("%+v", u)
	}
}

func TestSince(t *testing.T) {
	s, err := OpenJSONL(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Now()
	s.LogRequest(Record{TS: now.Add(-48 * time.Hour), Target: "old"})
	s.LogRequest(Record{TS: now, Target: "new", Trail: []string{"a/m: upstream 500", "b/m: ok"}})
	got, _ := s.Since(now.Add(-time.Hour))
	if len(got) != 1 || got[0].Target != "new" || len(got[0].Trail) != 2 {
		t.Fatalf("%+v", got)
	}
}
