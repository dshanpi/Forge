package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/dshanpi/Forge/internal/store"
	"github.com/google/uuid"
)

type CreateChangeRequestRequest struct {
	ProjectID      string                `json:"project_id"`
	BaseBaselineID string                `json:"base_baseline_id"`
	Title          string                `json:"title"`
	Description    string                `json:"description"`
	Proposed       CreateBaselineRequest `json:"proposed_baseline"`
}

func (o *Orchestrator) CreateChangeRequest(ctx context.Context, req CreateChangeRequestRequest, actor, correlation string) (string, error) {
	if req.ProjectID == "" || req.BaseBaselineID == "" || req.Title == "" || req.Description == "" || req.Proposed.Version == "" || req.Proposed.Content == "" {
		return "", fmt.Errorf("%w: incomplete change request", ErrValidation)
	}
	proposed, _ := json.Marshal(req.Proposed)
	id := "CR-" + uuid.NewString()
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		var current string
		if err := tx.QueryRowContext(ctx, `SELECT requirement_baseline_id FROM projects WHERE project_id=?`, req.ProjectID).Scan(&current); err != nil {
			return store.EventInput{}, ErrNotFound
		}
		if current != req.BaseBaselineID {
			return store.EventInput{}, fmt.Errorf("%w: change request baseline is not current", ErrConflict)
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO change_requests(change_request_id,project_id,baseline_id,title,description,status,proposed_baseline_json,created_by,created_at) VALUES(?,?,?,?,?,'draft',?,?,?)`, id, req.ProjectID, req.BaseBaselineID, req.Title, req.Description, string(proposed), actor, nowString())
		if err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "change_request", AggregateID: id, ProjectID: req.ProjectID, Type: "change_request.created.v1", ActorType: "user", ActorID: actor, Payload: map[string]string{"title": req.Title, "base_baseline_id": req.BaseBaselineID}, CorrelationID: correlation}, nil
	})
	return id, err
}

func (o *Orchestrator) AnalyzeChangeRequest(ctx context.Context, id, actor, correlation string) (json.RawMessage, error) {
	var projectID, baselineID, status string
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT project_id,baseline_id,status FROM change_requests WHERE change_request_id=?`, id).Scan(&projectID, &baselineID, &status); err != nil {
		return nil, ErrNotFound
	}
	if status != "draft" && status != "analyzing" {
		return nil, fmt.Errorf("%w: change request cannot be analyzed", ErrConflict)
	}
	queryIDs := func(query string, args ...any) ([]string, error) {
		rows, err := o.Store.DB().QueryContext(ctx, query, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var ids []string
		for rows.Next() {
			var value string
			if err := rows.Scan(&value); err != nil {
				return nil, err
			}
			ids = append(ids, value)
		}
		return ids, rows.Err()
	}
	tasks, err := queryIDs(`SELECT task_id FROM tasks WHERE project_id=? AND baseline_id=? AND status<>'cancelled'`, projectID, baselineID)
	if err != nil {
		return nil, err
	}
	artifacts, err := queryIDs(`SELECT artifact_id FROM artifacts WHERE project_id=?`, projectID)
	if err != nil {
		return nil, err
	}
	docs, err := queryIDs(`SELECT doc_job_id FROM doc_jobs WHERE project_id=? AND status<>'archived'`, projectID)
	if err != nil {
		return nil, err
	}
	validators, err := queryIDs(`SELECT validator_run_id FROM validator_runs WHERE project_id=?`, projectID)
	if err != nil {
		return nil, err
	}
	impact, _ := json.Marshal(map[string]any{"base_baseline_id": baselineID, "affected_tasks": tasks, "artifacts_to_revalidate": artifacts, "validator_runs_to_expire": validators, "documents_to_mark_stale": docs})
	_, err = o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		if _, err := tx.ExecContext(ctx, `UPDATE change_requests SET status='awaiting_approval',impact_snapshot_json=? WHERE change_request_id=? AND status IN ('draft','analyzing')`, string(impact), id); err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "change_request", AggregateID: id, ProjectID: projectID, Type: "change_request.impact_analyzed.v1", ActorType: "supervisor", ActorID: actor, Payload: json.RawMessage(impact), CorrelationID: correlation}, nil
	})
	return impact, err
}

func (o *Orchestrator) ApproveChangeRequest(ctx context.Context, id, actor, correlation string) (string, error) {
	var projectID, baseBaselineID, status, proposedJSON string
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT project_id,baseline_id,status,proposed_baseline_json FROM change_requests WHERE change_request_id=?`, id).Scan(&projectID, &baseBaselineID, &status, &proposedJSON); err != nil {
		return "", ErrNotFound
	}
	if status != "awaiting_approval" {
		return "", fmt.Errorf("%w: change request does not await approval", ErrConflict)
	}
	var proposed CreateBaselineRequest
	if err := json.Unmarshal([]byte(proposedJSON), &proposed); err != nil {
		return "", err
	}
	proposed.Supersedes = baseBaselineID
	baseline, err := o.CreateBaseline(ctx, projectID, proposed, actor, correlation)
	if err != nil {
		return "", err
	}
	if err := o.ConfirmBaseline(ctx, projectID, baseline.ID, actor, correlation); err != nil {
		return "", err
	}
	_, err = o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		if _, err := tx.ExecContext(ctx, `UPDATE change_requests SET status='implemented',resulting_baseline_id=?,decided_at=? WHERE change_request_id=?`, baseline.ID, nowString(), id); err != nil {
			return store.EventInput{}, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE doc_versions SET status='stale' WHERE project_id=? AND status IN ('draft','validated','approved')`, projectID); err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "change_request", AggregateID: id, ProjectID: projectID, Type: "change_request.approved.v1", ActorType: "user", ActorID: actor, Payload: map[string]string{"resulting_baseline_id": baseline.ID}, CorrelationID: correlation}, nil
	})
	return baseline.ID, err
}
