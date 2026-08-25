package service

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/dshanpi/Forge/internal/artifact"
	"github.com/dshanpi/Forge/internal/domain"
	"github.com/dshanpi/Forge/internal/events"
	"github.com/dshanpi/Forge/internal/lynx"
	"github.com/dshanpi/Forge/internal/store"
	"github.com/dshanpi/Forge/internal/validator"
	"github.com/dshanpi/Forge/internal/worker"
	"github.com/dshanpi/Forge/internal/workspace"
)

func testOrchestrator(t *testing.T) *Orchestrator {
	t.Helper()
	s, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return New(s, events.NewHub(32), worker.NewRegistry(worker.NewSimulatedProvider("codex"), worker.NewSimulatedProvider("claude-code")))
}

func TestSupervisorRequirementPlanAndExecution(t *testing.T) {
	o := testOrchestrator(t)
	root := t.TempDir()
	repository := filepath.Join(root, "source")
	if err := os.MkdirAll(repository, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"config", "user.name", "Supervisor Test"}, {"config", "user.email", "supervisor@example.invalid"}} {
		command := exec.Command("git", args...)
		command.Dir = repository
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, output)
		}
	}
	if err := os.WriteFile(filepath.Join(repository, "README.md"), []byte("# fixture\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "README.md"}, {"commit", "-qm", "baseline"}} {
		command := exec.Command("git", args...)
		command.Dir = repository
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, output)
		}
	}
	o.Workspaces = &workspace.Manager{Root: filepath.Join(root, "workspaces"), RepositoriesRoot: filepath.Join(root, "repositories")}
	if _, err := o.CreateProject(context.Background(), CreateProjectRequest{ID: "auto", Name: "Automatic", RepositoryURL: repository, DefaultBranch: "main", BoardProfileID: "auto-board"}, "tester", ""); err != nil {
		t.Fatal(err)
	}
	requirement := "实现设备状态页面\n必须显示实时连接状态\n不得绕过硬件审批"
	plan, err := o.PlanRequirement(context.Background(), SupervisorPlanRequest{ProjectID: "auto", Requirement: requirement, Provider: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Tasks) != 5 || len(plan.Features) != 3 || plan.Tasks[0].Provider != "codex" {
		t.Fatalf("unexpected plan: %+v", plan)
	}
	result, err := o.ExecuteRequirement(context.Background(), SupervisorPlanRequest{ProjectID: "auto", Requirement: requirement, Provider: "codex"}, "tester", "automation-test")
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "running" || len(result.Tasks) != 5 || result.BaselineID == "" {
		t.Fatalf("unexpected execution: %+v", result)
	}
	running := 0
	for _, task := range result.Tasks {
		if task.WorkerRunID != "" {
			running++
		}
	}
	if running != 3 {
		t.Fatalf("expected three isolated workers, got %d: %+v", running, result.Tasks)
	}
	rows, err := o.Store.DB().Query(`SELECT context_manifest_id FROM worker_runs WHERE project_id='auto'`)
	if err != nil {
		t.Fatal(err)
	}
	var manifestIDs []string
	for rows.Next() {
		var manifestID string
		if err := rows.Scan(&manifestID); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		manifestIDs = append(manifestIDs, manifestID)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	for _, manifestID := range manifestIDs {
		manifest, err := o.GetContextManifest(context.Background(), manifestID)
		if err != nil {
			t.Fatal(err)
		}
		if manifest.ProjectID != "auto" || manifest.BaselineID != result.BaselineID || manifest.SourceCommit == "" || len(manifest.Items) < 3 {
			t.Fatalf("manifest=%+v", manifest)
		}
	}
	if len(manifestIDs) != 3 {
		t.Fatalf("context manifests=%d", len(manifestIDs))
	}
	time.Sleep(150 * time.Millisecond)
	tasks, err := o.ListTasks(context.Background(), "auto")
	if err != nil || len(tasks) != 5 {
		t.Fatalf("tasks=%d err=%v", len(tasks), err)
	}
	resultReceived := 0
	for _, task := range tasks {
		if task["status"] == "result_received" {
			resultReceived++
		}
	}
	if resultReceived != 3 {
		t.Fatalf("expected three structured results, got %d", resultReceived)
	}
}
func seedProject(t *testing.T, o *Orchestrator, id string) {
	t.Helper()
	ctx := context.Background()
	_, err := o.CreateProject(ctx, CreateProjectRequest{ID: id, Name: id, RepositoryURL: "https://example.invalid/" + id + ".git", BoardProfileID: id + "-board"}, "tester", "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := o.CreateBaseline(ctx, id, CreateBaselineRequest{Version: "v1", Content: "REQ-1", AcceptanceSpecID: id + "-acceptance"}, "tester", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := o.ConfirmBaseline(ctx, id, b.ID, "tester", ""); err != nil {
		t.Fatal(err)
	}
}

func TestBaselineImmutableAndEventCommitted(t *testing.T) {
	o := testOrchestrator(t)
	seedProject(t, o, "alpha")
	p, err := o.GetProject(context.Background(), "alpha")
	if err != nil {
		t.Fatal(err)
	}
	if p.Status != domain.ProjectReady || p.RequirementBaselineID == "" {
		t.Fatalf("unexpected project: %+v", p)
	}
	if err := o.ConfirmBaseline(context.Background(), "alpha", p.RequirementBaselineID, "tester", ""); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected immutable conflict, got %v", err)
	}
	events, err := o.Store.ListEvents(context.Background(), 0, "alpha", 20)
	if err != nil || len(events) != 3 {
		t.Fatalf("events=%d err=%v", len(events), err)
	}
}

