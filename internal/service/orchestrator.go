package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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
		o.Hub.Publish(event)
	}
	return event, err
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
	ID                 string          `json:"task_id"`
	Title              string          `json:"title"`
	Type               string          `json:"type"`
	Priority           string          `json:"priority"`
	RequirementRefs    []string        `json:"requirement_refs"`
	Dependencies       []string        `json:"dependencies"`
	AllowedProviders   []string        `json:"allowed_providers"`
	RequiredValidators []string        `json:"required_validators"`
	RiskLevel          string          `json:"risk_level"`
	Metadata           json.RawMessage `json:"metadata"`
}

func (o *Orchestrator) CreateTask(ctx context.Context, projectID string, req CreateTaskRequest, actor, correlation string) (domain.Task, error) {
	if req.ID == "" {
		req.ID = "TASK-" + strings.ToUpper(strings.ReplaceAll(projectID, "-", "")) + "-" + uuid.NewString()[:8]
	}
	if req.Title == "" || req.Type == "" {
		return domain.Task{}, fmt.Errorf("%w: title and type are required", ErrValidation)
	}
	if req.Priority == "" {
		req.Priority = "P2"
	}
	if req.RiskLevel == "" {
		req.RiskLevel = "medium"
	}
	now := time.Now().UTC()
	t := domain.Task{ID: req.ID, ProjectID: projectID, Title: req.Title, Type: req.Type, Priority: req.Priority, Status: domain.TaskDraft, RequirementRefs: req.RequirementRefs, Dependencies: req.Dependencies, AllowedProviders: req.AllowedProviders, RequiredValidators: req.RequiredValidators, RiskLevel: req.RiskLevel, Metadata: req.Metadata, CreatedAt: now, UpdatedAt: now}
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
		_, err := tx.ExecContext(ctx, `INSERT INTO tasks(task_id,project_id,title,type,priority,status,requirement_refs_json,allowed_providers_json,required_validators_json,risk_level,metadata_json,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, t.ID, t.ProjectID, t.Title, t.Type, t.Priority, t.Status, jsonString(t.RequirementRefs), jsonString(t.AllowedProviders), jsonString(t.RequiredValidators), t.RiskLevel, string(t.Metadata), now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano))
		if err != nil {
			return store.EventInput{}, err
		}
		for _, dep := range t.Dependencies {
			var depProject string
			if err := tx.QueryRowContext(ctx, `SELECT project_id FROM tasks WHERE task_id=?`, dep).Scan(&depProject); err != nil {
				return store.EventInput{}, fmt.Errorf("dependency %s: %w", dep, ErrNotFound)
			}
			if depProject != projectID {
				return store.EventInput{}, fmt.Errorf("%w: cross-project task dependency", ErrValidation)
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO task_dependencies(task_id,depends_on_task_id) VALUES(?,?)`, t.ID, dep); err != nil {
				return store.EventInput{}, err
			}
		}
		return store.EventInput{AggregateType: "task", AggregateID: t.ID, ProjectID: projectID, TaskID: t.ID, Type: "task.created", ActorType: "user", ActorID: actor, Payload: t, CorrelationID: correlation}, nil
	})
	return t, err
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
			var pending int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM task_dependencies d JOIN tasks t ON t.task_id=d.depends_on_task_id WHERE d.task_id=? AND t.status<>'completed'`, taskID).Scan(&pending); err != nil {
				return store.EventInput{}, err
			}
			if pending > 0 {
				return store.EventInput{}, fmt.Errorf("%w: task dependencies are incomplete", ErrConflict)
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE tasks SET status=?,updated_at=? WHERE task_id=?`, to, nowString(), taskID); err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "task", AggregateID: taskID, ProjectID: projectID, TaskID: taskID, Type: "task.updated", ActorType: actorType, ActorID: actorID, Payload: map[string]any{"from": from, "to": to}, CorrelationID: correlation}, nil
	})
	return err
}

