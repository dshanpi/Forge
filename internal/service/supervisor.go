package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dshanpi/Forge/internal/domain"
	"github.com/dshanpi/Forge/internal/store"
	"github.com/google/uuid"
)

var supervisorActions = []string{"create_task", "spawn_worker", "request_build", "acquire_board", "request_flash", "request_test", "run_validator", "create_docs_job", "create_delivery", "block"}
var supervisorTools = []string{"project.list", "project.get_state", "requirement.get_baseline", "requirement.create_change_request", "task.create", "task.update", "task.list", "worker.spawn", "worker.send_message", "worker.get_status", "worker.get_result", "worker.interrupt", "worker.continue", "worker.terminate", "workspace.create", "workspace.get_diff", "workspace.merge_request", "lynx.request_build", "lynx.acquire_board", "lynx.request_flash", "lynx.request_test", "lynx.release_board", "validator.run", "docs.create_job", "docs.get_result", "docs.request_preview", "docs.request_publish", "delivery.create", "delivery.submit_for_user_acceptance"}

var structuredSupervisorActions = []string{"CREATE_TASKS", "UPDATE_TASK_PLAN", "START_WORKER", "CONTINUE_WORKER", "REQUEST_REVIEW", "REQUEST_BUILD", "REQUEST_FLASH", "REQUEST_VALIDATION", "REQUEST_DOCS", "ASSEMBLE_DELIVERY", "ASK_USER", "PAUSE_PROJECT", "REPLAN"}

type StartSupervisorRunRequest struct {
	Scope                 string `json:"scope"`
	ProjectID             string `json:"project_id"`
	TriggerType           string `json:"trigger_type"`
	TriggerRef            string `json:"trigger_ref"`
	ModelProvider         string `json:"model_provider"`
	ModelName             string `json:"model_name"`
	PromptTemplateVersion string `json:"prompt_template_version"`
}

