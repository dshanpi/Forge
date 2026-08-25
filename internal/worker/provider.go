package worker

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/dshanpi/Forge/internal/domain"
	"github.com/google/uuid"
)

type Capabilities struct {
	Available        bool     `json:"available"`
	Mode             string   `json:"mode"`
	Streaming        bool     `json:"streaming"`
	Interrupt        bool     `json:"interrupt"`
	Continue         bool     `json:"continue"`
	StructuredOutput bool     `json:"structured_output"`
	Tools            []string `json:"tools"`
}

type StartRequest struct {
	WorkerRunID       string
	ProjectID         string
	TaskID            string
	RoleProfile       string
	Workspace         string
	Prompt            string
	AllowedTools      []string
	OutputSchema      string
	ContextManifestID string
}

type Message struct {
	Body string `json:"body"`
}

type Handle struct {
	WorkerID  string `json:"worker_id"`
	SessionID string `json:"session_id"`
}

type Provider interface {
	Name() string
	Capabilities(context.Context) Capabilities
	Start(context.Context, StartRequest) (Handle, error)
	Send(context.Context, string, Message) error
	Status(context.Context, string) (domain.WorkerStatus, error)
	Result(context.Context, string) (json.RawMessage, error)
	Interrupt(context.Context, string) error
	Continue(context.Context, string, Message) error
	Terminate(context.Context, string) error
}

type Registry struct {
	mu        sync.RWMutex
	providers map[string]Provider
}

func NewRegistry(providers ...Provider) *Registry {
	r := &Registry{providers: make(map[string]Provider)}
	for _, p := range providers {
		r.providers[p.Name()] = p
	}
	return r
}

func (r *Registry) Get(name string) (Provider, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.providers[name]
	if !ok {
		return nil, errors.New("worker provider is not configured")
	}
	return p, nil
}

func (r *Registry) List(ctx context.Context) map[string]Capabilities {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make(map[string]Capabilities, len(r.providers))
	for name, p := range r.providers {
		out[name] = p.Capabilities(ctx)
	}
	return out
}

// SimulatedProvider is deterministic and intentionally cannot access the host.
// It is used for development and contract tests until a configured CLI adapter is supplied.
type SimulatedProvider struct {
	ProviderName string
	mu           sync.RWMutex
	runs         map[string]*simulatedRun
}

type simulatedRun struct {
	status domain.WorkerStatus
	result json.RawMessage
}

func NewSimulatedProvider(name string) *SimulatedProvider {
	return &SimulatedProvider{ProviderName: name, runs: make(map[string]*simulatedRun)}
}
func (p *SimulatedProvider) Name() string { return p.ProviderName }
func (p *SimulatedProvider) Capabilities(context.Context) Capabilities {
	return Capabilities{Available: true, Mode: "simulation", Streaming: true, Interrupt: true, Continue: true, StructuredOutput: true, Tools: []string{"fs.read", "fs.edit", "git.diff"}}
}
func (p *SimulatedProvider) Start(ctx context.Context, req StartRequest) (Handle, error) {
	id := req.WorkerRunID
	if id == "" {
		id = uuid.NewString()
	}
	p.mu.Lock()
	p.runs[id] = &simulatedRun{status: domain.WorkerRunning}
	p.mu.Unlock()
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(10 * time.Millisecond):
		}
		var result []byte
		if req.OutputSchema == "worker-analysis-result-v1" {
			result, _ = json.Marshal(map[string]any{"status": "completed", "finding": "simulated provider contract result", "evidence_refs": []string{}, "confidence": 0.0, "recommended_actions": []any{}, "unresolved_questions": []string{"not executed by a real provider"}})
		} else {
			result, _ = json.Marshal(map[string]any{"status": "completed", "summary": "simulated provider contract result", "changed_files": []string{}, "git_diff_stat": "+0 -0", "commands_executed": []string{}, "assumptions": []string{"simulation mode"}, "risks": []string{"not executed by a real provider"}, "verification_request": map[string]any{"validators": []string{}}})
		}
		p.mu.Lock()
		if run := p.runs[id]; run != nil && run.status == domain.WorkerRunning {
			run.status = domain.WorkerCompleted
			run.result = result
		}
		p.mu.Unlock()
	}()
	return Handle{WorkerID: id, SessionID: "sim-" + id}, nil
}
func (p *SimulatedProvider) lookup(id string) (*simulatedRun, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	run := p.runs[id]
	if run == nil {
		return nil, errors.New("worker not found")
	}
	return run, nil
}
func (p *SimulatedProvider) Send(context.Context, string, Message) error { return nil }
func (p *SimulatedProvider) Status(_ context.Context, id string) (domain.WorkerStatus, error) {
	r, e := p.lookup(id)
	if e != nil {
		return "", e
	}
	return r.status, nil
}
func (p *SimulatedProvider) Result(_ context.Context, id string) (json.RawMessage, error) {
	r, e := p.lookup(id)
	if e != nil {
		return nil, e
	}
	if r.status != domain.WorkerCompleted {
		return nil, errors.New("result is not ready")
	}
	return r.result, nil
}
func (p *SimulatedProvider) Interrupt(_ context.Context, id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.runs[id] == nil {
		return errors.New("worker not found")
	}
	p.runs[id].status = domain.WorkerInterrupted
	return nil
}
func (p *SimulatedProvider) Continue(_ context.Context, id string, _ Message) error {
	p.mu.Lock()
	if p.runs[id] == nil {
		p.mu.Unlock()
		return errors.New("worker not found")
	}
	p.runs[id].status = domain.WorkerRunning
	p.mu.Unlock()
	go func() {
		time.Sleep(10 * time.Millisecond)
		p.mu.Lock()
		defer p.mu.Unlock()
		if run := p.runs[id]; run != nil && run.status == domain.WorkerRunning {
			run.status = domain.WorkerCompleted
			if len(run.result) == 0 {
				run.result = json.RawMessage(`{"status":"completed","summary":"continued simulated result","changed_files":[],"git_diff_stat":"+0 -0","commands_executed":[],"assumptions":["simulation mode"],"risks":["not executed by a real provider"],"verification_request":{"validators":[]}}`)
			}
		}
	}()
	return nil
}
func (p *SimulatedProvider) Terminate(_ context.Context, id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.runs[id] == nil {
		return errors.New("worker not found")
	}
	p.runs[id].status = domain.WorkerTerminated
	return nil
}
