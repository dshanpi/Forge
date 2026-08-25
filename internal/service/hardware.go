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
	FencingToken   int64  `json:"fencing_token"`
	ArtifactID     string `json:"artifact_id"`
	BoardProfileID string `json:"board_profile_id"`
}

type BoardActionParameters struct {
	BoardID        string `json:"board_id"`
	LeaseID        string `json:"lease_id"`
	FencingToken   int64  `json:"fencing_token"`
	TimeoutSeconds int    `json:"timeout_seconds,omitempty"`
}

func (o *Orchestrator) ExecuteHardwareOperation(ctx context.Context, operationID, actor string) (any, error) {
	if o.Lynx == nil {
		return nil, fmt.Errorf("LYNX adapter is not configured")
	}
	var kind string
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT kind FROM operations WHERE operation_id=?`, operationID).Scan(&kind); err != nil {
		return nil, ErrNotFound
	}
	if kind == "flash" {
		return o.ExecuteFlash(ctx, operationID, actor)
	}
	if kind != "power_cycle" && kind != "serial_capture" {
		return nil, fmt.Errorf("%w: operation is not a hardware action", ErrValidation)
	}
	request, correlation, err := o.boardActionPreflight(ctx, operationID, kind)
	if err != nil {
		return nil, err
	}
	safety, err := o.Lynx.HardwareSafetyStatus(ctx, request.ProjectID, request.BoardID)
	if err != nil {
		return nil, err
	}
	if safety.Busy {
		return nil, fmt.Errorf("%w: LYNX hardware safety gate is busy", ErrConflict)
	}
	if err := o.setOperationRunning(ctx, operationID, actor); err != nil {
		return nil, err
	}
	var result any
	var rawLogPath string
	var authoritative bool
	if kind == "power_cycle" {
		actionResult, actionErr := o.Lynx.PowerCycle(ctx, lynx.PowerCycleRequest{CorrelationID: correlation, ProjectID: request.ProjectID, TaskID: request.TaskID, BoardID: request.BoardID, LeaseID: request.LeaseID, FencingToken: request.FencingToken})
		result, err, rawLogPath, authoritative = actionResult, actionErr, actionResult.RawLogPath, actionResult.Authoritative
	} else {
		captureResult, captureErr := o.Lynx.CaptureSerial(ctx, lynx.SerialCaptureRequest{CorrelationID: correlation, ProjectID: request.ProjectID, TaskID: request.TaskID, BoardID: request.BoardID, LeaseID: request.LeaseID, FencingToken: request.FencingToken, TimeoutSeconds: request.TimeoutSeconds})
		result, err, rawLogPath, authoritative = captureResult, captureErr, captureResult.RawLogPath, captureResult.Authoritative
	}
	status, message := "succeeded", ""
	if err != nil {
		status, message = "failed", err.Error()
	} else {
		resultStatus := ""
		switch value := result.(type) {
		case lynx.ActionResult:
			resultStatus = value.Status
		case lynx.SerialCaptureResult:
			resultStatus = value.Status
		}
		if resultStatus == "inconclusive" || resultStatus == "unknown" {
			status, message = "recovery_required", "external LYNX action terminal state is unknown"
			err = fmt.Errorf("%s", message)
		} else if resultStatus != "success" {
			status, message = "failed", "LYNX action result is "+resultStatus
			err = fmt.Errorf("%s", message)
		}
	}
	evidenceIDs := []string{}
	if rawLogPath != "" {
		evidenceID, evidenceErr := o.recordHardwareLog(ctx, request.ProjectID, request.TaskID, rawLogPath, kind+".log", authoritative, actor, correlation)
		if evidenceErr != nil && status == "succeeded" {
			status, message = "recovery_required", "hardware action completed but raw evidence could not be persisted: "+evidenceErr.Error()
			err = evidenceErr
		} else if evidenceErr == nil {
			evidenceIDs = append(evidenceIDs, evidenceID)
		}
	}
	if persistErr := o.finishOperation(ctx, operationID, status, message, actor, map[string]any{"result": result, "evidence_ids": evidenceIDs}); persistErr != nil {
		return result, persistErr
	}
	return result, err
}

type scopedBoardAction struct {
	ProjectID, TaskID, BoardID, LeaseID string
	FencingToken                        int64
	TimeoutSeconds                      int
}

func (o *Orchestrator) boardActionPreflight(ctx context.Context, operationID, expectedKind string) (scopedBoardAction, string, error) {
	var status, kind, projectID, taskID, paramsJSON, correlation string
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT status,kind,project_id,task_id,parameters_json,correlation_id FROM operations WHERE operation_id=?`, operationID).Scan(&status, &kind, &projectID, &taskID, &paramsJSON, &correlation); err != nil {
		return scopedBoardAction{}, "", ErrNotFound
	}
	if kind != expectedKind || status != "queued" {
		return scopedBoardAction{}, "", fmt.Errorf("%w: hardware operation is not queued", ErrConflict)
	}
	var params BoardActionParameters
	if err := json.Unmarshal([]byte(paramsJSON), &params); err != nil || params.BoardID == "" || params.LeaseID == "" || params.FencingToken <= 0 {
		return scopedBoardAction{}, "", fmt.Errorf("%w: invalid board action parameters", ErrValidation)
	}
	var leaseProject, leaseTask, resourceType, resourceID, leaseStatus, expires string
	var token, current int64
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT project_id,task_id,resource_type,resource_id,status,expires_at,fencing_token FROM resource_leases WHERE lease_id=?`, params.LeaseID).Scan(&leaseProject, &leaseTask, &resourceType, &resourceID, &leaseStatus, &expires, &token); err != nil {
		return scopedBoardAction{}, "", ErrNotFound
	}
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT last_token FROM resource_fencing_counters WHERE resource_type=? AND resource_id=?`, resourceType, resourceID).Scan(&current); err != nil {
		return scopedBoardAction{}, "", ErrPolicyDenied
	}
	expiry, _ := time.Parse(time.RFC3339Nano, expires)
	if leaseProject != projectID || leaseTask != taskID || resourceType != "board" || resourceID != params.BoardID || leaseStatus != "active" || token != params.FencingToken || current != token || time.Now().UTC().After(expiry) {
		return scopedBoardAction{}, "", fmt.Errorf("%w: board lease does not match operation", ErrPolicyDenied)
	}
	var allowedJSON string
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT allowed_project_ids_json FROM board_instances WHERE board_id=?`, params.BoardID).Scan(&allowedJSON); err != nil {
		return scopedBoardAction{}, "", ErrNotFound
	}
	var allowed []string
	_ = json.Unmarshal([]byte(allowedJSON), &allowed)
	if !slices.Contains(allowed, projectID) {
		return scopedBoardAction{}, "", fmt.Errorf("%w: board is not allowed for project", ErrPolicyDenied)
	}
	return scopedBoardAction{ProjectID: projectID, TaskID: taskID, BoardID: params.BoardID, LeaseID: params.LeaseID, FencingToken: params.FencingToken, TimeoutSeconds: params.TimeoutSeconds}, correlation, nil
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
	evidenceIDs := []string{}
	if result.RawLogPath != "" {
		evidenceID, evidenceErr := o.recordHardwareLog(ctx, request.ProjectID, request.TaskID, result.RawLogPath, "flash.log", result.Authoritative, actor, request.CorrelationID)
		if evidenceErr != nil && status == "succeeded" {
			status = "recovery_required"
			message = "flash completed but raw evidence could not be persisted: " + evidenceErr.Error()
			runErr = evidenceErr
		} else if evidenceErr == nil {
			evidenceIDs = append(evidenceIDs, evidenceID)
		}
	}
	persistErr := o.finishOperation(ctx, operationID, status, message, actor, map[string]any{"flash_result": result, "evidence_ids": evidenceIDs})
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

func (o *Orchestrator) recordHardwareLog(ctx context.Context, projectID, taskID, rawLogPath, evidenceType string, authoritative bool, actor, correlation string) (string, error) {
	metadata, _ := json.Marshal(map[string]any{"producer": "lynx_runner", "authoritative_source": authoritative})
	artifact, err := o.IngestArtifact(ctx, IngestArtifactRequest{
		ProjectID:  projectID,
		TaskID:     taskID,
		Type:       "hardware_log",
		SourcePath: rawLogPath,
		Metadata:   metadata,
	}, actor, correlation)
	if err != nil {
		return "", err
	}
	artifactID, ok := artifact["artifact_id"].(string)
	if !ok || artifactID == "" {
		return "", fmt.Errorf("hardware log artifact id is missing")
	}
	evidenceMetadata, _ := json.Marshal(map[string]any{"producer": "lynx_runner", "source": "external_adapter", "authoritative": authoritative})
	return o.RecordEvidence(ctx, RecordEvidenceRequest{
		ProjectID:     projectID,
		TaskID:        taskID,
		ArtifactID:    artifactID,
		Type:          evidenceType,
		Summary:       "Raw evidence captured by the external LYNX Runner",
		Authoritative: authoritative,
		Metadata:      evidenceMetadata,
	}, actor, correlation)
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
	var fencingToken, currentToken int64
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT project_id,task_id,resource_type,resource_id,status,expires_at,fencing_token FROM resource_leases WHERE lease_id=?`, params.LeaseID).Scan(&leaseProject, &leaseTask, &leaseType, &leaseResource, &leaseStatus, &expires, &fencingToken); err != nil {
		return lynx.FlashRequest{}, fmt.Errorf("%w: board lease is missing", ErrNotFound)
	}
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT last_token FROM resource_fencing_counters WHERE resource_type=? AND resource_id=?`, leaseType, leaseResource).Scan(&currentToken); err != nil {
		return lynx.FlashRequest{}, fmt.Errorf("%w: resource fencing state is missing", ErrPolicyDenied)
	}
	expiry, _ := time.Parse(time.RFC3339Nano, expires)
	if params.FencingToken <= 0 || params.FencingToken != fencingToken || fencingToken != currentToken || leaseProject != projectID || leaseTask != taskID || leaseType != "board" || leaseResource != params.BoardID || leaseStatus != "active" || time.Now().UTC().After(expiry) {
		return lynx.FlashRequest{}, fmt.Errorf("%w: board lease does not match operation", ErrPolicyDenied)
	}
	var artifactProject, artifactType, artifactStatus, path, sha, commit string
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT project_id,type,status,path,sha256,source_commit FROM artifacts WHERE artifact_id=?`, params.ArtifactID).Scan(&artifactProject, &artifactType, &artifactStatus, &path, &sha, &commit); err != nil {
		return lynx.FlashRequest{}, fmt.Errorf("%w: firmware artifact is missing", ErrNotFound)
	}
	if artifactProject != projectID || artifactType != "firmware" || artifactStatus != "verified" || sha == "" || commit == "" {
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
	return lynx.FlashRequest{CorrelationID: correlation, ProjectID: projectID, TaskID: taskID, BoardID: params.BoardID, BoardProfileID: params.BoardProfileID, ArtifactID: params.ArtifactID, ArtifactPath: path, FirmwareSHA256: sha, SourceCommit: commit, LeaseID: params.LeaseID, FencingToken: params.FencingToken}, nil
}

