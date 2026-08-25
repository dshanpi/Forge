package service

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/dshanpi/Forge/internal/domain"
	"github.com/dshanpi/Forge/internal/store"
	"github.com/google/uuid"
)

type SaveBuildProfileRequest struct {
	ID        string                    `json:"build_profile_id"`
	ProjectID string                    `json:"project_id"`
	HostID    string                    `json:"host_id"`
	Config    domain.BuildProfileConfig `json:"config"`
	Version   int                       `json:"version"`
}

type CreateBuildRunRequest struct {
	ProjectID      string `json:"project_id"`
	TaskID         string `json:"task_id"`
	WorkspaceID    string `json:"workspace_id"`
	SourceCommit   string `json:"source_commit"`
	BuildProfileID string `json:"build_profile_id"`
}

func (o *Orchestrator) SaveBuildProfile(ctx context.Context, req SaveBuildProfileRequest, actor, correlation string) (domain.BuildProfile, error) {
	if req.ID == "" || req.ProjectID == "" || req.Version < 1 || len(req.Config.Commands) == 0 {
		return domain.BuildProfile{}, fmt.Errorf("%w: profile id, project, version and commands are required", ErrValidation)
	}
	if req.Config.Execution == "" {
		req.Config.Execution = "local"
	}
	if req.Config.Execution != "local" && req.Config.Execution != "ssh" || req.Config.Execution == "ssh" && req.HostID == "" {
		return domain.BuildProfile{}, fmt.Errorf("%w: invalid build execution", ErrValidation)
	}
	if req.Config.TimeoutSeconds <= 0 {
		req.Config.TimeoutSeconds = 7200
	}
	for _, command := range req.Config.Commands {
		if command.Label == "" || len(command.Argv) == 0 || command.Argv[0] == "" {
			return domain.BuildProfile{}, fmt.Errorf("%w: command label and argv are required", ErrValidation)
		}
	}
	for _, rule := range req.Config.ArtifactRules {
		if rule.LogicalName == "" || rule.Kind == "" || rule.Path == "" || filepath.IsAbs(rule.Path) || escapesPath(rule.Path) {
			return domain.BuildProfile{}, fmt.Errorf("%w: unsafe artifact rule", ErrValidation)
		}
	}
	now := time.Now().UTC()
	profile := domain.BuildProfile{ID: req.ID, ProjectID: req.ProjectID, HostID: req.HostID, Config: req.Config, Version: req.Version, CreatedAt: now}
	configJSON, _ := json.Marshal(req.Config)
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		var projectCount int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM projects WHERE project_id=?`, req.ProjectID).Scan(&projectCount); err != nil || projectCount != 1 {
			return store.EventInput{}, ErrNotFound
		}
		var old int
		err := tx.QueryRowContext(ctx, `SELECT version FROM build_profiles WHERE build_profile_id=?`, req.ID).Scan(&old)
		if err == nil && req.Version <= old {
			return store.EventInput{}, fmt.Errorf("%w: profile version must increase", ErrConflict)
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return store.EventInput{}, err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO build_profiles(build_profile_id,project_id,host_id,config_json,version,created_at) VALUES(?,?,?,?,?,?) ON CONFLICT(build_profile_id) DO UPDATE SET host_id=excluded.host_id,config_json=excluded.config_json,version=excluded.version,created_at=excluded.created_at`, req.ID, req.ProjectID, req.HostID, string(configJSON), req.Version, now.Format(time.RFC3339Nano))
		if err != nil {
			return store.EventInput{}, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO build_profile_versions(build_profile_id,version,host_id,config_json,created_at) VALUES(?,?,?,?,?)`, req.ID, req.Version, req.HostID, string(configJSON), now.Format(time.RFC3339Nano)); err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "build_profile", AggregateID: req.ID, ProjectID: req.ProjectID, Type: "build.profile_saved.v1", ActorType: "user", ActorID: actor, Payload: profile, CorrelationID: correlation}, nil
	})
	return profile, err
}

func (o *Orchestrator) CreateBuildRun(ctx context.Context, req CreateBuildRunRequest, actor, correlation string) (domain.BuildRun, error) {
	if req.ProjectID == "" || req.TaskID == "" || req.WorkspaceID == "" || req.SourceCommit == "" || req.BuildProfileID == "" {
		return domain.BuildRun{}, fmt.Errorf("%w: incomplete build binding", ErrValidation)
	}
	var profileProject, configJSON string
	var profileVersion int
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT project_id,version,config_json FROM build_profiles WHERE build_profile_id=?`, req.BuildProfileID).Scan(&profileProject, &profileVersion, &configJSON); err != nil {
		return domain.BuildRun{}, ErrNotFound
	}
	if profileProject != req.ProjectID {
		return domain.BuildRun{}, fmt.Errorf("%w: build profile crosses project boundary", ErrPolicyDenied)
	}
	var config domain.BuildProfileConfig
	if err := json.Unmarshal([]byte(configJSON), &config); err != nil {
		return domain.BuildRun{}, fmt.Errorf("%w: stored build profile", ErrValidation)
	}
	now := time.Now().UTC()
	environment, _ := json.Marshal(map[string]any{"goos": runtime.GOOS, "goarch": runtime.GOARCH, "execution": config.Execution, "profile_version": profileVersion})
	run := domain.BuildRun{ID: "BUILD-" + uuid.NewString(), ProjectID: req.ProjectID, TaskID: req.TaskID, WorkspaceID: req.WorkspaceID, SourceCommit: req.SourceCommit, BuildProfileID: req.BuildProfileID, BuildProfileVersion: profileVersion, Execution: config.Execution, Status: "queued", Environment: environment, CorrelationID: correlation, CreatedAt: now, UpdatedAt: now}
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		var taskProject, workspaceProject, workspaceTask string
		if err := tx.QueryRowContext(ctx, `SELECT project_id FROM tasks WHERE task_id=?`, req.TaskID).Scan(&taskProject); err != nil {
			return store.EventInput{}, ErrNotFound
		}
		if err := tx.QueryRowContext(ctx, `SELECT project_id,task_id FROM workspaces WHERE workspace_id=?`, req.WorkspaceID).Scan(&workspaceProject, &workspaceTask); err != nil {
			return store.EventInput{}, ErrNotFound
		}
		if taskProject != req.ProjectID || workspaceProject != req.ProjectID || workspaceTask != req.TaskID {
			return store.EventInput{}, fmt.Errorf("%w: build binding crosses project boundary", ErrPolicyDenied)
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO build_runs(build_run_id,project_id,task_id,workspace_id,source_commit,build_profile_id,build_profile_version,execution,status,environment_json,correlation_id,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, run.ID, run.ProjectID, run.TaskID, run.WorkspaceID, run.SourceCommit, run.BuildProfileID, run.BuildProfileVersion, run.Execution, run.Status, string(run.Environment), run.CorrelationID, now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano))
		if err != nil {
			return store.EventInput{}, err
		}
		for index, command := range config.Commands {
			if _, err := tx.ExecContext(ctx, `INSERT INTO build_steps(build_run_id,ordinal,label,argv_json,status) VALUES(?,?,?,?,'queued')`, run.ID, index, command.Label, jsonString(command.Argv)); err != nil {
				return store.EventInput{}, err
			}
		}
		return store.EventInput{AggregateType: "build_run", AggregateID: run.ID, ProjectID: run.ProjectID, TaskID: run.TaskID, Type: "build.queued.v1", ActorType: "supervisor", ActorID: actor, Payload: run, CorrelationID: correlation}, nil
	})
	return run, err
}