func (o *Orchestrator) BuildSupervisorSnapshot(ctx context.Context, projectID, triggerType, triggerRef string) (domain.SupervisorSnapshot, error) {
	if triggerType == "" {
		return domain.SupervisorSnapshot{}, fmt.Errorf("%w: trigger_type is required", ErrValidation)
	}
	if projectID != "" {
		var exists int
		if err := o.Store.DB().QueryRowContext(ctx, `SELECT count(*) FROM projects WHERE project_id=?`, projectID).Scan(&exists); err != nil || exists != 1 {
			return domain.SupervisorSnapshot{}, ErrNotFound
		}
	}
	var version int64
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT COALESCE(MAX(sequence),0) FROM events WHERE aggregate_type NOT IN ('supervisor_run','supervisor_action')`).Scan(&version); err != nil {
		return domain.SupervisorSnapshot{}, err
	}
	projectQuery := `SELECT project_id,name,status,requirement_baseline_id FROM projects`
	args := []any{}
	if projectID != "" {
		projectQuery += ` WHERE project_id=?`
		args = append(args, projectID)
	}
	projectQuery += ` ORDER BY project_id`
	rows, err := o.Store.DB().QueryContext(ctx, projectQuery, args...)
	if err != nil {
		return domain.SupervisorSnapshot{}, err
	}
	type projectRow struct{ id, name, status, baseline string }
	projectRows := make([]projectRow, 0)
	for rows.Next() {
		var item projectRow
		if err := rows.Scan(&item.id, &item.name, &item.status, &item.baseline); err != nil {
			_ = rows.Close()
			return domain.SupervisorSnapshot{}, err
		}
		projectRows = append(projectRows, item)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return domain.SupervisorSnapshot{}, err
	}
	if err := rows.Close(); err != nil {
		return domain.SupervisorSnapshot{}, err
	}
	projects := make([]map[string]any, 0, len(projectRows))
	for _, item := range projectRows {
		tasks, err := o.snapshotTasks(ctx, item.id)
		if err != nil {
			return domain.SupervisorSnapshot{}, err
		}
		projects = append(projects, map[string]any{"project_id": item.id, "name": item.name, "status": item.status, "baseline_ref": item.baseline, "tasks": tasks})
	}
	var runningWorkers, activeLeases, pendingApprovals int
	_ = o.Store.DB().QueryRowContext(ctx, `SELECT count(*) FROM worker_runs WHERE status IN ('starting','running','waiting_tool')`).Scan(&runningWorkers)
	_ = o.Store.DB().QueryRowContext(ctx, `SELECT count(*) FROM resource_leases WHERE status='active'`).Scan(&activeLeases)
	_ = o.Store.DB().QueryRowContext(ctx, `SELECT count(*) FROM operations WHERE status='pending_approval'`).Scan(&pendingApprovals)
	global, _ := json.Marshal(map[string]any{"running_workers": runningWorkers, "active_leases": activeLeases, "pending_approvals": pendingApprovals, "worker_limits": o.Limits, "providers": o.Workers.List(ctx)})
	projectJSON, _ := json.Marshal(projects)
	policies, _ := json.Marshal(map[string]any{"version": "policy-v1", "decision_limits": map[string]int{"max_actions": 12, "max_new_tasks": 20}})
	return domain.SupervisorSnapshot{ID: "SNAP-" + uuid.NewString(), Version: version, Trigger: domain.SupervisorTrigger{Type: triggerType, Ref: triggerRef}, Global: global, Projects: projectJSON, Policies: policies, CreatedAt: time.Now().UTC()}, nil
}

func (o *Orchestrator) snapshotTasks(ctx context.Context, projectID string) ([]map[string]any, error) {
	rows, err := o.Store.DB().QueryContext(ctx, `SELECT task_id,title,status,priority,version,attempt_count,max_attempts,no_progress_count FROM tasks WHERE project_id=? AND status NOT IN ('completed','cancelled') ORDER BY created_at`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]map[string]any, 0)
	for rows.Next() {
		var id, title, status, priority string
		var version, attempts, maxAttempts, noProgress int
		if err := rows.Scan(&id, &title, &status, &priority, &version, &attempts, &maxAttempts, &noProgress); err != nil {
			return nil, err
		}
		items = append(items, map[string]any{"task_id": id, "title": title, "status": status, "priority": priority, "version": version, "attempt_count": attempts, "max_attempts": maxAttempts, "no_progress_count": noProgress})
	}
	return items, rows.Err()
}

func (o *Orchestrator) StartSupervisorRun(ctx context.Context, req StartSupervisorRunRequest, actor, correlation string) (domain.SupervisorRun, error) {
	if req.Scope == "" {
		if req.ProjectID == "" {
			req.Scope = "global"
		} else {
			req.Scope = "project"
		}
	}
	if (req.Scope == "project") != (req.ProjectID != "") || (req.Scope != "project" && req.Scope != "global") {
		return domain.SupervisorRun{}, fmt.Errorf("%w: invalid supervisor scope", ErrValidation)
	}
	if req.PromptTemplateVersion == "" {
		req.PromptTemplateVersion = "v1"
	}
	snapshot, err := o.BuildSupervisorSnapshot(ctx, req.ProjectID, req.TriggerType, req.TriggerRef)
	if err != nil {
		return domain.SupervisorRun{}, err
	}
	now := time.Now().UTC()
	run := domain.SupervisorRun{ID: "SUPRUN-" + uuid.NewString(), Scope: req.Scope, ProjectID: req.ProjectID, Trigger: snapshot.Trigger, Snapshot: &snapshot, SnapshotVersion: snapshot.Version, ModelProvider: req.ModelProvider, ModelName: req.ModelName, PromptTemplateVersion: req.PromptTemplateVersion, Status: "running", CreatedAt: now, UpdatedAt: now}
	snapshotJSON, _ := json.Marshal(snapshot)
	_, err = o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		var project any
		if run.ProjectID != "" {
			project = run.ProjectID
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO supervisor_runs(supervisor_run_id,scope,project_id,trigger_type,trigger_ref,snapshot_version,snapshot_json,model_provider,model_name,prompt_template_version,status,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, run.ID, run.Scope, project, run.Trigger.Type, run.Trigger.Ref, run.SnapshotVersion, string(snapshotJSON), run.ModelProvider, run.ModelName, run.PromptTemplateVersion, run.Status, now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano))
		if err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "supervisor_run", AggregateID: run.ID, ProjectID: run.ProjectID, Type: "supervisor.triggered.v1", ActorType: "user", ActorID: actor, Payload: map[string]any{"trigger": run.Trigger, "snapshot_id": snapshot.ID, "snapshot_version": snapshot.Version}, CorrelationID: correlation}, nil
	})
	return run, err
}

func (o *Orchestrator) GetSupervisorRun(ctx context.Context, id string) (domain.SupervisorRun, []domain.ActionApplicationResult, error) {
	var run domain.SupervisorRun
	var projectID, snapshotJSON, created, updated sql.NullString
	err := o.Store.DB().QueryRowContext(ctx, `SELECT supervisor_run_id,scope,project_id,trigger_type,trigger_ref,snapshot_version,snapshot_json,model_provider,model_name,prompt_template_version,status,error_code,error_message,created_at,updated_at FROM supervisor_runs WHERE supervisor_run_id=?`, id).Scan(&run.ID, &run.Scope, &projectID, &run.Trigger.Type, &run.Trigger.Ref, &run.SnapshotVersion, &snapshotJSON, &run.ModelProvider, &run.ModelName, &run.PromptTemplateVersion, &run.Status, &run.ErrorCode, &run.ErrorMessage, &created, &updated)
	if errorsIsNoRows(err) {
		return run, nil, ErrNotFound
	}
	if err != nil {
		return run, nil, err
	}
	run.ProjectID = projectID.String
	run.CreatedAt, _ = time.Parse(time.RFC3339Nano, created.String)
	run.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updated.String)
	var snapshot domain.SupervisorSnapshot
	if json.Unmarshal([]byte(snapshotJSON.String), &snapshot) == nil {
		run.Snapshot = &snapshot
	}
	rows, err := o.Store.DB().QueryContext(ctx, `SELECT action_id,status,result_code,result_ref,result_message FROM supervisor_actions WHERE supervisor_run_id=? ORDER BY ordinal`, id)
	if err != nil {
		return run, nil, err
	}
	defer rows.Close()
	results := make([]domain.ActionApplicationResult, 0)
	for rows.Next() {
		var result domain.ActionApplicationResult
		if err := rows.Scan(&result.ActionID, &result.Status, &result.Code, &result.ReferenceID, &result.Message); err != nil {
			return run, nil, err
		}
		results = append(results, result)
	}
	return run, results, rows.Err()
}

func errorsIsNoRows(err error) bool { return err == sql.ErrNoRows }

func (o *Orchestrator) ApplySupervisorDecision(ctx context.Context, runID string, decision domain.StructuredSupervisorDecision, actor, correlation string) ([]domain.ActionApplicationResult, error) {
	if decision.DecisionVersion != "1.0" || decision.Summary == "" || len(decision.Actions) > 12 || decision.Confidence < 0 || decision.Confidence > 1 {
		return nil, fmt.Errorf("%w: invalid structured supervisor decision", ErrValidation)
	}
	run, _, err := o.GetSupervisorRun(ctx, runID)
	if err != nil {
		return nil, err
	}
	if run.Status != "running" {
		return nil, fmt.Errorf("%w: supervisor run is not running", ErrConflict)
	}
	var factVersion int64
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT COALESCE(MAX(sequence),0) FROM events WHERE aggregate_type NOT IN ('supervisor_run','supervisor_action')`).Scan(&factVersion); err != nil {
		return nil, err
	}
	if factVersion != run.SnapshotVersion {
		if err := o.rejectSupervisorRun(ctx, run, decision, "STALE_SNAPSHOT", "facts changed after snapshot", actor, correlation); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("%w: facts changed after supervisor snapshot", ErrConflict)
	}
	if err := o.setSupervisorRunState(ctx, run, "validating", decision, "", "", actor, correlation); err != nil {
		return nil, err
	}
	results := make([]domain.ActionApplicationResult, 0, len(decision.Actions))
	for index, action := range decision.Actions {
		result := o.applySupervisorAction(ctx, run, action, actor, correlation)
		if err := o.recordSupervisorAction(ctx, run, action, index, result, actor, correlation); err != nil {
			return results, err
		}
		results = append(results, result)
	}
	if err := o.setSupervisorRunState(ctx, run, "applied", decision, "", "", actor, correlation); err != nil {
		return results, err
	}
	return results, nil
}

