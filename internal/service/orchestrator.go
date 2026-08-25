package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dshanpi/Forge/internal/artifact"
	"github.com/dshanpi/Forge/internal/domain"
	"github.com/dshanpi/Forge/internal/events"
	"github.com/dshanpi/Forge/internal/lynx"
	"github.com/dshanpi/Forge/internal/policy"
	"github.com/dshanpi/Forge/internal/store"
	"github.com/dshanpi/Forge/internal/validator"
	"github.com/dshanpi/Forge/internal/worker"
	"github.com/dshanpi/Forge/internal/workspace"
	"github.com/google/uuid"
)

var (
	ErrNotFound     = errors.New("resource not found")
	ErrConflict     = errors.New("resource conflict")
	ErrPolicyDenied = errors.New("policy denied")
	ErrValidation   = errors.New("validation failed")
)

type Limits struct {
	GlobalMaxRunning     int            `json:"global_max_running"`
	PerProjectMaxRunning int            `json:"per_project_max_running"`
	ProviderMaxRunning   map[string]int `json:"provider_max_running"`
}

type Orchestrator struct {
	Store      *store.Store
	Hub        *events.Hub
	Policy     policy.Engine
	Workers    *worker.Registry
	Validator  validator.Engine
	Limits     Limits
	Artifacts  *artifact.Store
	Lynx       lynx.Adapter
	Workspaces *workspace.Manager
}

func New(s *store.Store, hub *events.Hub, workers *worker.Registry) *Orchestrator {
	return &Orchestrator{Store: s, Hub: hub, Workers: workers, Validator: validator.Engine{}, Limits: Limits{GlobalMaxRunning: 8, PerProjectMaxRunning: 3, ProviderMaxRunning: map[string]int{"codex": 4, "claude-code": 4, "docsagent": 2}}}
}

func nowString() string { return time.Now().UTC().Format(time.RFC3339Nano) }
func hashString(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}
func jsonString(v any) string { b, _ := json.Marshal(v); return string(b) }

func (o *Orchestrator) commit(ctx context.Context, mutate func(*sql.Tx) (store.EventInput, error)) (domain.Event, error) {
	var event domain.Event
	err := o.Store.WithTx(ctx, func(tx *sql.Tx) error {
		input, err := mutate(tx)
		if err != nil {
			return err
		}
		event, err = store.AppendEvent(ctx, tx, input)
		return err
	})
	if err == nil {
		o.publishAndAcknowledge(ctx, event)
	}
	return event, err
}

func (o *Orchestrator) publishAndAcknowledge(ctx context.Context, event domain.Event) {
	o.Hub.Publish(event)
	_ = o.Store.MarkOutboxDelivered(ctx, event.ID)
}

// DispatchOutbox republishes events that committed before an earlier process
// could acknowledge delivery. Consumers must deduplicate by event_id.
func (o *Orchestrator) DispatchOutbox(ctx context.Context, limit int) (int, error) {
	events, err := o.Store.ListPendingOutbox(ctx, limit)
	if err != nil {
		return 0, err
	}
	delivered := 0
	for _, event := range events {
		o.Hub.Publish(event)
		if err := o.Store.MarkOutboxDelivered(ctx, event.ID); err != nil {
			return delivered, err
		}
		delivered++
	}
	return delivered, nil
}

type CreateProjectRequest struct {
	ID             string `json:"project_id"`
	Name           string `json:"name"`
	RepositoryURL  string `json:"repository_url"`
	DefaultBranch  string `json:"default_branch"`
	SDKHostID      string `json:"sdk_host_id"`
	BoardProfileID string `json:"board_profile_id"`
	DocsTarget     string `json:"docs_target"`
}

func (o *Orchestrator) CreateProject(ctx context.Context, req CreateProjectRequest, actor, correlation string) (domain.Project, error) {
	if req.ID == "" || req.Name == "" || req.RepositoryURL == "" || req.BoardProfileID == "" {
		return domain.Project{}, fmt.Errorf("%w: project_id, name, repository_url and board_profile_id are required", ErrValidation)
	}
	if req.DefaultBranch == "" {
		req.DefaultBranch = "main"
	}
	now := time.Now().UTC()
	p := domain.Project{ID: req.ID, Name: req.Name, Status: domain.ProjectCreated, RepositoryURL: req.RepositoryURL, DefaultBranch: req.DefaultBranch, SDKHostID: req.SDKHostID, BoardProfileID: req.BoardProfileID, DocsTarget: req.DocsTarget, CreatedAt: now, UpdatedAt: now}
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		_, err := tx.ExecContext(ctx, `INSERT INTO projects(project_id,name,status,repository_url,default_branch,sdk_host_id,board_profile_id,docs_target,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?)`, p.ID, p.Name, p.Status, p.RepositoryURL, p.DefaultBranch, p.SDKHostID, p.BoardProfileID, p.DocsTarget, now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano))
		if err != nil {
			return store.EventInput{}, fmt.Errorf("create project: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO scheduler_project_state(project_id,deficit,updated_at) VALUES(?,0,?)`, p.ID, now.Format(time.RFC3339Nano)); err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "project", AggregateID: p.ID, ProjectID: p.ID, Type: "project.created", ActorType: "user", ActorID: actor, Payload: p, CorrelationID: correlation}, nil
	})
	return p, err
}

func scanProject(row interface{ Scan(...any) error }) (domain.Project, error) {
	var p domain.Project
	var created, updated string
	err := row.Scan(&p.ID, &p.Name, &p.Status, &p.RepositoryURL, &p.DefaultBranch, &p.SDKHostID, &p.BoardProfileID, &p.RequirementBaselineID, &p.AcceptanceSpecID, &p.DocsTarget, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	if err != nil {
		return p, err
	}
	p.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	p.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updated)
	return p, nil
}

const projectColumns = `project_id,name,status,repository_url,default_branch,sdk_host_id,board_profile_id,requirement_baseline_id,acceptance_spec_id,docs_target,created_at,updated_at`

