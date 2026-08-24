package workspace

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestManagedRepositoryAndIsolatedWorktree(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "source")
	if err := os.Mkdir(source, 0o700); err != nil {
		t.Fatal(err)
	}
	runGit(t, source, "init", "-b", "main")
	runGit(t, source, "config", "user.email", "test@example.com")
	runGit(t, source, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(source, "README.md"), []byte("baseline"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(t, source, "add", "README.md")
	runGit(t, source, "commit", "-m", "baseline")
	manager := Manager{Root: filepath.Join(root, "workspaces"), RepositoriesRoot: filepath.Join(root, "repos")}
	repo, err := manager.EnsureRepository(context.Background(), "alpha", source)
	if err != nil {
		t.Fatal(err)
	}
	result, err := manager.Create(context.Background(), CreateRequest{ProjectID: "alpha", TaskID: "TASK-1", WorkerID: "WORKER-1", RepositoryPath: repo, BaseRef: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(result.Path, "README.md")); err != nil {
		t.Fatal(err)
	}
	if result.BaseCommit == "" || result.Branch != "ai/TASK-1/WORKER-1" {
		t.Fatalf("unexpected result: %+v", result)
	}
	if _, err := manager.Create(context.Background(), CreateRequest{ProjectID: "alpha", TaskID: "TASK-1", WorkerID: "WORKER-1", RepositoryPath: repo, BaseRef: "main"}); !errors.Is(err, ErrWorkspaceExists) {
		t.Fatalf("expected workspace conflict, got %v", err)
	}
}

func TestWorkspaceRejectsPathTraversalIDs(t *testing.T) {
	manager := Manager{Root: t.TempDir()}
	if _, err := manager.Create(context.Background(), CreateRequest{ProjectID: "../other", TaskID: "task", WorkerID: "worker", RepositoryPath: t.TempDir()}); err == nil {
		t.Fatal("path traversal ID was accepted")
	}
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, output)
	}
}