func (o *Orchestrator) ExecuteBuildRun(ctx context.Context, runID, actor string) error {
	run, config, workspacePath, hostID, err := o.loadBuildExecution(ctx, runID)
	if err != nil {
		return err
	}
	if run.Status != "queued" {
		return fmt.Errorf("%w: build is not queued", ErrConflict)
	}
	if o.Artifacts == nil {
		return o.failBuild(ctx, run, "ARTIFACT_STORE_UNAVAILABLE", "artifact store is not configured", nil, "", actor)
	}
	if err := verifyBuildWorkspace(ctx, workspacePath, run.SourceCommit); err != nil {
		return o.failBuild(ctx, run, "BUILD_SOURCE_MISMATCH", err.Error(), nil, "", actor)
	}
	if err := o.transitionBuild(ctx, run, "running", "build.started.v1", nil, actor); err != nil {
		return err
	}
	timeout := time.Duration(config.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = 2 * time.Hour
	}
	buildCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	logFile, err := os.CreateTemp("", "forge-build-log-*")
	if err != nil {
		return o.failBuild(ctx, run, "BUILD_LOG_CREATE_FAILED", err.Error(), nil, "", actor)
	}
	logPath := logFile.Name()
	defer os.Remove(logPath)
	defer logFile.Close()
	for index, command := range config.Commands {
		if _, err := o.Store.DB().ExecContext(ctx, `UPDATE build_steps SET status='running',started_at=? WHERE build_run_id=? AND ordinal=? AND status='queued'`, nowString(), run.ID, index); err != nil {
			return o.failBuild(ctx, run, "BUILD_STEP_STATE_FAILED", err.Error(), nil, "", actor)
		}
		exitCode, runErr := executeBuildCommand(buildCtx, config, hostID, workspacePath, command, logFile)
		if err := o.finishBuildStep(ctx, run, index, command.Label, exitCode, runErr, actor); err != nil {
			return err
		}
		if runErr != nil {
			code := "BUILD_COMMAND_FAILED"
			if errors.Is(buildCtx.Err(), context.DeadlineExceeded) {
				code = "BUILD_TIMEOUT"
			}
			_ = logFile.Sync()
			logID, _ := o.ingestBuildArtifact(ctx, run, "build-log", "build_log", logPath, "verified", actor)
			return o.failBuild(ctx, run, code, runErr.Error(), &exitCode, logID, actor)
		}
	}
	if err := logFile.Sync(); err != nil {
		return o.failBuild(ctx, run, "BUILD_LOG_SYNC_FAILED", err.Error(), nil, "", actor)
	}
	if err := o.transitionBuild(ctx, run, "collecting", "build.collecting.v1", nil, actor); err != nil {
		return err
	}
	logID, err := o.ingestBuildArtifact(ctx, run, "build-log", "build_log", logPath, "verified", actor)
	if err != nil {
		return o.failBuild(ctx, run, "BUILD_LOG_INGEST_FAILED", err.Error(), nil, "", actor)
	}
	artifactIDs := make([]string, 0, len(config.ArtifactRules))
	for _, rule := range config.ArtifactRules {
		path, pathErr := safeBuildOutput(workspacePath, rule.Path)
		if pathErr != nil {
			if rule.Required {
				return o.failBuild(ctx, run, "BUILD_ARTIFACT_MISSING", rule.LogicalName+": "+pathErr.Error(), nil, logID, actor)
			}
			continue
		}
		id, ingestErr := o.ingestBuildArtifact(ctx, run, rule.LogicalName, rule.Kind, path, "candidate", actor)
		if ingestErr != nil {
			return o.failBuild(ctx, run, "BUILD_ARTIFACT_INGEST_FAILED", ingestErr.Error(), nil, logID, actor)
		}
		artifactIDs = append(artifactIDs, id)
	}
	exitCode := 0
	return o.completeBuild(ctx, run, logID, artifactIDs, &exitCode, actor)
}

