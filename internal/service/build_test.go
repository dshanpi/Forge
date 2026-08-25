package service

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/dshanpi/Forge/internal/artifact"
	"github.com/dshanpi/Forge/internal/domain"
)

func TestLocalBuildRunProducesProvenance(t *testing.T) {
	o, workspacePath, commit, taskID, workspaceID := buildFixture(t)
	profile, err := o.SaveBuildProfile(context.Background(), SaveBuildProfileRequest{
		ID: "PROFILE-LOCAL", ProjectID: "alpha", Version: 1,
		Config: domain.BuildProfileConfig{Execution: "local", Commands: []domain.BuildCommand{{Label: "copy", Argv: []string{"cp", "input.txt", "firmware.bin"}}}, ArtifactRules: []domain.ArtifactRule{{LogicalName: "firmware", Kind: "firmware", Path: "firmware.bin", Required: true}}, TimeoutSeconds: 10},
	}, "tester", "build-test")
	if err != nil {
		t.Fatal(err)
	}
	run, err := o.CreateBuildRun(context.Background(), CreateBuildRunRequest{ProjectID: "alpha", TaskID: taskID, WorkspaceID: workspaceID, SourceCommit: commit, BuildProfileID: profile.ID}, "tester", "build-test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.SaveBuildProfile(context.Background(), SaveBuildProfileRequest{ID: profile.ID, ProjectID: "alpha", Version: 2, Config: domain.BuildProfileConfig{Execution: "local", Commands: []domain.BuildCommand{{Label: "new-version-must-not-affect-run", Argv: []string{"false"}}}}}, "tester", ""); err != nil {
		t.Fatal(err)
	}
	if err := o.ExecuteBuildRun(context.Background(), run.ID, "local-executor"); err != nil {
		t.Fatal(err)
	}
	stored, err := o.GetBuildRun(context.Background(), run.ID)
	if err != nil || stored.Status != "succeeded" || stored.LogArtifactID == "" || stored.ExitCode == nil || *stored.ExitCode != 0 {
		t.Fatalf("stored=%+v err=%v", stored, err)
	}
	var sourceCommit, buildRunID, logicalName, status string
	if err := o.Store.DB().QueryRow(`SELECT source_commit,build_run_id,logical_name,status FROM artifacts WHERE project_id='alpha' AND type='firmware'`).Scan(&sourceCommit, &buildRunID, &logicalName, &status); err != nil {
		t.Fatal(err)
	}
	if sourceCommit != commit || buildRunID != run.ID || logicalName != "firmware" || status != "candidate" {
		t.Fatalf("provenance=%q %q %q %q", sourceCommit, buildRunID, logicalName, status)
	}
	if _, err := os.Stat(filepath.Join(workspacePath, "firmware.bin")); err != nil {
		t.Fatal(err)
	}
}

