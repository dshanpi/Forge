package service

import (
	"context"
	"encoding/json"
	"testing"
)

func TestAcceptanceGapsRequireExplicitTraceAndPassedTask(t *testing.T) {
	o := testOrchestrator(t)
	ctx := context.Background()
	if _, err := o.CreateProject(ctx, CreateProjectRequest{ID: "trace", Name: "trace", RepositoryURL: "https://example.invalid/trace.git", BoardProfileID: "trace-board"}, "tester", ""); err != nil {
		t.Fatal(err)
	}
	baseline, err := o.CreateBaseline(ctx, "trace", CreateBaselineRequest{Version: "v1", Content: "requirements", FeatureList: json.RawMessage(`["camera switches","boot succeeds"]`), AcceptanceSpecID: "accept"}, "tester", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := o.ConfirmBaseline(ctx, "trace", baseline.ID, "tester", ""); err != nil {
		t.Fatal(err)
	}
	gaps, err := o.AcceptanceGaps(ctx, "trace", false)
	if err != nil || len(gaps) != 2 {
		t.Fatalf("gaps=%+v err=%v", gaps, err)
	}
	if _, err := o.CreateTask(ctx, "trace", CreateTaskRequest{ID: "TASK-TRACE", Title: "cover camera", Type: "analysis", RequirementRefs: []string{"REQ-001"}}, "tester", ""); err != nil {
		t.Fatal(err)
	}
	gaps, err = o.AcceptanceGaps(ctx, "trace", false)
	if err != nil || len(gaps) != 1 || gaps[0].RequirementID != "REQ-002" {
		t.Fatalf("gaps=%+v err=%v", gaps, err)
	}
	gaps, err = o.AcceptanceGaps(ctx, "trace", true)
	if err != nil || len(gaps) != 2 {
		t.Fatalf("passed gaps=%+v err=%v", gaps, err)
	}
}
