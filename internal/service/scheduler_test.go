package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/dshanpi/Forge/internal/domain"
)

func TestReadyCandidatesRespectPriorityProviderAndWriteConflicts(t *testing.T) {
	o := testOrchestrator(t)
	seedProject(t, o, "alpha")
	ctx := context.Background()
	if err := o.TransitionProject(ctx, "alpha", domain.ProjectActive, "user", "tester", ""); err != nil {
		t.Fatal(err)
	}
	requests := []CreateTaskRequest{
		{ID: "TASK-RUNNING", Title: "running", Objective: "hold camera", Type: "code", Priority: "P1", WriteScope: []string{"drivers/camera/**"}, AllowedProviders: []string{"codex"}},
		{ID: "TASK-CONFLICT", Title: "conflict", Objective: "edit camera", Type: "code", Priority: "P0", WriteScope: []string{"drivers/camera/sensor.c"}, AllowedProviders: []string{"codex"}},
		{ID: "TASK-READY", Title: "ready", Objective: "edit docs", Type: "code", Priority: "P1", WriteScope: []string{"docs/**"}, ExpectedOutputs: json.RawMessage(`{"commit":true}`), AllowedProviders: []string{"codex"}},
		{ID: "TASK-OFFLINE", Title: "offline", Objective: "unavailable provider", Type: "code", Priority: "P0", WriteScope: []string{"tools/**"}, AllowedProviders: []string{"missing"}},
	}
	for _, request := range requests {
		if _, err := o.CreateTask(ctx, "alpha", request, "tester", ""); err != nil {
			t.Fatal(err)
		}
		if err := o.TransitionTask(ctx, request.ID, domain.TaskReady, "user", "tester", ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := o.TransitionTask(ctx, "TASK-RUNNING", domain.TaskAssigned, "supervisor", "test", ""); err != nil {
		t.Fatal(err)
	}
	candidates, err := o.ReadyCandidates(ctx, 8)
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 1 || candidates[0].TaskID != "TASK-READY" {
		t.Fatalf("candidates=%+v", candidates)
	}
}

func TestEvidenceDependencyBlocksUntilEvidenceExists(t *testing.T) {
	o := testOrchestrator(t)
	seedProject(t, o, "alpha")
	ctx := context.Background()
	if _, err := o.CreateTask(ctx, "alpha", CreateTaskRequest{ID: "TASK-SOURCE", Title: "source", Type: "analysis"}, "tester", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := o.CreateTask(ctx, "alpha", CreateTaskRequest{ID: "TASK-CONSUMER", Title: "consumer", Type: "code", DependencySpecs: []domain.TaskDependency{{DependsOnTaskID: "TASK-SOURCE", Type: "evidence"}}}, "tester", ""); err != nil {
		t.Fatal(err)
	}
	if err := o.TransitionTask(ctx, "TASK-CONSUMER", domain.TaskReady, "user", "tester", ""); err == nil {
		t.Fatal("evidence dependency was ignored")
	}
	if _, err := o.Store.DB().Exec(`INSERT INTO artifacts(artifact_id,project_id,task_id,type,path,sha256,size_bytes,source_commit,created_at) VALUES('ART-EVIDENCE','alpha','TASK-SOURCE','report','objects/test','digest',1,'commit',?)`, nowString()); err != nil {
		t.Fatal(err)
	}
	if _, err := o.RecordEvidence(ctx, RecordEvidenceRequest{ProjectID: "alpha", TaskID: "TASK-SOURCE", ArtifactID: "ART-EVIDENCE", Type: "analysis", Summary: "verified input"}, "validator", ""); err != nil {
		t.Fatal(err)
	}
	if err := o.TransitionTask(ctx, "TASK-CONSUMER", domain.TaskReady, "user", "tester", ""); err != nil {
		t.Fatal(err)
	}
}
