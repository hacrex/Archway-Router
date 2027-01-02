package localruntime

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/example/archway/internal/hardware"
)

type RatedModel struct {
	Model
	Fit hardware.Fit `json:"fit"`
}
type Snapshot struct {
	Runtime         string         `json:"runtime"`
	Capabilities    Capabilities   `json:"capabilities"`
	Catalog         []CatalogModel `json:"catalog"`
	State           string         `json:"state"`
	Version         string         `json:"version,omitempty"`
	Hardware        hardware.Info  `json:"hardware"`
	Installed       []RatedModel   `json:"installed"`
	Running         []Model        `json:"running"`
	OfflineVerified bool           `json:"offline_verified"`
	Operation       Operation      `json:"operation"`
}
type Operation struct {
	ID       uint64   `json:"id"`
	Action   string   `json:"action,omitempty"`
	Model    string   `json:"model,omitempty"`
	State    string   `json:"state"`
	Progress Progress `json:"progress"`
}
type Service struct {
	client    Adapter
	allowPull bool
	mu        sync.Mutex
	op        Operation
	cancel    context.CancelFunc
	closed    bool
	probe     func(context.Context) hardware.Info
}

var ErrBusy = errors.New("runtime operation already active")
var ErrInvalid = errors.New("invalid runtime operation")
var ErrPolicy = errors.New("runtime operation disallowed by policy")

func NewService(c Adapter, allowPull bool) *Service {
	return &Service{client: c, allowPull: allowPull, op: Operation{State: "idle"}, probe: hardware.Probe}
}
func (s *Service) Operation() Operation { s.mu.Lock(); defer s.mu.Unlock(); return s.op }
func (s *Service) Snapshot(ctx context.Context) Snapshot {
	out := Snapshot{State: "unavailable", Installed: []RatedModel{}, Running: []Model{}, Operation: s.Operation(), Hardware: s.probe(ctx)}
	view := s.client.Inspect(ctx)
	out.Runtime = view.Runtime
	out.State = view.State
	out.Version = view.Version
	out.Capabilities = view.Capabilities
	out.Catalog = view.Catalog
	for _, m := range view.Installed {
		size := m.Size
		if m.RemoteHost != "" || m.RemoteModel != "" || (view.Runtime == Ollama && validModel(m.Name) != nil) {
			size = 0
		}
		out.Installed = append(out.Installed, RatedModel{m, hardware.Estimate(out.Hardware, size)})
	}
	out.Running = view.Running
	out.Operation = s.Operation()
	return out
}
func (s *Service) Start(action, name string, confirm bool) (Operation, error) {
	if s.client.Kind() != Ollama {
		return Operation{}, ErrPolicy
	}
	if validModel(name) != nil {
		return Operation{}, ErrInvalid
	}
	switch action {
	case "pull":
		if !s.allowPull {
			return Operation{}, ErrPolicy
		}
		if !confirm {
			return Operation{}, ErrInvalid
		}
	case "delete":
		if !confirm {
			return Operation{}, ErrInvalid
		}
	case "load", "unload":
	default:
		return Operation{}, ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return Operation{}, ErrPolicy
	}
	if s.cancel != nil {
		return Operation{}, ErrBusy
	}
	timeout := time.Minute
	if action == "pull" {
		timeout = 30 * time.Minute
	} else if action == "load" {
		timeout = 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	s.cancel = cancel
	s.op = Operation{ID: s.op.ID + 1, Action: action, Model: name, State: "running"}
	op := s.op
	go func() {
		defer cancel()
		var err error
		switch action {
		case "pull":
			err = s.client.Pull(ctx, name, func(p Progress) error { s.mu.Lock(); s.op.Progress = p; s.mu.Unlock(); return nil })
		case "delete":
			err = s.client.Delete(ctx, name)
		case "load", "unload":
			err = s.client.SetLoaded(ctx, name, action == "load")
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		switch {
		case err == nil:
			s.op.State = "succeeded"
		case errors.Is(ctx.Err(), context.Canceled):
			s.op.State = "cancelled"
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			s.op.State = "timed_out"
		default:
			s.op.State = "failed"
		}
		s.cancel = nil
	}()
	return op, nil
}
func (s *Service) Cancel(id uint64) (Operation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel == nil || id == 0 || id != s.op.ID {
		return Operation{}, fmt.Errorf("%w: no matching active operation", ErrInvalid)
	}
	s.op.State = "cancelling"
	s.cancel()
	return s.op, nil
}
func (s *Service) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	if s.cancel != nil {
		s.cancel()
	}
}
