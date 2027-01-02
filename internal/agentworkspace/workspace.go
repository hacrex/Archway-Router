package agentworkspace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/example/archway/internal/agent"
	"github.com/example/archway/internal/mcp"
)

var nameRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,48}$`)

type ToolRef struct {
	Server string `json:"server"`
	Tool   string `json:"tool"`
}
type Profile struct {
	Name           string    `json:"name"`
	Instructions   string    `json:"instructions"`
	Gateway        string    `json:"gateway"`
	Model          string    `json:"model"`
	Execution      string    `json:"execution"`
	Mode           string    `json:"mode"`
	Tools          []ToolRef `json:"tools"`
	Memory         []string  `json:"memory,omitempty"`
	MaxTurns       int       `json:"max_turns"`
	MaxCalls       int       `json:"max_calls"`
	AnswerTokens   int       `json:"answer_tokens"`
	ContextBytes   int       `json:"context_bytes"`
	TotalBytes     int       `json:"total_bytes"`
	TimeoutSeconds int       `json:"timeout_seconds"`
}
type Workflow struct {
	Name  string   `json:"name"`
	Steps []string `json:"steps"`
}
type Stage struct {
	Task    string       `json:"task"`
	State   string       `json:"state"`
	Answer  string       `json:"answer,omitempty"`
	Result  agent.Result `json:"result"`
	Updated time.Time    `json:"updated"`
}
type Job struct {
	ID             string  `json:"id"`
	Profile        string  `json:"profile"`
	Workflow       string  `json:"workflow"`
	ProfileDigest  string  `json:"profile_digest"`
	RegistryDigest string  `json:"registry_digest"`
	Stages         []Stage `json:"stages"`
	Next           int     `json:"next"`
}
type Summary struct {
	Profiles  []string     `json:"profiles"`
	Workflows []string     `json:"workflows"`
	Jobs      []JobSummary `json:"jobs"`
}
type JobSummary struct {
	ID       string `json:"id"`
	Profile  string `json:"profile"`
	Workflow string `json:"workflow"`
	Next     int    `json:"next"`
	Total    int    `json:"total"`
	State    string `json:"state"`
}

func textOK(s string, max int, emptyOK bool) bool {
	return len(s) <= max && utf8.ValidString(s) && (emptyOK || strings.TrimSpace(s) != "")
}
func (p Profile) validate() error {
	if !nameRE.MatchString(p.Name) || !textOK(p.Instructions, 2048, true) || (p.Execution != "local" && p.Execution != "cloud") || (p.Mode != "native" && p.Mode != "json") || len(p.Tools) < 1 || len(p.Tools) > 24 || len(p.Memory) > 8 || p.MaxTurns < 1 || p.MaxTurns > 12 || p.MaxCalls < 0 || p.MaxCalls > 8 || p.AnswerTokens < 64 || p.AnswerTokens > 2048 || p.ContextBytes < 1024 || p.ContextBytes > 32768 || p.TotalBytes < p.ContextBytes || p.TotalBytes > 262144 || p.TimeoutSeconds < 1 || p.TimeoutSeconds > 600 {
		return errors.New("invalid profile")
	}
	if _, err := agent.NewGateway(p.Gateway, p.Model, "validation-only", p.Execution == "cloud"); err != nil {
		return err
	}
	seen := map[ToolRef]bool{}
	for _, t := range p.Tools {
		if t.Server == "" || t.Tool == "" || seen[t] {
			return errors.New("invalid duplicate tool reference")
		}
		seen[t] = true
	}
	for _, m := range p.Memory {
		if !textOK(m, 512, false) {
			return errors.New("invalid memory note")
		}
	}
	return nil
}
func (w Workflow) validate() error {
	if !nameRE.MatchString(w.Name) || len(w.Steps) < 1 || len(w.Steps) > 6 {
		return errors.New("invalid workflow")
	}
	for _, s := range w.Steps {
		if !textOK(s, 2048, false) {
			return errors.New("invalid workflow step")
		}
	}
	return nil
}
func digest(v any) string {
	b, _ := json.Marshal(v)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// Filter is an intersection, never grants permissions missing from the live registry.
func (p Profile) Filter(r mcp.Registry) (mcp.Registry, error) {
	out := mcp.Registry{}
	seen := map[string]int{}
	for _, ref := range p.Tools {
		s, err := r.Select(ref.Server)
		if err != nil {
			return out, err
		}
		if _, err = mcp.MakePlan(s, "call", ref.Tool, json.RawMessage("{}")); err != nil {
			return out, err
		}
		if i, ok := seen[s.ID]; ok {
			out.Servers[i].AllowedTools = append(out.Servers[i].AllowedTools, ref.Tool)
		} else {
			s.AllowedTools = []string{ref.Tool}
			seen[s.ID] = len(out.Servers)
			out.Servers = append(out.Servers, s)
		}
	}
	return out, nil
}
func (s *Store) PutProfile(p Profile) error {
	if err := p.validate(); err != nil {
		return err
	}
	if _, ok := s.state.Profiles[p.Name]; !ok && len(s.state.Profiles) >= 16 {
		return errors.New("profile limit")
	}
	s.state.Profiles[p.Name] = p
	return s.save()
}
func (s *Store) PutWorkflow(w Workflow) error {
	if err := w.validate(); err != nil {
		return err
	}
	if _, ok := s.state.Workflows[w.Name]; !ok && len(s.state.Workflows) >= 16 {
		return errors.New("workflow limit")
	}
	s.state.Workflows[w.Name] = w
	return s.save()
}
func (s *Store) Profile(name string) (Profile, error) {
	p, ok := s.state.Profiles[name]
	if !ok {
		return p, errors.New("profile not found")
	}
	return p, nil
}
func (s *Store) Workflow(name string) (Workflow, error) {
	w, ok := s.state.Workflows[name]
	if !ok {
		return w, errors.New("workflow not found")
	}
	return w, nil
}
func (s *Store) Job(id string) (Job, error) {
	j, ok := s.state.Jobs[id]
	if !ok {
		return j, errors.New("job not found")
	}
	if j.Next < 0 || j.Next > len(j.Stages) || len(j.Stages) < 1 || len(j.Stages) > 6 {
		return j, errors.New("invalid job checkpoint")
	}
	return j, nil
}
func (s *Store) AddMemory(name, note string) error {
	p, err := s.Profile(name)
	if err != nil {
		return err
	}
	p.Memory = append(p.Memory, note)
	return s.PutProfile(p)
}
func (s *Store) ClearMemory(name string) error {
	p, err := s.Profile(name)
	if err != nil {
		return err
	}
	p.Memory = nil
	return s.PutProfile(p)
}
func (s *Store) List() Summary {
	out := Summary{Profiles: []string{}, Workflows: []string{}, Jobs: []JobSummary{}}
	for name := range s.state.Profiles {
		out.Profiles = append(out.Profiles, name)
	}
	for name := range s.state.Workflows {
		out.Workflows = append(out.Workflows, name)
	}
	for _, j := range s.state.Jobs {
		state := "completed"
		if j.Next >= 0 && j.Next < len(j.Stages) {
			state = j.Stages[j.Next].State
		}
		out.Jobs = append(out.Jobs, JobSummary{j.ID, j.Profile, j.Workflow, j.Next, len(j.Stages), state})
	}
	sort.Strings(out.Profiles)
	sort.Strings(out.Workflows)
	sort.Slice(out.Jobs, func(i, j int) bool { return out.Jobs[i].ID < out.Jobs[j].ID })
	return out
}
func (s *Store) Delete(kind, id string) error {
	switch kind {
	case "profile":
		if _, ok := s.state.Profiles[id]; !ok {
			return errors.New("profile not found")
		}
		delete(s.state.Profiles, id)
	case "workflow":
		if _, ok := s.state.Workflows[id]; !ok {
			return errors.New("workflow not found")
		}
		delete(s.state.Workflows, id)
	case "job":
		if _, ok := s.state.Jobs[id]; !ok {
			return errors.New("job not found")
		}
		delete(s.state.Jobs, id)
	default:
		return errors.New("unknown delete kind")
	}
	return s.save()
}
func (s *Store) CreateJob(id, profile, workflow string, r mcp.Registry) (Job, error) {
	var j Job
	if !nameRE.MatchString(id) || len(s.state.Jobs) >= 32 {
		return j, errors.New("invalid job ID or job limit")
	}
	if _, ok := s.state.Jobs[id]; ok {
		return j, errors.New("job already exists")
	}
	p, err := s.Profile(profile)
	if err != nil {
		return j, err
	}
	if err = p.validate(); err != nil {
		return j, err
	}
	w, err := s.Workflow(workflow)
	if err != nil {
		return j, err
	}
	if err = w.validate(); err != nil {
		return j, err
	}
	filtered, err := p.Filter(r)
	if err != nil {
		return j, err
	}
	j = Job{ID: id, Profile: profile, Workflow: workflow, ProfileDigest: digest(p), RegistryDigest: digest(filtered)}
	for _, step := range w.Steps {
		j.Stages = append(j.Stages, Stage{Task: step, State: "pending"})
	}
	s.state.Jobs[id] = j
	return j, s.save()
}

type Preview struct {
	Job          string    `json:"job"`
	Stage        int       `json:"stage"`
	Gateway      string    `json:"gateway"`
	Model        string    `json:"model"`
	Execution    string    `json:"execution"`
	Instructions string    `json:"instructions"`
	Task         string    `json:"task"`
	Tools        []ToolRef `json:"tools"`
}
type StageReview func(context.Context, Preview) (bool, error)
type Runner func(context.Context, *agent.Gateway, mcp.Registry, string, agent.Options, agent.Approver) (agent.Result, error)

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + " [truncated]"
}
func (s *Store) RunNext(ctx context.Context, id string, r mcp.Registry, key, audit string, cloud, cloudOutput bool, review StageReview, approve agent.Approver) (Job, error) {
	return s.runNext(ctx, id, r, key, audit, cloud, cloudOutput, review, approve, agent.Run)
}
func (s *Store) runNext(ctx context.Context, id string, r mcp.Registry, key, audit string, cloud, cloudOutput bool, review StageReview, approve agent.Approver, run Runner) (Job, error) {
	j, err := s.Job(id)
	if s.failed {
		return j, errors.New("workspace write previously failed; close and reopen")
	}
	if err != nil {
		return j, err
	}
	if j.Next == len(j.Stages) {
		return j, errors.New("job already complete")
	}
	if j.Stages[j.Next].State != "pending" {
		return j, errors.New("stage not pending; reconcile blocked or interrupted stage without retry")
	}
	p, err := s.Profile(j.Profile)
	if err != nil {
		return j, err
	}
	if err = p.validate(); err != nil {
		return j, err
	}
	if digest(p) != j.ProfileDigest {
		return j, errors.New("profile changed; create a new job after review")
	}
	filtered, err := p.Filter(r)
	if err != nil {
		return j, err
	}
	if digest(filtered) != j.RegistryDigest {
		return j, errors.New("selected registry changed; create new job after review")
	}
	if cloud != (p.Execution == "cloud") || cloudOutput && !cloud || cloud && j.Next > 0 && !cloudOutput {
		return j, errors.New("profile execution and explicit cloud consent must agree")
	}
	g, err := agent.NewGateway(p.Gateway, p.Model, key, cloud)
	if err != nil {
		return j, err
	}
	var prior string
	if j.Next > 0 {
		prior = clip(j.Stages[j.Next-1].Answer, 2048)
	}
	data, err := json.Marshal(struct {
		Task   string   `json:"task"`
		Memory []string `json:"operator_memory"`
		Prior  string   `json:"untrusted_prior_stage_output,omitempty"`
	}{j.Stages[j.Next].Task, p.Memory, prior})
	if err != nil || len(data) > 8192 {
		return j, errors.New("stage prompt exceeds bounds; revise workflow in new job")
	}
	if review == nil || approve == nil {
		return j, errors.New("interactive review required")
	}
	ok, err := review(ctx, Preview{j.ID, j.Next + 1, p.Gateway, p.Model, p.Execution, p.Instructions, string(data), p.Tools})
	if err != nil {
		return j, err
	}
	if !ok {
		return j, nil
	}
	if ctx.Err() != nil {
		return j, ctx.Err()
	}
	i := j.Next
	// Persist intent before model or tool requests. Any uncertain run is blocked.
	j.Stages[i].State = "running"
	j.Stages[i].Updated = time.Now().UTC()
	s.state.Jobs[id] = j
	if err = s.save(); err != nil {
		return j, err
	}
	res, runErr := run(ctx, g, filtered, string(data), agent.Options{Mode: p.Mode, MaxTurns: p.MaxTurns, MaxCalls: p.MaxCalls, AnswerTokens: p.AnswerTokens, ContextBytes: p.ContextBytes, TotalBytes: p.TotalBytes, Timeout: time.Duration(p.TimeoutSeconds) * time.Second, AllowCloudOutput: cloudOutput, AuditDir: audit, Instructions: p.Instructions}, approve)
	j.Stages[i].Result = res
	j.Stages[i].Answer = res.Answer
	j.Stages[i].Result.Answer = ""
	j.Stages[i].Updated = time.Now().UTC()
	if runErr == nil && res.State == "completed" && textOK(res.Answer, 16384, false) {
		j.Stages[i].State = "completed"
		j.Next++
	} else {
		j.Stages[i].State = "blocked"
	}
	s.state.Jobs[id] = j
	if err = s.save(); err != nil {
		return j, errors.New("checkpoint write failed; operation may have occurred; do not retry")
	}
	return j, runErr
}

// Resolve records a human-verified outcome for a blocked/unknown stage. It never reruns it.
func (s *Store) Resolve(id, answer string) (Job, error) {
	j, err := s.Job(id)
	if err != nil {
		return j, err
	}
	if j.Next >= len(j.Stages) || !textOK(answer, 8192, false) {
		return j, errors.New("invalid resolution")
	}
	st := &j.Stages[j.Next]
	if st.State != "blocked" && st.State != "running" {
		return j, errors.New("only blocked/interrupted stages may be reconciled")
	}
	st.State = "operator_resolved"
	st.Answer = answer
	st.Updated = time.Now().UTC()
	j.Next++
	s.state.Jobs[id] = j
	return j, s.save()
}
