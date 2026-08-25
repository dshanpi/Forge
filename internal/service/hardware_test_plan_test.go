package service

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/dshanpi/Forge/internal/artifact"
	"github.com/dshanpi/Forge/internal/validator"
)

func TestHardwareTestPlanPausesForApprovalAndPersistsRunnerEvidence(t *testing.T) {
	o := testOrchestrator(t)
	seedProject(t, o, "alpha")
	ctx := context.Background()
	if _, err := o.CreateTask(ctx, "alpha", CreateTaskRequest{ID: "TASK-HIL", Title: "HIL plan", Type: "hardware", RiskLevel: "high"}, "tester", "hil-correlation"); err != nil {
		t.Fatal(err)
	}
	if err := o.SaveBoardInstance(ctx, BoardInstanceRequest{ID: "BOARD-HIL", BoardProfileID: "alpha-board", USBTopologyPath: "1-9", SerialNumber: "hil-serial", AllowedProjectIDs: []string{"alpha"}}, "tester", "hil-correlation"); err != nil {
		t.Fatal(err)
	}
	lease, err := o.AcquireLease(ctx, AcquireLeaseRequest{ProjectID: "alpha", TaskID: "TASK-HIL", ResourceType: "board", ResourceID: "BOARD-HIL", TTLSeconds: 300}, "tester", "hil-correlation")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	o.Artifacts = &artifact.Store{Root: filepath.Join(root, "objects")}
	firmwarePath := filepath.Join(root, "firmware.bin")
	if err := os.WriteFile(firmwarePath, []byte("hil-firmware"), 0o600); err != nil {
		t.Fatal(err)
	}
	firmware, err := o.IngestArtifact(ctx, IngestArtifactRequest{ProjectID: "alpha", TaskID: "TASK-HIL", Type: "firmware", SourcePath: firmwarePath, SourceCommit: "hil-commit"}, "tester", "hil-correlation")
	if err != nil {
		t.Fatal(err)
	}
	artifactID := firmware["artifact_id"].(string)
	if err := o.VerifyArtifact(ctx, artifactID, "validator", "hil-correlation"); err != nil {
		t.Fatal(err)
	}
	powerLog := filepath.Join(root, "power.log")
	serialLog := filepath.Join(root, "serial.log")
	if err := os.WriteFile(powerLog, []byte("power cycle completed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(serialLog, []byte("boot marker: ready"), 0o600); err != nil {
		t.Fatal(err)
	}
	o.Lynx = &fakeLynx{powerLog: powerLog, serialLog: serialLog}
	planID, err := o.CreateHardwareTestPlan(ctx, CreateHardwareTestPlanRequest{
		ProjectID: "alpha", TaskID: "TASK-HIL", BoardID: "BOARD-HIL", ArtifactID: artifactID,
		LeaseID: lease.ID, FencingToken: lease.FencingToken,
		Steps: []HardwareTestStepRequest{{Kind: "power_cycle"}, {Kind: "serial_capture"}},
	}, "tester", "hil-correlation")
	if err != nil {
		t.Fatal(err)
	}
	result, err := o.AdvanceHardwareTestPlan(ctx, planID, "tester")
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "awaiting_approval" || result.OperationID == "" {
		t.Fatalf("first advance=%+v", result)
	}
	if _, err := o.ApproveOperation(ctx, result.OperationID, "tester", "confirmed HIL board power cycle", "hil-correlation"); err != nil {
		t.Fatal(err)
	}
	result, err = o.AdvanceHardwareTestPlan(ctx, planID, "tester")
	if err != nil || result.StepKind != "power_cycle" {
		t.Fatalf("power result=%+v err=%v", result, err)
	}
	result, err = o.AdvanceHardwareTestPlan(ctx, planID, "tester")
	if err != nil || result.StepKind != "serial_capture" {
		t.Fatalf("serial result=%+v err=%v", result, err)
	}
	result, err = o.AdvanceHardwareTestPlan(ctx, planID, "tester")
	if err != nil || result.Status != "completed" {
		t.Fatalf("completion=%+v err=%v", result, err)
	}
	plan, err := o.GetHardwareTestPlan(ctx, planID)
	if err != nil || plan["status"] != "completed" {
		t.Fatalf("plan=%+v err=%v", plan, err)
	}
	var evidenceCount, authoritativeCount, artifactCount int
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT count(*) FROM evidence WHERE project_id='alpha' AND task_id='TASK-HIL' AND type IN ('power_cycle.log','serial_capture.log')`).Scan(&evidenceCount); err != nil {
		t.Fatal(err)
	}
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT count(*) FROM artifacts WHERE project_id='alpha' AND task_id='TASK-HIL' AND type='hardware_log'`).Scan(&artifactCount); err != nil {
		t.Fatal(err)
	}
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT count(*) FROM evidence WHERE project_id='alpha' AND task_id='TASK-HIL' AND authoritative=1`).Scan(&authoritativeCount); err != nil {
		t.Fatal(err)
	}
	if evidenceCount != 2 || artifactCount != 2 || authoritativeCount != 0 {
		t.Fatalf("evidence=%d authoritative=%d artifacts=%d", evidenceCount, authoritativeCount, artifactCount)
	}
	var evidenceID string
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT evidence_id FROM evidence WHERE project_id='alpha' AND task_id='TASK-HIL' ORDER BY created_at LIMIT 1`).Scan(&evidenceID); err != nil {
		t.Fatal(err)
	}
	zero := 0
	validatorRunID, _, status, err := o.RunValidator(ctx, RunValidatorRequest{ProjectID: "alpha", TaskID: "TASK-HIL", AcceptanceSpecID: "hil-safety", Rules: []validator.Rule{{ID: "HIL-SIM", Type: "exit_code"}}, Facts: validator.Facts{BuildExitCode: &zero}, Environment: "real", EvidenceRefs: []string{evidenceID}}, "validator", "hil-correlation")
	if err != nil || status != "pass" {
		t.Fatalf("validator status=%s err=%v", status, err)
	}
	var validatorAuthoritative int
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT authoritative FROM validator_runs WHERE validator_run_id=?`, validatorRunID).Scan(&validatorAuthoritative); err != nil {
		t.Fatal(err)
	}
	if validatorAuthoritative != 0 {
		t.Fatal("non-authoritative Runner evidence must not become a real validator authority")
	}
}
