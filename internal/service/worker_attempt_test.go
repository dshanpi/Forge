package service

import (
	"context"
	"testing"
	"time"

	"github.com/dshanpi/Forge/internal/domain"
)

func TestRepeatedWorkerResultConsumesBudgetAndBlocksNoProgress(t *testing.T) {
	o := testOrchestrator(t)
	seedProject(t, o, "alpha")
	ctx := context.Background()
	if _, err := o.CreateTask(ctx, "alpha", CreateTaskRequest{ID: "TASK-NO-PROGRESS", Title: "repeat", Type: "analysis", AllowedProviders: []string{"codex"}, MaxAttempts: 3}, "tester", ""); err != nil {
		t.Fatal(err)
	}
	if err := o.TransitionTask(ctx, "TASK-NO-PROGRESS", domain.TaskReady, "system", "test", ""); err != nil {
		t.Fatal(err)
	}
	workspacePath := t.TempDir()
	if _, err := o.Store.DB().Exec(`INSERT INTO workspaces(workspace_id,project_id,task_id,mode,path,base_commit,branch,status,created_at) VALUES('WS-NP','alpha','TASK-NO-PROGRESS','write',?,'commit','np-branch','clean',?)`, workspacePath, nowString()); err != nil {
		t.Fatal(err)
	}
	for attempt := 1; attempt <= 3; attempt++ {
		run, err := o.SpawnWorker(ctx, SpawnWorkerRequest{Provider: "codex", ProjectID: "alpha", TaskID: "TASK-NO-PROGRESS", RoleProfile: "analysis", WorkspaceID: "WS-NP", Prompt: "same prompt", AllowedTools: []string{"fs.read"}, OutputSchema: "worker-analysis-result-v1"}, "supervisor", "")
		if err != nil {
			t.Fatalf("attempt %d: %v", attempt, err)
		}
		time.Sleep(20 * time.Millisecond)
		if _, err := o.RefreshWorker(ctx, run.ID, ""); err != nil {
			t.Fatalf("refresh %d: %v", attempt, err)
		}
		if attempt < 3 {
			if err := o.TransitionTask(ctx, "TASK-NO-PROGRESS", domain.TaskRetryWaiting, "supervisor", "test", ""); err != nil {
				t.Fatalf("retry %d: %v", attempt, err)
			}
		}
	}
	var status string
	var attempts, noProgress int
	if err := o.Store.DB().QueryRow(`SELECT status,attempt_count,no_progress_count FROM tasks WHERE task_id='TASK-NO-PROGRESS'`).Scan(&status, &attempts, &noProgress); err != nil {
		t.Fatal(err)
	}
	if status != "blocked" || attempts != 3 || noProgress != 2 {
		t.Fatalf("status=%s attempts=%d no_progress=%d", status, attempts, noProgress)
	}
	var recorded int
	if err := o.Store.DB().QueryRow(`SELECT count(*) FROM task_attempts WHERE task_id='TASK-NO-PROGRESS' AND result_digest<>''`).Scan(&recorded); err != nil {
		t.Fatal(err)
	}
	if recorded != 3 {
		t.Fatalf("recorded attempts=%d", recorded)
	}
}
