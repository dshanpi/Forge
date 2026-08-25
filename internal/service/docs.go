package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/dshanpi/Forge/internal/store"
	"github.com/google/uuid"
)

type RequestPublicationRequest struct {
	DocVersionID  string `json:"doc_version_id"`
	Target        string `json:"target"`
	TargetVersion string `json:"target_version"`
}

func (o *Orchestrator) RequestDocPublication(ctx context.Context, req RequestPublicationRequest, actor, correlation string) (string, string, error) {
	if req.DocVersionID == "" || req.Target == "" || req.TargetVersion == "" {
		return "", "", fmt.Errorf("%w: document version, target and target version are required", ErrValidation)
	}
	var jobID, projectID, digest, status string
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT doc_job_id,project_id,content_sha256,status FROM doc_versions WHERE doc_version_id=?`, req.DocVersionID).Scan(&jobID, &projectID, &digest, &status); err != nil {
		return "", "", ErrNotFound
	}
	if status != "validated" && status != "approved" {
		return "", "", fmt.Errorf("%w: document version is not publishable", ErrConflict)
	}
	parameters, _ := json.Marshal(map[string]string{"doc_version_id": req.DocVersionID, "target": req.Target, "target_version": req.TargetVersion, "content_sha256": digest})
	op, err := o.CreateOperation(ctx, CreateOperationRequest{Kind: "docs_publish", ProjectID: projectID, RiskLevel: "high", Parameters: parameters, IdempotencyKey: "docs-publish:" + req.DocVersionID + ":" + req.Target + ":" + req.TargetVersion}, actor, correlation)
	if err != nil {
		return "", "", err
	}
	publicationID := "PUB-" + uuid.NewString()
	_, err = o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		_, err := tx.ExecContext(ctx, `INSERT INTO doc_publications(publication_id,doc_job_id,doc_version_id,operation_id,target,version,status,target_digest,created_at) VALUES(?,?,?,?,?,?,'pending',?,?)`, publicationID, jobID, req.DocVersionID, op.ID, req.Target, req.TargetVersion, digest, nowString())
		if err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "publication", AggregateID: publicationID, ProjectID: projectID, Type: "publication.requested.v1", ActorType: "user", ActorID: actor, Payload: map[string]string{"doc_version_id": req.DocVersionID, "operation_id": op.ID, "target": req.Target, "target_digest": digest}, CorrelationID: correlation}, nil
	})
	return publicationID, op.ID, err
}

// ReconcileSimulatedPublication closes only a non-authoritative staging/fake loop.
// A production publisher adapter must have its own authenticated command path.
func (o *Orchestrator) ReconcileSimulatedPublication(ctx context.Context, id, observedDigest, publicURL, actor, correlation string) error {
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		var projectID, versionID, operationID, expected, status string
		if err := tx.QueryRowContext(ctx, `SELECT dv.project_id,p.doc_version_id,p.operation_id,p.target_digest,p.status FROM doc_publications p JOIN doc_versions dv ON dv.doc_version_id=p.doc_version_id WHERE p.publication_id=?`, id).Scan(&projectID, &versionID, &operationID, &expected, &status); err != nil {
			return store.EventInput{}, ErrNotFound
		}
		if status != "pending" {
			return store.EventInput{}, fmt.Errorf("%w: publication is not pending", ErrConflict)
		}
		var operationStatus string
		if err := tx.QueryRowContext(ctx, `SELECT status FROM operations WHERE operation_id=?`, operationID).Scan(&operationStatus); err != nil || operationStatus != "queued" {
			return store.EventInput{}, fmt.Errorf("%w: publication approval is absent", ErrConflict)
		}
		if observedDigest != expected {
			return store.EventInput{}, fmt.Errorf("%w: remote content digest mismatch", ErrConflict)
		}
		now := nowString()
		approval, err := tx.ExecContext(ctx, `UPDATE user_approvals SET status='consumed' WHERE operation_id=? AND status='approved' AND expires_at>?`, operationID, now)
		if err != nil {
			return store.EventInput{}, err
		}
		if count, _ := approval.RowsAffected(); count != 1 {
			return store.EventInput{}, fmt.Errorf("%w: publication approval could not be consumed", ErrPolicyDenied)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE doc_publications SET status='published',public_url=?,authoritative=0 WHERE publication_id=?`, publicURL, id); err != nil {
			return store.EventInput{}, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE doc_versions SET status='published' WHERE doc_version_id=?`, versionID); err != nil {
			return store.EventInput{}, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE operations SET status='succeeded',updated_at=? WHERE operation_id=?`, now, operationID); err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "publication", AggregateID: id, ProjectID: projectID, Type: "publication.published.v1", ActorType: "system", ActorID: actor, Payload: map[string]any{"public_url": publicURL, "content_sha256": observedDigest, "authoritative": false, "environment": "simulated"}, CorrelationID: correlation}, nil
	})
	return err
}