func (o *Orchestrator) GetProject(ctx context.Context, id string) (domain.Project, error) {
	return scanProject(o.Store.DB().QueryRowContext(ctx, `SELECT `+projectColumns+` FROM projects WHERE project_id=?`, id))
}
func (o *Orchestrator) ListProjects(ctx context.Context) ([]domain.Project, error) {
	rows, err := o.Store.DB().QueryContext(ctx, `SELECT `+projectColumns+` FROM projects ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.Project, 0)
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (o *Orchestrator) TransitionProject(ctx context.Context, id string, to domain.ProjectStatus, actorType, actorID, correlation string) error {
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		var from domain.ProjectStatus
		if err := tx.QueryRowContext(ctx, `SELECT status FROM projects WHERE project_id=?`, id).Scan(&from); err != nil {
			return store.EventInput{}, ErrNotFound
		}
		if err := domain.ValidateProjectTransition(from, to); err != nil {
			return store.EventInput{}, fmt.Errorf("%w: %v", ErrValidation, err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE projects SET status=?,updated_at=? WHERE project_id=?`, to, nowString(), id); err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "project", AggregateID: id, ProjectID: id, Type: "project.updated", ActorType: actorType, ActorID: actorID, Payload: map[string]any{"from": from, "to": to}, CorrelationID: correlation}, nil
	})
	return err
}

type CreateBaselineRequest struct {
	Version          string          `json:"version"`
	SourceFile       string          `json:"source_file"`
	Content          string          `json:"content"`
	FeatureList      json.RawMessage `json:"feature_list"`
	Constraints      json.RawMessage `json:"constraints"`
	AcceptanceSpecID string          `json:"acceptance_spec_id"`
	Supersedes       string          `json:"supersedes"`
}

func (o *Orchestrator) CreateBaseline(ctx context.Context, projectID string, req CreateBaselineRequest, actor, correlation string) (domain.RequirementBaseline, error) {
	if req.Version == "" || strings.TrimSpace(req.Content) == "" {
		return domain.RequirementBaseline{}, fmt.Errorf("%w: version and content are required", ErrValidation)
	}
	if _, err := o.GetProject(ctx, projectID); err != nil {
		return domain.RequirementBaseline{}, err
	}
	now := time.Now().UTC()
	b := domain.RequirementBaseline{ID: uuid.NewString(), ProjectID: projectID, Version: req.Version, SourceFile: req.SourceFile, SHA256: hashString(req.Content), Content: req.Content, FeatureList: req.FeatureList, Constraints: req.Constraints, AcceptanceSpecID: req.AcceptanceSpecID, Supersedes: req.Supersedes, CreatedAt: now}
	if len(b.FeatureList) == 0 {
		b.FeatureList = json.RawMessage(`[]`)
	}
	if len(b.Constraints) == 0 {
		b.Constraints = json.RawMessage(`[]`)
	}
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		if req.Supersedes != "" {
			var oldProject string
			if err := tx.QueryRowContext(ctx, `SELECT project_id FROM requirement_baselines WHERE baseline_id=?`, req.Supersedes).Scan(&oldProject); err != nil {
				return store.EventInput{}, fmt.Errorf("superseded baseline: %w", err)
			}
			if oldProject != projectID {
				return store.EventInput{}, fmt.Errorf("%w: superseded baseline belongs to another project", ErrValidation)
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO requirement_baselines(baseline_id,project_id,version,source_file,sha256,content,feature_list_json,constraints_json,acceptance_spec_id,supersedes,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?)`, b.ID, b.ProjectID, b.Version, b.SourceFile, b.SHA256, b.Content, string(b.FeatureList), string(b.Constraints), b.AcceptanceSpecID, b.Supersedes, now.Format(time.RFC3339Nano))
		if err != nil {
			return store.EventInput{}, err
		}
		for index, text := range baselineRequirementTexts(b.FeatureList, b.Content) {
			requirementID := fmt.Sprintf("REQ-%03d", index+1)
			if _, err := tx.ExecContext(ctx, `INSERT INTO requirements(baseline_id,requirement_id,project_id,text,required,created_at) VALUES(?,?,?,?,1,?)`, b.ID, requirementID, projectID, text, now.Format(time.RFC3339Nano)); err != nil {
				return store.EventInput{}, err
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE projects SET status=?,updated_at=? WHERE project_id=? AND status IN ('created','baseline_pending')`, domain.ProjectBaselinePending, now.Format(time.RFC3339Nano), projectID)
		if err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "requirement_baseline", AggregateID: b.ID, ProjectID: projectID, Type: "requirement.baseline_created", ActorType: "user", ActorID: actor, Payload: map[string]any{"baseline_id": b.ID, "version": b.Version, "sha256": b.SHA256}, CorrelationID: correlation}, nil
	})
	return b, err
}

func (o *Orchestrator) ConfirmBaseline(ctx context.Context, projectID, baselineID, actor, correlation string) error {
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		now := nowString()
		var confirmed sql.NullString
		var baselineProject, acceptance string
		if err := tx.QueryRowContext(ctx, `SELECT project_id,confirmed_at,acceptance_spec_id FROM requirement_baselines WHERE baseline_id=?`, baselineID).Scan(&baselineProject, &confirmed, &acceptance); err != nil {
			return store.EventInput{}, ErrNotFound
		}
		if baselineProject != projectID {
			return store.EventInput{}, fmt.Errorf("%w: baseline belongs to another project", ErrValidation)
		}
		if confirmed.Valid {
			return store.EventInput{}, fmt.Errorf("%w: baseline is already confirmed and immutable", ErrConflict)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE requirement_baselines SET confirmed_by=?,confirmed_at=? WHERE baseline_id=?`, actor, now, baselineID); err != nil {
			return store.EventInput{}, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE projects SET requirement_baseline_id=?,acceptance_spec_id=?,status=?,updated_at=? WHERE project_id=?`, baselineID, acceptance, domain.ProjectReady, now, projectID); err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "requirement_baseline", AggregateID: baselineID, ProjectID: projectID, Type: "requirement.baseline_confirmed", ActorType: "user", ActorID: actor, Payload: map[string]string{"baseline_id": baselineID}, CorrelationID: correlation}, nil
	})
	return err
}

type CreateTaskRequest struct {
	ID                 string                  `json:"task_id"`
	BaselineID         string                  `json:"baseline_id"`
	Title              string                  `json:"title"`
	Objective          string                  `json:"objective"`
	Type               string                  `json:"type"`
	Priority           string                  `json:"priority"`
	WriteScope         []string                `json:"write_scope"`
	ExpectedOutputs    json.RawMessage         `json:"expected_outputs"`
	RequirementRefs    []string                `json:"requirement_refs"`
	Dependencies       []string                `json:"dependencies"`
	DependencySpecs    []domain.TaskDependency `json:"dependency_specs"`
	AllowedProviders   []string                `json:"allowed_providers"`
	RequiredValidators []string                `json:"required_validators"`
	RiskLevel          string                  `json:"risk_level"`
	MaxAttempts        int                     `json:"max_attempts"`
	DueAt              *time.Time              `json:"due_at"`
	Metadata           json.RawMessage         `json:"metadata"`
}