func (o *Orchestrator) rejectSupervisorRun(ctx context.Context, run domain.SupervisorRun, decision domain.StructuredSupervisorDecision, code, message, actor, correlation string) error {
	return o.setSupervisorRunState(ctx, run, "rejected", decision, code, message, actor, correlation)
}

func (o *Orchestrator) setSupervisorRunState(ctx context.Context, run domain.SupervisorRun, status string, decision domain.StructuredSupervisorDecision, code, message, actor, correlation string) error {
	decisionJSON, _ := json.Marshal(decision)
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		result, err := tx.ExecContext(ctx, `UPDATE supervisor_runs SET status=?,decision_json=?,error_code=?,error_message=?,updated_at=? WHERE supervisor_run_id=?`, status, string(decisionJSON), code, message, nowString(), run.ID)
		if err != nil {
			return store.EventInput{}, err
		}
		if count, _ := result.RowsAffected(); count != 1 {
			return store.EventInput{}, ErrNotFound
		}
		return store.EventInput{AggregateType: "supervisor_run", AggregateID: run.ID, ProjectID: run.ProjectID, Type: "supervisor." + status + ".v1", ActorType: "supervisor", ActorID: actor, Payload: map[string]any{"status": status, "error_code": code, "error_message": message}, CorrelationID: correlation}, nil
	})
	return err
}