func (o *Orchestrator) ListTasks(ctx context.Context, projectID string) ([]map[string]any, error) {
	rows, err := o.Store.DB().QueryContext(ctx, `SELECT task_id,project_id,title,type,priority,status,requirement_refs_json,allowed_providers_json,required_validators_json,risk_level,metadata_json,created_at,updated_at FROM tasks WHERE (?='' OR project_id=?) ORDER BY CASE priority WHEN 'P0' THEN 0 WHEN 'P1' THEN 1 ELSE 2 END,created_at`, projectID, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var id, pid, title, typ, priority, status, refs, providers, validators, risk, metadata, created, updated string
		if err := rows.Scan(&id, &pid, &title, &typ, &priority, &status, &refs, &providers, &validators, &risk, &metadata, &created, &updated); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{"task_id": id, "project_id": pid, "title": title, "type": typ, "priority": priority, "status": status, "requirement_refs": json.RawMessage(refs), "allowed_providers": json.RawMessage(providers), "required_validators": json.RawMessage(validators), "risk_level": risk, "metadata": json.RawMessage(metadata), "created_at": created, "updated_at": updated})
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
	now := time.Now().UTC()
	l := domain.Lease{ID: uuid.NewString(), ProjectID: req.ProjectID, TaskID: req.TaskID, ResourceType: req.ResourceType, ResourceID: req.ResourceID, Purpose: req.Purpose, Status: "active", ExpiresAt: now.Add(time.Duration(req.TTLSeconds) * time.Second), CreatedAt: now}
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		var taskProject string
		if err := tx.QueryRowContext(ctx, `SELECT project_id FROM tasks WHERE task_id=?`, req.TaskID).Scan(&taskProject); err != nil {
			return store.EventInput{}, ErrNotFound
		}
		if taskProject != req.ProjectID {
			return store.EventInput{}, fmt.Errorf("%w: task belongs to another project", ErrValidation)
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO resource_leases(lease_id,project_id,task_id,resource_type,resource_id,purpose,status,expires_at,created_at) VALUES(?,?,?,?,?,?,?,?,?)`, l.ID, l.ProjectID, l.TaskID, l.ResourceType, l.ResourceID, l.Purpose, l.Status, l.ExpiresAt.Format(time.RFC3339Nano), l.CreatedAt.Format(time.RFC3339Nano))
		if err != nil {
			return store.EventInput{}, fmt.Errorf("%w: resource already leased", ErrConflict)
		}
		return store.EventInput{AggregateType: "lease", AggregateID: l.ID, ProjectID: l.ProjectID, TaskID: l.TaskID, Type: "lease.acquired", ActorType: "orchestrator", ActorID: actor, Payload: l, CorrelationID: correlation}, nil
	})
	return l, err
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
		o.Hub.Publish(committedEvent)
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
}

func (o *Orchestrator) RunValidator(ctx context.Context, req RunValidatorRequest, actor, correlation string) (string, []domain.ValidatorResult, string, error) {
	if req.ProjectID == "" || req.AcceptanceSpecID == "" || len(req.Rules) == 0 {
		return nilResult("project_id, acceptance_spec_id and at least one rule are required")
	}
	runID := uuid.NewString()
	results := o.Validator.Run(ctx, req.Rules, req.Facts)
	status := validator.Aggregate(results)
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		now := nowString()
		if _, err := tx.ExecContext(ctx, `INSERT INTO validator_runs(validator_run_id,project_id,task_id,acceptance_spec_id,status,started_at,ended_at) VALUES(?,?,?,?,?,?,?)`, runID, req.ProjectID, req.TaskID, req.AcceptanceSpecID, status, now, now); err != nil {
			return store.EventInput{}, err
		}
		for _, r := range results {
			if _, err := tx.ExecContext(ctx, `INSERT INTO validator_results(validator_run_id,rule_id,status,message,evidence_refs_json,details_json) VALUES(?,?,?,?,?,?)`, runID, r.RuleID, r.Status, r.Message, jsonString(r.EvidenceRefs), string(r.Details)); err != nil {
				return store.EventInput{}, err
			}
		}
		return store.EventInput{AggregateType: "validator_run", AggregateID: runID, ProjectID: req.ProjectID, TaskID: req.TaskID, Type: "validator.result", ActorType: "validator", ActorID: actor, Payload: map[string]any{"status": status, "results": results}, CorrelationID: correlation}, nil
	})
	return runID, results, status, err
}
func nilResult(message string) (string, []domain.ValidatorResult, string, error) {
	return "", nil, "", fmt.Errorf("%w: %s", ErrValidation, message)
}

// ReconcileAfterRestart never repeats external side effects. It makes uncertainty visible.
func (o *Orchestrator) ReconcileAfterRestart(ctx context.Context) error {
	return o.Store.WithTx(ctx, func(tx *sql.Tx) error {
		now := nowString()
		if _, err := tx.ExecContext(ctx, `UPDATE worker_runs SET status='orphaned',error='service restarted while worker was active',ended_at=? WHERE status IN ('starting','running','waiting_tool')`, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE operations SET status='recovery_required',error='service restarted during external operation',updated_at=? WHERE status='running'`, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE runner_channels SET status='unchecked',last_error='Supervisor restarted; explicit health and scope recheck required',updated_at=? WHERE status='online'`, now); err != nil {
			return err
		}
		return nil
	})
}
