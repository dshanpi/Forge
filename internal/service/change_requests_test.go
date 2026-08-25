package service

import (
	"context"
	"encoding/json"
	"testing"
)

func TestChangeRequestCreatesIncrementalBaselineAndStalesDocs(t *testing.T) {
	o := testOrchestrator(t)
	seedProject(t, o, "alpha")
	ctx := context.Background()
	project, err := o.GetProject(ctx, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.CreateTask(ctx, "alpha", CreateTaskRequest{ID: "TASK-OLD", Title: "old", Type: "analysis", RequirementRefs: []string{project.RequirementBaselineID}}, "tester", ""); err != nil {
		t.Fatal(err)
	}
	job, err := o.CreateDocJob(ctx, DocJobRequest{ProjectID: "alpha", Type: "readme", Facts: json.RawMessage(`{"baseline":"v1"}`)}, "tester", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{"drafting", "validating"} {
		if err := o.UpdateDocJob(ctx, job, state, nil, "docsagent", ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := o.UpdateDocJob(ctx, job, "preview_ready", json.RawMessage(`{"version":"docs-v1","content_sha256":"change-doc"}`), "docsagent", ""); err != nil {
		t.Fatal(err)
	}
	id, err := o.CreateChangeRequest(ctx, CreateChangeRequestRequest{ProjectID: "alpha", BaseBaselineID: project.RequirementBaselineID, Title: "new behavior", Description: "change one acceptance condition", Proposed: CreateBaselineRequest{Version: "v2", Content: "REQ-1 changed", FeatureList: json.RawMessage(`["changed requirement"]`), AcceptanceSpecID: "alpha-acceptance-v2"}}, "tester", "change-test")
	if err != nil {
		t.Fatal(err)
	}
	impact, err := o.AnalyzeChangeRequest(ctx, id, "configured-supervisor", "change-test")
	if err != nil || !json.Valid(impact) {
		t.Fatalf("impact=%s err=%v", impact, err)
	}
	newBaseline, err := o.ApproveChangeRequest(ctx, id, "tester", "change-test")
	if err != nil {
		t.Fatal(err)
	}
	updated, err := o.GetProject(ctx, "alpha")
	if err != nil || updated.RequirementBaselineID != newBaseline || newBaseline == project.RequirementBaselineID {
		t.Fatalf("project=%+v err=%v", updated, err)
	}
	var docStatus string
	if err := o.Store.DB().QueryRow(`SELECT status FROM doc_versions WHERE doc_job_id=?`, job).Scan(&docStatus); err != nil || docStatus != "stale" {
		t.Fatalf("doc status=%s err=%v", docStatus, err)
	}
}