func (o *Orchestrator) MarkDocumentationStale(ctx context.Context, projectID, dependencyRef, actor, correlation string) (int64, error) {
	var affected int64
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		result, err := tx.ExecContext(ctx, `UPDATE doc_versions SET status='stale' WHERE project_id=? AND status IN ('draft','validated','approved') AND EXISTS (SELECT 1 FROM json_each(dependency_refs_json) WHERE value=?)`, projectID, dependencyRef)
		if err != nil {
			return store.EventInput{}, err
		}
		affected, _ = result.RowsAffected()
		if _, err := tx.ExecContext(ctx, `UPDATE doc_jobs SET status='stale',updated_at=? WHERE doc_job_id IN (SELECT doc_job_id FROM doc_versions WHERE project_id=? AND status='stale')`, nowString(), projectID); err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "project", AggregateID: projectID, ProjectID: projectID, Type: "docs.dependencies_stale.v1", ActorType: "system", ActorID: actor, Payload: map[string]any{"dependency_ref": dependencyRef, "affected": affected}, CorrelationID: correlation}, nil
	})
	return affected, err
}

func (o *Orchestrator) RequestPublicationRollback(ctx context.Context, publicationID, actor, correlation string) (string, error) {
	var projectID, target, version, digest, status string
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT dv.project_id,p.target,p.version,p.target_digest,p.status FROM doc_publications p JOIN doc_versions dv ON dv.doc_version_id=p.doc_version_id WHERE p.publication_id=?`, publicationID).Scan(&projectID, &target, &version, &digest, &status); err != nil {
		return "", ErrNotFound
	}
	if status != "published" {
		return "", fmt.Errorf("%w: only a published version can be rolled back", ErrConflict)
	}
	parameters, _ := json.Marshal(map[string]string{"publication_id": publicationID, "target": target, "target_version": version, "content_sha256": digest})
	op, err := o.CreateOperation(ctx, CreateOperationRequest{Kind: "docs_rollback", ProjectID: projectID, RiskLevel: "high", Parameters: parameters, IdempotencyKey: "docs-rollback:" + publicationID}, actor, correlation)
	if err != nil {
		return "", err
	}
	_, err = o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		if _, err := tx.ExecContext(ctx, `UPDATE doc_publications SET status='rollback_pending',operation_id=? WHERE publication_id=?`, op.ID, publicationID); err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "publication", AggregateID: publicationID, ProjectID: projectID, Type: "publication.rollback_requested.v1", ActorType: "user", ActorID: actor, Payload: map[string]string{"operation_id": op.ID, "target": target}, CorrelationID: correlation}, nil
	})
	return op.ID, err
}

func (o *Orchestrator) ReconcileSimulatedRollback(ctx context.Context, publicationID, actor, correlation string) error {
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		var projectID, operationID, status string
		if err := tx.QueryRowContext(ctx, `SELECT dv.project_id,p.operation_id,p.status FROM doc_publications p JOIN doc_versions dv ON dv.doc_version_id=p.doc_version_id WHERE p.publication_id=?`, publicationID).Scan(&projectID, &operationID, &status); err != nil {
			return store.EventInput{}, ErrNotFound
		}
		if status != "rollback_pending" {
			return store.EventInput{}, fmt.Errorf("%w: rollback is not pending", ErrConflict)
		}
		approval, err := tx.ExecContext(ctx, `UPDATE user_approvals SET status='consumed' WHERE operation_id=? AND status='approved' AND expires_at>?`, operationID, nowString())
		if err != nil {
			return store.EventInput{}, err
		}
		if count, _ := approval.RowsAffected(); count != 1 {
			return store.EventInput{}, fmt.Errorf("%w: rollback approval could not be consumed", ErrPolicyDenied)
		}
		var operationStatus string
		if err := tx.QueryRowContext(ctx, `SELECT status FROM operations WHERE operation_id=?`, operationID).Scan(&operationStatus); err != nil || operationStatus != "queued" {
			return store.EventInput{}, fmt.Errorf("%w: rollback approval is absent", ErrConflict)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE doc_publications SET status='rolled_back',authoritative=0 WHERE publication_id=?`, publicationID); err != nil {
			return store.EventInput{}, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE operations SET status='succeeded',updated_at=? WHERE operation_id=?`, nowString(), operationID); err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "publication", AggregateID: publicationID, ProjectID: projectID, Type: "publication.rolled_back.v1", ActorType: "system", ActorID: actor, Payload: map[string]any{"authoritative": false, "environment": "simulated"}, CorrelationID: correlation}, nil
	})
	return err
}
