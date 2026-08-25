package service

import (
	"context"
	"encoding/json"
	"testing"
)

func TestDocumentVersionStaleAndSimulatedPublication(t *testing.T) {
	o := testOrchestrator(t)
	seedProject(t, o, "alpha")
	ctx := context.Background()
	jobID, err := o.CreateDocJob(ctx, DocJobRequest{ProjectID: "alpha", Type: "readme", Facts: json.RawMessage(`{"snapshot_id":"facts-1"}`)}, "tester", "docs-test")
	if err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{"drafting", "validating"} {
		if err := o.UpdateDocJob(ctx, jobID, status, nil, "docsagent", "docs-test"); err != nil {
			t.Fatal(err)
		}
	}
	result := json.RawMessage(`{"version":"docs-v1","source_commit":"abc","object_id":"object:doc","content_sha256":"doc-digest","dependency_refs":["artifact:firmware-v1"],"validation_summary":{"links":"pass"}}`)
	if err := o.UpdateDocJob(ctx, jobID, "preview_ready", result, "docsagent", "docs-test"); err != nil {
		t.Fatal(err)
	}
	var versionID string
	if err := o.Store.DB().QueryRow(`SELECT doc_version_id FROM doc_versions WHERE doc_job_id=?`, jobID).Scan(&versionID); err != nil {
		t.Fatal(err)
	}
	publicationID, operationID, err := o.RequestDocPublication(ctx, RequestPublicationRequest{DocVersionID: versionID, Target: "staging", TargetVersion: "v1"}, "tester", "docs-test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.ApproveOperation(ctx, operationID, "tester", "reviewed staging target", "docs-test"); err != nil {
		t.Fatal(err)
	}
	if err := o.ReconcileSimulatedPublication(ctx, publicationID, "doc-digest", "https://example.invalid/docs/v1", "simulated-docs-adapter", "docs-test"); err != nil {
		t.Fatal(err)
	}
	var authoritative int
	var publicationStatus string
	if err := o.Store.DB().QueryRow(`SELECT status,authoritative FROM doc_publications WHERE publication_id=?`, publicationID).Scan(&publicationStatus, &authoritative); err != nil {
		t.Fatal(err)
	}
	if publicationStatus != "published" || authoritative != 0 {
		t.Fatalf("status=%s authoritative=%d", publicationStatus, authoritative)
	}
	rollbackOperation, err := o.RequestPublicationRollback(ctx, publicationID, "tester", "docs-test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.ApproveOperation(ctx, rollbackOperation, "tester", "rollback staging preview", "docs-test"); err != nil {
		t.Fatal(err)
	}
	if err := o.ReconcileSimulatedRollback(ctx, publicationID, "simulated-docs-adapter", "docs-test"); err != nil {
		t.Fatal(err)
	}

	job2, err := o.CreateDocJob(ctx, DocJobRequest{ProjectID: "alpha", Type: "developer_guide", Facts: json.RawMessage(`{"snapshot_id":"facts-2"}`)}, "tester", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{"drafting", "validating"} {
		if err := o.UpdateDocJob(ctx, job2, status, nil, "docsagent", ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := o.UpdateDocJob(ctx, job2, "preview_ready", json.RawMessage(`{"version":"docs-v2","content_sha256":"doc-digest-2","dependency_refs":["artifact:firmware-v1"]}`), "docsagent", ""); err != nil {
		t.Fatal(err)
	}
	affected, err := o.MarkDocumentationStale(ctx, "alpha", "artifact:firmware-v1", "fact-index", "")
	if err != nil || affected != 1 {
		t.Fatalf("affected=%d err=%v", affected, err)
	}
}
