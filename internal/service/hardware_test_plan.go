package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/dshanpi/Forge/internal/store"
	"github.com/google/uuid"
)

type HardwareTestStepRequest struct {
	Kind   string          `json:"kind"`
	Config json.RawMessage `json:"config,omitempty"`
}

type CreateHardwareTestPlanRequest struct {
	ProjectID    string                    `json:"project_id"`
	TaskID       string                    `json:"task_id"`
	BoardID      string                    `json:"board_id"`
	ArtifactID   string                    `json:"artifact_id"`
	LeaseID      string                    `json:"lease_id"`
	FencingToken int64                     `json:"fencing_token"`
	Steps        []HardwareTestStepRequest `json:"steps"`
}

type HardwareTestPlanResult struct {
	PlanID      string `json:"hardware_test_plan_id"`
	Status      string `json:"status"`
	StepOrdinal int    `json:"step_ordinal,omitempty"`
	StepKind    string `json:"step_kind,omitempty"`
	OperationID string `json:"operation_id,omitempty"`
	ResultRef   string `json:"result_ref,omitempty"`
	Message     string `json:"message,omitempty"`
}

func (o *Orchestrator) CreateHardwareTestPlan(ctx context.Context, req CreateHardwareTestPlanRequest, actor, correlation string) (string, error) {
	if req.ProjectID == "" || req.TaskID == "" || req.BoardID == "" || req.ArtifactID == "" || req.LeaseID == "" || req.FencingToken <= 0 || len(req.Steps) == 0 {
		return "", fmt.Errorf("%w: incomplete hardware test plan", ErrValidation)
	}
	for _, step := range req.Steps {
		if !slices.Contains([]string{"flash", "power_cycle", "serial_capture", "validator"}, step.Kind) {
			return "", fmt.Errorf("%w: unsupported hardware test step %q", ErrValidation, step.Kind)
		}
	}
	if err := o.validateHardwareTestPlanScope(ctx, req); err != nil {
		return "", err
	}
	planID := "HTP-" + uuid.NewString()
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		now := nowString()
		if _, err := tx.ExecContext(ctx, `INSERT INTO hardware_test_plans(hardware_test_plan_id,project_id,task_id,board_id,artifact_id,lease_id,fencing_token,status,current_step,correlation_id,created_at,updated_at) VALUES(?,?,?,?,?,?,?,'queued',0,?,?,?)`, planID, req.ProjectID, req.TaskID, req.BoardID, req.ArtifactID, req.LeaseID, req.FencingToken, correlation, now, now); err != nil {
			return store.EventInput{}, err
		}
		for ordinal, step := range req.Steps {
			config := step.Config
			if len(config) == 0 {
				config = json.RawMessage(`{}`)
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO hardware_test_steps(hardware_test_plan_id,ordinal,kind,config_json,status) VALUES(?,?,?,?,'queued')`, planID, ordinal+1, step.Kind, string(config)); err != nil {
				return store.EventInput{}, err
			}
		}
		return store.EventInput{AggregateType: "hardware_test_plan", AggregateID: planID, ProjectID: req.ProjectID, TaskID: req.TaskID, Type: "hardware_test_plan.created.v1", ActorType: "user", ActorID: actor, Payload: map[string]any{"board_id": req.BoardID, "artifact_id": req.ArtifactID, "step_count": len(req.Steps), "fencing_token": req.FencingToken}, CorrelationID: correlation}, nil
	})
	return planID, err
}

func (o *Orchestrator) validateHardwareTestPlanScope(ctx context.Context, req CreateHardwareTestPlanRequest) error {
	var taskProject string
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT project_id FROM tasks WHERE task_id=?`, req.TaskID).Scan(&taskProject); err != nil || taskProject != req.ProjectID {
		return fmt.Errorf("%w: task does not belong to project", ErrPolicyDenied)
	}
	var artifactProject, artifactType, artifactStatus string
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT project_id,type,status FROM artifacts WHERE artifact_id=?`, req.ArtifactID).Scan(&artifactProject, &artifactType, &artifactStatus); err != nil || artifactProject != req.ProjectID || artifactType != "firmware" || artifactStatus != "verified" {
		return fmt.Errorf("%w: plan requires a verified project firmware artifact", ErrPolicyDenied)
	}
	var leaseProject, leaseTask, resourceType, resourceID, leaseStatus, expiresAt string
	var token, currentToken int64
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT project_id,task_id,resource_type,resource_id,status,fencing_token,expires_at FROM resource_leases WHERE lease_id=?`, req.LeaseID).Scan(&leaseProject, &leaseTask, &resourceType, &resourceID, &leaseStatus, &token, &expiresAt); err != nil {
		return fmt.Errorf("%w: board lease is missing", ErrNotFound)
	}
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT last_token FROM resource_fencing_counters WHERE resource_type=? AND resource_id=?`, resourceType, resourceID).Scan(&currentToken); err != nil {
		return fmt.Errorf("%w: board fencing state is missing", ErrPolicyDenied)
	}
	expires, _ := time.Parse(time.RFC3339Nano, expiresAt)
	if leaseProject != req.ProjectID || leaseTask != req.TaskID || resourceType != "board" || resourceID != req.BoardID || leaseStatus != "active" || token != req.FencingToken || currentToken != token || time.Now().UTC().After(expires) {
		return fmt.Errorf("%w: plan board lease scope or fencing token is invalid", ErrPolicyDenied)
	}
	var allowedJSON string
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT allowed_project_ids_json FROM board_instances WHERE board_id=?`, req.BoardID).Scan(&allowedJSON); err != nil {
		return fmt.Errorf("%w: board is missing", ErrNotFound)
	}
	var allowed []string
	_ = json.Unmarshal([]byte(allowedJSON), &allowed)
	if !slices.Contains(allowed, req.ProjectID) {
		return fmt.Errorf("%w: board is outside project scope", ErrPolicyDenied)
	}
	return nil
}

