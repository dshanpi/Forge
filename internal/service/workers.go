package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/dshanpi/Forge/internal/domain"
	"github.com/dshanpi/Forge/internal/store"
	"github.com/dshanpi/Forge/internal/worker"
	"github.com/dshanpi/Forge/internal/workspace"
	"github.com/google/uuid"
)

type CreateWorkspaceRequest struct {
	ID         string `json:"workspace_id"`
	ProjectID  string `json:"project_id"`
	TaskID     string `json:"task_id"`
	Mode       string `json:"mode"`
	Path       string `json:"path"`
	BaseCommit string `json:"base_commit"`
	Branch     string `json:"branch"`
	WriteOwner string `json:"write_owner"`
}

type CreateManagedWorkspaceRequest struct {
	ProjectID string `json:"project_id"`
	TaskID    string `json:"task_id"`
	WorkerID  string `json:"worker_id"`
	BaseRef   string `json:"base_ref"`
	ReadOnly  bool   `json:"read_only"`
}

func (o *Orchestrator) CreateManagedWorkspace(ctx context.Context, req CreateManagedWorkspaceRequest, actor, correlation string) (domain.Workspace, error) {
	if o.Workspaces == nil {
		return domain.Workspace{}, fmt.Errorf("workspace manager is not configured")
	}
	if req.ProjectID == "" || req.TaskID == "" || req.WorkerID == "" {
		return domain.Workspace{}, fmt.Errorf("%w: incomplete workspace scope", ErrValidation)
	}
	var repositoryURL, defaultBranch, taskProject string
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT p.repository_url,p.default_branch,t.project_id FROM projects p JOIN tasks t ON t.task_id=? WHERE p.project_id=?`, req.TaskID, req.ProjectID).Scan(&repositoryURL, &defaultBranch, &taskProject); err != nil {
		return domain.Workspace{}, ErrNotFound
	}
	if taskProject != req.ProjectID {
		return domain.Workspace{}, fmt.Errorf("%w: task belongs to another project", ErrPolicyDenied)
	}
	repo, err := o.Workspaces.EnsureRepository(ctx, req.ProjectID, repositoryURL)
	if err != nil {
		return domain.Workspace{}, err
	}
	if req.BaseRef == "" {
		req.BaseRef = defaultBranch
	}
	result, err := o.Workspaces.Create(ctx, workspace.CreateRequest{ProjectID: req.ProjectID, TaskID: req.TaskID, WorkerID: req.WorkerID, RepositoryPath: repo, BaseRef: req.BaseRef, ReadOnly: req.ReadOnly})
	if err != nil {
		if errors.Is(err, workspace.ErrWorkspaceExists) {
			return domain.Workspace{}, fmt.Errorf("%w: workspace already exists", ErrConflict)
		}
		return domain.Workspace{}, err
	}
	writeOwner := req.WorkerID
	mode := "git-worktree"
	if req.ReadOnly {
		writeOwner = ""
		mode = "read-only"
		// Detached worktrees have no Git branch, but the persistence schema keeps
		// this identity unique. This is an audit label, not a writable ref.
		result.Branch = "detached/" + req.TaskID + "/" + req.WorkerID
	}
	registered, registerErr := o.RegisterWorkspace(ctx, CreateWorkspaceRequest{ID: "WS-" + req.WorkerID, ProjectID: req.ProjectID, TaskID: req.TaskID, Mode: mode, Path: result.Path, BaseCommit: result.BaseCommit, Branch: result.Branch, WriteOwner: writeOwner}, actor, correlation)
	if registerErr != nil {
		_ = o.Workspaces.Remove(context.Background(), repo, result.Path)
		return domain.Workspace{}, registerErr
	}
	return registered, nil
}

func (o *Orchestrator) RegisterWorkspace(ctx context.Context, req CreateWorkspaceRequest, actor, correlation string) (domain.Workspace, error) {
	if req.ID == "" {
		req.ID = "WS-" + uuid.NewString()
	}
	if req.ProjectID == "" || req.TaskID == "" || req.Path == "" || req.BaseCommit == "" {
		return domain.Workspace{}, fmt.Errorf("%w: incomplete workspace", ErrValidation)
	}
	if req.Mode == "" {
		req.Mode = "git-worktree"
	}
	now := time.Now().UTC()
	w := domain.Workspace{ID: req.ID, ProjectID: req.ProjectID, TaskID: req.TaskID, Mode: req.Mode, Path: req.Path, BaseCommit: req.BaseCommit, Branch: req.Branch, WriteOwner: req.WriteOwner, Status: "active", CreatedAt: now}
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		var project string
		if err := tx.QueryRowContext(ctx, `SELECT project_id FROM tasks WHERE task_id=?`, req.TaskID).Scan(&project); err != nil {
			return store.EventInput{}, ErrNotFound
		}
		if project != req.ProjectID {
			return store.EventInput{}, fmt.Errorf("%w: workspace task belongs to another project", ErrValidation)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO workspaces(workspace_id,project_id,task_id,mode,path,base_commit,branch,write_owner,status,created_at) VALUES(?,?,?,?,?,?,?,?,?,?)`, w.ID, w.ProjectID, w.TaskID, w.Mode, w.Path, w.BaseCommit, w.Branch, w.WriteOwner, w.Status, now.Format(time.RFC3339Nano)); err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "workspace", AggregateID: w.ID, ProjectID: w.ProjectID, TaskID: w.TaskID, Type: "workspace.created", ActorType: "orchestrator", ActorID: actor, Payload: w, CorrelationID: correlation}, nil
	})
	return w, err
}