func (o *Orchestrator) setOperationRunning(ctx context.Context, id, actor string) error {
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		var projectID, taskID, correlation, riskLevel string
		result, err := tx.ExecContext(ctx, `UPDATE operations SET status='running',updated_at=? WHERE operation_id=? AND status='queued'`, nowString(), id)
		if err != nil {
			return store.EventInput{}, err
		}
		affected, _ := result.RowsAffected()
		if affected != 1 {
			return store.EventInput{}, fmt.Errorf("%w: operation is not queued", ErrConflict)
		}
		if err := tx.QueryRowContext(ctx, `SELECT project_id,task_id,correlation_id,risk_level FROM operations WHERE operation_id=?`, id).Scan(&projectID, &taskID, &correlation, &riskLevel); err != nil {
			return store.EventInput{}, err
		}
		if riskLevel == "high" || riskLevel == "critical" {
			approval, err := tx.ExecContext(ctx, `UPDATE user_approvals SET status='consumed' WHERE operation_id=? AND status='approved' AND expires_at>?`, id, nowString())
			if err != nil {
				return store.EventInput{}, err
			}
			if count, _ := approval.RowsAffected(); count != 1 {
				return store.EventInput{}, fmt.Errorf("%w: approval could not be consumed", ErrPolicyDenied)
			}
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
