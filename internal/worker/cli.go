package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"

	"github.com/dshanpi/Forge/internal/domain"
)

type CLIKind string

const (
	CLICodex     CLIKind = "codex"
	CLIClaude    CLIKind = "claude-code"
	CLIHarness   CLIKind = "harness"
	CLIOpenHands CLIKind = "openhands"
	CLIDocsAgent CLIKind = "docsagent"
)

type CLIProvider struct {
	name   string
	kind   CLIKind
	binary string
	mu     sync.RWMutex
	runs   map[string]*cliRun
}

type cliRun struct {
	status domain.WorkerStatus
	result json.RawMessage
	error  string
	cancel context.CancelFunc
}

func NewCLIProvider(name string, kind CLIKind, binary string) *CLIProvider {
	return &CLIProvider{name: name, kind: kind, binary: binary, runs: make(map[string]*cliRun)}
}

func (p *CLIProvider) Name() string { return p.name }
func (p *CLIProvider) Capabilities(context.Context) Capabilities {
	return Capabilities{Available: p.binary != "", Mode: "cli", Streaming: false, Interrupt: true, Continue: false, StructuredOutput: true, Tools: []string{"fs.read", "fs.edit", "git.diff"}}
}

func (p *CLIProvider) Start(_ context.Context, req StartRequest) (Handle, error) {
	if p.binary == "" {
		return Handle{}, errors.New("CLI binary is not configured")
	}
	ctx, cancel := context.WithCancel(context.Background())
	p.mu.Lock()
	if _, exists := p.runs[req.WorkerRunID]; exists {
		p.mu.Unlock()
		cancel()
		return Handle{}, errors.New("worker already exists")
	}
	p.runs[req.WorkerRunID] = &cliRun{status: domain.WorkerRunning, cancel: cancel}
	p.mu.Unlock()
	go p.execute(ctx, req)
	return Handle{WorkerID: req.WorkerRunID, SessionID: string(p.kind) + "-" + req.WorkerRunID}, nil
}

func (p *CLIProvider) execute(ctx context.Context, req StartRequest) {
	result, err := p.runCommand(ctx, req)
	p.mu.Lock()
	defer p.mu.Unlock()
	run := p.runs[req.WorkerRunID]
	if run == nil || run.status == domain.WorkerInterrupted || run.status == domain.WorkerTerminated {
		return
	}
	if err != nil {
		run.status = domain.WorkerProviderError
		run.error = err.Error()
		return
	}
	run.status = domain.WorkerCompleted
	run.result = result
}

func (p *CLIProvider) runCommand(ctx context.Context, req StartRequest) (json.RawMessage, error) {
	schema, err := outputSchema(req.OutputSchema)
	if err != nil {
		return nil, err
	}
	switch p.kind {
	case CLICodex:
		schemaFile, err := os.CreateTemp("", "forge-worker-schema-*.json")
		if err != nil {
			return nil, err
		}
		schemaPath := schemaFile.Name()
		defer os.Remove(schemaPath)
		if _, err := schemaFile.WriteString(schema); err != nil {
			schemaFile.Close()
			return nil, err
		}
		if err := schemaFile.Close(); err != nil {
			return nil, err
		}
		outputFile, err := os.CreateTemp("", "forge-worker-result-*.json")
		if err != nil {
			return nil, err
		}
		outputPath := outputFile.Name()
		outputFile.Close()
		defer os.Remove(outputPath)
		command := exec.CommandContext(ctx, p.binary, "exec", "--cd", req.Workspace, "--sandbox", "workspace-write", "--color", "never", "--output-schema", schemaPath, "--output-last-message", outputPath, "-")
		command.Stdin = strings.NewReader(req.Prompt)
		if output, err := command.CombinedOutput(); err != nil {
			return nil, fmt.Errorf("codex exec: %w: %s", err, truncateOutput(output))
		}
		data, err := os.ReadFile(outputPath)
		if err != nil {
			return nil, err
		}
		return normalizeStructuredResult(data)
	case CLIClaude:
		allowed := claudeAllowedTools(req.AllowedTools)
		args := []string{"-p", "--output-format", "json", "--permission-mode", "acceptEdits", "--no-session-persistence", "--json-schema", schema}
		if allowed != "" {
			args = append(args, "--allowedTools", allowed)
		}
		args = append(args, req.Prompt)
		command := exec.CommandContext(ctx, p.binary, args...)
		command.Dir = req.Workspace
		output, err := command.CombinedOutput()
		if err != nil {
			return nil, fmt.Errorf("claude: %w: %s", err, truncateOutput(output))
		}
		return normalizeClaudeResult(output)
	case CLIHarness, CLIOpenHands, CLIDocsAgent:
		request, err := json.Marshal(map[string]any{"contract_version": "1.0", "worker_run_id": req.WorkerRunID, "project_id": req.ProjectID, "task_id": req.TaskID, "role_profile": req.RoleProfile, "workspace": req.Workspace, "prompt": req.Prompt, "allowed_tools": req.AllowedTools, "output_schema": req.OutputSchema, "context_manifest_id": req.ContextManifestID})
		if err != nil {
			return nil, err
		}
		command := exec.CommandContext(ctx, p.binary)
		command.Dir = req.Workspace
		command.Env = minimalProviderEnvironment()
		command.Stdin = strings.NewReader(string(request))
		output, err := command.CombinedOutput()
		if err != nil {
			return nil, fmt.Errorf("%s adapter: %w: %s", p.kind, err, truncateOutput(output))
		}
		if len(output) > 4<<20 {
			return nil, fmt.Errorf("%s adapter output exceeds 4 MiB", p.kind)
		}
		return normalizeStructuredResult(output)
	default:
		return nil, errors.New("unknown CLI provider kind")
	}
}