func TestBuildFailsWhenRequiredArtifactMissing(t *testing.T) {
	o, _, commit, taskID, workspaceID := buildFixture(t)
	profile, err := o.SaveBuildProfile(context.Background(), SaveBuildProfileRequest{ID: "PROFILE-MISSING", ProjectID: "alpha", Version: 1, Config: domain.BuildProfileConfig{Execution: "local", Commands: []domain.BuildCommand{{Label: "true", Argv: []string{"true"}}}, ArtifactRules: []domain.ArtifactRule{{LogicalName: "firmware", Kind: "firmware", Path: "missing.bin", Required: true}}}}, "tester", "")
	if err != nil {
		t.Fatal(err)
	}
	run, err := o.CreateBuildRun(context.Background(), CreateBuildRunRequest{ProjectID: "alpha", TaskID: taskID, WorkspaceID: workspaceID, SourceCommit: commit, BuildProfileID: profile.ID}, "tester", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := o.ExecuteBuildRun(context.Background(), run.ID, "local-executor"); err == nil {
		t.Fatal("expected missing artifact failure")
	}
	stored, err := o.GetBuildRun(context.Background(), run.ID)
	if err != nil || stored.Status != "failed" || stored.ErrorCode != "BUILD_ARTIFACT_MISSING" {
		t.Fatalf("stored=%+v err=%v", stored, err)
	}
}

func TestBuildProfileVersionIsMonotonic(t *testing.T) {
	o := testOrchestrator(t)
	seedProject(t, o, "alpha")
	request := SaveBuildProfileRequest{ID: "PROFILE", ProjectID: "alpha", Version: 1, Config: domain.BuildProfileConfig{Commands: []domain.BuildCommand{{Label: "true", Argv: []string{"true"}}}}}
	if _, err := o.SaveBuildProfile(context.Background(), request, "tester", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := o.SaveBuildProfile(context.Background(), request, "tester", ""); err == nil {
		t.Fatal("expected non-increasing version rejection")
	}
}

func TestRunningBuildBecomesLostAfterRestart(t *testing.T) {
	o, _, commit, taskID, workspaceID := buildFixture(t)
	profile, err := o.SaveBuildProfile(context.Background(), SaveBuildProfileRequest{ID: "PROFILE-RECOVERY", ProjectID: "alpha", Version: 1, Config: domain.BuildProfileConfig{Commands: []domain.BuildCommand{{Label: "true", Argv: []string{"true"}}}}}, "tester", "")
	if err != nil {
		t.Fatal(err)
	}
	run, err := o.CreateBuildRun(context.Background(), CreateBuildRunRequest{ProjectID: "alpha", TaskID: taskID, WorkspaceID: workspaceID, SourceCommit: commit, BuildProfileID: profile.ID}, "tester", "recovery-build")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.Store.DB().Exec(`UPDATE build_runs SET status='running' WHERE build_run_id=?`, run.ID); err != nil {
		t.Fatal(err)
	}
	if err := o.ReconcileAfterRestart(context.Background()); err != nil {
		t.Fatal(err)
	}
	stored, err := o.GetBuildRun(context.Background(), run.ID)
	if err != nil || stored.Status != "lost" || stored.ErrorCode != "ORCHESTRATOR_RESTART" {
		t.Fatalf("stored=%+v err=%v", stored, err)
	}
}

func buildFixture(t *testing.T) (*Orchestrator, string, string, string, string) {
	t.Helper()
	o := testOrchestrator(t)
	seedProject(t, o, "alpha")
	ctx := context.Background()
	taskID, workspaceID := "TASK-BUILD", "WORKSPACE-BUILD"
	if _, err := o.CreateTask(ctx, "alpha", CreateTaskRequest{ID: taskID, Title: "build", Type: "build"}, "tester", ""); err != nil {
		t.Fatal(err)
	}
	path := t.TempDir()
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"config", "user.name", "Build Test"}, {"config", "user.email", "build@example.invalid"}} {
		command := exec.Command("git", args...)
		command.Dir = path
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, output)
		}
	}
	if err := os.WriteFile(filepath.Join(path, "input.txt"), []byte("firmware fixture\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "input.txt"}, {"commit", "-qm", "fixture"}} {
		command := exec.Command("git", args...)
		command.Dir = path
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, output)
		}
	}
	command := exec.Command("git", "rev-parse", "HEAD")
	command.Dir = path
	output, err := command.Output()
	if err != nil {
		t.Fatal(err)
	}
	commit := string(output[:len(output)-1])
	if _, err := o.Store.DB().Exec(`INSERT INTO workspaces(workspace_id,project_id,task_id,mode,path,base_commit,branch,status,created_at) VALUES(?,?,?,?,?,?,?,?,?)`, workspaceID, "alpha", taskID, "read_only", path, commit, "build-fixture", "clean", nowString()); err != nil {
		t.Fatal(err)
	}
	o.Artifacts = &artifact.Store{Root: filepath.Join(t.TempDir(), "objects")}
	return o, path, commit, taskID, workspaceID
}