func TestPendingOutboxIsReplayedAndAcknowledged(t *testing.T) {
	o := testOrchestrator(t)
	seedProject(t, o, "alpha")
	ctx := context.Background()
	events, err := o.Store.ListEvents(ctx, 0, "alpha", 10)
	if err != nil || len(events) == 0 {
		t.Fatalf("events=%d err=%v", len(events), err)
	}
	event := events[len(events)-1]
	if _, err := o.Store.DB().Exec(`UPDATE outbox SET status='pending',delivered_at=NULL WHERE event_id=?`, event.ID); err != nil {
		t.Fatal(err)
	}
	stream, unsubscribe := o.Hub.Subscribe()
	defer unsubscribe()
	count, err := o.DispatchOutbox(ctx, 10)
	if err != nil || count != 1 {
		t.Fatalf("count=%d err=%v", count, err)
	}
	select {
	case replayed := <-stream:
		if replayed.ID != event.ID {
			t.Fatalf("replayed=%s want=%s", replayed.ID, event.ID)
		}
	case <-time.After(time.Second):
		t.Fatal("pending event was not replayed")
	}
	pending, err := o.Store.ListPendingOutbox(ctx, 10)
	if err != nil || len(pending) != 0 {
		t.Fatalf("pending=%+v err=%v", pending, err)
	}
}

func TestCrossProjectDependencyRejected(t *testing.T) {
	o := testOrchestrator(t)
	seedProject(t, o, "alpha")
	seedProject(t, o, "beta")
	ctx := context.Background()
	first, err := o.CreateTask(ctx, "alpha", CreateTaskRequest{ID: "TASK-A", Title: "a", Type: "code"}, "tester", "")
	if err != nil {
		t.Fatal(err)
	}
	_, err = o.CreateTask(ctx, "beta", CreateTaskRequest{ID: "TASK-B", Title: "b", Type: "code", Dependencies: []string{first.ID}}, "tester", "")
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("expected cross-project rejection, got %v", err)
	}
}