func (o *Orchestrator) applySupervisorAction(ctx context.Context, run domain.SupervisorRun, action domain.SupervisorAction, actor, correlation string) domain.ActionApplicationResult {
	result := domain.ActionApplicationResult{ActionID: action.ID, Status: "rejected"}
	if action.ID == "" || action.ProjectID == "" || action.Reason == "" || !slices.Contains(structuredSupervisorActions, action.Type) {
		result.Code, result.Message = "INVALID_ACTION", "action id, type, project and reason are required"
		return result
	}
	if run.Scope == "project" && action.ProjectID != run.ProjectID {
		result.Code, result.Message = "CROSS_PROJECT_SCOPE", "action is outside the supervisor run project"
		return result
	}
	if err := o.checkSupervisorPreconditions(ctx, run, action); err != nil {
		result.Code, result.Message = "STALE_OR_INVALID_PRECONDITION", err.Error()
		return result
	}
	if len(action.Parameters) == 0 {
		action.Parameters = json.RawMessage(`{}`)
	}
	switch action.Type {
	case "CREATE_TASKS":
		var parameters struct {
			Tasks []CreateTaskRequest `json:"tasks"`
		}
		if err := json.Unmarshal(action.Parameters, &parameters); err != nil || len(parameters.Tasks) == 0 || len(parameters.Tasks) > 20 {
			result.Code, result.Message = "INVALID_PARAMETERS", "CREATE_TASKS requires 1..20 tasks"
			return result
		}
		ids := make([]string, 0, len(parameters.Tasks))
		for _, request := range parameters.Tasks {
			task, err := o.CreateTask(ctx, action.ProjectID, request, actor, correlation)
			if err != nil {
				result.Code, result.Message = "COMMAND_REJECTED", err.Error()
				return result
			}
			ids = append(ids, task.ID)
		}
		result.Status, result.ReferenceID = "accepted", strings.Join(ids, ",")
	case "UPDATE_TASK_PLAN":
		var request struct {
			ExpectedVersion int             `json:"expected_version"`
			Priority        string          `json:"priority"`
			ExpectedOutputs json.RawMessage `json:"expected_outputs"`
		}
		if err := json.Unmarshal(action.Parameters, &request); err != nil || action.TaskID == "" || request.ExpectedVersion < 1 {
			result.Code, result.Message = "INVALID_PARAMETERS", "task_id and expected_version are required"
			return result
		}
		if err := o.updateTaskPlan(ctx, action, request.ExpectedVersion, request.Priority, request.ExpectedOutputs, actor, correlation); err != nil {
			result.Code, result.Message = "COMMAND_REJECTED", err.Error()
			return result
		}
		result.Status, result.ReferenceID = "accepted", action.TaskID
	case "START_WORKER":
		var request SpawnWorkerRequest
		if err := json.Unmarshal(action.Parameters, &request); err != nil {
			result.Code, result.Message = "INVALID_PARAMETERS", err.Error()
			return result
		}
		request.ProjectID, request.TaskID = action.ProjectID, action.TaskID
		if request.Provider == "" && len(action.ProviderPreferences) > 0 {
			request.Provider = action.ProviderPreferences[0]
		}
		run, err := o.SpawnWorker(ctx, request, actor, correlation)
		if err != nil {
			result.Code, result.Message = "COMMAND_REJECTED", err.Error()
			return result
		}
		result.Status, result.ReferenceID = "accepted", run.ID
	case "CONTINUE_WORKER":
		var request struct {
			WorkerRunID string `json:"worker_run_id"`
			Message     string `json:"message"`
		}
		if err := json.Unmarshal(action.Parameters, &request); err != nil || request.WorkerRunID == "" || request.Message == "" {
			result.Code, result.Message = "INVALID_PARAMETERS", "worker_run_id and message are required"
			return result
		}
		var workerProject, workerTask string
		if err := o.Store.DB().QueryRowContext(ctx, `SELECT project_id,task_id FROM worker_runs WHERE worker_run_id=?`, request.WorkerRunID).Scan(&workerProject, &workerTask); err != nil || workerProject != action.ProjectID || action.TaskID != "" && workerTask != action.TaskID {
			result.Code, result.Message = "CROSS_PROJECT_SCOPE", "worker is outside action scope"
			return result
		}
		if err := o.ControlWorker(ctx, request.WorkerRunID, "continue", request.Message, correlation); err != nil {
			result.Code, result.Message = "COMMAND_REJECTED", err.Error()
			return result
		}
		result.Status, result.ReferenceID = "accepted", request.WorkerRunID
	case "REQUEST_REVIEW":
		var request CreateTaskRequest
		if err := json.Unmarshal(action.Parameters, &request); err != nil {
			result.Code, result.Message = "INVALID_PARAMETERS", err.Error()
			return result
		}
		if request.Type == "" {
			request.Type = "review"
		}
		if action.TaskID != "" {
			request.DependencySpecs = append(request.DependencySpecs, domain.TaskDependency{DependsOnTaskID: action.TaskID, Type: "soft"})
		}
		task, err := o.CreateTask(ctx, action.ProjectID, request, actor, correlation)
		if err != nil {
			result.Code, result.Message = "COMMAND_REJECTED", err.Error()
			return result
		}
		result.Status, result.ReferenceID = "accepted", task.ID
	case "REQUEST_DOCS":
		var request DocJobRequest
		if err := json.Unmarshal(action.Parameters, &request); err != nil {
			result.Code, result.Message = "INVALID_PARAMETERS", err.Error()
			return result
		}
		request.ProjectID, request.TaskID = action.ProjectID, action.TaskID
		id, err := o.CreateDocJob(ctx, request, actor, correlation)
		if err != nil {
			result.Code, result.Message = "COMMAND_REJECTED", err.Error()
			return result
		}
		result.Status, result.ReferenceID = "accepted", id
	case "REQUEST_BUILD":
		var request CreateBuildRunRequest
		if err := json.Unmarshal(action.Parameters, &request); err != nil {
			result.Code, result.Message = "INVALID_PARAMETERS", err.Error()
			return result
		}
		request.ProjectID, request.TaskID = action.ProjectID, action.TaskID
		run, err := o.CreateBuildRun(ctx, request, actor, correlation)
		if err != nil {
			result.Code, result.Message = "COMMAND_REJECTED", err.Error()
			return result
		}
		result.Status, result.ReferenceID = "accepted", run.ID
		go func() { _ = o.ExecuteBuildRun(context.Background(), run.ID, "build-executor") }()
	case "REQUEST_VALIDATION":
		var request RunValidatorRequest
		if err := json.Unmarshal(action.Parameters, &request); err != nil {
			result.Code, result.Message = "INVALID_PARAMETERS", err.Error()
			return result
		}
		request.ProjectID, request.TaskID = action.ProjectID, action.TaskID
		id, _, _, err := o.RunValidator(ctx, request, "validator", correlation)
		if err != nil {
			result.Code, result.Message = "COMMAND_REJECTED", err.Error()
			return result
		}
		result.Status, result.ReferenceID = "accepted", id
	case "ASSEMBLE_DELIVERY":
		var request CreateDeliveryRequest
		if err := json.Unmarshal(action.Parameters, &request); err != nil {
			result.Code, result.Message = "INVALID_PARAMETERS", err.Error()
			return result
		}
		request.ProjectID = action.ProjectID
		id, _, err := o.CreateDelivery(ctx, request, actor, correlation)
		if err != nil {
			result.Code, result.Message = "COMMAND_REJECTED", err.Error()
			return result
		}
		result.Status, result.ReferenceID = "accepted", id
	case "PAUSE_PROJECT":
		if err := o.TransitionProject(ctx, action.ProjectID, domain.ProjectPaused, "supervisor", actor, correlation); err != nil {
			result.Code, result.Message = "COMMAND_REJECTED", err.Error()
			return result
		}
		result.Status, result.ReferenceID = "accepted", action.ProjectID
	case "REQUEST_FLASH":
		op, err := o.CreateOperation(ctx, CreateOperationRequest{Kind: "flash", ProjectID: action.ProjectID, TaskID: action.TaskID, RiskLevel: "high", Parameters: action.Parameters, IdempotencyKey: "supervisor:" + run.ID + ":" + action.ID}, actor, correlation)
		if err != nil {
			result.Code, result.Message = "COMMAND_REJECTED", err.Error()
			return result
		}
		result.ReferenceID = op.ID
		if op.Status == "pending_approval" {
			result.Status, result.Code = "awaiting_approval", "APPROVAL_REQUIRED"
		} else {
			result.Status = "accepted"
		}
	case "ASK_USER", "REPLAN":
		result.Status, result.ReferenceID = "accepted", action.ID
	default:
		result.Code, result.Message = "UNSUPPORTED_ACTION", "action type is outside the versioned supervisor contract"
	}
	return result
}

