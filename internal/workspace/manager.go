package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

var safeID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

var ErrWorkspaceExists = errors.New("workspace already exists")

type Manager struct {
	Root             string
	RepositoriesRoot string
}

type CreateRequest struct {
	ProjectID      string
	TaskID         string
	WorkerID       string
	RepositoryPath string
	BaseRef        string
	ReadOnly       bool
}

type Result struct {
	Path       string
	Branch     string
	BaseCommit string
}

func (m Manager) Create(ctx context.Context, req CreateRequest) (Result, error) {
	for _, value := range []string{req.ProjectID, req.TaskID, req.WorkerID} {
		if !safeID.MatchString(value) {
			return Result{}, errors.New("project, task and worker IDs must be path-safe")
		}
	}
	root, err := filepath.Abs(m.Root)
	if err != nil {
		return Result{}, err
	}
	repo, err := filepath.Abs(req.RepositoryPath)
	if err != nil {
		return Result{}, err
	}
	if root == repo {
		return Result{}, errors.New("workspace root cannot be the source repository")
	}
	if req.BaseRef == "" {
		req.BaseRef = "HEAD"
	}
	base, err := gitOutput(ctx, repo, "rev-parse", "--verify", req.BaseRef+"^{commit}")
	if err != nil {
		return Result{}, fmt.Errorf("resolve base ref: %w", err)
	}
	path := filepath.Join(root, req.ProjectID, req.TaskID, req.WorkerID)
	clean, err := filepath.Abs(path)
	if err != nil {
		return Result{}, err
	}
	if clean != root && !strings.HasPrefix(clean, root+string(filepath.Separator)) {
		return Result{}, errors.New("workspace path escapes root")
	}
	if _, err := os.Stat(clean); err == nil {
		return Result{}, ErrWorkspaceExists
	} else if !os.IsNotExist(err) {
		return Result{}, err
	}
	if err := os.MkdirAll(filepath.Dir(clean), 0o700); err != nil {
		return Result{}, err
	}
	branch := "ai/" + req.TaskID + "/" + req.WorkerID
	args := []string{"worktree", "add"}
	if req.ReadOnly {
		args = append(args, "--detach", clean, base)
	} else {
		args = append(args, "-b", branch, clean, base)
	}
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = repo
	if output, err := cmd.CombinedOutput(); err != nil {
		return Result{}, fmt.Errorf("git worktree add: %w: %s", err, strings.TrimSpace(string(output)))
	}
	if req.ReadOnly {
		branch = ""
	}
	return Result{Path: clean, Branch: branch, BaseCommit: base}, nil
}

func (m Manager) EnsureRepository(ctx context.Context, projectID, repositoryURL string) (string, error) {
	if !safeID.MatchString(projectID) || repositoryURL == "" {
		return "", errors.New("project ID and repository URL are required")
	}
	root, err := filepath.Abs(m.RepositoriesRoot)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(root, projectID+".git")
	if _, err := os.Stat(path); os.IsNotExist(err) {
		cmd := exec.CommandContext(ctx, "git", "clone", "--mirror", "--", repositoryURL, path)
		if output, runErr := cmd.CombinedOutput(); runErr != nil {
			return "", fmt.Errorf("git clone --mirror: %w: %s", runErr, strings.TrimSpace(string(output)))
		}
	} else if err != nil {
		return "", err
	} else {
		cmd := exec.CommandContext(ctx, "git", "remote", "update", "--prune")
		cmd.Dir = path
		if output, runErr := cmd.CombinedOutput(); runErr != nil {
			return "", fmt.Errorf("git remote update: %w: %s", runErr, strings.TrimSpace(string(output)))
		}
	}
	return path, nil
}

func (m Manager) Remove(ctx context.Context, repositoryPath, workspacePath string) error {
	root, err := filepath.Abs(m.Root)
	if err != nil {
		return err
	}
	target, err := filepath.Abs(workspacePath)
	if err != nil {
		return err
	}
	if target == root || !strings.HasPrefix(target, root+string(filepath.Separator)) {
		return errors.New("refusing to remove path outside workspace root")
	}
	cmd := exec.CommandContext(ctx, "git", "worktree", "remove", "--", target)
	cmd.Dir = repositoryPath
	if output, runErr := cmd.CombinedOutput(); runErr != nil {
		return fmt.Errorf("git worktree remove: %w: %s", runErr, strings.TrimSpace(string(output)))
	}
	return nil
}

func (m Manager) Diff(ctx context.Context, path string) (string, error) {
	return gitOutput(ctx, path, "diff", "--no-ext-diff", "--binary", "HEAD")
}

func gitOutput(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	output, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(output)))
	}
	return strings.TrimSpace(string(output)), nil
}