func (o *Orchestrator) CreateTask(ctx context.Context, projectID string, req CreateTaskRequest, actor, correlation string) (domain.Task, error) {
	if req.ID == "" {
		req.ID = "TASK-" + strings.ToUpper(strings.ReplaceAll(projectID, "-", "")) + "-" + uuid.NewString()[:8]
	}
	if req.Title == "" || req.Type == "" {
		return domain.Task{}, fmt.Errorf("%w: title and type are required", ErrValidation)
	}
	if req.Objective == "" {
		req.Objective = req.Title
	}
	if req.Priority == "" {
		req.Priority = "P2"
	}
	if req.RiskLevel == "" {
		req.RiskLevel = "medium"
	}
	if req.MaxAttempts <= 0 {
		req.MaxAttempts = 3
	}
	if len(req.ExpectedOutputs) == 0 {
		req.ExpectedOutputs = json.RawMessage(`{}`)
	}
	now := time.Now().UTC()
	t := domain.Task{ID: req.ID, ProjectID: projectID, BaselineID: req.BaselineID, Title: req.Title, Objective: req.Objective, Type: req.Type, Priority: req.Priority, Status: domain.TaskDraft, WriteScope: req.WriteScope, ExpectedOutputs: req.ExpectedOutputs, RequirementRefs: req.RequirementRefs, Dependencies: req.Dependencies, AllowedProviders: req.AllowedProviders, RequiredValidators: req.RequiredValidators, RiskLevel: req.RiskLevel, Metadata: req.Metadata, MaxAttempts: req.MaxAttempts, DueAt: req.DueAt, Version: 1, CreatedAt: now, UpdatedAt: now}
	if len(t.Metadata) == 0 {
		t.Metadata = json.RawMessage(`{}`)
	}
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		var baseline string
		if err := tx.QueryRowContext(ctx, `SELECT requirement_baseline_id FROM projects WHERE project_id=?`, projectID).Scan(&baseline); err != nil {
			return store.EventInput{}, ErrNotFound
		}
		if baseline == "" {
			return store.EventInput{}, fmt.Errorf("%w: project baseline is not confirmed", ErrConflict)
		}
		if t.BaselineID == "" {
			t.BaselineID = baseline
		}
		if t.BaselineID != baseline {
			return store.EventInput{}, fmt.Errorf("%w: task baseline is not current", ErrConflict)
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO tasks(task_id,project_id,baseline_id,title,objective,type,priority,status,write_scope_json,expected_outputs_json,requirement_refs_json,allowed_providers_json,required_validators_json,risk_level,metadata_json,max_attempts,due_at,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, t.ID, t.ProjectID, t.BaselineID, t.Title, t.Objective, t.Type, t.Priority, t.Status, jsonString(t.WriteScope), string(t.ExpectedOutputs), jsonString(t.RequirementRefs), jsonString(t.AllowedProviders), jsonString(t.RequiredValidators), t.RiskLevel, string(t.Metadata), t.MaxAttempts, nullableTime(t.DueAt), now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano))
		if err != nil {
			return store.EventInput{}, err
		}
		dependencies := make([]domain.TaskDependency, 0, len(t.Dependencies)+len(req.DependencySpecs))
		for _, dep := range t.Dependencies {
			dependencies = append(dependencies, domain.TaskDependency{TaskID: t.ID, DependsOnTaskID: dep, Type: "finish_to_start"})
		}
		dependencies = append(dependencies, req.DependencySpecs...)
		seen := map[string]bool{}
		for _, dependency := range dependencies {
			dep := dependency.DependsOnTaskID
			if dependency.Type == "" {
				dependency.Type = "finish_to_start"
			}
			if dep == t.ID || seen[dep] || !slices.Contains([]string{"finish_to_start", "evidence", "soft", "mutex", "same_artifact"}, dependency.Type) {
				return store.EventInput{}, fmt.Errorf("%w: invalid or duplicate task dependency", ErrValidation)
			}
			seen[dep] = true
			var depProject string
			if err := tx.QueryRowContext(ctx, `SELECT project_id FROM tasks WHERE task_id=?`, dep).Scan(&depProject); err != nil {
				return store.EventInput{}, fmt.Errorf("dependency %s: %w", dep, ErrNotFound)
			}
			if depProject != projectID {
				return store.EventInput{}, fmt.Errorf("%w: cross-project task dependency", ErrValidation)
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO task_dependencies(task_id,depends_on_task_id,dependency_type) VALUES(?,?,?)`, t.ID, dep, dependency.Type); err != nil {
				return store.EventInput{}, err
			}
		}
		disposition := requirementDisposition(t.Type)
		traceAll := false
		for _, ref := range t.RequirementRefs {
			if ref == t.BaselineID {
				traceAll = true
				continue
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO requirement_traces(baseline_id,requirement_id,task_id,project_id,disposition,created_at) SELECT baseline_id,requirement_id,?,?,?,? FROM requirements WHERE baseline_id=? AND requirement_id=?`, t.ID, projectID, disposition, now.Format(time.RFC3339Nano), t.BaselineID, ref); err != nil {
				return store.EventInput{}, err
			}
		}
		if traceAll {
			if _, err := tx.ExecContext(ctx, `INSERT INTO requirement_traces(baseline_id,requirement_id,task_id,project_id,disposition,created_at) SELECT baseline_id,requirement_id,?,?,?,? FROM requirements WHERE baseline_id=?`, t.ID, projectID, disposition, now.Format(time.RFC3339Nano), t.BaselineID); err != nil {
				return store.EventInput{}, err
			}
		}
		return store.EventInput{AggregateType: "task", AggregateID: t.ID, ProjectID: projectID, TaskID: t.ID, Type: "task.created", ActorType: "user", ActorID: actor, Payload: t, CorrelationID: correlation}, nil
	})
	return t, err
}

func baselineRequirementTexts(features json.RawMessage, content string) []string {
	var values []string
	if json.Unmarshal(features, &values) == nil {
		values = compactStrings(values)
	}
	if len(values) == 0 {
		for _, line := range strings.Split(content, "\n") {
			line = strings.TrimSpace(line)
			if line != "" {
				values = append(values, line)
			}
		}
	}
	if len(values) == 0 {
		values = []string{strings.TrimSpace(content)}
	}
	return values
}

func requirementDisposition(taskType string) string {
	switch taskType {
	case "validation", "test", "build":
		return "validation"
	case "docs", "documentation":
		return "documentation"
	case "flash", "hardware":
		return "hardware"
	default:
		return "implementation"
	}
}