func (o *Orchestrator) updateTaskPlan(ctx context.Context, action domain.SupervisorAction, expectedVersion int, priority string, expectedOutputs json.RawMessage, actor, correlation string) error {
	if priority == "" && len(expectedOutputs) == 0 {
		return fmt.Errorf("%w: no task plan fields supplied", ErrValidation)
	}
	if priority != "" && !slices.Contains([]string{"P0", "P1", "P2", "P3"}, priority) {
		return fmt.Errorf("%w: invalid priority", ErrValidation)
	}
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		var currentPriority, currentOutputs, projectID string
		var version int
		if err := tx.QueryRowContext(ctx, `SELECT project_id,priority,expected_outputs_json,version FROM tasks WHERE task_id=?`, action.TaskID).Scan(&projectID, &currentPriority, &currentOutputs, &version); err != nil {
			return store.EventInput{}, ErrNotFound
		}
		if projectID != action.ProjectID {
			return store.EventInput{}, fmt.Errorf("%w: task crosses project boundary", ErrPolicyDenied)
		}
		if version != expectedVersion {
			return store.EventInput{}, fmt.Errorf("%w: task version changed", ErrConflict)
		}
		if priority == "" {
			priority = currentPriority
		}
		if len(expectedOutputs) == 0 {
			expectedOutputs = json.RawMessage(currentOutputs)
		}
		result, err := tx.ExecContext(ctx, `UPDATE tasks SET priority=?,expected_outputs_json=?,version=version+1,updated_at=? WHERE task_id=? AND version=?`, priority, string(expectedOutputs), nowString(), action.TaskID, expectedVersion)
		if err != nil {
			return store.EventInput{}, err
		}
		if count, _ := result.RowsAffected(); count != 1 {
			return store.EventInput{}, fmt.Errorf("%w: task version changed", ErrConflict)
		}
		return store.EventInput{AggregateType: "task", AggregateID: action.TaskID, ProjectID: action.ProjectID, TaskID: action.TaskID, Type: "task.plan_updated.v1", ActorType: "supervisor", ActorID: actor, Payload: map[string]any{"priority": priority, "expected_outputs": expectedOutputs, "version": expectedVersion + 1}, CorrelationID: correlation}, nil
	})
	return err
}

