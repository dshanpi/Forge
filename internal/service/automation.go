package service

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dshanpi/Forge/internal/domain"
	"github.com/dshanpi/Forge/internal/worker"
	"github.com/google/uuid"
)

var requirementPrefix = regexp.MustCompile(`^\s*(?:[-*+•]+|\d+[.)、]|[一二三四五六七八九十]+[、.)])\s*`)

type SupervisorPlanRequest struct {
	ProjectID   string `json:"project_id"`
	Requirement string `json:"requirement"`
	Provider    string `json:"provider,omitempty"`
}

type PlannedTask struct {
	Key                string   `json:"key"`
	Title              string   `json:"title"`
	Type               string   `json:"type"`
	Priority           string   `json:"priority"`
	Provider           string   `json:"provider,omitempty"`
	RoleProfile        string   `json:"role_profile,omitempty"`
	RiskLevel          string   `json:"risk_level"`
	ReadOnly           bool     `json:"read_only"`
	AutoStart          bool     `json:"auto_start"`
	Dependencies       []string `json:"dependencies,omitempty"`
	RequiredValidators []string `json:"required_validators,omitempty"`
	AllowedTools       []string `json:"allowed_tools,omitempty"`
	OutputSchema       string   `json:"output_schema,omitempty"`
}

type SupervisorPlan struct {
	ProjectID          string            `json:"project_id"`
	Requirement        string            `json:"requirement"`
	Features           []string          `json:"features"`
	Constraints        []string          `json:"constraints"`
	AcceptanceCriteria []string          `json:"acceptance_criteria"`
	Tasks              []PlannedTask     `json:"tasks"`
	ProviderModes      map[string]string `json:"provider_modes"`
}

type AutomationTaskResult struct {
	TaskID      string `json:"task_id"`
	Key         string `json:"key"`
	Title       string `json:"title"`
	Status      string `json:"status"`
	WorkspaceID string `json:"workspace_id,omitempty"`
	WorkerRunID string `json:"worker_run_id,omitempty"`
	Error       string `json:"error,omitempty"`
}

type AutomationResult struct {
	AutomationID string                 `json:"automation_id"`
	ProjectID    string                 `json:"project_id"`
	BaselineID   string                 `json:"baseline_id"`
	Status       string                 `json:"status"`
	Simulation   bool                   `json:"simulation"`
	Tasks        []AutomationTaskResult `json:"tasks"`
	NextGate     string                 `json:"next_gate"`
}