func TestLeaseIsExclusiveAcrossProjects(t *testing.T) {
	o := testOrchestrator(t)
	seedProject(t, o, "alpha")
	seedProject(t, o, "beta")
	ctx := context.Background()
	for _, item := range []struct{ p, id string }{{"alpha", "TASK-A"}, {"beta", "TASK-B"}} {
		if _, err := o.CreateTask(ctx, item.p, CreateTaskRequest{ID: item.id, Title: item.id, Type: "test"}, "tester", ""); err != nil {
			t.Fatal(err)
		}
	}
	lease, err := o.AcquireLease(ctx, AcquireLeaseRequest{ProjectID: "alpha", TaskID: "TASK-A", ResourceType: "board", ResourceID: "BOARD-1"}, "tester", "")
	if err != nil {
		t.Fatal(err)
	}
	_, err = o.AcquireLease(ctx, AcquireLeaseRequest{ProjectID: "beta", TaskID: "TASK-B", ResourceType: "board", ResourceID: "BOARD-1"}, "tester", "")
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("expected lease conflict, got %v", err)
	}
	if err := o.ReleaseLease(ctx, lease.ID, "tester", ""); err != nil {
		t.Fatal(err)
	}
	replacement, err := o.AcquireLease(ctx, AcquireLeaseRequest{ProjectID: "beta", TaskID: "TASK-B", ResourceType: "board", ResourceID: "BOARD-1"}, "tester", "")
	if err != nil {
		t.Fatal(err)
	}
	if lease.FencingToken <= 0 || replacement.FencingToken <= lease.FencingToken {
		t.Fatalf("fencing tokens did not increase: first=%d replacement=%d", lease.FencingToken, replacement.FencingToken)
	}
	if _, err := o.RenewLease(ctx, replacement.ID, RenewLeaseRequest{FencingToken: lease.FencingToken, TTLSeconds: 60}, "tester", ""); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("stale fencing token renewed lease: %v", err)
	}
	renewed, err := o.RenewLease(ctx, replacement.ID, RenewLeaseRequest{FencingToken: replacement.FencingToken, TTLSeconds: 60}, "tester", "")
	if err != nil || renewed.FencingToken != replacement.FencingToken || renewed.HeartbeatAt == nil {
		t.Fatalf("renewed=%+v err=%v", renewed, err)
	}
}

func TestOperationIdempotencyAndApprovalBinding(t *testing.T) {
	o := testOrchestrator(t)
	seedProject(t, o, "alpha")
	ctx := context.Background()
	req := CreateOperationRequest{Kind: "flash", ProjectID: "alpha", RiskLevel: "high", Parameters: json.RawMessage(`{"artifact":"A"}`), IdempotencyKey: "same"}
	first, err := o.CreateOperation(ctx, req, "tester", "")
	if err != nil {
		t.Fatal(err)
	}
	if first.Status != "pending_approval" {
		t.Fatalf("status=%s", first.Status)
	}
	second, err := o.CreateOperation(ctx, req, "tester", "")
	if err != nil || second.ID != first.ID {
		t.Fatalf("idempotency failed: %+v %v", second, err)
	}
	req.Parameters = json.RawMessage(`{"artifact":"B"}`)
	if _, err := o.CreateOperation(ctx, req, "tester", ""); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected changed payload conflict, got %v", err)
	}
	if _, err := o.ApproveOperation(ctx, first.ID, "tester", "confirmed target", ""); err != nil {
		t.Fatal(err)
	}
}

func TestValidatorPersistsInconclusive(t *testing.T) {
	o := testOrchestrator(t)
	seedProject(t, o, "alpha")
	id, _, status, err := o.RunValidator(context.Background(), RunValidatorRequest{ProjectID: "alpha", AcceptanceSpecID: "alpha-acceptance", Rules: []validator.Rule{{ID: "BUILD", Type: "exit_code"}}}, "validator", "")
	if err != nil {
		t.Fatal(err)
	}
	if id == "" || status != "inconclusive" {
		t.Fatalf("id=%s status=%s", id, status)
	}
}

func TestRestartDoesNotReplaySideEffects(t *testing.T) {
	o := testOrchestrator(t)
	seedProject(t, o, "alpha")
	_, err := o.Store.DB().Exec(`INSERT INTO operations(operation_id,kind,risk_level,status,parameters_json,parameters_hash,correlation_id,idempotency_key,created_at,updated_at) VALUES('op','flash','high','running','{}','h','c','i','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`)
	if err != nil {
		t.Fatal(err)
	}
	if err := o.ReconcileAfterRestart(context.Background()); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := o.Store.DB().QueryRow(`SELECT status FROM operations WHERE operation_id='op'`).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "recovery_required" {
		t.Fatalf("status=%s", status)
	}
}