func nullableTime(value *time.Time) any {
	if value == nil {
		return nil
	}
	return value.UTC().Format(time.RFC3339Nano)
}

func (o *Orchestrator) TransitionTask(ctx context.Context, taskID string, to domain.TaskStatus, actorType, actorID, correlation string) error {
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		var from domain.TaskStatus
		var projectID string
		if err := tx.QueryRowContext(ctx, `SELECT project_id,status FROM tasks WHERE task_id=?`, taskID).Scan(&projectID, &from); err != nil {
			return store.EventInput{}, ErrNotFound
		}
		if err := domain.ValidateTaskTransition(from, to); err != nil {
			return store.EventInput{}, fmt.Errorf("%w: %v", ErrValidation, err)
		}
		if to == domain.TaskReady {
			var currentBaseline, taskBaseline string
			if err := tx.QueryRowContext(ctx, `SELECT p.requirement_baseline_id,t.baseline_id FROM tasks t JOIN projects p ON p.project_id=t.project_id WHERE t.task_id=?`, taskID).Scan(&currentBaseline, &taskBaseline); err != nil {
				return store.EventInput{}, err
			}
			if taskBaseline != currentBaseline {
				return store.EventInput{}, fmt.Errorf("%w: task baseline is stale", ErrConflict)
			}
			var pending int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM task_dependencies d JOIN tasks t ON t.task_id=d.depends_on_task_id WHERE d.task_id=? AND d.dependency_type IN ('finish_to_start','same_artifact') AND t.status NOT IN ('passed','completed')`, taskID).Scan(&pending); err != nil {
				return store.EventInput{}, err
			}
			var missingEvidence int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM task_dependencies d WHERE d.task_id=? AND d.dependency_type='evidence' AND NOT EXISTS (SELECT 1 FROM evidence e WHERE e.task_id=d.depends_on_task_id)`, taskID).Scan(&missingEvidence); err != nil {
				return store.EventInput{}, err
			}
			if pending > 0 || missingEvidence > 0 {
				return store.EventInput{}, fmt.Errorf("%w: task dependencies are incomplete", ErrConflict)
			}
		}
		if to == domain.TaskPassed {
			var validatorsJSON, taskType string
			if err := tx.QueryRowContext(ctx, `SELECT required_validators_json,type FROM tasks WHERE task_id=?`, taskID).Scan(&validatorsJSON, &taskType); err != nil {
				return store.EventInput{}, err
			}
			var validatorIDs []string
			_ = json.Unmarshal([]byte(validatorsJSON), &validatorIDs)
			if len(validatorIDs) == 0 && !slices.Contains([]string{"analysis", "review", "manual"}, taskType) {
				return store.EventInput{}, fmt.Errorf("%w: task has no deterministic validators", ErrConflict)
			}
			for _, validatorID := range validatorIDs {
				var gateStatus string
				var authoritative int
				err := tx.QueryRowContext(ctx, `SELECT status,authoritative FROM gate_records WHERE project_id=? AND task_id=? AND gate_key=? ORDER BY recorded_at DESC LIMIT 1`, projectID, taskID, validatorID).Scan(&gateStatus, &authoritative)
				if err != nil || gateStatus != "pass" || authoritative != 1 {
					return store.EventInput{}, fmt.Errorf("%w: required validator %s has no authoritative PASS", ErrConflict, validatorID)
				}
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE tasks SET status=?,version=version+1,updated_at=? WHERE task_id=?`, to, nowString(), taskID); err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "task", AggregateID: taskID, ProjectID: projectID, TaskID: taskID, Type: "task.updated", ActorType: actorType, ActorID: actorID, Payload: map[string]any{"from": from, "to": to}, CorrelationID: correlation}, nil
	})
	return err
}

func (o *Orchestrator) ListTasks(ctx context.Context, projectID string) ([]map[string]any, error) {
	rows, err := o.Store.DB().QueryContext(ctx, `SELECT task_id,project_id,baseline_id,title,objective,type,priority,status,write_scope_json,expected_outputs_json,requirement_refs_json,allowed_providers_json,required_validators_json,risk_level,metadata_json,max_attempts,attempt_count,no_progress_count,due_at,version,created_at,updated_at FROM tasks WHERE (?='' OR project_id=?) ORDER BY CASE priority WHEN 'P0' THEN 0 WHEN 'P1' THEN 1 ELSE 2 END,created_at`, projectID, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var id, pid, baseline, title, objective, typ, priority, status, writeScope, expected, refs, providers, validators, risk, metadata, created, updated string
		var due sql.NullString
		var maxAttempts, attempts, noProgress, version int
		if err := rows.Scan(&id, &pid, &baseline, &title, &objective, &typ, &priority, &status, &writeScope, &expected, &refs, &providers, &validators, &risk, &metadata, &maxAttempts, &attempts, &noProgress, &due, &version, &created, &updated); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{"task_id": id, "project_id": pid, "baseline_id": baseline, "title": title, "objective": objective, "type": typ, "priority": priority, "status": status, "write_scope": json.RawMessage(writeScope), "expected_outputs": json.RawMessage(expected), "requirement_refs": json.RawMessage(refs), "allowed_providers": json.RawMessage(providers), "required_validators": json.RawMessage(validators), "risk_level": risk, "metadata": json.RawMessage(metadata), "max_attempts": maxAttempts, "attempt_count": attempts, "no_progress_count": noProgress, "due_at": due.String, "version": version, "created_at": created, "updated_at": updated})
	}
	return out, rows.Err()
}

type AcquireLeaseRequest struct {
	ProjectID    string `json:"project_id"`
	TaskID       string `json:"task_id"`
	ResourceType string `json:"resource_type"`
	ResourceID   string `json:"resource_id"`
	Purpose      string `json:"purpose"`
	TTLSeconds   int    `json:"ttl_seconds"`
}

func (o *Orchestrator) AcquireLease(ctx context.Context, req AcquireLeaseRequest, actor, correlation string) (domain.Lease, error) {
	if req.ProjectID == "" || req.TaskID == "" || req.ResourceType == "" || req.ResourceID == "" {
		return domain.Lease{}, fmt.Errorf("%w: incomplete lease scope", ErrValidation)
	}
	if req.TTLSeconds <= 0 || req.TTLSeconds > 86400 {
		req.TTLSeconds = 1800
	}
	if err := o.ExpireLeases(ctx, actor, correlation); err != nil {
		return domain.Lease{}, err
	}
	now := time.Now().UTC()
	l := domain.Lease{ID: uuid.NewString(), ProjectID: req.ProjectID, TaskID: req.TaskID, ResourceType: req.ResourceType, ResourceID: req.ResourceID, Purpose: req.Purpose, Status: "active", ExpiresAt: now.Add(time.Duration(req.TTLSeconds) * time.Second), HeartbeatAt: &now, CreatedAt: now}
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		var taskProject string
		if err := tx.QueryRowContext(ctx, `SELECT project_id FROM tasks WHERE task_id=?`, req.TaskID).Scan(&taskProject); err != nil {
			return store.EventInput{}, ErrNotFound
		}
		if taskProject != req.ProjectID {
			return store.EventInput{}, fmt.Errorf("%w: task belongs to another project", ErrValidation)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO resource_fencing_counters(resource_type,resource_id,last_token,updated_at) VALUES(?,?,1,?) ON CONFLICT(resource_type,resource_id) DO UPDATE SET last_token=last_token+1,updated_at=excluded.updated_at`, l.ResourceType, l.ResourceID, now.Format(time.RFC3339Nano)); err != nil {
			return store.EventInput{}, err
		}
		if err := tx.QueryRowContext(ctx, `SELECT last_token FROM resource_fencing_counters WHERE resource_type=? AND resource_id=?`, l.ResourceType, l.ResourceID).Scan(&l.FencingToken); err != nil {
			return store.EventInput{}, err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO resource_leases(lease_id,project_id,task_id,resource_type,resource_id,purpose,status,fencing_token,expires_at,heartbeat_at,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?)`, l.ID, l.ProjectID, l.TaskID, l.ResourceType, l.ResourceID, l.Purpose, l.Status, l.FencingToken, l.ExpiresAt.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano), l.CreatedAt.Format(time.RFC3339Nano))
		if err != nil {
			return store.EventInput{}, fmt.Errorf("%w: resource already leased", ErrConflict)
		}
		return store.EventInput{AggregateType: "lease", AggregateID: l.ID, ProjectID: l.ProjectID, TaskID: l.TaskID, Type: "lease.acquired", ActorType: "orchestrator", ActorID: actor, Payload: l, CorrelationID: correlation}, nil
	})
	return l, err
}

// ExpireLeases invalidates elapsed leases before resources are considered for
// allocation. Raising the fence is part of the same transaction as expiry.
func (o *Orchestrator) ExpireLeases(ctx context.Context, actor, correlation string) error {
	var committed []domain.Event
	now := nowString()
	err := o.Store.WithTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT lease_id,project_id,task_id,resource_type,resource_id FROM resource_leases WHERE status='active' AND expires_at<=?`, now)
		if err != nil {
			return err
		}
		type expiredLease struct{ id, projectID, taskID, resourceType, resourceID string }
		var expired []expiredLease
		for rows.Next() {
			var item expiredLease
			if err := rows.Scan(&item.id, &item.projectID, &item.taskID, &item.resourceType, &item.resourceID); err != nil {
				rows.Close()
				return err
			}
			expired = append(expired, item)
		}
		if err := rows.Close(); err != nil {
			return err
		}
		for _, item := range expired {
			if _, err := tx.ExecContext(ctx, `INSERT INTO resource_fencing_counters(resource_type,resource_id,last_token,updated_at) VALUES(?,?,1,?) ON CONFLICT(resource_type,resource_id) DO UPDATE SET last_token=last_token+1,updated_at=excluded.updated_at`, item.resourceType, item.resourceID, now); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE resource_leases SET status='expired',released_at=? WHERE lease_id=? AND status='active'`, now, item.id); err != nil {
				return err
			}
			var token int64
			if err := tx.QueryRowContext(ctx, `SELECT last_token FROM resource_fencing_counters WHERE resource_type=? AND resource_id=?`, item.resourceType, item.resourceID).Scan(&token); err != nil {
				return err
			}
			event, err := store.AppendEvent(ctx, tx, store.EventInput{AggregateType: "lease", AggregateID: item.id, ProjectID: item.projectID, TaskID: item.taskID, Type: "lease.expired", ActorType: "system", ActorID: actor, Payload: map[string]any{"lease_id": item.id, "fencing_token": token}, CorrelationID: correlation})
			if err != nil {
				return err
			}
			committed = append(committed, event)
		}
		return nil
	})
	if err == nil {
		for _, event := range committed {
			o.publishAndAcknowledge(ctx, event)
		}
	}
	return err
}

type RenewLeaseRequest struct {
	FencingToken int64 `json:"fencing_token"`
	TTLSeconds   int   `json:"ttl_seconds"`
}

// RenewLease extends only the currently fenced lease. A delayed heartbeat from
// an old owner can never revive or extend a lease after the resource is re-let.
func (o *Orchestrator) RenewLease(ctx context.Context, id string, req RenewLeaseRequest, actor, correlation string) (domain.Lease, error) {
	if req.FencingToken <= 0 {
		return domain.Lease{}, fmt.Errorf("%w: fencing_token is required", ErrValidation)
	}
	if req.TTLSeconds <= 0 || req.TTLSeconds > 86400 {
		req.TTLSeconds = 60
	}
	now := time.Now().UTC()
	expires := now.Add(time.Duration(req.TTLSeconds) * time.Second)
	var lease domain.Lease
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		var currentToken int64
		var created, oldExpiry string
		if err := tx.QueryRowContext(ctx, `SELECT l.project_id,l.task_id,l.resource_type,l.resource_id,l.purpose,l.status,l.fencing_token,l.created_at,l.expires_at,c.last_token FROM resource_leases l JOIN resource_fencing_counters c ON c.resource_type=l.resource_type AND c.resource_id=l.resource_id WHERE l.lease_id=?`, id).Scan(&lease.ProjectID, &lease.TaskID, &lease.ResourceType, &lease.ResourceID, &lease.Purpose, &lease.Status, &lease.FencingToken, &created, &oldExpiry, &currentToken); err != nil {
			return store.EventInput{}, ErrNotFound
		}
		previousExpiry, parseErr := time.Parse(time.RFC3339Nano, oldExpiry)
		if parseErr != nil || !now.Before(previousExpiry) || lease.Status != "active" || lease.FencingToken != req.FencingToken || currentToken != req.FencingToken {
			return store.EventInput{}, fmt.Errorf("%w: stale or inactive lease", ErrPolicyDenied)
		}
		result, err := tx.ExecContext(ctx, `UPDATE resource_leases SET expires_at=?,heartbeat_at=? WHERE lease_id=? AND status='active' AND fencing_token=?`, expires.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano), id, req.FencingToken)
		if err != nil {
			return store.EventInput{}, err
		}
		affected, _ := result.RowsAffected()
		if affected != 1 {
			return store.EventInput{}, fmt.Errorf("%w: lease heartbeat lost a concurrent race", ErrConflict)
		}
		lease.ID, lease.ExpiresAt, lease.HeartbeatAt = id, expires, &now
		lease.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
		return store.EventInput{AggregateType: "lease", AggregateID: id, ProjectID: lease.ProjectID, TaskID: lease.TaskID, Type: "lease.heartbeat", ActorType: "orchestrator", ActorID: actor, Payload: map[string]any{"lease_id": id, "fencing_token": lease.FencingToken, "expires_at": expires}, CorrelationID: correlation}, nil
	})
	return lease, err
}
func (o *Orchestrator) ReleaseLease(ctx context.Context, id, actor, correlation string) error {
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		var projectID, taskID, status string
		if err := tx.QueryRowContext(ctx, `SELECT project_id,task_id,status FROM resource_leases WHERE lease_id=?`, id).Scan(&projectID, &taskID, &status); err != nil {
			return store.EventInput{}, ErrNotFound
		}
		if status != "active" {
			return store.EventInput{}, fmt.Errorf("%w: lease is not active", ErrConflict)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE resource_leases SET status='released',released_at=? WHERE lease_id=?`, nowString(), id); err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "lease", AggregateID: id, ProjectID: projectID, TaskID: taskID, Type: "lease.released", ActorType: "orchestrator", ActorID: actor, Payload: map[string]string{"lease_id": id}, CorrelationID: correlation}, nil
	})
	return err
}

