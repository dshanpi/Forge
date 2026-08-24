package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/dshanpi/Forge/internal/lynx"
	"github.com/dshanpi/Forge/internal/store"
)

type FlashParameters struct {
	BoardID        string `json:"board_id"`
	LeaseID        string `json:"lease_id"`
	ArtifactID     string `json:"artifact_id"`
	BoardProfileID string `json:"board_profile_id"`
}

// ExecuteFlash performs one attempt only. A failure is terminal until an
// operator creates and approves a new operation, matching the LYNX baseline.
func (o *Orchestrator) ExecuteFlash(ctx context.Context, operationID, actor string) (lynx.FlashResult, error) {
	if o.Lynx == nil {
		return lynx.FlashResult{}, fmt.Errorf("LYNX adapter is not configured")
	}
	request, err := o.flashPreflight(ctx, operationID)
	if err != nil {
		return lynx.FlashResult{}, err
	}
	safety, err := o.Lynx.HardwareSafetyStatus(ctx, request.ProjectID, request.BoardID)
	if err != nil {
		return lynx.FlashResult{}, err
	}
	if safety.Busy {
		return lynx.FlashResult{}, fmt.Errorf("%w: LYNX hardware safety gate is busy: %v", ErrConflict, safety.Activities)
	}
	if err := o.setOperationRunning(ctx, operationID, actor); err != nil {
		return lynx.FlashResult{}, err
	}
	result, runErr := o.Lynx.StartFlash(ctx, request)
	status := "succeeded"
	message := ""
	if result.Status == "inconclusive" {
		status = "recovery_required"
		message = "external LYNX flash task terminal state is unknown; reconcile the remote task before any new hardware action"
		if runErr != nil {
			message += ": " + runErr.Error()
		}
	} else if runErr != nil {
		status = "failed"
		message = runErr.Error()
	} else if result.Status != "success" {
		status = "failed"
		message = "LYNX flash result is " + result.Status
	}
	persistErr := o.finishOperation(ctx, operationID, status, message, actor, map[string]any{"flash_result": result})
	if persistErr != nil {
		return result, persistErr
	}
	if runErr != nil {
		return result, runErr
	}
	if status != "succeeded" {
		return result, fmt.Errorf("flash failed: %s", message)
	}
	return result, nil
}