func (o *Orchestrator) checkSupervisorPreconditions(ctx context.Context, run domain.SupervisorRun, action domain.SupervisorAction) error {
	var projectStatus string
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT status FROM projects WHERE project_id=?`, action.ProjectID).Scan(&projectStatus); err != nil {
		return ErrNotFound
	}
	var taskProject, taskStatus string
	var taskVersion int
	if action.TaskID != "" {
		if err := o.Store.DB().QueryRowContext(ctx, `SELECT project_id,status,version FROM tasks WHERE task_id=?`, action.TaskID).Scan(&taskProject, &taskStatus, &taskVersion); err != nil {
			return ErrNotFound
		}
		if taskProject != action.ProjectID {
			return fmt.Errorf("task crosses project boundary")
		}
	}
	for _, precondition := range action.Preconditions {
		parts := strings.SplitN(precondition, "=", 2)
		if len(parts) != 2 {
			return fmt.Errorf("invalid precondition %q", precondition)
		}
		switch parts[0] {
		case "snapshot.version":
			value, err := strconv.ParseInt(parts[1], 10, 64)
			if err != nil || value != run.SnapshotVersion {
				return fmt.Errorf("snapshot version mismatch")
			}
		case "project.status":
			if parts[1] != projectStatus {
				return fmt.Errorf("project status mismatch")
			}
		case "task.version":
			value, err := strconv.Atoi(parts[1])
			if action.TaskID == "" || err != nil || value != taskVersion {
				return fmt.Errorf("task version mismatch")
			}
		case "task.status":
			if action.TaskID == "" || parts[1] != taskStatus {
				return fmt.Errorf("task status mismatch")
			}
		default:
			return fmt.Errorf("unsupported precondition %q", parts[0])
		}
	}
	return nil
}

func (o *Orchestrator) recordSupervisorAction(ctx context.Context, run domain.SupervisorRun, action domain.SupervisorAction, ordinal int, result domain.ActionApplicationResult, actor, correlation string) error {
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		parameters := action.Parameters
		if len(parameters) == 0 {
			parameters = json.RawMessage(`{}`)
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO supervisor_actions(action_id,supervisor_run_id,ordinal,action_type,project_id,task_id,reason,preconditions_json,parameters_json,status,result_code,result_ref,result_message,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, action.ID, run.ID, ordinal, action.Type, action.ProjectID, nullableString(action.TaskID), action.Reason, jsonString(action.Preconditions), string(parameters), result.Status, result.Code, result.ReferenceID, result.Message, nowString())
		if err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "supervisor_action", AggregateID: action.ID, ProjectID: action.ProjectID, TaskID: action.TaskID, Type: "supervisor.action_" + result.Status + ".v1", ActorType: "supervisor", ActorID: actor, Payload: map[string]any{"action": action, "result": result}, CorrelationID: correlation, CausationID: run.ID}, nil
	})
	return err
}

func nullableString(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func (o *Orchestrator) RecordSupervisorDecision(ctx context.Context, decision domain.SupervisorDecision, actor, correlation string) error {
	if decision.ID == "" || decision.ProjectID == "" || decision.Action == "" || decision.Reason == "" {
		return fmt.Errorf("%w: incomplete supervisor decision", ErrValidation)
	}
	if !slices.Contains(supervisorActions, decision.Action) {
		return fmt.Errorf("%w: supervisor action is not enumerated", ErrPolicyDenied)
	}
	for _, tool := range decision.AllowedTools {
		if !slices.Contains(supervisorTools, tool) {
			return fmt.Errorf("%w: supervisor tool %q is not available", ErrPolicyDenied, tool)
		}
	}
	if decision.Action == "spawn_worker" && (decision.TaskID == "" || decision.Provider == "" || decision.RoleProfile == "") {
		return fmt.Errorf("%w: spawn_worker requires task, provider and role profile", ErrValidation)
	}
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		var projectCount int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM projects WHERE project_id=?`, decision.ProjectID).Scan(&projectCount); err != nil || projectCount != 1 {
			return store.EventInput{}, ErrNotFound
		}
		if decision.TaskID != "" {
			var taskProject string
			if err := tx.QueryRowContext(ctx, `SELECT project_id FROM tasks WHERE task_id=?`, decision.TaskID).Scan(&taskProject); err != nil {
				return store.EventInput{}, ErrNotFound
			}
			if taskProject != decision.ProjectID {
				return store.EventInput{}, fmt.Errorf("%w: supervisor decision crosses project boundary", ErrPolicyDenied)
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO supervisor_decisions(decision_id,project_id,task_id,action,provider,role_profile,reason,required_inputs_json,allowed_tools_json,completion_contract_json,status,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, decision.ID, decision.ProjectID, decision.TaskID, decision.Action, decision.Provider, decision.RoleProfile, decision.Reason, jsonString(decision.RequiredInputs), jsonString(decision.AllowedTools), string(decision.CompletionContract), "accepted", nowString()); err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "supervisor_decision", AggregateID: decision.ID, ProjectID: decision.ProjectID, TaskID: decision.TaskID, Type: "supervisor.decision", ActorType: "supervisor", ActorID: actor, Payload: decision, CorrelationID: correlation}, nil
	})
	return err
}