func (o *Orchestrator) GetBuildRun(ctx context.Context, id string) (domain.BuildRun, error) {
	var run domain.BuildRun
	var environment, created, updated string
	var started, finished sql.NullString
	var exitCode sql.NullInt64
	err := o.Store.DB().QueryRowContext(ctx, `SELECT build_run_id,project_id,task_id,workspace_id,source_commit,build_profile_id,build_profile_version,execution,status,exit_code,COALESCE(log_artifact_id,''),environment_json,error_code,error_message,correlation_id,started_at,finished_at,created_at,updated_at FROM build_runs WHERE build_run_id=?`, id).Scan(&run.ID, &run.ProjectID, &run.TaskID, &run.WorkspaceID, &run.SourceCommit, &run.BuildProfileID, &run.BuildProfileVersion, &run.Execution, &run.Status, &exitCode, &run.LogArtifactID, &environment, &run.ErrorCode, &run.ErrorMessage, &run.CorrelationID, &started, &finished, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return run, ErrNotFound
	}
	if err != nil {
		return run, err
	}
	run.Environment = json.RawMessage(environment)
	if exitCode.Valid {
		value := int(exitCode.Int64)
		run.ExitCode = &value
	}
	run.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	run.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updated)
	if started.Valid {
		value, _ := time.Parse(time.RFC3339Nano, started.String)
		run.StartedAt = &value
	}
	if finished.Valid {
		value, _ := time.Parse(time.RFC3339Nano, finished.String)
		run.FinishedAt = &value
	}
	return run, nil
}

