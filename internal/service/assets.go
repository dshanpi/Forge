package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/dshanpi/Forge/internal/domain"
	"github.com/dshanpi/Forge/internal/store"
	"github.com/google/uuid"
)

func (o *Orchestrator) VerifyArtifact(ctx context.Context, artifactID, actor, correlation string) error {
	var projectID, taskID, path, expected, status string
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT project_id,task_id,path,sha256,status FROM artifacts WHERE artifact_id=?`, artifactID).Scan(&projectID, &taskID, &path, &expected, &status); err != nil {
		return ErrNotFound
	}
	if status == "verified" {
		return nil
	}
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("%w: artifact object unavailable", ErrConflict)
	}
	hash := sha256.New()
	_, copyErr := io.Copy(hash, file)
	closeErr := file.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	actual := hex.EncodeToString(hash.Sum(nil))
	if actual != expected {
		return fmt.Errorf("%w: artifact digest mismatch", ErrConflict)
	}
	_, err = o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		result, err := tx.ExecContext(ctx, `UPDATE artifacts SET status='verified' WHERE artifact_id=? AND status='candidate' AND sha256=?`, artifactID, expected)
		if err != nil {
			return store.EventInput{}, err
		}
		if count, _ := result.RowsAffected(); count != 1 {
			return store.EventInput{}, fmt.Errorf("%w: artifact is not a candidate", ErrConflict)
		}
		return store.EventInput{AggregateType: "artifact", AggregateID: artifactID, ProjectID: projectID, TaskID: taskID, Type: "artifact.verified.v1", ActorType: "validator", ActorID: actor, Payload: map[string]string{"artifact_id": artifactID, "sha256": actual}, CorrelationID: correlation}, nil
	})
	return err
}

type BoardProfileRequest struct {
	ID        string          `json:"board_profile_id"`
	ProjectID string          `json:"project_id"`
	Version   int             `json:"version"`
	Config    json.RawMessage `json:"config"`
}

func (o *Orchestrator) SaveBoardProfile(ctx context.Context, req BoardProfileRequest, actor, correlation string) error {
	if req.ID == "" || req.ProjectID == "" || len(req.Config) == 0 {
		return fmt.Errorf("%w: invalid board profile", ErrValidation)
	}
	if req.Version < 1 {
		req.Version = 1
	}
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		if _, err := tx.ExecContext(ctx, `INSERT INTO board_profiles(board_profile_id,project_id,config_json,version,created_at) VALUES(?,?,?,?,?) ON CONFLICT(board_profile_id) DO UPDATE SET config_json=excluded.config_json,version=excluded.version`, req.ID, req.ProjectID, string(req.Config), req.Version, nowString()); err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "board_profile", AggregateID: req.ID, ProjectID: req.ProjectID, Type: "board_profile.updated", ActorType: "user", ActorID: actor, Payload: req, CorrelationID: correlation}, nil
	})
	return err
}

type BoardInstanceRequest struct {
	ID                string   `json:"board_id"`
	BoardProfileID    string   `json:"board_profile_id"`
	USBVID            string   `json:"usb_vid"`
	USBPID            string   `json:"usb_pid"`
	USBTopologyPath   string   `json:"usb_topology_path"`
	SerialNumber      string   `json:"serial_number"`
	FlasherID         string   `json:"flasher_id"`
	PowerChannel      string   `json:"power_channel"`
	MACAddress        string   `json:"mac_address"`
	DeviceUUID        string   `json:"device_uuid"`
	AllowedProjectIDs []string `json:"allowed_project_ids"`
}

func (o *Orchestrator) SaveBoardInstance(ctx context.Context, req BoardInstanceRequest, actor, correlation string) error {
	if req.ID == "" || req.BoardProfileID == "" || len(req.AllowedProjectIDs) == 0 {
		return fmt.Errorf("%w: board identity and allowed projects are required", ErrValidation)
	}
	identityCount := 0
	for _, v := range []string{req.USBTopologyPath, req.SerialNumber, req.FlasherID, req.PowerChannel, req.MACAddress, req.DeviceUUID} {
		if v != "" {
			identityCount++
		}
	}
	if identityCount < 2 {
		return fmt.Errorf("%w: board requires at least two stable identity features", ErrValidation)
	}
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		if _, err := tx.ExecContext(ctx, `INSERT INTO board_instances(board_id,board_profile_id,usb_vid,usb_pid,usb_topology_path,serial_number,flasher_id,power_channel,mac_address,device_uuid,allowed_project_ids_json,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(board_id) DO UPDATE SET board_profile_id=excluded.board_profile_id,usb_vid=excluded.usb_vid,usb_pid=excluded.usb_pid,usb_topology_path=excluded.usb_topology_path,serial_number=excluded.serial_number,flasher_id=excluded.flasher_id,power_channel=excluded.power_channel,mac_address=excluded.mac_address,device_uuid=excluded.device_uuid,allowed_project_ids_json=excluded.allowed_project_ids_json`, req.ID, req.BoardProfileID, req.USBVID, req.USBPID, req.USBTopologyPath, req.SerialNumber, req.FlasherID, req.PowerChannel, req.MACAddress, req.DeviceUUID, jsonString(req.AllowedProjectIDs), nowString()); err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "board_instance", AggregateID: req.ID, Type: "board.updated", ActorType: "user", ActorID: actor, Payload: req, CorrelationID: correlation}, nil
	})
	return err
}

type IngestArtifactRequest struct {
	ProjectID    string
	TaskID       string
	Type         string
	SourcePath   string
	SourceCommit string
	Metadata     json.RawMessage
}

func (o *Orchestrator) IngestArtifact(ctx context.Context, req IngestArtifactRequest, actor, correlation string) (map[string]any, error) {
	if o.Artifacts == nil {
		return nil, fmt.Errorf("artifact store is not configured")
	}
	if req.ProjectID == "" || req.Type == "" || req.SourcePath == "" {
		return nil, fmt.Errorf("%w: incomplete artifact", ErrValidation)
	}
	id := uuid.NewString()
	result, err := o.Artifacts.Ingest(ctx, req.ProjectID, id, req.SourcePath)
	if err != nil {
		return nil, err
	}
	if len(req.Metadata) == 0 {
		req.Metadata = json.RawMessage(`{}`)
	}
	_, err = o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		if _, err := tx.ExecContext(ctx, `INSERT INTO artifacts(artifact_id,project_id,task_id,type,path,sha256,size_bytes,source_commit,metadata_json,created_at) VALUES(?,?,?,?,?,?,?,?,?,?)`, id, req.ProjectID, req.TaskID, req.Type, result.Path, result.SHA256, result.Size, req.SourceCommit, string(req.Metadata), nowString()); err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "artifact", AggregateID: id, ProjectID: req.ProjectID, TaskID: req.TaskID, Type: "artifact.created", ActorType: "orchestrator", ActorID: actor, Payload: map[string]any{"artifact_id": id, "type": req.Type, "sha256": result.SHA256, "size_bytes": result.Size}, CorrelationID: correlation}, nil
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"artifact_id": id, "project_id": req.ProjectID, "type": req.Type, "sha256": result.SHA256, "size_bytes": result.Size}, nil
}

type RecordEvidenceRequest struct {
	ProjectID     string          `json:"project_id"`
	TaskID        string          `json:"task_id"`
	ArtifactID    string          `json:"artifact_id"`
	Type          string          `json:"type"`
	Summary       string          `json:"summary"`
	Authoritative bool            `json:"authoritative"`
	Metadata      json.RawMessage `json:"metadata"`
}

func (o *Orchestrator) RecordEvidence(ctx context.Context, req RecordEvidenceRequest, actor, correlation string) (string, error) {
	if req.ProjectID == "" || req.ArtifactID == "" || req.Type == "" || req.Summary == "" {
		return "", fmt.Errorf("%w: incomplete evidence", ErrValidation)
	}
	if len(req.Metadata) == 0 {
		req.Metadata = json.RawMessage(`{}`)
	}
	id := uuid.NewString()
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		var artifactProject, artifactTask string
		if err := tx.QueryRowContext(ctx, `SELECT project_id,task_id FROM artifacts WHERE artifact_id=?`, req.ArtifactID).Scan(&artifactProject, &artifactTask); err != nil {
			return store.EventInput{}, ErrNotFound
		}
		if artifactProject != req.ProjectID || (req.TaskID != "" && artifactTask != "" && artifactTask != req.TaskID) {
			return store.EventInput{}, fmt.Errorf("%w: evidence artifact crosses project or task boundary", ErrPolicyDenied)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO evidence(evidence_id,project_id,task_id,artifact_id,type,summary,authoritative,metadata_json,created_at) VALUES(?,?,?,?,?,?,?,?,?)`, id, req.ProjectID, req.TaskID, req.ArtifactID, req.Type, req.Summary, req.Authoritative, string(req.Metadata), nowString()); err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "evidence", AggregateID: id, ProjectID: req.ProjectID, TaskID: req.TaskID, Type: "evidence.created", ActorType: "orchestrator", ActorID: actor, Payload: map[string]string{"evidence_id": id, "artifact_id": req.ArtifactID, "type": req.Type}, CorrelationID: correlation}, nil
	})
	return id, err
}

