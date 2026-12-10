package api

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/example/archway/internal/budget"
)

const okUp = `{"choices":[{"message":{"role":"assistant","content":"hi"}}],"usage":{"prompt_tokens":1000000,"completion_tokens":0}}`

func TestBudgetCapRefusesAndIsLogged(t *testing.T) {
	var hits int
	e := setupPriced(t, func(w http.ResponseWriter, r *http.Request) {
		hits++
		io.WriteString(w, okUp)
	})
	e.api.Budget = &budget.Guard{Store: e.st, Daily: 0.5} // one request costs $1.00 (1M tokens at $1/M)
	body := `{"model":"hermes","messages":[{"role":"user","content":"x"}]}`

	r1 := e.post(t, e.token, body)
	r1.Body.Close()
	if r1.StatusCode != 200 {
		t.Fatalf("first request should pass: %d", r1.StatusCode)
	}
	// the guard caches for 5s, so build a fresh one to see the new spend
	e.api.Budget = &budget.Guard{Store: e.st, Daily: 0.5}
	r2 := e.post(t, e.token, body)
	b, _ := io.ReadAll(r2.Body)
	r2.Body.Close()
	if r2.StatusCode != http.StatusPaymentRequired || !strings.Contains(string(b), "budget_exceeded") || !strings.Contains(string(b), "daily budget") {
		t.Fatalf("want 402 budget_exceeded, got %d %s", r2.StatusCode, b)
	}
	if hits != 1 {
		t.Fatalf("a refused request must not reach the provider, hits=%d", hits)
	}
	recs, _ := e.st.Recent(0)
	if last := recs[len(recs)-1]; last.Status != 402 || last.Err == "" {
		t.Fatalf("refusal not logged: %+v", last)
	}
}

func TestNoBudgetMeansNoLimit(t *testing.T) {
	e := setupPriced(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, okUp) })
	for i := 0; i < 3; i++ {
		r := e.post(t, e.token, `{"model":"hermes","messages":[{"role":"user","content":"x"}]}`)
		r.Body.Close()
		if r.StatusCode != 200 {
			t.Fatalf("request %d: %d", i, r.StatusCode)
		}
	}
}