type SpawnWorkerRequest struct {
	Provider       string   `json:"provider"`
	ProjectID      string   `json:"project_id"`
	TaskID         string   `json:"task_id"`
	RoleProfile    string   `json:"role_profile"`
	WorkspaceID    string   `json:"workspace_id"`
	Prompt         string   `json:"prompt"`
	AllowedTools   []string `json:"allowed_tools"`
	ForbiddenTools []string `json:"forbidden_tools"`
	OutputSchema   string   `json:"output_schema"`
	RetryOf        string   `json:"retry_of"`
}

func (o *Orchestrator) SpawnWorker(ctx context.Context, req SpawnWorkerRequest, actor, correlation string) (domain.WorkerRun, error) {
	if req.OutputSchema != "worker-code-result-v1" && req.OutputSchema != "worker-analysis-result-v1" {
		return domain.WorkerRun{}, fmt.Errorf("%w: unsupported worker output schema", ErrValidation)
	}
	provider, err := o.Workers.Get(req.Provider)
	if err != nil {
		return domain.WorkerRun{}, err
	}
	var taskProject, status, allowedJSON, workspacePath string
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT t.project_id,t.status,t.allowed_providers_json,w.path FROM tasks t JOIN workspaces w ON w.workspace_id=? AND w.task_id=t.task_id WHERE t.task_id=?`, req.WorkspaceID, req.TaskID).Scan(&taskProject, &status, &allowedJSON, &workspacePath); err != nil {
		return domain.WorkerRun{}, ErrNotFound
	}
	if taskProject != req.ProjectID {
		return domain.WorkerRun{}, fmt.Errorf("%w: cross-project workspace or task", ErrValidation)
	}
	if status != "ready" && status != "assigned" && status != "retry_waiting" {
		return domain.WorkerRun{}, fmt.Errorf("%w: task is not assignable", ErrConflict)
	}
	var allowedProviders []string
	_ = json.Unmarshal([]byte(allowedJSON), &allowedProviders)
	if len(allowedProviders) > 0 && !slices.Contains(allowedProviders, req.Provider) {
		return domain.WorkerRun{}, fmt.Errorf("%w: provider is not allowed by task", ErrPolicyDenied)
	}
	if err := o.checkWorkerLimits(ctx, req.ProjectID, req.Provider); err != nil {
		return domain.WorkerRun{}, err
	}
	id := uuid.NewString()
	now := time.Now().UTC()
	run := domain.WorkerRun{ID: id, Provider: req.Provider, ProjectID: req.ProjectID, TaskID: req.TaskID, RoleProfile: req.RoleProfile, WorkspaceID: req.WorkspaceID, InputPromptHash: hashString(req.Prompt), AllowedTools: req.AllowedTools, ForbiddenTools: req.ForbiddenTools, Status: domain.WorkerStarting, RetryOf: req.RetryOf, CreatedAt: now, StartedAt: &now}
	_, err = o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		if _, err := tx.ExecContext(ctx, `INSERT INTO worker_runs(worker_run_id,provider,project_id,task_id,role_profile,workspace_id,input_prompt_hash,output_schema,allowed_tools_json,forbidden_tools_json,status,retry_of,started_at,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, run.ID, run.Provider, run.ProjectID, run.TaskID, run.RoleProfile, run.WorkspaceID, run.InputPromptHash, req.OutputSchema, jsonString(run.AllowedTools), jsonString(run.ForbiddenTools), run.Status, run.RetryOf, now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano)); err != nil {
			return store.EventInput{}, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE tasks SET status='assigned',updated_at=? WHERE task_id=?`, nowString(), req.TaskID); err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "worker_run", AggregateID: id, ProjectID: req.ProjectID, TaskID: req.TaskID, Type: "worker.started", ActorType: "supervisor", ActorID: actor, Payload: run, CorrelationID: correlation}, nil
	})
	if err != nil {
		return domain.WorkerRun{}, err
	}
	handle, startErr := provider.Start(context.Background(), worker.StartRequest{WorkerRunID: id, ProjectID: req.ProjectID, TaskID: req.TaskID, RoleProfile: req.RoleProfile, Workspace: workspacePath, Prompt: req.Prompt, AllowedTools: req.AllowedTools, OutputSchema: req.OutputSchema})
	if startErr != nil {
		_ = o.updateWorkerStatus(context.Background(), id, domain.WorkerProviderError, "", startErr.Error(), correlation)
		return domain.WorkerRun{}, startErr
	}
	run.Status = domain.WorkerRunning
	run.SessionID = handle.SessionID
	if err := o.updateWorkerStatus(ctx, id, domain.WorkerRunning, handle.SessionID, "", correlation); err != nil {
		return domain.WorkerRun{}, err
	}
	return run, nil
}

func (o *Orchestrator) checkWorkerLimits(ctx context.Context, projectID, provider string) error {
	var global, project, providerCount int
	query := `SELECT count(*) FROM worker_runs WHERE status IN ('starting','running','waiting_tool')`
	if err := o.Store.DB().QueryRowContext(ctx, query).Scan(&global); err != nil {
		return err
	}
	if err := o.Store.DB().QueryRowContext(ctx, query+` AND project_id=?`, projectID).Scan(&project); err != nil {
		return err
	}
	if err := o.Store.DB().QueryRowContext(ctx, query+` AND provider=?`, provider).Scan(&providerCount); err != nil {
		return err
	}
	if global >= o.Limits.GlobalMaxRunning {
		return fmt.Errorf("%w: global worker limit reached", ErrConflict)
	}
	if project >= o.Limits.PerProjectMaxRunning {
		return fmt.Errorf("%w: project worker limit reached", ErrConflict)
	}
	if max := o.Limits.ProviderMaxRunning[provider]; max > 0 && providerCount >= max {
		return fmt.Errorf("%w: provider worker limit reached", ErrConflict)
	}
	return nil
}

func (o *Orchestrator) updateWorkerStatus(ctx context.Context, id string, status domain.WorkerStatus, sessionID, message, correlation string) error {
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		var projectID, taskID string
		if err := tx.QueryRowContext(ctx, `SELECT project_id,task_id FROM worker_runs WHERE worker_run_id=?`, id).Scan(&projectID, &taskID); err != nil {
			return store.EventInput{}, ErrNotFound
		}
		ended := any(nil)
		if status == domain.WorkerCompleted || status == domain.WorkerProviderError || status == domain.WorkerTerminated || status == domain.WorkerInterrupted {
			ended = nowString()
		}
		if _, err := tx.ExecContext(ctx, `UPDATE worker_runs SET status=?,session_id=CASE WHEN ?<>'' THEN ? ELSE session_id END,error=?,ended_at=? WHERE worker_run_id=?`, status, sessionID, sessionID, message, ended, id); err != nil {
			return store.EventInput{}, err
		}
		if status == domain.WorkerRunning {
			if _, err := tx.ExecContext(ctx, `UPDATE tasks SET status='running',updated_at=? WHERE task_id=? AND status='assigned'`, nowString(), taskID); err != nil {
				return store.EventInput{}, err
			}
		}
		return store.EventInput{AggregateType: "worker_run", AggregateID: id, ProjectID: projectID, TaskID: taskID, Type: "worker.updated", ActorType: "provider", ActorID: "worker-manager", Payload: map[string]any{"status": status, "error": message}, CorrelationID: correlation}, nil
	})
	return err
}

func (o *Orchestrator) RefreshWorker(ctx context.Context, id, correlation string) (domain.WorkerStatus, error) {
	var providerName, outputSchema string
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT provider,output_schema FROM worker_runs WHERE worker_run_id=?`, id).Scan(&providerName, &outputSchema); err != nil {
		return "", ErrNotFound
	}
	provider, err := o.Workers.Get(providerName)
	if err != nil {
		return "", err
	}
	status, err := provider.Status(ctx, id)
	if err != nil {
		return "", err
	}
	if status == domain.WorkerCompleted {
		result, err := provider.Result(ctx, id)
		if err != nil {
			return "", err
		}
		if err := worker.ValidateResult(outputSchema, result); err != nil {
			_ = o.updateWorkerStatus(context.Background(), id, domain.WorkerProviderError, "", "structured result validation failed: "+err.Error(), correlation)
			return domain.WorkerProviderError, fmt.Errorf("%w: worker result schema: %v", ErrValidation, err)
		}
		_, err = o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
			var projectID, taskID string
			if err := tx.QueryRowContext(ctx, `SELECT project_id,task_id FROM worker_runs WHERE worker_run_id=?`, id).Scan(&projectID, &taskID); err != nil {
				return store.EventInput{}, err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE worker_runs SET status='completed',structured_result_json=?,ended_at=? WHERE worker_run_id=?`, string(result), nowString(), id); err != nil {
				return store.EventInput{}, err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE tasks SET status='result_received',updated_at=? WHERE task_id=? AND status IN ('assigned','running')`, nowString(), taskID); err != nil {
				return store.EventInput{}, err
			}
			return store.EventInput{AggregateType: "worker_run", AggregateID: id, ProjectID: projectID, TaskID: taskID, Type: "worker.completed", ActorType: "provider", ActorID: providerName, Payload: json.RawMessage(result), CorrelationID: correlation}, nil
		})
		return status, err
	}
	return status, o.updateWorkerStatus(ctx, id, status, "", "", correlation)
}

func (o *Orchestrator) ControlWorker(ctx context.Context, id, action, message, correlation string) error {
	var providerName string
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT provider FROM worker_runs WHERE worker_run_id=?`, id).Scan(&providerName); err != nil {
		return ErrNotFound
	}
	provider, err := o.Workers.Get(providerName)
	if err != nil {
		return err
	}
	switch action {
	case "interrupt":
		err = provider.Interrupt(ctx, id)
		if err == nil {
			err = o.updateWorkerStatus(ctx, id, domain.WorkerInterrupted, "", "", correlation)
		}
	case "continue":
		err = provider.Continue(ctx, id, worker.Message{Body: message})
		if err == nil {
			err = o.updateWorkerStatus(ctx, id, domain.WorkerRunning, "", "", correlation)
		}
	case "terminate":
		err = provider.Terminate(ctx, id)
		if err == nil {
			err = o.updateWorkerStatus(ctx, id, domain.WorkerTerminated, "", "", correlation)
		}
	default:
		return fmt.Errorf("%w: unknown worker action", ErrValidation)
	}
	return err
}