func (o *Orchestrator) GetHardwareTestPlan(ctx context.Context, planID string) (map[string]any, error) {
	var projectID, taskID, boardID, artifactID, leaseID, status, correlation, createdAt, updatedAt string
	var fencingToken int64
	var currentStep int
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT project_id,task_id,board_id,artifact_id,lease_id,fencing_token,status,current_step,correlation_id,created_at,updated_at FROM hardware_test_plans WHERE hardware_test_plan_id=?`, planID).Scan(&projectID, &taskID, &boardID, &artifactID, &leaseID, &fencingToken, &status, &currentStep, &correlation, &createdAt, &updatedAt); err != nil {
		return nil, ErrNotFound
	}
	rows, err := o.Store.DB().QueryContext(ctx, `SELECT ordinal,kind,config_json,status,COALESCE(operation_id,''),result_ref,error,COALESCE(started_at,''),COALESCE(finished_at,'') FROM hardware_test_steps WHERE hardware_test_plan_id=? ORDER BY ordinal`, planID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	steps := []map[string]any{}
	for rows.Next() {
		var ordinal int
		var kind, configJSON, stepStatus, operationID, resultRef, stepError, startedAt, finishedAt string
		if err := rows.Scan(&ordinal, &kind, &configJSON, &stepStatus, &operationID, &resultRef, &stepError, &startedAt, &finishedAt); err != nil {
			return nil, err
		}
		steps = append(steps, map[string]any{"ordinal": ordinal, "kind": kind, "config": json.RawMessage(configJSON), "status": stepStatus, "operation_id": operationID, "result_ref": resultRef, "error": stepError, "started_at": startedAt, "finished_at": finishedAt})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return map[string]any{"hardware_test_plan_id": planID, "project_id": projectID, "task_id": taskID, "board_id": boardID, "artifact_id": artifactID, "lease_id": leaseID, "fencing_token": fencingToken, "status": status, "current_step": currentStep, "correlation_id": correlation, "created_at": createdAt, "updated_at": updatedAt, "steps": steps}, nil
}

// AdvanceHardwareTestPlan executes at most one step. This gives approvals,
// cancellation and recovery a durable safe point between every side effect.
func (o *Orchestrator) AdvanceHardwareTestPlan(ctx context.Context, planID, actor string) (HardwareTestPlanResult, error) {
	var projectID, taskID, boardID, artifactID, leaseID, planStatus, correlation string
	var fencingToken int64
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT project_id,task_id,board_id,artifact_id,lease_id,fencing_token,status,correlation_id FROM hardware_test_plans WHERE hardware_test_plan_id=?`, planID).Scan(&projectID, &taskID, &boardID, &artifactID, &leaseID, &fencingToken, &planStatus, &correlation); err != nil {
		return HardwareTestPlanResult{}, ErrNotFound
	}
	if planStatus == "completed" || planStatus == "blocked" || planStatus == "cancelled" {
		return HardwareTestPlanResult{}, fmt.Errorf("%w: hardware test plan is terminal", ErrConflict)
	}
	if err := o.validateHardwareTestPlanScope(ctx, CreateHardwareTestPlanRequest{ProjectID: projectID, TaskID: taskID, BoardID: boardID, ArtifactID: artifactID, LeaseID: leaseID, FencingToken: fencingToken, Steps: []HardwareTestStepRequest{{Kind: "validator"}}}); err != nil {
		_ = o.finishHardwareTestStep(ctx, planID, 0, "blocked", "", err.Error(), actor, correlation)
		return HardwareTestPlanResult{PlanID: planID, Status: "blocked", Message: err.Error()}, err
	}
	var ordinal int
	var kind, configJSON, stepStatus, operationID string
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT ordinal,kind,config_json,status,COALESCE(operation_id,'') FROM hardware_test_steps WHERE hardware_test_plan_id=? AND status IN ('queued','awaiting_approval') ORDER BY ordinal LIMIT 1`, planID).Scan(&ordinal, &kind, &configJSON, &stepStatus, &operationID); err != nil {
		if err == sql.ErrNoRows {
			if finishErr := o.completeHardwareTestPlan(ctx, planID, actor, correlation); finishErr != nil {
				return HardwareTestPlanResult{}, finishErr
			}
			return HardwareTestPlanResult{PlanID: planID, Status: "completed"}, nil
		}
		return HardwareTestPlanResult{}, err
	}
	if kind == "validator" {
		var req RunValidatorRequest
		if err := json.Unmarshal([]byte(configJSON), &req); err != nil {
			return o.blockHardwareTestPlan(ctx, planID, ordinal, kind, operationID, "invalid validator step config", actor, correlation)
		}
		req.ProjectID, req.TaskID = projectID, taskID
		runID, _, status, err := o.RunValidator(ctx, req, actor, correlation)
		if err != nil || status != "pass" {
			message := "validator did not pass: " + status
			if err != nil {
				message = err.Error()
			}
			return o.blockHardwareTestPlan(ctx, planID, ordinal, kind, "", message, actor, correlation)
		}
		if err := o.finishHardwareTestStep(ctx, planID, ordinal, "passed", runID, "", actor, correlation); err != nil {
			return HardwareTestPlanResult{}, err
		}
		return HardwareTestPlanResult{PlanID: planID, Status: "running", StepOrdinal: ordinal, StepKind: kind, ResultRef: runID}, nil
	}
	if operationID == "" {
		parameters := any(BoardActionParameters{BoardID: boardID, LeaseID: leaseID, FencingToken: fencingToken})
		risk := "medium"
		if kind == "flash" {
			var boardProfileID string
			if err := o.Store.DB().QueryRowContext(ctx, `SELECT board_profile_id FROM projects WHERE project_id=?`, projectID).Scan(&boardProfileID); err != nil {
				return HardwareTestPlanResult{}, err
			}
			parameters = FlashParameters{BoardID: boardID, LeaseID: leaseID, FencingToken: fencingToken, ArtifactID: artifactID, BoardProfileID: boardProfileID}
			risk = "high"
		} else if kind == "power_cycle" {
			risk = "high"
		}
		if kind == "serial_capture" {
			var config struct {
				TimeoutSeconds int `json:"timeout_seconds"`
			}
			_ = json.Unmarshal([]byte(configJSON), &config)
			parameters = BoardActionParameters{BoardID: boardID, LeaseID: leaseID, FencingToken: fencingToken, TimeoutSeconds: config.TimeoutSeconds}
		}
		encoded, _ := json.Marshal(parameters)
		op, err := o.CreateOperation(ctx, CreateOperationRequest{Kind: kind, ProjectID: projectID, TaskID: taskID, RiskLevel: risk, Parameters: encoded, IdempotencyKey: fmt.Sprintf("hardware-test-plan:%s:%d", planID, ordinal)}, actor, correlation)
		if err != nil {
			return o.blockHardwareTestPlan(ctx, planID, ordinal, kind, "", err.Error(), actor, correlation)
		}
		operationID = op.ID
		if _, err := o.Store.DB().ExecContext(ctx, `UPDATE hardware_test_steps SET operation_id=?,status=?,started_at=? WHERE hardware_test_plan_id=? AND ordinal=?`, operationID, map[bool]string{true: "awaiting_approval", false: "running"}[op.Status == "pending_approval"], nowString(), planID, ordinal); err != nil {
			return HardwareTestPlanResult{}, err
		}
		if op.Status == "pending_approval" {
			_, _ = o.Store.DB().ExecContext(ctx, `UPDATE hardware_test_plans SET status='awaiting_approval',current_step=?,updated_at=? WHERE hardware_test_plan_id=?`, ordinal, nowString(), planID)
			return HardwareTestPlanResult{PlanID: planID, Status: "awaiting_approval", StepOrdinal: ordinal, StepKind: kind, OperationID: operationID, Message: "operation approval is required"}, nil
		}
	}
	var operationStatus string
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT status FROM operations WHERE operation_id=?`, operationID).Scan(&operationStatus); err != nil {
		return HardwareTestPlanResult{}, err
	}
	if operationStatus == "pending_approval" {
		return HardwareTestPlanResult{PlanID: planID, Status: "awaiting_approval", StepOrdinal: ordinal, StepKind: kind, OperationID: operationID, Message: "operation approval is required"}, nil
	}
	if operationStatus == "queued" {
		if _, err := o.ExecuteHardwareOperation(ctx, operationID, actor); err != nil {
			_ = o.Store.DB().QueryRowContext(ctx, `SELECT status FROM operations WHERE operation_id=?`, operationID).Scan(&operationStatus)
			return o.blockHardwareTestPlan(ctx, planID, ordinal, kind, operationID, "hardware operation ended as "+operationStatus+": "+err.Error(), actor, correlation)
		}
		operationStatus = "succeeded"
	}
	if operationStatus != "succeeded" {
		return o.blockHardwareTestPlan(ctx, planID, ordinal, kind, operationID, "hardware operation is "+operationStatus, actor, correlation)
	}
	if err := o.finishHardwareTestStep(ctx, planID, ordinal, "passed", operationID, "", actor, correlation); err != nil {
		return HardwareTestPlanResult{}, err
	}
	return HardwareTestPlanResult{PlanID: planID, Status: "running", StepOrdinal: ordinal, StepKind: kind, OperationID: operationID, ResultRef: operationID}, nil
}