type CreateOperationRequest struct {
	Kind           string          `json:"kind"`
	ProjectID      string          `json:"project_id"`
	TaskID         string          `json:"task_id"`
	RiskLevel      string          `json:"risk_level"`
	Parameters     json.RawMessage `json:"parameters"`
	IdempotencyKey string          `json:"-"`
}

func (o *Orchestrator) CreateOperation(ctx context.Context, req CreateOperationRequest, actor, correlation string) (domain.Operation, error) {
	if req.Kind == "" || req.IdempotencyKey == "" {
		return domain.Operation{}, fmt.Errorf("%w: kind and Idempotency-Key are required", ErrValidation)
	}
	if len(req.Parameters) == 0 {
		req.Parameters = json.RawMessage(`{}`)
	}
	if req.RiskLevel == "" {
		req.RiskLevel = "medium"
	}
	paramsHash := hashString(string(req.Parameters))
	decision := o.Policy.Evaluate(policy.Request{ActorType: "user", ActorID: actor, ProjectID: req.ProjectID, TaskID: req.TaskID, Tool: req.Kind, RiskLevel: req.RiskLevel})
	status := "queued"
	if decision.RequiresApproval {
		status = "pending_approval"
	} else if !decision.Allowed {
		return domain.Operation{}, fmt.Errorf("%w: %s", ErrPolicyDenied, decision.Reason)
	}
	now := time.Now().UTC()
	op := domain.Operation{ID: uuid.NewString(), Kind: req.Kind, ProjectID: req.ProjectID, TaskID: req.TaskID, RiskLevel: req.RiskLevel, Status: status, Parameters: req.Parameters, ParametersHash: paramsHash, CorrelationID: correlation, CreatedAt: now, UpdatedAt: now}
	var existing domain.Operation
	var committedEvent domain.Event
	err := o.Store.WithTx(ctx, func(tx *sql.Tx) error {
		row := tx.QueryRowContext(ctx, `SELECT operation_id,kind,project_id,task_id,risk_level,status,parameters_json,parameters_hash,correlation_id,error,created_at,updated_at FROM operations WHERE idempotency_key=?`, req.IdempotencyKey)
		var params, created, updated string
		if scanErr := row.Scan(&existing.ID, &existing.Kind, &existing.ProjectID, &existing.TaskID, &existing.RiskLevel, &existing.Status, &params, &existing.ParametersHash, &existing.CorrelationID, &existing.Error, &created, &updated); scanErr == nil {
			existing.Parameters = json.RawMessage(params)
			existing.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
			existing.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updated)
			return nil
		} else if !errors.Is(scanErr, sql.ErrNoRows) {
			return scanErr
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO operations(operation_id,kind,project_id,task_id,risk_level,status,parameters_json,parameters_hash,correlation_id,idempotency_key,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, op.ID, op.Kind, op.ProjectID, op.TaskID, op.RiskLevel, op.Status, string(op.Parameters), op.ParametersHash, op.CorrelationID, req.IdempotencyKey, now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano)); err != nil {
			return err
		}
		var err error
		committedEvent, err = store.AppendEvent(ctx, tx, store.EventInput{AggregateType: "operation", AggregateID: op.ID, ProjectID: op.ProjectID, TaskID: op.TaskID, Type: "operation.created", ActorType: "user", ActorID: actor, Payload: map[string]any{"operation": op, "policy": decision}, CorrelationID: correlation})
		return err
	})
	if existing.ID != "" {
		if existing.ParametersHash != paramsHash {
			return domain.Operation{}, fmt.Errorf("%w: idempotency key reused with different parameters", ErrConflict)
		}
		return existing, nil
	}
	if err == nil {
		o.publishAndAcknowledge(ctx, committedEvent)
	}
	return op, err
}