func (o *Orchestrator) PlanRequirement(ctx context.Context, req SupervisorPlanRequest) (SupervisorPlan, error) {
	req.Requirement = strings.TrimSpace(req.Requirement)
	if req.ProjectID == "" || utf8.RuneCountInString(req.Requirement) < 8 {
		return SupervisorPlan{}, fmt.Errorf("%w: project_id and a requirement of at least 8 characters are required", ErrValidation)
	}
	if _, err := o.GetProject(ctx, req.ProjectID); err != nil {
		return SupervisorPlan{}, err
	}
	providers := o.Workers.List(ctx)
	implementation, err := selectProvider(req.Provider, []string{"codex", "codex-sim"}, providers)
	if err != nil {
		return SupervisorPlan{}, err
	}
	reviewerPreference := []string{"claude-code", "claude-code-sim", implementation}
	docsPreference := []string{"docsagent", "docsagent-sim"}
	if strings.HasSuffix(req.Provider, "-sim") {
		reviewerPreference = []string{"claude-code-sim", implementation}
		docsPreference = []string{"docsagent-sim", reviewerPreference[0]}
	}
	reviewer, _ := selectProvider("", reviewerPreference, providers)
	docsPreference = append(docsPreference, reviewer)
	docs, _ := selectProvider("", docsPreference, providers)
	features, constraints, acceptance := decomposeRequirement(req.Requirement)
	summary := features[0]
	if utf8.RuneCountInString(summary) > 42 {
		summary = string([]rune(summary)[:42]) + "…"
	}
	tasks := []PlannedTask{
		{Key: "implementation", Title: "实现需求：" + summary, Type: "code", Priority: "P0", Provider: implementation, RoleProfile: "embedded_application_developer", RiskLevel: "medium", AutoStart: true, RequiredValidators: []string{"build-success", "requirement-acceptance"}, AllowedTools: []string{"fs.read", "fs.edit", "git.diff"}, OutputSchema: "worker-code-result-v1"},
		{Key: "coverage-review", Title: "独立检查需求覆盖与遗漏", Type: "analysis", Priority: "P1", Provider: reviewer, RoleProfile: "requirement_coverage_reviewer", RiskLevel: "low", ReadOnly: true, AutoStart: true, AllowedTools: []string{"fs.read", "git.diff"}, OutputSchema: "worker-analysis-result-v1"},
		{Key: "risk-review", Title: "独立分析失败风险与反证", Type: "analysis", Priority: "P1", Provider: reviewer, RoleProfile: "failure_diagnostic_reviewer", RiskLevel: "low", ReadOnly: true, AutoStart: true, AllowedTools: []string{"fs.read", "git.diff"}, OutputSchema: "worker-analysis-result-v1"},
		{Key: "validation", Title: "执行确定性构建与验收", Type: "validation", Priority: "P0", RiskLevel: "medium", Dependencies: []string{"implementation", "coverage-review", "risk-review"}, RequiredValidators: []string{"build-success", "requirement-acceptance"}},
		{Key: "documentation", Title: "生成文档与交付说明", Type: "docs", Priority: "P1", Provider: docs, RoleProfile: "documentation_writer", RiskLevel: "low", Dependencies: []string{"implementation", "validation"}, RequiredValidators: []string{"docs-required"}, AllowedTools: []string{"fs.read", "git.diff"}, OutputSchema: "worker-analysis-result-v1"},
	}
	modes := make(map[string]string)
	for _, task := range tasks {
		if task.Provider != "" {
			modes[task.Provider] = providers[task.Provider].Mode
		}
	}
	return SupervisorPlan{ProjectID: req.ProjectID, Requirement: req.Requirement, Features: features, Constraints: constraints, AcceptanceCriteria: acceptance, Tasks: tasks, ProviderModes: modes}, nil
}

func selectProvider(requested string, preferred []string, providers map[string]worker.Capabilities) (string, error) {
	if requested != "" {
		capabilities, ok := providers[requested]
		if !ok || !capabilities.Available || !capabilities.StructuredOutput {
			return "", fmt.Errorf("%w: provider %q is unavailable or lacks structured output", ErrConflict, requested)
		}
		return requested, nil
	}
	for _, name := range preferred {
		if capabilities, ok := providers[name]; ok && capabilities.Available && capabilities.StructuredOutput {
			return name, nil
		}
	}
	for name, capabilities := range providers {
		if capabilities.Available && capabilities.StructuredOutput {
			return name, nil
		}
	}
	return "", fmt.Errorf("%w: no structured-output worker provider is available", ErrConflict)
}

func decomposeRequirement(requirement string) ([]string, []string, []string) {
	features := make([]string, 0, 8)
	constraints := make([]string, 0)
	acceptance := make([]string, 0)
	seen := make(map[string]bool)
	for _, raw := range strings.Split(strings.ReplaceAll(requirement, "\r", ""), "\n") {
		line := strings.TrimSpace(requirementPrefix.ReplaceAllString(raw, ""))
		line = strings.TrimSpace(strings.Trim(line, "#>：: "))
		if utf8.RuneCountInString(line) < 4 || seen[line] {
			continue
		}
		seen[line] = true
		lower := strings.ToLower(line)
		if strings.Contains(line, "不得") || strings.Contains(line, "禁止") || strings.Contains(lower, "must not") {
			constraints = append(constraints, line)
		}
		if strings.Contains(line, "验收") || strings.Contains(line, "必须") || strings.Contains(lower, "accept") || strings.Contains(lower, "must ") || strings.Contains(lower, "test") {
			acceptance = append(acceptance, line)
		}
		if len(features) < 8 {
			features = append(features, line)
		}
	}
	if len(features) == 0 {
		features = []string{strings.TrimSpace(requirement)}
	}
	if len(acceptance) == 0 {
		acceptance = []string{"预定义构建成功", "需求覆盖 Validator 通过", "所有结果绑定可审计证据"}
	}
	return features, constraints, acceptance
}