func (o *Orchestrator) flashPreflight(ctx context.Context, operationID string) (lynx.FlashRequest, error) {
	var status, kind, projectID, taskID, paramsJSON, paramsHash, correlation string
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT status,kind,project_id,task_id,parameters_json,parameters_hash,correlation_id FROM operations WHERE operation_id=?`, operationID).Scan(&status, &kind, &projectID, &taskID, &paramsJSON, &paramsHash, &correlation); err != nil {
		return lynx.FlashRequest{}, ErrNotFound
	}
	if kind != "flash" || status != "queued" {
		return lynx.FlashRequest{}, fmt.Errorf("%w: flash operation is not queued", ErrConflict)
	}
	var params FlashParameters
	if err := json.Unmarshal([]byte(paramsJSON), &params); err != nil {
		return lynx.FlashRequest{}, fmt.Errorf("%w: invalid flash parameters", ErrValidation)
	}
	var projectProfile string
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT board_profile_id FROM projects WHERE project_id=?`, projectID).Scan(&projectProfile); err != nil {
		return lynx.FlashRequest{}, ErrNotFound
	}
	if params.BoardProfileID != projectProfile {
		return lynx.FlashRequest{}, fmt.Errorf("%w: flash profile does not match project", ErrPolicyDenied)
	}
	var boardProfile, allowedJSON string
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT board_profile_id,allowed_project_ids_json FROM board_instances WHERE board_id=?`, params.BoardID).Scan(&boardProfile, &allowedJSON); err != nil {
		return lynx.FlashRequest{}, fmt.Errorf("%w: board is not registered", ErrNotFound)
	}
	var allowed []string
	_ = json.Unmarshal([]byte(allowedJSON), &allowed)
	if boardProfile != params.BoardProfileID || !slices.Contains(allowed, projectID) {
		return lynx.FlashRequest{}, fmt.Errorf("%w: board is not allowed for project", ErrPolicyDenied)
	}
	var leaseProject, leaseTask, leaseType, leaseResource, leaseStatus, expires string
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT project_id,task_id,resource_type,resource_id,status,expires_at FROM resource_leases WHERE lease_id=?`, params.LeaseID).Scan(&leaseProject, &leaseTask, &leaseType, &leaseResource, &leaseStatus, &expires); err != nil {
		return lynx.FlashRequest{}, fmt.Errorf("%w: board lease is missing", ErrNotFound)
	}
	expiry, _ := time.Parse(time.RFC3339Nano, expires)
	if leaseProject != projectID || leaseTask != taskID || leaseType != "board" || leaseResource != params.BoardID || leaseStatus != "active" || time.Now().UTC().After(expiry) {
		return lynx.FlashRequest{}, fmt.Errorf("%w: board lease does not match operation", ErrPolicyDenied)
	}
	var artifactProject, artifactType, path, sha, commit string
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT project_id,type,path,sha256,source_commit FROM artifacts WHERE artifact_id=?`, params.ArtifactID).Scan(&artifactProject, &artifactType, &path, &sha, &commit); err != nil {
		return lynx.FlashRequest{}, fmt.Errorf("%w: firmware artifact is missing", ErrNotFound)
	}
	if artifactProject != projectID || artifactType != "firmware" || sha == "" || commit == "" {
		return lynx.FlashRequest{}, fmt.Errorf("%w: firmware binding is incomplete", ErrPolicyDenied)
	}
	var approvals int
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT count(*) FROM user_approvals WHERE operation_id=? AND action_hash=? AND status='approved' AND expires_at>?`, operationID, paramsHash, nowString()).Scan(&approvals); err != nil {
		return lynx.FlashRequest{}, err
	}
	if approvals != 1 {
		return lynx.FlashRequest{}, fmt.Errorf("%w: valid flash approval is missing", ErrPolicyDenied)
	}
	var conflicts int
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT count(*) FROM operations WHERE operation_id<>? AND status='running' AND kind IN ('flash','power_cycle','serial_capture')`, operationID).Scan(&conflicts); err != nil {
		return lynx.FlashRequest{}, err
	}
	if conflicts > 0 {
		return lynx.FlashRequest{}, fmt.Errorf("%w: another exclusive hardware operation is active", ErrConflict)
	}
	return lynx.FlashRequest{CorrelationID: correlation, ProjectID: projectID, TaskID: taskID, BoardID: params.BoardID, BoardProfileID: params.BoardProfileID, ArtifactID: params.ArtifactID, ArtifactPath: path, FirmwareSHA256: sha, SourceCommit: commit, LeaseID: params.LeaseID}, nil
}

func (o *Orchestrator) setOperationRunning(ctx context.Context, id, actor string) error {
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		var projectID, taskID, correlation string
		result, err := tx.ExecContext(ctx, `UPDATE operations SET status='running',updated_at=? WHERE operation_id=? AND status='queued'`, nowString(), id)
		if err != nil {
			return store.EventInput{}, err
		}
		affected, _ := result.RowsAffected()
		if affected != 1 {
			return store.EventInput{}, fmt.Errorf("%w: operation is not queued", ErrConflict)
		}
		if err := tx.QueryRowContext(ctx, `SELECT project_id,task_id,correlation_id FROM operations WHERE operation_id=?`, id).Scan(&projectID, &taskID, &correlation); err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "operation", AggregateID: id, ProjectID: projectID, TaskID: taskID, Type: "operation.running", ActorType: "orchestrator", ActorID: actor, Payload: map[string]string{"status": "running"}, CorrelationID: correlation}, nil
	})
	return err
}
func (o *Orchestrator) finishOperation(ctx context.Context, id, status, message, actor string, payload any) error {
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		var projectID, taskID, correlation string
		if err := tx.QueryRowContext(ctx, `SELECT project_id,task_id,correlation_id FROM operations WHERE operation_id=?`, id).Scan(&projectID, &taskID, &correlation); err != nil {
			return store.EventInput{}, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE operations SET status=?,error=?,updated_at=? WHERE operation_id=? AND status='running'`, status, message, nowString(), id); err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "operation", AggregateID: id, ProjectID: projectID, TaskID: taskID, Type: "operation." + status, ActorType: "lynx_adapter", ActorID: actor, Payload: payload, CorrelationID: correlation}, nil
	})
	return err
}