type DocJobRequest struct {
	ProjectID string          `json:"project_id"`
	TaskID    string          `json:"task_id"`
	Type      string          `json:"type"`
	Facts     json.RawMessage `json:"facts"`
}

func (o *Orchestrator) CreateDocJob(ctx context.Context, req DocJobRequest, actor, correlation string) (string, error) {
	if req.ProjectID == "" || req.Type == "" || len(req.Facts) == 0 {
		return "", fmt.Errorf("%w: project_id, type and facts are required", ErrValidation)
	}
	id := uuid.NewString()
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		if _, err := tx.ExecContext(ctx, `INSERT INTO doc_jobs(doc_job_id,project_id,task_id,type,status,facts_json,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?)`, id, req.ProjectID, req.TaskID, req.Type, "collecting", string(req.Facts), nowString(), nowString()); err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "doc_job", AggregateID: id, ProjectID: req.ProjectID, TaskID: req.TaskID, Type: "docs.job_created", ActorType: "supervisor", ActorID: actor, Payload: map[string]string{"doc_job_id": id, "type": req.Type}, CorrelationID: correlation}, nil
	})
	return id, err
}

var docTransitions = map[string]map[string]bool{
	"collecting":        {"drafting": true},
	"drafting":          {"validating": true},
	"validating":        {"drafting": true, "preview_ready": true},
	"preview_ready":     {"awaiting_approval": true},
	"awaiting_approval": {"drafting": true, "publishing": true},
	"publishing":        {"published": true, "publish_failed": true},
	"published":         {"archived": true},
}

