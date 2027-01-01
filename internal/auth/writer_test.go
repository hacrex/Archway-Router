package auth

import (
	"fmt"
	"sync"
	"testing"
)

func TestIndependentKeyWritersDoNotLoseUpdates(t *testing.T) {
	dir := t.TempDir()
	var wg sync.WaitGroup
	for i := 0; i < 15; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ks, e := Open(dir)
			if e != nil {
				t.Error(e)
				return
			}
			_, _, e = ks.CreateScoped(fmt.Sprint(i), nil, []string{"p"}, "local_only")
			if e != nil {
				t.Error(e)
			}
		}(i)
	}
	wg.Wait()
	ks, e := Open(dir)
	if e != nil {
		t.Fatal(e)
	}
	list, e := ks.List()
	if e != nil || len(list) != 15 {
		t.Fatalf("got %d, %v", len(list), e)
	}
	for _, k := range list {
		if k.NetworkPolicy != "local_only" || !k.AllowsProvider("p") || k.AllowsProvider("q") {
			t.Fatal("scope lost")
		}
	}
}
