package budget

import (
	"sync"
	"testing"

	"github.com/example/archway/internal/auth"
	"github.com/example/archway/internal/config"
)

func TestConcurrentCapsReloadAndChecks(t *testing.T) {
	g := &Guard{Store: &fakeStore{}}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 1000; i++ {
			g.SetCaps(config.Budget{DailyUSD: float64(i), Keys: map[string]config.Limit{"k": {DailyUSD: 1}}})
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 1000; i++ {
			g.Enabled()
			g.Check()
			g.CheckKey(&auth.Key{ID: "k"})
			g.CheckCombo("c")
			g.Warning()
			g.Caps()
		}
	}()
	wg.Wait()
}
