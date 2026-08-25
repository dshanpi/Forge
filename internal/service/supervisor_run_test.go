package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/dshanpi/Forge/internal/domain"
)

func TestSupervisorSnapshotAndPartialActionApplication(t *testing.T) {
	o := testOrchestrator(t)
	seedProject(t, o, "alpha")
	seedProject(t, o, "beta")
	ctx := context.Background()
	run, err := o.StartSupervisorRun(ctx, StartSupervisorRunRequest{ProjectID: "alpha", TriggerType: "user", TriggerRef: "test", ModelProvider: "simulated", ModelName: "fixture"}, "tester", "supervisor-test")
	if err != nil {
		t.Fatal(err)
	}
	if run.Scope != "project" || run.Snapshot == nil || run.Snapshot.Version == 0 {
		t.Fatalf("run=%+v", run)
	}
	var projects []map[string]any
	if err := json.Unmarshal(run.Snapshot.Projects, &projects); err != nil || len(projects) != 1 || projects[0]["project_id"] != "alpha" {
		t.Fatalf("projects=%v err=%v", projects, err)
	}
	parameters := json.RawMessage(`{"tasks":[{"task_id":"TASK-FROM-SUPERVISOR","title":"observable task","objective":"produce a bounded result","type":"analysis","risk_level":"low"}]}`)
	decision := domain.StructuredSupervisorDecision{
		DecisionVersion: "1.0", Summary: "create one bounded task and reject a cross-project action",
		Observations: json.RawMessage(`[]`), Hypotheses: json.RawMessage(`[]`), CompletionAssessment: json.RawMessage(`{"can_deliver":false}`), Confidence: 0.8,
		Actions: []domain.SupervisorAction{
			{ID: "ACTION-CREATE", Type: "CREATE_TASKS", ProjectID: "alpha", Reason: "requirement has an acceptance gap", Preconditions: []string{fmt.Sprintf("snapshot.version=%d", run.SnapshotVersion)}, Parameters: parameters},
			{ID: "ACTION-CROSS", Type: "ASK_USER", ProjectID: "beta", Reason: "must not cross scope"},
		},
	}
	results, err := o.ApplySupervisorDecision(ctx, run.ID, decision, "configured-supervisor", "supervisor-test")
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 2 || results[0].Status != "accepted" || results[0].ReferenceID != "TASK-FROM-SUPERVISOR" || results[1].Code != "CROSS_PROJECT_SCOPE" {
		t.Fatalf("results=%+v", results)
	}
	stored, storedResults, err := o.GetSupervisorRun(ctx, run.ID)
	if err != nil || stored.Status != "applied" || len(storedResults) != 2 {
		t.Fatalf("stored=%+v results=%+v err=%v", stored, storedResults, err)
	}
	var taskCount, eventCount, outboxCount int
	_ = o.Store.DB().QueryRowContext(ctx, `SELECT count(*) FROM tasks WHERE task_id='TASK-FROM-SUPERVISOR' AND project_id='alpha'`).Scan(&taskCount)
	_ = o.Store.DB().QueryRowContext(ctx, `SELECT count(*) FROM events WHERE aggregate_type='supervisor_action' AND causation_id=?`, run.ID).Scan(&eventCount)
	_ = o.Store.DB().QueryRowContext(ctx, `SELECT count(*) FROM outbox o JOIN events e ON e.event_id=o.event_id WHERE e.aggregate_type='supervisor_action' AND e.causation_id=?`, run.ID).Scan(&outboxCount)
	if taskCount != 1 || eventCount != 2 || outboxCount != 2 {
		t.Fatalf("task=%d event=%d outbox=%d", taskCount, eventCount, outboxCount)
	}
}

