package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/dshanpi/Forge/internal/store"
	"github.com/google/uuid"
)

type RecordGateRequest struct {
	ID           string          `json:"gate_record_id"`
	ProjectID    string          `json:"project_id"`
	TaskID       string          `json:"task_id"`
	GateKey      string          `json:"gate_key"`
	GateType     string          `json:"gate_type"`
	Status       string          `json:"status"`
	Environment  string          `json:"environment"`
	SourceType   string          `json:"source_type"`
	SourceID     string          `json:"source_id"`
	EvidenceRefs []string        `json:"evidence_refs"`
	Details      json.RawMessage `json:"details"`
}

type GateRecord struct {
	ID            string          `json:"gate_record_id"`
	ProjectID     string          `json:"project_id"`
	TaskID        string          `json:"task_id"`
	GateKey       string          `json:"gate_key"`
	GateType      string          `json:"gate_type"`
	Status        string          `json:"status"`
	Environment   string          `json:"environment"`
	Authoritative bool            `json:"authoritative"`
	SourceType    string          `json:"source_type"`
	SourceID      string          `json:"source_id"`
	EvidenceRefs  []string        `json:"evidence_refs"`
	Details       json.RawMessage `json:"details"`
	RecordedBy    string          `json:"recorded_by"`
	RecordedAt    string          `json:"recorded_at"`
	CorrelationID string          `json:"correlation_id"`
}

func (o *Orchestrator) RecordGate(ctx context.Context, req RecordGateRequest, actor, correlation string) (GateRecord, error) {
	if req.ID == "" {
		req.ID = "GATE-" + uuid.NewString()
	}
	if req.ProjectID == "" || req.GateKey == "" || req.GateType == "" || req.SourceType == "" {
		return GateRecord{}, fmt.Errorf("%w: incomplete gate identity", ErrValidation)
	}
	if req.Status != "pass" && req.Status != "fail" && req.Status != "blocked" && req.Status != "inconclusive" {
		return GateRecord{}, fmt.Errorf("%w: invalid gate status", ErrValidation)
	}
	if req.Environment != "simulated" && req.Environment != "real" && req.Environment != "unspecified" {
		return GateRecord{}, fmt.Errorf("%w: invalid gate environment", ErrValidation)
	}
	if len(req.Details) == 0 {
		req.Details = json.RawMessage(`{}`)
	}
	authoritative := req.Environment == "real" && req.Status == "pass" && len(req.EvidenceRefs) > 0
	if authoritative {
		for _, evidenceID := range req.EvidenceRefs {
			var count, authoritativeCount int
			if err := o.Store.DB().QueryRowContext(ctx, `SELECT count(*),COALESCE(sum(authoritative),0) FROM evidence WHERE evidence_id=? AND project_id=?`, evidenceID, req.ProjectID).Scan(&count, &authoritativeCount); err != nil {
				return GateRecord{}, err
			}
			if count != 1 {
				return GateRecord{}, fmt.Errorf("%w: gate evidence %s is not persisted for this project", ErrValidation, evidenceID)
			}
			authoritative = authoritative && authoritativeCount == 1
		}
	}
	gate := GateRecord{ID: req.ID, ProjectID: req.ProjectID, TaskID: req.TaskID, GateKey: req.GateKey, GateType: req.GateType, Status: req.Status, Environment: req.Environment, Authoritative: authoritative, SourceType: req.SourceType, SourceID: req.SourceID, EvidenceRefs: req.EvidenceRefs, Details: req.Details, RecordedBy: actor, RecordedAt: nowString(), CorrelationID: correlation}
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		if _, err := tx.ExecContext(ctx, `INSERT INTO gate_records(gate_record_id,project_id,task_id,gate_key,gate_type,status,environment,authoritative,source_type,source_id,evidence_refs_json,details_json,recorded_by,recorded_at,correlation_id) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, gate.ID, gate.ProjectID, gate.TaskID, gate.GateKey, gate.GateType, gate.Status, gate.Environment, gate.Authoritative, gate.SourceType, gate.SourceID, jsonString(gate.EvidenceRefs), string(gate.Details), gate.RecordedBy, gate.RecordedAt, gate.CorrelationID); err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "gate_record", AggregateID: gate.ID, ProjectID: gate.ProjectID, TaskID: gate.TaskID, Type: "gate.recorded", ActorType: "validator", ActorID: actor, Payload: gate, CorrelationID: correlation}, nil
	})
	return gate, err
}

func (o *Orchestrator) ListGates(ctx context.Context, projectID string) ([]GateRecord, error) {
	query := `SELECT gate_record_id,project_id,task_id,gate_key,gate_type,status,environment,authoritative,source_type,source_id,evidence_refs_json,details_json,recorded_by,recorded_at,correlation_id FROM gate_records`
	args := []any{}
	if projectID != "" {
		query += ` WHERE project_id=?`
		args = append(args, projectID)
	}
	query += ` ORDER BY recorded_at DESC`
	rows, err := o.Store.DB().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []GateRecord{}
	for rows.Next() {
		var gate GateRecord
		var authoritative int
		var evidence, details string
		if err := rows.Scan(&gate.ID, &gate.ProjectID, &gate.TaskID, &gate.GateKey, &gate.GateType, &gate.Status, &gate.Environment, &authoritative, &gate.SourceType, &gate.SourceID, &evidence, &details, &gate.RecordedBy, &gate.RecordedAt, &gate.CorrelationID); err != nil {
			return nil, err
		}
		gate.Authoritative = authoritative == 1
		_ = json.Unmarshal([]byte(evidence), &gate.EvidenceRefs)
		gate.Details = json.RawMessage(details)
		result = append(result, gate)
	}
	return result, rows.Err()
}