func (o *Orchestrator) ApproveOperation(ctx context.Context, operationID, actor, reason, correlation string) (string, error) {
	approvalID := uuid.NewString()
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		var status, risk, hash, projectID, taskID string
		if err := tx.QueryRowContext(ctx, `SELECT status,risk_level,parameters_hash,project_id,task_id FROM operations WHERE operation_id=?`, operationID).Scan(&status, &risk, &hash, &projectID, &taskID); err != nil {
			return store.EventInput{}, ErrNotFound
		}
		if status != "pending_approval" {
			return store.EventInput{}, fmt.Errorf("%w: operation does not await approval", ErrConflict)
		}
		expires := time.Now().UTC().Add(15 * time.Minute).Format(time.RFC3339Nano)
		if _, err := tx.ExecContext(ctx, `INSERT INTO user_approvals(approval_id,operation_id,action_hash,status,requested_at,expires_at,decided_by,decided_at,reason) VALUES(?,?,?,'approved',?,?,?,?,?)`, approvalID, operationID, hash, nowString(), expires, actor, nowString(), reason); err != nil {
			return store.EventInput{}, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE operations SET status='queued',updated_at=? WHERE operation_id=? AND parameters_hash=?`, nowString(), operationID, hash); err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "approval", AggregateID: approvalID, ProjectID: projectID, TaskID: taskID, Type: "approval.approved", ActorType: "user", ActorID: actor, Payload: map[string]string{"approval_id": approvalID, "operation_id": operationID, "action_hash": hash}, CorrelationID: correlation}, nil
	})
	return approvalID, err
}

type RunValidatorRequest struct {
	ProjectID        string           `json:"project_id"`
	TaskID           string           `json:"task_id"`
	AcceptanceSpecID string           `json:"acceptance_spec_id"`
	Rules            []validator.Rule `json:"rules"`
	Facts            validator.Facts  `json:"facts"`
	TargetType       string           `json:"target_type"`
	TargetID         string           `json:"target_id"`
	TargetDigest     string           `json:"target_digest"`
	ValidatorVersion string           `json:"validator_version"`
	Environment      string           `json:"environment"`
	EvidenceRefs     []string         `json:"evidence_refs"`
}

func (o *Orchestrator) RunValidator(ctx context.Context, req RunValidatorRequest, actor, correlation string) (string, []domain.ValidatorResult, string, error) {
	if req.ProjectID == "" || req.AcceptanceSpecID == "" || len(req.Rules) == 0 {
		return nilResult("project_id, acceptance_spec_id and at least one rule are required")
	}
	if req.ValidatorVersion == "" {
		req.ValidatorVersion = "v1"
	}
	if req.TargetType == "" {
		req.TargetType = "acceptance"
	}
	if req.Environment == "" {
		req.Environment = "unspecified"
	}
	if req.Environment != "real" && req.Environment != "simulated" && req.Environment != "unspecified" {
		return nilResult("invalid validator environment")
	}
	allEvidenceAuthoritative := len(req.EvidenceRefs) > 0
	for _, evidenceID := range req.EvidenceRefs {
		var evidenceProject, evidenceTask string
		var evidenceAuthoritative int
		if err := o.Store.DB().QueryRowContext(ctx, `SELECT project_id,task_id,authoritative FROM evidence WHERE evidence_id=?`, evidenceID).Scan(&evidenceProject, &evidenceTask, &evidenceAuthoritative); err != nil || evidenceProject != req.ProjectID || req.TaskID != "" && evidenceTask != "" && evidenceTask != req.TaskID {
			return nilResult("validator evidence is missing or crosses scope")
		}
		allEvidenceAuthoritative = allEvidenceAuthoritative && evidenceAuthoritative == 1
	}
	runID := uuid.NewString()
	results := o.Validator.Run(ctx, req.Rules, req.Facts)
	status := validator.Aggregate(results)
	authoritative := req.Environment == "real" && status == "pass" && allEvidenceAuthoritative
	resultKey := hashString(req.TargetType + "\x00" + req.TargetID + "\x00" + req.TargetDigest + "\x00" + req.ValidatorVersion)
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		now := nowString()
		if _, err := tx.ExecContext(ctx, `INSERT INTO validator_runs(validator_run_id,project_id,task_id,acceptance_spec_id,status,target_type,target_id,target_digest,validator_version,environment,authoritative,evidence_refs_json,result_key,started_at,ended_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, runID, req.ProjectID, req.TaskID, req.AcceptanceSpecID, status, req.TargetType, req.TargetID, req.TargetDigest, req.ValidatorVersion, req.Environment, authoritative, jsonString(req.EvidenceRefs), resultKey, now, now); err != nil {
			return store.EventInput{}, err
		}
		for _, r := range results {
			if _, err := tx.ExecContext(ctx, `INSERT INTO validator_results(validator_run_id,rule_id,status,message,evidence_refs_json,details_json) VALUES(?,?,?,?,?,?)`, runID, r.RuleID, r.Status, r.Message, jsonString(r.EvidenceRefs), string(r.Details)); err != nil {
				return store.EventInput{}, err
			}
		}
		return store.EventInput{AggregateType: "validator_run", AggregateID: runID, ProjectID: req.ProjectID, TaskID: req.TaskID, Type: "validator.result", ActorType: "validator", ActorID: actor, Payload: map[string]any{"status": status, "results": results, "environment": req.Environment, "authoritative": authoritative, "evidence_refs": req.EvidenceRefs, "result_key": resultKey}, CorrelationID: correlation}, nil
	})
	if err == nil {
		for _, result := range results {
			if _, gateErr := o.RecordGate(ctx, RecordGateRequest{ProjectID: req.ProjectID, TaskID: req.TaskID, GateKey: result.RuleID, GateType: req.TargetType, Status: result.Status, Environment: req.Environment, SourceType: "validator", SourceID: runID, EvidenceRefs: req.EvidenceRefs, Details: result.Details}, actor, correlation); gateErr != nil {
				return runID, results, status, gateErr
			}
		}
	}
	return runID, results, status, err
}
func nilResult(message string) (string, []domain.ValidatorResult, string, error) {
	return "", nil, "", fmt.Errorf("%w: %s", ErrValidation, message)
}