func minimalProviderEnvironment() []string {
	allowed := map[string]bool{"PATH": true, "TMPDIR": true, "TEMP": true, "TMP": true, "LANG": true, "LC_ALL": true, "SYSTEMROOT": true}
	values := make([]string, 0, len(allowed))
	for _, item := range os.Environ() {
		key, _, _ := strings.Cut(item, "=")
		if allowed[strings.ToUpper(key)] {
			values = append(values, item)
		}
	}
	return values
}

func (p *CLIProvider) Send(context.Context, string, Message) error {
	return errors.New("CLI provider does not support live messages")
}
func (p *CLIProvider) Continue(context.Context, string, Message) error {
	return errors.New("CLI provider does not support continue")
}
func (p *CLIProvider) Status(_ context.Context, id string) (domain.WorkerStatus, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	run := p.runs[id]
	if run == nil {
		return "", errors.New("worker not found")
	}
	return run.status, nil
}
func (p *CLIProvider) Result(_ context.Context, id string) (json.RawMessage, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	run := p.runs[id]
	if run == nil {
		return nil, errors.New("worker not found")
	}
	if run.status == domain.WorkerProviderError {
		return nil, errors.New(run.error)
	}
	if run.status != domain.WorkerCompleted {
		return nil, errors.New("result is not ready")
	}
	return run.result, nil
}
func (p *CLIProvider) Interrupt(_ context.Context, id string) error {
	return p.stop(id, domain.WorkerInterrupted)
}
func (p *CLIProvider) Terminate(_ context.Context, id string) error {
	return p.stop(id, domain.WorkerTerminated)
}
func (p *CLIProvider) stop(id string, status domain.WorkerStatus) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	run := p.runs[id]
	if run == nil {
		return errors.New("worker not found")
	}
	run.status = status
	if run.cancel != nil {
		run.cancel()
	}
	return nil
}

func outputSchema(id string) (string, error) {
	switch id {
	case "worker-code-result-v1":
		return `{"type":"object","additionalProperties":false,"properties":{"status":{"type":"string","enum":["completed","blocked","failed"]},"summary":{"type":"string"},"changed_files":{"type":"array","items":{"type":"string"}},"git_diff_stat":{"type":"string"},"commands_executed":{"type":"array","items":{"type":"string"}},"assumptions":{"type":"array","items":{"type":"string"}},"risks":{"type":"array","items":{"type":"string"}},"verification_request":{"type":"object","additionalProperties":false,"properties":{"build_profile":{"type":"string"},"validators":{"type":"array","items":{"type":"string"}}},"required":["validators"]}},"required":["status","summary","changed_files","git_diff_stat","commands_executed","assumptions","risks","verification_request"]}`, nil
	case "worker-analysis-result-v1":
		return `{"type":"object","additionalProperties":false,"properties":{"status":{"type":"string","enum":["completed","blocked","failed"]},"finding":{"type":"string"},"evidence_refs":{"type":"array","items":{"type":"string"}},"confidence":{"type":"number","minimum":0,"maximum":1},"recommended_actions":{"type":"array","items":{}},"unresolved_questions":{"type":"array","items":{"type":"string"}}},"required":["status","finding","evidence_refs","confidence","recommended_actions","unresolved_questions"]}`, nil
	default:
		return "", errors.New("unsupported output schema")
	}
}

func claudeAllowedTools(tools []string) string {
	out := make([]string, 0)
	for _, tool := range tools {
		switch tool {
		case "fs.read":
			out = append(out, "Read", "Grep", "Glob")
		case "fs.edit":
			out = append(out, "Edit", "Write")
		case "git.diff":
			out = append(out, "Bash(git diff *)", "Bash(git status *)")
		}
	}
	return strings.Join(out, ",")
}

func normalizeStructuredResult(data []byte) (json.RawMessage, error) {
	trimmed := strings.TrimSpace(string(data))
	trimmed = strings.TrimPrefix(trimmed, "```json")
	trimmed = strings.TrimPrefix(trimmed, "```")
	trimmed = strings.TrimSuffix(trimmed, "```")
	trimmed = strings.TrimSpace(trimmed)
	if !json.Valid([]byte(trimmed)) {
		return nil, errors.New("CLI final response is not valid JSON")
	}
	return json.RawMessage(trimmed), nil
}

func normalizeClaudeResult(data []byte) (json.RawMessage, error) {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(data, &envelope); err != nil {
		return normalizeStructuredResult(data)
	}
	if structured := envelope["structured_output"]; len(structured) > 0 && string(structured) != "null" {
		return normalizeStructuredResult(structured)
	}
	if raw := envelope["result"]; len(raw) > 0 {
		var text string
		if json.Unmarshal(raw, &text) == nil {
			return normalizeStructuredResult([]byte(text))
		}
	}
	return normalizeStructuredResult(data)
}

func truncateOutput(output []byte) string {
	const limit = 4096
	if len(output) > limit {
		output = output[len(output)-limit:]
	}
	return strings.TrimSpace(string(output))
}