func (o *Orchestrator) blockHardwareTestPlan(ctx context.Context, planID string, ordinal int, kind, operationID, message, actor, correlation string) (HardwareTestPlanResult, error) {
	if err := o.finishHardwareTestStep(ctx, planID, ordinal, "failed", operationID, message, actor, correlation); err != nil {
		return HardwareTestPlanResult{}, err
	}
	return HardwareTestPlanResult{PlanID: planID, Status: "blocked", StepOrdinal: ordinal, StepKind: kind, OperationID: operationID, Message: message}, fmt.Errorf("hardware test plan blocked: %s", message)
}

func (o *Orchestrator) finishHardwareTestStep(ctx context.Context, planID string, ordinal int, status, resultRef, message, actor, correlation string) error {
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		var projectID, taskID string
		if err := tx.QueryRowContext(ctx, `SELECT project_id,task_id FROM hardware_test_plans WHERE hardware_test_plan_id=?`, planID).Scan(&projectID, &taskID); err != nil {
			return store.EventInput{}, ErrNotFound
		}
		if ordinal > 0 {
			if _, err := tx.ExecContext(ctx, `UPDATE hardware_test_steps SET status=?,result_ref=?,error=?,finished_at=? WHERE hardware_test_plan_id=? AND ordinal=?`, status, resultRef, message, nowString(), planID, ordinal); err != nil {
				return store.EventInput{}, err
			}
		}
		planStatus := "running"
		if status == "failed" || status == "blocked" {
			planStatus = "blocked"
			if _, err := tx.ExecContext(ctx, `UPDATE hardware_test_steps SET status='blocked',error='prior step did not pass' WHERE hardware_test_plan_id=? AND ordinal>? AND status='queued'`, planID, ordinal); err != nil {
				return store.EventInput{}, err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE hardware_test_plans SET status=?,current_step=?,updated_at=? WHERE hardware_test_plan_id=?`, planStatus, ordinal, nowString(), planID); err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "hardware_test_plan", AggregateID: planID, ProjectID: projectID, TaskID: taskID, Type: "hardware_test_plan.step_" + status + ".v1", ActorType: "orchestrator", ActorID: actor, Payload: map[string]any{"ordinal": ordinal, "status": status, "result_ref": resultRef, "message": message}, CorrelationID: correlation}, nil
	})
	return err
}

func (o *Orchestrator) completeHardwareTestPlan(ctx context.Context, planID, actor, correlation string) error {
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		var projectID, taskID string
		if err := tx.QueryRowContext(ctx, `SELECT project_id,task_id FROM hardware_test_plans WHERE hardware_test_plan_id=?`, planID).Scan(&projectID, &taskID); err != nil {
			return store.EventInput{}, ErrNotFound
		}
		if _, err := tx.ExecContext(ctx, `UPDATE hardware_test_plans SET status='completed',updated_at=? WHERE hardware_test_plan_id=? AND status IN ('queued','running','awaiting_approval')`, nowString(), planID); err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "hardware_test_plan", AggregateID: planID, ProjectID: projectID, TaskID: taskID, Type: "hardware_test_plan.completed.v1", ActorType: "orchestrator", ActorID: actor, Payload: map[string]string{"status": "completed"}, CorrelationID: correlation}, nil
	})
	return err
}