func (o *Orchestrator) Overview(ctx context.Context) (map[string]any, error) {
	projects, err := o.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := o.Store.DB().QueryContext(ctx, `SELECT project_id,status,count(*) FROM tasks GROUP BY project_id,status`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := map[string]map[string]int{}
	for rows.Next() {
		var project, status string
		var count int
		if err := rows.Scan(&project, &status, &count); err != nil {
			return nil, err
		}
		if counts[project] == nil {
			counts[project] = map[string]int{}
		}
		counts[project][status] = count
	}
	var workers, leases, approvals int
	_ = o.Store.DB().QueryRowContext(ctx, `SELECT count(*) FROM worker_runs WHERE status IN ('starting','running','waiting_tool')`).Scan(&workers)
	_ = o.Store.DB().QueryRowContext(ctx, `SELECT count(*) FROM resource_leases WHERE status='active'`).Scan(&leases)
	_ = o.Store.DB().QueryRowContext(ctx, `SELECT count(*) FROM operations WHERE status='pending_approval'`).Scan(&approvals)
	return map[string]any{"projects": projects, "task_counts": counts, "running_workers": workers, "active_leases": leases, "pending_approvals": approvals, "worker_limits": o.Limits, "providers": o.Workers.List(ctx)}, rows.Err()
}