func (o *Orchestrator) loadBuildExecution(ctx context.Context, id string) (domain.BuildRun, domain.BuildProfileConfig, string, string, error) {
	run, err := o.GetBuildRun(ctx, id)
	if err != nil {
		return run, domain.BuildProfileConfig{}, "", "", err
	}
	var configJSON, path, hostID string
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT bpv.config_json,w.path,bpv.host_id FROM build_profile_versions bpv JOIN workspaces w ON w.workspace_id=? WHERE bpv.build_profile_id=? AND bpv.version=?`, run.WorkspaceID, run.BuildProfileID, run.BuildProfileVersion).Scan(&configJSON, &path, &hostID); err != nil {
		return run, domain.BuildProfileConfig{}, "", "", fmt.Errorf("%w: immutable build profile version unavailable", ErrConflict)
	}
	var config domain.BuildProfileConfig
	if err := json.Unmarshal([]byte(configJSON), &config); err != nil {
		return run, config, "", "", err
	}
	return run, config, path, hostID, nil
}

func verifyBuildWorkspace(ctx context.Context, path, commit string) error {
	head, err := exec.CommandContext(ctx, "git", "-C", path, "rev-parse", "HEAD").Output()
	if err != nil || strings.TrimSpace(string(head)) != commit {
		return fmt.Errorf("workspace HEAD does not match source_commit")
	}
	status, err := exec.CommandContext(ctx, "git", "-C", path, "status", "--porcelain").Output()
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(status)) != 0 {
		return fmt.Errorf("workspace has uncommitted changes")
	}
	return nil
}

func executeBuildCommand(ctx context.Context, config domain.BuildProfileConfig, hostID, localDir string, command domain.BuildCommand, output *os.File) (int, error) {
	var cmd *exec.Cmd
	if config.Execution == "ssh" {
		if !safeSSHHost(hostID) || config.WorkingDirectory == "" {
			return -1, fmt.Errorf("invalid ssh host or working_directory")
		}
		cmd = exec.CommandContext(ctx, "ssh", "--", hostID, "cd -- "+shellQuote(config.WorkingDirectory)+" && "+shellJoin(command.Argv))
	} else {
		cmd = exec.CommandContext(ctx, command.Argv[0], command.Argv[1:]...)
		cmd.Dir = localDir
	}
	keys := make([]string, 0, len(config.Environment))
	for key := range config.Environment {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	cmd.Env = os.Environ()
	for _, key := range keys {
		cmd.Env = append(cmd.Env, key+"="+config.Environment[key])
	}
	cmd.Stdout, cmd.Stderr = output, output
	err := cmd.Run()
	if err == nil {
		return 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), err
	}
	return -1, err
}

func (o *Orchestrator) finishBuildStep(ctx context.Context, run domain.BuildRun, ordinal int, label string, exitCode int, runErr error, actor string) error {
	status := "succeeded"
	if runErr != nil {
		status = "failed"
	}
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		if _, err := tx.ExecContext(ctx, `UPDATE build_steps SET status=?,exit_code=?,finished_at=? WHERE build_run_id=? AND ordinal=?`, status, exitCode, nowString(), run.ID, ordinal); err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "build_run", AggregateID: run.ID, ProjectID: run.ProjectID, TaskID: run.TaskID, Type: "build.command_finished.v1", ActorType: "system", ActorID: actor, Payload: map[string]any{"ordinal": ordinal, "label": label, "status": status, "exit_code": exitCode}, CorrelationID: run.CorrelationID}, nil
	})
	return err
}

func (o *Orchestrator) transitionBuild(ctx context.Context, run domain.BuildRun, status, eventType string, exitCode *int, actor string) error {
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		now := nowString()
		if status == "running" {
			_, err := tx.ExecContext(ctx, `UPDATE build_runs SET status=?,started_at=?,updated_at=? WHERE build_run_id=?`, status, now, now, run.ID)
			if err != nil {
				return store.EventInput{}, err
			}
		} else if _, err := tx.ExecContext(ctx, `UPDATE build_runs SET status=?,exit_code=?,updated_at=? WHERE build_run_id=?`, status, exitCode, now, run.ID); err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "build_run", AggregateID: run.ID, ProjectID: run.ProjectID, TaskID: run.TaskID, Type: eventType, ActorType: "system", ActorID: actor, Payload: map[string]any{"status": status}, CorrelationID: run.CorrelationID}, nil
	})
	return err
}

func (o *Orchestrator) ingestBuildArtifact(ctx context.Context, run domain.BuildRun, logicalName, kind, sourcePath, status, actor string) (string, error) {
	id := uuid.NewString()
	result, err := o.Artifacts.Ingest(ctx, run.ProjectID, id, sourcePath)
	if err != nil {
		return "", err
	}
	_, err = o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		_, err := tx.ExecContext(ctx, `INSERT INTO artifacts(artifact_id,project_id,task_id,type,path,sha256,size_bytes,source_commit,build_run_id,logical_name,build_profile_version,status,metadata_json,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, run.ProjectID, run.TaskID, kind, result.Path, result.SHA256, result.Size, run.SourceCommit, run.ID, logicalName, fmt.Sprintf("%d", run.BuildProfileVersion), status, `{}`, nowString())
		if err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "artifact", AggregateID: id, ProjectID: run.ProjectID, TaskID: run.TaskID, Type: "artifact.registered.v1", ActorType: "system", ActorID: actor, Payload: map[string]any{"artifact_id": id, "build_run_id": run.ID, "logical_name": logicalName, "kind": kind, "sha256": result.SHA256, "status": status}, CorrelationID: run.CorrelationID}, nil
	})
	return id, err
}