func (o *Orchestrator) UpdateDocJob(ctx context.Context, id, to string, result json.RawMessage, actor, correlation string) error {
	var versionResult struct {
		Version           string          `json:"version"`
		SourceCommit      string          `json:"source_commit"`
		ObjectID          string          `json:"object_id"`
		ContentSHA256     string          `json:"content_sha256"`
		DependencyRefs    []string        `json:"dependency_refs"`
		ValidationSummary json.RawMessage `json:"validation_summary"`
	}
	if to == "preview_ready" {
		if err := json.Unmarshal(result, &versionResult); err != nil || versionResult.Version == "" {
			return fmt.Errorf("%w: preview_ready requires a document version", ErrValidation)
		}
		if versionResult.ContentSHA256 == "" {
			versionResult.ContentSHA256 = hashString(string(result))
		}
		if versionResult.ObjectID == "" {
			versionResult.ObjectID = "inline:" + versionResult.ContentSHA256
		}
		if len(versionResult.ValidationSummary) == 0 {
			versionResult.ValidationSummary = json.RawMessage(`{"legacy_preview":true}`)
		}
	}
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		var from, projectID, taskID string
		if err := tx.QueryRowContext(ctx, `SELECT status,project_id,task_id FROM doc_jobs WHERE doc_job_id=?`, id).Scan(&from, &projectID, &taskID); err != nil {
			return store.EventInput{}, ErrNotFound
		}
		if !docTransitions[from][to] {
			return store.EventInput{}, fmt.Errorf("%w: invalid docs transition %s -> %s", ErrValidation, from, to)
		}
		if (to == "preview_ready" || to == "published") && len(result) == 0 {
			return store.EventInput{}, fmt.Errorf("%w: document result with version is required", ErrValidation)
		}
		if len(result) == 0 {
			result = json.RawMessage(`{}`)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE doc_jobs SET status=?,result_json=?,updated_at=? WHERE doc_job_id=?`, to, string(result), nowString(), id); err != nil {
			return store.EventInput{}, err
		}
		if to == "preview_ready" {
			if _, err := tx.ExecContext(ctx, `INSERT INTO doc_versions(doc_version_id,doc_job_id,project_id,version_label,source_commit,object_id,content_sha256,dependency_refs_json,validation_summary_json,status,created_at) VALUES(?,?,?,?,?,?,?,?,?,'validated',?)`, "DOCVER-"+uuid.NewString(), id, projectID, versionResult.Version, versionResult.SourceCommit, versionResult.ObjectID, versionResult.ContentSHA256, jsonString(versionResult.DependencyRefs), string(versionResult.ValidationSummary), nowString()); err != nil {
				return store.EventInput{}, err
			}
		}
		return store.EventInput{AggregateType: "doc_job", AggregateID: id, ProjectID: projectID, TaskID: taskID, Type: "docs." + to, ActorType: "docsagent", ActorID: actor, Payload: map[string]any{"from": from, "to": to, "result": result}, CorrelationID: correlation}, nil
	})
	return err
}

type CreateDeliveryRequest struct {
	ProjectID             string          `json:"project_id"`
	RequirementBaselineID string          `json:"requirement_baseline_id"`
	SourceCommit          string          `json:"source_commit"`
	FirmwareHash          string          `json:"firmware_hash"`
	AcceptanceRunID       string          `json:"acceptance_run_id"`
	DocumentationVersion  string          `json:"documentation_version"`
	KnownIssues           []string        `json:"known_issues"`
	EvidenceIndex         json.RawMessage `json:"evidence_index"`
}

func (o *Orchestrator) CreateDelivery(ctx context.Context, req CreateDeliveryRequest, actor, correlation string) (string, json.RawMessage, error) {
	if req.ProjectID == "" || req.RequirementBaselineID == "" || req.SourceCommit == "" || req.FirmwareHash == "" || req.AcceptanceRunID == "" || req.DocumentationVersion == "" || len(req.EvidenceIndex) == 0 {
		return "", nil, fmt.Errorf("%w: incomplete delivery binding", ErrValidation)
	}
	id := uuid.NewString()
	manifest, _ := json.Marshal(map[string]any{"delivery_id": id, "project_id": req.ProjectID, "requirement_baseline_id": req.RequirementBaselineID, "source_commit": req.SourceCommit, "firmware_hash": req.FirmwareHash, "acceptance_run_id": req.AcceptanceRunID, "documentation_version": req.DocumentationVersion, "known_issues": req.KnownIssues, "evidence_index": json.RawMessage(req.EvidenceIndex), "created_at": time.Now().UTC()})
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		var currentBaseline, confirmed, projectStatus string
		if err := tx.QueryRowContext(ctx, `SELECT p.requirement_baseline_id,COALESCE(b.confirmed_at,''),p.status FROM projects p JOIN requirement_baselines b ON b.baseline_id=? AND b.project_id=p.project_id WHERE p.project_id=?`, req.RequirementBaselineID, req.ProjectID).Scan(&currentBaseline, &confirmed, &projectStatus); err != nil {
			return store.EventInput{}, fmt.Errorf("%w: delivery baseline", ErrValidation)
		}
		if currentBaseline != req.RequirementBaselineID || confirmed == "" {
			return store.EventInput{}, fmt.Errorf("%w: delivery baseline is not current and confirmed", ErrConflict)
		}
		if projectStatus != string(domain.ProjectDeliveryReady) {
			return store.EventInput{}, fmt.Errorf("%w: project is not delivery_ready", ErrConflict)
		}
		var acceptanceGaps int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM requirements r WHERE r.project_id=? AND r.baseline_id=? AND r.required=1 AND NOT EXISTS (SELECT 1 FROM requirement_traces rt JOIN tasks t ON t.task_id=rt.task_id WHERE rt.baseline_id=r.baseline_id AND rt.requirement_id=r.requirement_id AND rt.disposition<>'not_applicable' AND t.status IN ('passed','completed'))`, req.ProjectID, req.RequirementBaselineID).Scan(&acceptanceGaps); err != nil {
			return store.EventInput{}, err
		}
		if acceptanceGaps > 0 {
			return store.EventInput{}, fmt.Errorf("%w: %d requirement acceptance gaps remain", ErrConflict, acceptanceGaps)
		}
		var validationStatus, validationProject string
		var authoritative int
		if err := tx.QueryRowContext(ctx, `SELECT status,project_id,authoritative FROM validator_runs WHERE validator_run_id=?`, req.AcceptanceRunID).Scan(&validationStatus, &validationProject, &authoritative); err != nil || validationProject != req.ProjectID || validationStatus != "pass" || authoritative != 1 {
			return store.EventInput{}, fmt.Errorf("%w: authoritative acceptance validator has not passed", ErrConflict)
		}
		var firmwareCount int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM artifacts WHERE project_id=? AND type='firmware' AND sha256=? AND source_commit=?`, req.ProjectID, req.FirmwareHash, req.SourceCommit).Scan(&firmwareCount); err != nil {
			return store.EventInput{}, err
		}
		if firmwareCount != 1 {
			return store.EventInput{}, fmt.Errorf("%w: firmware is not bound to project and source commit", ErrConflict)
		}
		var docsCount int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM doc_versions WHERE project_id=? AND version_label=? AND status IN ('validated','approved','published')`, req.ProjectID, req.DocumentationVersion).Scan(&docsCount); err != nil {
			return store.EventInput{}, err
		}
		if docsCount < 1 {
			return store.EventInput{}, fmt.Errorf("%w: required documentation preview/version is missing", ErrConflict)
		}
		var evidenceCount int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM evidence WHERE project_id=?`, req.ProjectID).Scan(&evidenceCount); err != nil {
			return store.EventInput{}, err
		}
		if evidenceCount < 1 {
			return store.EventInput{}, fmt.Errorf("%w: delivery has no persisted evidence", ErrConflict)
		}
		var active int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM resource_leases WHERE project_id=? AND status='active' AND resource_type IN ('board','flasher','power')`, req.ProjectID).Scan(&active); err != nil {
			return store.EventInput{}, err
		}
		if active > 0 {
			return store.EventInput{}, fmt.Errorf("%w: high-risk resource leases remain active", ErrConflict)
		}
		now := nowString()
		if _, err := tx.ExecContext(ctx, `INSERT INTO deliveries(delivery_id,project_id,requirement_baseline_id,source_commit,firmware_hash,acceptance_run_id,documentation_version,known_issues_json,evidence_index_json,manifest_json,delivery_status,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?, ?,?)`, id, req.ProjectID, req.RequirementBaselineID, req.SourceCommit, req.FirmwareHash, req.AcceptanceRunID, req.DocumentationVersion, jsonString(req.KnownIssues), string(req.EvidenceIndex), string(manifest), "awaiting_user_acceptance", now, now); err != nil {
			return store.EventInput{}, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE projects SET status='awaiting_user_acceptance',updated_at=? WHERE project_id=?`, now, req.ProjectID); err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "delivery", AggregateID: id, ProjectID: req.ProjectID, Type: "delivery.ready", ActorType: "supervisor", ActorID: actor, Payload: json.RawMessage(manifest), CorrelationID: correlation}, nil
	})
	return id, manifest, err
}

func (o *Orchestrator) DecideDelivery(ctx context.Context, id, decision, actor, reason, correlation string) error {
	if decision != "approved" && decision != "rejected" && decision != "returned" {
		return fmt.Errorf("%w: invalid delivery decision", ErrValidation)
	}
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		var projectID, status string
		if err := tx.QueryRowContext(ctx, `SELECT project_id,delivery_status FROM deliveries WHERE delivery_id=?`, id).Scan(&projectID, &status); err != nil {
			return store.EventInput{}, ErrNotFound
		}
		if status != "awaiting_user_acceptance" {
			return store.EventInput{}, fmt.Errorf("%w: delivery is not awaiting acceptance", ErrConflict)
		}
		nextDelivery := "rejected"
		nextProject := "active"
		if decision == "approved" {
			nextDelivery = "accepted"
			nextProject = "accepted"
		}
		now := nowString()
		if _, err := tx.ExecContext(ctx, `UPDATE deliveries SET delivery_status=?,user_decision=?,updated_at=? WHERE delivery_id=?`, nextDelivery, decision+":"+reason, now, id); err != nil {
			return store.EventInput{}, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE projects SET status=?,updated_at=? WHERE project_id=?`, nextProject, now, projectID); err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "delivery", AggregateID: id, ProjectID: projectID, Type: "delivery." + decision, ActorType: "user", ActorID: actor, Payload: map[string]string{"decision": decision, "reason": reason}, CorrelationID: correlation}, nil
	})
	return err
}
