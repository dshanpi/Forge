package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/dshanpi/Forge/internal/domain"
)

func (o *Orchestrator) ListBuildRuns(ctx context.Context, projectID string) ([]domain.BuildRun, error) {
	query := `SELECT build_run_id FROM build_runs`
	args := []any{}
	if projectID != "" {
		query += ` WHERE project_id=?`
		args = append(args, projectID)
	}
	query += ` ORDER BY created_at DESC LIMIT 200`
	rows, err := o.Store.DB().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	items := make([]domain.BuildRun, 0, len(ids))
	for _, id := range ids {
		item, err := o.GetBuildRun(ctx, id)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, nil
}

func (o *Orchestrator) ListOperations(ctx context.Context, projectID string) ([]domain.Operation, error) {
	query := `SELECT operation_id,kind,project_id,task_id,risk_level,status,parameters_json,parameters_hash,correlation_id,error,created_at,updated_at FROM operations`
	args := []any{}
	if projectID != "" {
		query += ` WHERE project_id=?`
		args = append(args, projectID)
	}
	query += ` ORDER BY created_at DESC LIMIT 200`
	rows, err := o.Store.DB().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]domain.Operation, 0)
	for rows.Next() {
		var item domain.Operation
		var parameters, created, updated string
		if err := rows.Scan(&item.ID, &item.Kind, &item.ProjectID, &item.TaskID, &item.RiskLevel, &item.Status, &parameters, &item.ParametersHash, &item.CorrelationID, &item.Error, &created, &updated); err != nil {
			return nil, err
		}
		item.Parameters = json.RawMessage(parameters)
		item.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
		item.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updated)
		items = append(items, item)
	}
	return items, rows.Err()
}

func (o *Orchestrator) ListWorkflowRows(ctx context.Context, table, projectID string) ([]map[string]any, error) {
	var query string
	switch table {
	case "doc_jobs":
		query = `SELECT doc_job_id,project_id,task_id,type,status,facts_json,result_json,created_at,updated_at FROM doc_jobs`
	case "deliveries":
		query = `SELECT delivery_id,project_id,'',documentation_version,delivery_status,manifest_json,user_decision,created_at,updated_at FROM deliveries`
	case "worker_runs":
		query = `SELECT worker_run_id,project_id,task_id,provider,status,role_profile,COALESCE(structured_result_json,'{}'),created_at,COALESCE(ended_at,'') FROM worker_runs`
	case "hardware_test_plans":
		query = `SELECT hardware_test_plan_id,project_id,task_id,board_id,status,artifact_id,json_object('lease_id',lease_id,'fencing_token',fencing_token,'current_step',current_step),created_at,updated_at FROM hardware_test_plans`
	default:
		return nil, ErrValidation
	}
	args := []any{}
	if projectID != "" {
		query += ` WHERE project_id=?`
		args = append(args, projectID)
	}
	query += ` ORDER BY created_at DESC LIMIT 200`
	rows, err := o.Store.DB().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]map[string]any, 0)
	for rows.Next() {
		var id, project, task, kind, status, detail, payload, created, updated sql.NullString
		if err := rows.Scan(&id, &project, &task, &kind, &status, &detail, &payload, &created, &updated); err != nil {
			return nil, err
		}
		items = append(items, map[string]any{"id": id.String, "project_id": project.String, "task_id": task.String, "kind": kind.String, "status": status.String, "detail": detail.String, "payload": json.RawMessage(payload.String), "created_at": created.String, "updated_at": updated.String})
	}
	return items, rows.Err()
}
