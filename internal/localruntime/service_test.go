package localruntime

import (
	"context"
	"errors"
	"fmt"
	"github.com/example/archway/internal/hardware"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestService(t *testing.T) {
	entered := make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/version":
			fmt.Fprint(w, `{"version":"test"}`)
		case "/api/tags":
			fmt.Fprint(w, `{"models":[{"name":"qwen:7b","size":4294967296},{"name":"remote:latest","size":123,"remote_model":"r"}]}`)
		case "/api/ps":
			fmt.Fprint(w, `{"models":[]}`)
		case "/api/pull":
			io.Copy(io.Discard, r.Body)
			close(entered)
			w.Write([]byte("{\"status\":\"pulling\"}\n"))
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer up.Close()
	c, _ := New(up.URL)
	s := NewService(c, true)
	defer s.Close()
	s.probe = func(context.Context) hardware.Info {
		return hardware.Info{AvailableRAM: 8 * hardware.GiB, TotalRAM: 16 * hardware.GiB}
	}
	snap := s.Snapshot(context.Background())
	if snap.State != "ready" || snap.OfflineVerified || len(snap.Installed) != 2 || snap.Installed[0].Fit.RAM != "likely" || snap.Installed[1].Fit.RAM != "unknown" {
		t.Fatal(snap)
	}
	if _, err := s.Start("pull", "qwen:7b", false); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := NewService(c, false).Start("pull", "qwen:7b", true); !errors.Is(err, ErrPolicy) {
		t.Fatal(err)
	}
	op, err := s.Start("pull", "qwen:7b", true)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("pull not started")
	}
	if _, err = s.Start("load", "qwen:7b", false); !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	if _, err = s.Cancel(op.ID + 1); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err = s.Cancel(op.ID); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if s.Operation().State == "cancelled" {
			return
		}
		time.Sleep(time.Millisecond * 10)
	}
	t.Fatal(s.Operation())
}

func TestServiceSuccessAndDegraded(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/version":
			fmt.Fprint(w, `{"version":"test"}`)
		case "/api/tags":
			fmt.Fprint(w, `{"models":[{"name":"m:latest","size":100}]}`)
		case "/api/ps":
			w.WriteHeader(503)
		case "/api/show":
			fmt.Fprint(w, `{}`)
		case "/api/generate":
			fmt.Fprint(w, `{"done":true}`)
		default:
			w.WriteHeader(404)
		}
	}))
	c, _ := New(up.URL)
	s := NewService(c, false)
	defer s.Close()
	s.probe = func(context.Context) hardware.Info { return hardware.Info{} }
	if snap := s.Snapshot(context.Background()); snap.State != "degraded" || len(snap.Installed) != 1 {
		t.Fatal(snap)
	}
	op, err := s.Start("load", "m", false)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && s.Operation().State == "running" {
		time.Sleep(time.Millisecond * 10)
	}
	if got := s.Operation(); got.State != "succeeded" || got.ID != op.ID {
		t.Fatal(got)
	}
	up.Close()
	if snap := s.Snapshot(context.Background()); snap.State != "unavailable" {
		t.Fatal(snap)
	}
}