func (o *Orchestrator) completeBuild(ctx context.Context, run domain.BuildRun, logID string, artifacts []string, exitCode *int, actor string) error {
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		now := nowString()
		_, err := tx.ExecContext(ctx, `UPDATE build_runs SET status='succeeded',exit_code=?,log_artifact_id=?,finished_at=?,updated_at=? WHERE build_run_id=?`, exitCode, logID, now, now, run.ID)
		if err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "build_run", AggregateID: run.ID, ProjectID: run.ProjectID, TaskID: run.TaskID, Type: "build.succeeded.v1", ActorType: "system", ActorID: actor, Payload: map[string]any{"status": "succeeded", "log_artifact_id": logID, "artifact_ids": artifacts}, CorrelationID: run.CorrelationID}, nil
	})
	return err
}

func (o *Orchestrator) failBuild(ctx context.Context, run domain.BuildRun, code, message string, exitCode *int, logID, actor string) error {
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		now := nowString()
		_, err := tx.ExecContext(ctx, `UPDATE build_runs SET status='failed',exit_code=?,log_artifact_id=?,error_code=?,error_message=?,finished_at=?,updated_at=? WHERE build_run_id=?`, exitCode, nullableString(logID), code, message, now, now, run.ID)
		if err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "build_run", AggregateID: run.ID, ProjectID: run.ProjectID, TaskID: run.TaskID, Type: "build.failed.v1", ActorType: "system", ActorID: actor, Payload: map[string]any{"status": "failed", "error_code": code, "error_message": message, "log_artifact_id": logID}, CorrelationID: run.CorrelationID}, nil
	})
	if err != nil {
		return err
	}
	return fmt.Errorf("%s: %s", code, message)
}

func safeBuildOutput(root, relative string) (string, error) {
	if filepath.IsAbs(relative) || escapesPath(relative) {
		return "", fmt.Errorf("unsafe artifact path")
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	target, err := filepath.Abs(filepath.Join(rootAbs, relative))
	if err != nil || target == rootAbs || !strings.HasPrefix(target, rootAbs+string(filepath.Separator)) {
		return "", fmt.Errorf("artifact path escapes workspace")
	}
	info, err := os.Lstat(target)
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return "", fmt.Errorf("artifact must be a regular non-symlink file")
	}
	return target, nil
}

func escapesPath(path string) bool {
	clean := filepath.Clean(path)
	return clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator))
}

func safeSSHHost(host string) bool {
	if host == "" {
		return false
	}
	for _, ch := range host {
		if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || strings.ContainsRune("._@:-", ch)) {
			return false
		}
	}
	return true
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}
func shellJoin(argv []string) string {
	parts := make([]string, len(argv))
	for index, value := range argv {
		parts[index] = shellQuote(value)
	}
	return strings.Join(parts, " ")
}