func TestRestartRevokesActiveLeaseAndRaisesFence(t *testing.T) {
	o := testOrchestrator(t)
	seedProject(t, o, "alpha")
	ctx := context.Background()
	if _, err := o.CreateTask(ctx, "alpha", CreateTaskRequest{ID: "TASK-LEASE", Title: "lease", Type: "test"}, "tester", ""); err != nil {
		t.Fatal(err)
	}
	lease, err := o.AcquireLease(ctx, AcquireLeaseRequest{ProjectID: "alpha", TaskID: "TASK-LEASE", ResourceType: "board", ResourceID: "BOARD-1", TTLSeconds: 300}, "tester", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := o.ReconcileAfterRestart(ctx); err != nil {
		t.Fatal(err)
	}
	var status string
	var currentToken int64
	if err := o.Store.DB().QueryRow(`SELECT status FROM resource_leases WHERE lease_id=?`, lease.ID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if err := o.Store.DB().QueryRow(`SELECT last_token FROM resource_fencing_counters WHERE resource_type='board' AND resource_id='BOARD-1'`).Scan(&currentToken); err != nil {
		t.Fatal(err)
	}
	if status != "revoked" || currentToken <= lease.FencingToken {
		t.Fatalf("status=%s old_token=%d current_token=%d", status, lease.FencingToken, currentToken)
	}
}

func TestExpiredLeaseIsFencedBeforeResourceIsReallocated(t *testing.T) {
	o := testOrchestrator(t)
	seedProject(t, o, "alpha")
	ctx := context.Background()
	for _, id := range []string{"TASK-OLD", "TASK-NEW"} {
		if _, err := o.CreateTask(ctx, "alpha", CreateTaskRequest{ID: id, Title: id, Type: "test"}, "tester", ""); err != nil {
			t.Fatal(err)
		}
	}
	old, err := o.AcquireLease(ctx, AcquireLeaseRequest{ProjectID: "alpha", TaskID: "TASK-OLD", ResourceType: "board", ResourceID: "BOARD-1", TTLSeconds: 60}, "tester", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.Store.DB().Exec(`UPDATE resource_leases SET expires_at=? WHERE lease_id=?`, time.Now().UTC().Add(-time.Second).Format(time.RFC3339Nano), old.ID); err != nil {
		t.Fatal(err)
	}
	replacement, err := o.AcquireLease(ctx, AcquireLeaseRequest{ProjectID: "alpha", TaskID: "TASK-NEW", ResourceType: "board", ResourceID: "BOARD-1", TTLSeconds: 60}, "tester", "")
	if err != nil {
		t.Fatal(err)
	}
	if replacement.FencingToken <= old.FencingToken+1 {
		t.Fatalf("expiry and reallocation must each raise fence: old=%d new=%d", old.FencingToken, replacement.FencingToken)
	}
	var status string
	if err := o.Store.DB().QueryRow(`SELECT status FROM resource_leases WHERE lease_id=?`, old.ID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "expired" {
		t.Fatalf("old lease status=%s", status)
	}
}

func TestRestartInvalidatesPreviouslyOnlineRunner(t *testing.T) {
	o := testOrchestrator(t)
	seedProject(t, o, "alpha")
	now := nowString()
	if _, err := o.Store.DB().Exec(`INSERT INTO board_instances(board_id,board_profile_id,usb_topology_path,serial_number,allowed_project_ids_json,created_at) VALUES('BOARD-1','alpha-board','1-2','serial','["alpha"]',?)`, now); err != nil {
		t.Fatal(err)
	}
	if _, err := o.Store.DB().Exec(`INSERT INTO runner_channels(channel_id,runner_id,name,project_id,board_id,domain,endpoint,status,scope_fingerprint,tool_manifest_hash,last_checked_at,created_at,updated_at) VALUES('channel','runner','runner','alpha','BOARD-1','linux','http://127.0.0.1:9999/mcp','online','scope','tools',?,?,?)`, now, now, now); err != nil {
		t.Fatal(err)
	}
	if err := o.ReconcileAfterRestart(context.Background()); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := o.Store.DB().QueryRow(`SELECT status FROM runner_channels WHERE channel_id='channel'`).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "unchecked" {
		t.Fatalf("status=%s", status)
	}
}

type fakeLynx struct {
	flashCalls, powerCalls, serialCalls int
	flashLog, powerLog, serialLog       string
}

func (f *fakeLynx) HardwareSafetyStatus(context.Context, string, string) (lynx.HardwareSafetyStatus, error) {
	return lynx.HardwareSafetyStatus{}, nil
}
func (f *fakeLynx) StartBuild(context.Context, lynx.BuildRequest) (lynx.BuildResult, error) {
	return lynx.BuildResult{}, nil
}
func (f *fakeLynx) StartFlash(_ context.Context, req lynx.FlashRequest) (lynx.FlashResult, error) {
	f.flashCalls++
	return lynx.FlashResult{Status: "success", Tool: "existing-lynx-adapter", ExitCode: 0, RawLogPath: f.flashLog}, nil
}
func (f *fakeLynx) PowerCycle(context.Context, lynx.PowerCycleRequest) (lynx.ActionResult, error) {
	f.powerCalls++
	return lynx.ActionResult{Status: "success", RawLogPath: f.powerLog}, nil
}
func (f *fakeLynx) CaptureSerial(context.Context, lynx.SerialCaptureRequest) (lynx.SerialCaptureResult, error) {
	f.serialCalls++
	return lynx.SerialCaptureResult{Status: "success", RawLogPath: f.serialLog}, nil
}

func TestPowerAndSerialUseScopedLease(t *testing.T) {
	o := testOrchestrator(t)
	seedProject(t, o, "alpha")
	ctx := context.Background()
	if _, err := o.CreateTask(ctx, "alpha", CreateTaskRequest{ID: "TASK-BOARD-ACTIONS", Title: "board actions", Type: "hardware"}, "tester", ""); err != nil {
		t.Fatal(err)
	}
	if err := o.SaveBoardInstance(ctx, BoardInstanceRequest{ID: "BOARD-ACTIONS", BoardProfileID: "alpha-board", USBTopologyPath: "1-4", SerialNumber: "serial-actions", AllowedProjectIDs: []string{"alpha"}}, "tester", ""); err != nil {
		t.Fatal(err)
	}
	lease, err := o.AcquireLease(ctx, AcquireLeaseRequest{ProjectID: "alpha", TaskID: "TASK-BOARD-ACTIONS", ResourceType: "board", ResourceID: "BOARD-ACTIONS"}, "tester", "")
	if err != nil {
		t.Fatal(err)
	}
	adapter := &fakeLynx{}
	o.Lynx = adapter
	for _, item := range []struct{ kind, risk string }{{"power_cycle", "high"}, {"serial_capture", "medium"}} {
		parameters, _ := json.Marshal(BoardActionParameters{BoardID: "BOARD-ACTIONS", LeaseID: lease.ID, FencingToken: lease.FencingToken, TimeoutSeconds: 1})
		op, err := o.CreateOperation(ctx, CreateOperationRequest{Kind: item.kind, ProjectID: "alpha", TaskID: "TASK-BOARD-ACTIONS", RiskLevel: item.risk, Parameters: parameters, IdempotencyKey: "board-action-" + item.kind}, "tester", "")
		if err != nil {
			t.Fatal(err)
		}
		if item.risk == "high" {
			if _, err := o.ApproveOperation(ctx, op.ID, "tester", "confirmed board", ""); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := o.ExecuteHardwareOperation(ctx, op.ID, "tester"); err != nil {
			t.Fatal(err)
		}
	}
	if adapter.powerCalls != 1 || adapter.serialCalls != 1 {
		t.Fatalf("power=%d serial=%d", adapter.powerCalls, adapter.serialCalls)
	}
}

func TestFlashRequiresEveryBindingAndExecutesOnce(t *testing.T) {
	o := testOrchestrator(t)
	seedProject(t, o, "alpha")
	ctx := context.Background()
	if _, err := o.CreateTask(ctx, "alpha", CreateTaskRequest{ID: "TASK-FLASH", Title: "flash", Type: "hardware", RiskLevel: "high"}, "tester", ""); err != nil {
		t.Fatal(err)
	}
	if err := o.TransitionTask(ctx, "TASK-FLASH", domain.TaskReady, "user", "tester", ""); err != nil {
		t.Fatal(err)
	}
	if err := o.SaveBoardProfile(ctx, BoardProfileRequest{ID: "alpha-board", ProjectID: "alpha", Version: 1, Config: json.RawMessage(`{"flasher":"validated"}`)}, "tester", ""); err != nil {
		t.Fatal(err)
	}
	if err := o.SaveBoardInstance(ctx, BoardInstanceRequest{ID: "BOARD-1", BoardProfileID: "alpha-board", USBTopologyPath: "1-2", SerialNumber: "serial-1", AllowedProjectIDs: []string{"alpha"}}, "tester", ""); err != nil {
		t.Fatal(err)
	}
	lease, err := o.AcquireLease(ctx, AcquireLeaseRequest{ProjectID: "alpha", TaskID: "TASK-FLASH", ResourceType: "board", ResourceID: "BOARD-1"}, "tester", "")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	source := filepath.Join(dir, "firmware.bin")
	if err := os.WriteFile(source, []byte("firmware-v1"), 0o600); err != nil {
		t.Fatal(err)
	}
	o.Artifacts = &artifact.Store{Root: filepath.Join(dir, "artifacts")}
	item, err := o.IngestArtifact(ctx, IngestArtifactRequest{ProjectID: "alpha", TaskID: "TASK-FLASH", Type: "firmware", SourcePath: source, SourceCommit: "abc123"}, "tester", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := o.VerifyArtifact(ctx, item["artifact_id"].(string), "artifact-validator", ""); err != nil {
		t.Fatal(err)
	}
	params, _ := json.Marshal(FlashParameters{BoardID: "BOARD-1", LeaseID: lease.ID, FencingToken: lease.FencingToken, ArtifactID: item["artifact_id"].(string), BoardProfileID: "alpha-board"})
	op, err := o.CreateOperation(ctx, CreateOperationRequest{Kind: "flash", ProjectID: "alpha", TaskID: "TASK-FLASH", RiskLevel: "high", Parameters: params, IdempotencyKey: "flash-once"}, "tester", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.ApproveOperation(ctx, op.ID, "tester", "board and firmware confirmed", ""); err != nil {
		t.Fatal(err)
	}
	adapter := &fakeLynx{}
	o.Lynx = adapter
	if _, err := o.ExecuteFlash(ctx, op.ID, "tester"); err != nil {
		t.Fatal(err)
	}
	if adapter.flashCalls != 1 {
		t.Fatalf("calls=%d", adapter.flashCalls)
	}
	if _, err := o.ExecuteFlash(ctx, op.ID, "tester"); !errors.Is(err, ErrConflict) {
		t.Fatalf("second execution must be rejected, got %v", err)
	}
	if adapter.flashCalls != 1 {
		t.Fatal("flash was repeated")
	}
	var approvalStatus string
	if err := o.Store.DB().QueryRow(`SELECT status FROM user_approvals WHERE operation_id=?`, op.ID).Scan(&approvalStatus); err != nil || approvalStatus != "consumed" {
		t.Fatalf("approval status=%s err=%v", approvalStatus, err)
	}
}

func TestDeliveryRequiresAndBindsAllFacts(t *testing.T) {
	o := testOrchestrator(t)
	seedProject(t, o, "alpha")
	ctx := context.Background()
	baselineProject, err := o.GetProject(ctx, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.CreateTask(ctx, "alpha", CreateTaskRequest{ID: "TASK-DELIVERY-COVERAGE", Title: "delivery coverage", Type: "validation", RequirementRefs: []string{baselineProject.RequirementBaselineID}, RequiredValidators: []string{"BUILD"}}, "tester", ""); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	source := filepath.Join(dir, "firmware.bin")
	if err := os.WriteFile(source, []byte("delivery-firmware"), 0o600); err != nil {
		t.Fatal(err)
	}
	o.Artifacts = &artifact.Store{Root: filepath.Join(dir, "artifacts")}
	item, err := o.IngestArtifact(ctx, IngestArtifactRequest{ProjectID: "alpha", Type: "firmware", SourcePath: source, SourceCommit: "commit-1"}, "tester", "")
	if err != nil {
		t.Fatal(err)
	}
	evidenceID, err := o.RecordEvidence(ctx, RecordEvidenceRequest{ProjectID: "alpha", ArtifactID: item["artifact_id"].(string), Type: "build.log", Summary: "build evidence", Authoritative: true}, "tester", "")
	if err != nil {
		t.Fatal(err)
	}
	zero := 0
	validatorID, _, status, err := o.RunValidator(ctx, RunValidatorRequest{ProjectID: "alpha", TaskID: "TASK-DELIVERY-COVERAGE", AcceptanceSpecID: "alpha-acceptance", Rules: []validator.Rule{{ID: "BUILD", Type: "exit_code"}}, Facts: validator.Facts{BuildExitCode: &zero}, TargetType: "delivery", TargetID: "candidate-1", TargetDigest: "commit-1", ValidatorVersion: "v1", Environment: "real", EvidenceRefs: []string{evidenceID}}, "validator", "")
	if err != nil || status != "pass" {
		t.Fatalf("validator status=%s err=%v", status, err)
	}
	for _, next := range []domain.TaskStatus{domain.TaskReady, domain.TaskAssigned, domain.TaskRunning, domain.TaskResultReceived, domain.TaskValidating, domain.TaskPassed} {
		if err := o.TransitionTask(ctx, "TASK-DELIVERY-COVERAGE", next, "system", "test", ""); err != nil {
			t.Fatalf("task transition %s: %v", next, err)
		}
	}
	docID, err := o.CreateDocJob(ctx, DocJobRequest{ProjectID: "alpha", Type: "release", Facts: json.RawMessage(`{"commit":"commit-1"}`)}, "tester", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, next := range []string{"drafting", "validating", "preview_ready"} {
		result := json.RawMessage(nil)
		if next == "preview_ready" {
			result = json.RawMessage(`{"version":"docs-v1","preview":"local"}`)
		}
		if err := o.UpdateDocJob(ctx, docID, next, result, "docsagent", ""); err != nil {
			t.Fatal(err)
		}
	}
	for _, next := range []domain.ProjectStatus{domain.ProjectActive, domain.ProjectValidating, domain.ProjectDeliveryReady} {
		if err := o.TransitionProject(ctx, "alpha", next, "supervisor", "test", ""); err != nil {
			t.Fatal(err)
		}
	}
	project, err := o.GetProject(ctx, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	deliveryID, manifest, err := o.CreateDelivery(ctx, CreateDeliveryRequest{ProjectID: "alpha", RequirementBaselineID: project.RequirementBaselineID, SourceCommit: "commit-1", FirmwareHash: item["sha256"].(string), AcceptanceRunID: validatorID, DocumentationVersion: "docs-v1", EvidenceIndex: json.RawMessage(`["` + evidenceID + `"]`)}, "supervisor", "")
	if err != nil {
		t.Fatal(err)
	}
	if deliveryID == "" || !json.Valid(manifest) {
		t.Fatalf("delivery=%s manifest=%s", deliveryID, manifest)
	}
	if err := o.DecideDelivery(ctx, deliveryID, "approved", "tester", "accepted evidence", ""); err != nil {
		t.Fatal(err)
	}
	project, err = o.GetProject(ctx, "alpha")
	if err != nil || project.Status != domain.ProjectAccepted {
		t.Fatalf("project=%+v err=%v", project, err)
	}
}