// ReconcileAfterRestart never repeats external side effects. It makes uncertainty visible.
func (o *Orchestrator) ReconcileAfterRestart(ctx context.Context) error {
	var committed []domain.Event
	err := o.Store.WithTx(ctx, func(tx *sql.Tx) error {
		now := nowString()
		type recoveryItem struct {
			id, projectID, taskID, correlation, resourceType, resourceID string
		}
		collect := func(query string) ([]recoveryItem, error) {
			rows, err := tx.QueryContext(ctx, query)
			if err != nil {
				return nil, err
			}
			defer rows.Close()
			var items []recoveryItem
			for rows.Next() {
				var item recoveryItem
				if err := rows.Scan(&item.id, &item.projectID, &item.taskID, &item.correlation, &item.resourceType, &item.resourceID); err != nil {
					return nil, err
				}
				items = append(items, item)
			}
			return items, rows.Err()
		}
		appendRecoveryEvent := func(input store.EventInput) error {
			event, err := store.AppendEvent(ctx, tx, input)
			if err == nil {
				committed = append(committed, event)
			}
			return err
		}

		supervisorRuns, err := collect(`SELECT supervisor_run_id,COALESCE(project_id,''),'','','','' FROM supervisor_runs WHERE status IN ('queued','running','validating')`)
		if err != nil {
			return err
		}

		buildRuns, err := collect(`SELECT build_run_id,project_id,task_id,correlation_id,'','' FROM build_runs WHERE status IN ('preparing','running','collecting')`)
		if err != nil {
			return err
		}
		for _, item := range buildRuns {
			if _, err := tx.ExecContext(ctx, `UPDATE build_runs SET status='lost',error_code='ORCHESTRATOR_RESTART',error_message='external build state requires reconciliation',updated_at=? WHERE build_run_id=?`, now, item.id); err != nil {
				return err
			}
			if err := appendRecoveryEvent(store.EventInput{AggregateType: "build_run", AggregateID: item.id, ProjectID: item.projectID, TaskID: item.taskID, Type: "build.lost.v1", ActorType: "system", ActorID: "recovery", Payload: map[string]string{"reason": "orchestrator_restart", "recovery": "inspect_markers_before_retry"}, CorrelationID: item.correlation}); err != nil {
				return err
			}
		}
		for _, item := range supervisorRuns {
			if _, err := tx.ExecContext(ctx, `UPDATE supervisor_runs SET status='failed',error_code='ORCHESTRATOR_RESTART',error_message='decision must be regenerated from a fresh snapshot',updated_at=? WHERE supervisor_run_id=?`, now, item.id); err != nil {
				return err
			}
			if err := appendRecoveryEvent(store.EventInput{AggregateType: "supervisor_run", AggregateID: item.id, ProjectID: item.projectID, Type: "supervisor.failed.v1", ActorType: "system", ActorID: "recovery", Payload: map[string]string{"reason": "orchestrator_restart", "recovery": "create_fresh_run"}}); err != nil {
				return err
			}
		}

		workers, err := collect(`SELECT worker_run_id,project_id,task_id,'','','' FROM worker_runs WHERE status IN ('starting','running','waiting_tool')`)
		if err != nil {
			return err
		}
		for _, item := range workers {
			if _, err := tx.ExecContext(ctx, `UPDATE worker_runs SET status='orphaned',error='service restarted while worker was active',ended_at=? WHERE worker_run_id=?`, now, item.id); err != nil {
				return err
			}
			if err := appendRecoveryEvent(store.EventInput{AggregateType: "worker_run", AggregateID: item.id, ProjectID: item.projectID, TaskID: item.taskID, Type: "worker.orphaned", ActorType: "system", ActorID: "recovery", Payload: map[string]string{"reason": "orchestrator_restart"}}); err != nil {
				return err
			}
		}

		operations, err := collect(`SELECT operation_id,project_id,task_id,correlation_id,'','' FROM operations WHERE status='running'`)
		if err != nil {
			return err
		}
		for _, item := range operations {
			if _, err := tx.ExecContext(ctx, `UPDATE operations SET status='recovery_required',error='service restarted during external operation',updated_at=? WHERE operation_id=?`, now, item.id); err != nil {
				return err
			}
			if err := appendRecoveryEvent(store.EventInput{AggregateType: "operation", AggregateID: item.id, ProjectID: item.projectID, TaskID: item.taskID, Type: "operation.recovery_required", ActorType: "system", ActorID: "recovery", Payload: map[string]string{"reason": "orchestrator_restart"}, CorrelationID: item.correlation}); err != nil {
				return err
			}
		}

		hardwarePlans, err := collect(`SELECT hardware_test_plan_id,project_id,task_id,correlation_id,'','' FROM hardware_test_plans WHERE status IN ('queued','running','awaiting_approval')`)
		if err != nil {
			return err
		}
		for _, item := range hardwarePlans {
			if _, err := tx.ExecContext(ctx, `UPDATE hardware_test_plans SET status='blocked',updated_at=? WHERE hardware_test_plan_id=?`, now, item.id); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE hardware_test_steps SET status='blocked',error='orchestrator restart revoked the board lease',finished_at=? WHERE hardware_test_plan_id=? AND status IN ('queued','running','awaiting_approval')`, now, item.id); err != nil {
				return err
			}
			if err := appendRecoveryEvent(store.EventInput{AggregateType: "hardware_test_plan", AggregateID: item.id, ProjectID: item.projectID, TaskID: item.taskID, Type: "hardware_test_plan.blocked.v1", ActorType: "system", ActorID: "recovery", Payload: map[string]string{"reason": "orchestrator_restart", "recovery": "acquire_new_lease_and_create_new_plan"}, CorrelationID: item.correlation}); err != nil {
				return err
			}
		}

		runners, err := collect(`SELECT channel_id,project_id,'','','','' FROM runner_channels WHERE status='online'`)
		if err != nil {
			return err
		}
		for _, item := range runners {
			if _, err := tx.ExecContext(ctx, `UPDATE runner_channels SET status='unchecked',last_error='Supervisor restarted; explicit health and scope recheck required',updated_at=? WHERE channel_id=?`, now, item.id); err != nil {
				return err
			}
			if err := appendRecoveryEvent(store.EventInput{AggregateType: "runner_channel", AggregateID: item.id, ProjectID: item.projectID, Type: "runner.unchecked", ActorType: "system", ActorID: "recovery", Payload: map[string]string{"reason": "orchestrator_restart"}}); err != nil {
				return err
			}
		}

		active, err := collect(`SELECT lease_id,project_id,task_id,'',resource_type,resource_id FROM resource_leases WHERE status='active'`)
		if err != nil {
			return err
		}
		for _, item := range active {
			if _, err := tx.ExecContext(ctx, `INSERT INTO resource_fencing_counters(resource_type,resource_id,last_token,updated_at) VALUES(?,?,1,?) ON CONFLICT(resource_type,resource_id) DO UPDATE SET last_token=last_token+1,updated_at=excluded.updated_at`, item.resourceType, item.resourceID, now); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE resource_leases SET status='revoked',released_at=? WHERE lease_id=? AND status='active'`, now, item.id); err != nil {
				return err
			}
			var token int64
			if err := tx.QueryRowContext(ctx, `SELECT last_token FROM resource_fencing_counters WHERE resource_type=? AND resource_id=?`, item.resourceType, item.resourceID).Scan(&token); err != nil {
				return err
			}
			if err := appendRecoveryEvent(store.EventInput{AggregateType: "lease", AggregateID: item.id, ProjectID: item.projectID, TaskID: item.taskID, Type: "lease.revoked", ActorType: "system", ActorID: "recovery", Payload: map[string]any{"reason": "orchestrator_restart", "fencing_token": token}}); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		for _, event := range committed {
			o.publishAndAcknowledge(ctx, event)
		}
	}
	return err
}