func (o *Orchestrator) ExecuteRequirement(ctx context.Context, req SupervisorPlanRequest, actor, correlation string) (AutomationResult, error) {
	plan, err := o.PlanRequirement(ctx, req)
	if err != nil {
		return AutomationResult{}, err
	}
	project, err := o.GetProject(ctx, req.ProjectID)
	if err != nil {
		return AutomationResult{}, err
	}
	var existing int
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT count(*) FROM requirement_baselines WHERE project_id=? AND sha256=?`, req.ProjectID, hashString(plan.Requirement)).Scan(&existing); err != nil {
		return AutomationResult{}, err
	}
	if existing > 0 {
		return AutomationResult{}, fmt.Errorf("%w: identical requirement baseline already exists", ErrConflict)
	}
	automationID := "AUTO-" + strings.ToUpper(uuid.NewString()[:8])
	featureJSON, _ := json.Marshal(plan.Features)
	constraintJSON, _ := json.Marshal(plan.Constraints)
	baseline, err := o.CreateBaseline(ctx, req.ProjectID, CreateBaselineRequest{
		Version:          "auto-" + time.Now().UTC().Format("20060102-150405") + "-" + strings.ToLower(automationID[5:]),
		SourceFile:       "supervisor-input",
		Content:          plan.Requirement,
		FeatureList:      featureJSON,
		Constraints:      constraintJSON,
		AcceptanceSpecID: "acceptance-" + strings.ToLower(automationID),
		Supersedes:       project.RequirementBaselineID,
	}, actor, correlation)
	if err != nil {
		return AutomationResult{}, err
	}
	if err := o.ConfirmBaseline(ctx, req.ProjectID, baseline.ID, actor, correlation); err != nil {
		return AutomationResult{}, err
	}

	result := AutomationResult{AutomationID: automationID, ProjectID: req.ProjectID, BaselineID: baseline.ID, Status: "running", Tasks: make([]AutomationTaskResult, 0, len(plan.Tasks)), NextGate: "deterministic_validation"}
	keyToID := make(map[string]string, len(plan.Tasks))
	for index, planned := range plan.Tasks {
		keyToID[planned.Key] = fmt.Sprintf("TASK-%s-%02d", automationID, index+1)
	}
	for _, planned := range plan.Tasks {
		dependencies := make([]string, 0, len(planned.Dependencies))
		for _, key := range planned.Dependencies {
			dependencies = append(dependencies, keyToID[key])
		}
		metadata, _ := json.Marshal(map[string]any{"automation_id": automationID, "plan_key": planned.Key, "features": plan.Features, "acceptance_criteria": plan.AcceptanceCriteria})
		task, createErr := o.CreateTask(ctx, req.ProjectID, CreateTaskRequest{ID: keyToID[planned.Key], Title: planned.Title, Type: planned.Type, Priority: planned.Priority, RequirementRefs: []string{baseline.ID}, Dependencies: dependencies, AllowedProviders: compactStrings([]string{planned.Provider}), RequiredValidators: planned.RequiredValidators, RiskLevel: planned.RiskLevel, Metadata: metadata}, "configured-supervisor", correlation)
		item := AutomationTaskResult{TaskID: keyToID[planned.Key], Key: planned.Key, Title: planned.Title, Status: "draft"}
		if createErr != nil {
			item.Status, item.Error = "failed", createErr.Error()
			result.Status = "partial"
			result.Tasks = append(result.Tasks, item)
			continue
		}
		_ = o.RecordSupervisorDecision(ctx, domain.SupervisorDecision{ID: "DEC-" + uuid.NewString(), ProjectID: req.ProjectID, TaskID: task.ID, Action: "create_task", Reason: "需求基线确认后由 Supervisor 生成任务 DAG", RequiredInputs: []string{baseline.ID}, AllowedTools: []string{"task.create", "task.update"}, CompletionContract: json.RawMessage(`{"must_include":["status","evidence_refs"]}`)}, "configured-supervisor", correlation)
		if !planned.AutoStart {
			result.Tasks = append(result.Tasks, item)
			continue
		}
		if err := o.TransitionTask(ctx, task.ID, domain.TaskReady, "supervisor", "configured-supervisor", correlation); err != nil {
			item.Status, item.Error = "blocked", err.Error()
			result.Status = "partial"
			result.Tasks = append(result.Tasks, item)
			continue
		}
		workerID := strings.ToLower(automationID + "-" + planned.Key)
		workspaceItem, err := o.CreateManagedWorkspace(ctx, CreateManagedWorkspaceRequest{ProjectID: req.ProjectID, TaskID: task.ID, WorkerID: workerID, BaseRef: project.DefaultBranch, ReadOnly: planned.ReadOnly}, "configured-supervisor", correlation)
		if err != nil {
			item.Status, item.Error = "blocked", err.Error()
			result.Status = "partial"
			result.Tasks = append(result.Tasks, item)
			continue
		}
		prompt := buildWorkerPrompt(plan, planned, baseline.ID)
		run, err := o.SpawnWorker(ctx, SpawnWorkerRequest{Provider: planned.Provider, ProjectID: req.ProjectID, TaskID: task.ID, RoleProfile: planned.RoleProfile, WorkspaceID: workspaceItem.ID, Prompt: prompt, AllowedTools: planned.AllowedTools, ForbiddenTools: []string{"hardware", "publish", "cross_project_write"}, OutputSchema: planned.OutputSchema}, "configured-supervisor", correlation)
		item.WorkspaceID = workspaceItem.ID
		if err != nil {
			item.Status, item.Error = "blocked", err.Error()
			result.Status = "partial"
			result.Tasks = append(result.Tasks, item)
			continue
		}
		item.Status, item.WorkerRunID = "running", run.ID
		result.Simulation = result.Simulation || plan.ProviderModes[planned.Provider] == "simulation"
		_ = o.RecordSupervisorDecision(ctx, domain.SupervisorDecision{ID: "DEC-" + uuid.NewString(), ProjectID: req.ProjectID, TaskID: task.ID, Action: "spawn_worker", Provider: planned.Provider, RoleProfile: planned.RoleProfile, Reason: "任务满足自动启动条件且工作区隔离已建立", RequiredInputs: []string{baseline.ID, workspaceItem.ID}, AllowedTools: []string{"workspace.create", "worker.spawn", "worker.get_status", "worker.get_result"}, CompletionContract: json.RawMessage(fmt.Sprintf(`{"output_schema":%q}`, planned.OutputSchema))}, "configured-supervisor", correlation)
		result.Tasks = append(result.Tasks, item)
		o.monitorWorker(run.ID, planned.Provider, correlation)
	}
	if err := o.TransitionProject(ctx, req.ProjectID, domain.ProjectActive, "supervisor", "configured-supervisor", correlation); err != nil {
		result.Status = "partial"
	}
	return result, nil
}

func compactStrings(values []string) []string {
	return slices.DeleteFunc(values, func(value string) bool { return value == "" })
}

func buildWorkerPrompt(plan SupervisorPlan, task PlannedTask, baselineID string) string {
	features, _ := json.Marshal(plan.Features)
	acceptance, _ := json.Marshal(plan.AcceptanceCriteria)
	return fmt.Sprintf("Project: %s\nRequirement baseline: %s\nRole: %s\nTask: %s\nFeatures: %s\nAcceptance: %s\nReturn only the configured structured result. Do not operate hardware or publish releases.", plan.ProjectID, baselineID, task.RoleProfile, task.Title, features, acceptance)
}

func (o *Orchestrator) monitorWorker(workerID, providerName, correlation string) {
	go func() {
		provider, err := o.Workers.Get(providerName)
		if err != nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 24*time.Hour)
		defer cancel()
		initial := time.NewTimer(50 * time.Millisecond)
		defer initial.Stop()
		select {
		case <-ctx.Done():
			return
		case <-initial.C:
		}
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			status, statusErr := provider.Status(ctx, workerID)
			if statusErr != nil {
				_ = o.updateWorkerStatus(context.Background(), workerID, domain.WorkerProviderError, "", statusErr.Error(), correlation)
				return
			}
			if status != domain.WorkerRunning && status != domain.WorkerStarting && status != domain.WorkerWaitingTool {
				_, _ = o.RefreshWorker(ctx, workerID, correlation)
				return
			}
			select {
			case <-ctx.Done():
				_ = o.updateWorkerStatus(context.Background(), workerID, domain.WorkerTimedOut, "", "worker exceeded 24 hour monitor timeout", correlation)
				return
			case <-ticker.C:
			}
		}
	}()
}