func TestSupervisorRejectsStaleSnapshot(t *testing.T) {
	o := testOrchestrator(t)
	seedProject(t, o, "alpha")
	ctx := context.Background()
	run, err := o.StartSupervisorRun(ctx, StartSupervisorRunRequest{ProjectID: "alpha", TriggerType: "event", TriggerRef: "task.ready"}, "tester", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.CreateTask(ctx, "alpha", CreateTaskRequest{ID: "TASK-CONCURRENT", Title: "concurrent", Type: "analysis"}, "tester", ""); err != nil {
		t.Fatal(err)
	}
	_, err = o.ApplySupervisorDecision(ctx, run.ID, validEmptyDecision(), "configured-supervisor", "")
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("expected stale snapshot conflict, got %v", err)
	}
	stored, _, getErr := o.GetSupervisorRun(ctx, run.ID)
	if getErr != nil || stored.Status != "rejected" || stored.ErrorCode != "STALE_SNAPSHOT" {
		t.Fatalf("stored=%+v err=%v applyErr=%v", stored, getErr, err)
	}
}

func TestSupervisorFlashOnlyCreatesApprovalBoundOperation(t *testing.T) {
	o := testOrchestrator(t)
	seedProject(t, o, "alpha")
	ctx := context.Background()
	task, err := o.CreateTask(ctx, "alpha", CreateTaskRequest{ID: "TASK-FLASH-SUP", Title: "flash", Type: "flash", RiskLevel: "high"}, "tester", "")
	if err != nil {
		t.Fatal(err)
	}
	run, err := o.StartSupervisorRun(ctx, StartSupervisorRunRequest{ProjectID: "alpha", TriggerType: "event", TriggerRef: "artifact.verified"}, "tester", "")
	if err != nil {
		t.Fatal(err)
	}
	decision := validEmptyDecision()
	decision.Actions = []domain.SupervisorAction{{ID: "ACTION-FLASH", Type: "REQUEST_FLASH", ProjectID: "alpha", TaskID: task.ID, Reason: "hardware validation is required", Preconditions: []string{"task.version=1"}, Parameters: json.RawMessage(`{"artifact_id":"artifact-1","board_instance_id":"board-1"}`)}}
	results, err := o.ApplySupervisorDecision(ctx, run.ID, decision, "configured-supervisor", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || results[0].Status != "awaiting_approval" || results[0].Code != "APPROVAL_REQUIRED" {
		t.Fatalf("results=%+v", results)
	}
	var status string
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT status FROM operations WHERE operation_id=?`, results[0].ReferenceID).Scan(&status); err != nil || status != "pending_approval" {
		t.Fatalf("status=%q err=%v", status, err)
	}
}

func TestSupervisorDecisionActionLimit(t *testing.T) {
	o := testOrchestrator(t)
	seedProject(t, o, "alpha")
	run, err := o.StartSupervisorRun(context.Background(), StartSupervisorRunRequest{ProjectID: "alpha", TriggerType: "user"}, "tester", "")
	if err != nil {
		t.Fatal(err)
	}
	decision := validEmptyDecision()
	for index := 0; index < 13; index++ {
		decision.Actions = append(decision.Actions, domain.SupervisorAction{ID: fmt.Sprintf("ACTION-%d", index), Type: "REPLAN", ProjectID: "alpha", Reason: "test limit"})
	}
	if _, err := o.ApplySupervisorDecision(context.Background(), run.ID, decision, "configured-supervisor", ""); !errors.Is(err, ErrValidation) {
		t.Fatalf("expected validation error, got %v", err)
	}
}

func TestSupervisorRunRecoveryRequiresFreshSnapshot(t *testing.T) {
	o := testOrchestrator(t)
	seedProject(t, o, "alpha")
	run, err := o.StartSupervisorRun(context.Background(), StartSupervisorRunRequest{ProjectID: "alpha", TriggerType: "recovery"}, "tester", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := o.ReconcileAfterRestart(context.Background()); err != nil {
		t.Fatal(err)
	}
	stored, _, err := o.GetSupervisorRun(context.Background(), run.ID)
	if err != nil || stored.Status != "failed" || stored.ErrorCode != "ORCHESTRATOR_RESTART" {
		t.Fatalf("stored=%+v err=%v", stored, err)
	}
}

func validEmptyDecision() domain.StructuredSupervisorDecision {
	return domain.StructuredSupervisorDecision{DecisionVersion: "1.0", Summary: "no safe action", Observations: json.RawMessage(`[]`), Hypotheses: json.RawMessage(`[]`), Actions: []domain.SupervisorAction{}, CompletionAssessment: json.RawMessage(`{"can_deliver":false}`), Confidence: 0.5}
}
