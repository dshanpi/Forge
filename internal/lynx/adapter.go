package lynx

import (
	"context"
	"encoding/json"
	"errors"
)

// Adapter is implemented by an external Runner client. Supervisor never embeds,
// starts, stops, or modifies LYNX and never exposes arbitrary command execution.
type Adapter interface {
	HardwareSafetyStatus(context.Context, string, string) (HardwareSafetyStatus, error)
	StartBuild(context.Context, BuildRequest) (BuildResult, error)
	StartFlash(context.Context, FlashRequest) (FlashResult, error)
	PowerCycle(context.Context, PowerCycleRequest) (ActionResult, error)
	CaptureSerial(context.Context, SerialCaptureRequest) (SerialCaptureResult, error)
}

type HardwareSafetyStatus struct {
	Busy       bool     `json:"busy"`
	Activities []string `json:"activities"`
}
type BuildRequest struct {
	CorrelationID  string `json:"correlation_id"`
	ProjectID      string `json:"project_id"`
	TaskID         string `json:"task_id"`
	BuildProfileID string `json:"build_profile_id"`
	WorkspacePath  string `json:"workspace_path"`
}
type BuildResult struct {
	Status        string   `json:"status"`
	ExitCode      int      `json:"exit_code"`
	ArtifactPaths []string `json:"artifact_paths"`
	RawLogPath    string   `json:"raw_log_path"`
}
type FlashRequest struct {
	CorrelationID  string `json:"correlation_id"`
	ProjectID      string `json:"project_id"`
	TaskID         string `json:"task_id"`
	BoardID        string `json:"board_id"`
	BoardProfileID string `json:"board_profile_id"`
	ArtifactID     string `json:"artifact_id"`
	ArtifactPath   string `json:"artifact_path"`
	FirmwareSHA256 string `json:"firmware_sha256"`
	SourceCommit   string `json:"source_commit"`
	LeaseID        string `json:"lease_id"`
	FencingToken   int64  `json:"fencing_token"`
}
type FlashResult struct {
	Status        string          `json:"status"`
	Tool          string          `json:"tool"`
	ExitCode      int             `json:"exit_code"`
	RawLogPath    string          `json:"raw_log_path"`
	Authoritative bool            `json:"authoritative"`
	Details       json.RawMessage `json:"details"`
}
type PowerCycleRequest struct {
	CorrelationID string `json:"correlation_id"`
	ProjectID     string `json:"project_id"`
	TaskID        string `json:"task_id"`
	BoardID       string `json:"board_id"`
	LeaseID       string `json:"lease_id"`
	FencingToken  int64  `json:"fencing_token"`
}
type ActionResult struct {
	Status        string `json:"status"`
	RawLogPath    string `json:"raw_log_path"`
	Authoritative bool   `json:"authoritative"`
}
type SerialCaptureRequest struct {
	CorrelationID  string `json:"correlation_id"`
	ProjectID      string `json:"project_id"`
	TaskID         string `json:"task_id"`
	BoardID        string `json:"board_id"`
	LeaseID        string `json:"lease_id"`
	FencingToken   int64  `json:"fencing_token"`
	TimeoutSeconds int    `json:"timeout_seconds"`
}
type SerialCaptureResult struct {
	Status        string `json:"status"`
	RawLogPath    string `json:"raw_log_path"`
	Bytes         int64  `json:"bytes"`
	Authoritative bool   `json:"authoritative"`
}

type UnavailableAdapter struct{}

func (UnavailableAdapter) HardwareSafetyStatus(context.Context, string, string) (HardwareSafetyStatus, error) {
	return HardwareSafetyStatus{}, errors.New("external LYNX Runner is not connected")
}
func (UnavailableAdapter) StartBuild(context.Context, BuildRequest) (BuildResult, error) {
	return BuildResult{}, errors.New("external LYNX Runner is not connected")
}
func (UnavailableAdapter) StartFlash(context.Context, FlashRequest) (FlashResult, error) {
	return FlashResult{}, errors.New("external LYNX Runner is not connected")
}
func (UnavailableAdapter) PowerCycle(context.Context, PowerCycleRequest) (ActionResult, error) {
	return ActionResult{}, errors.New("external LYNX Runner is not connected")
}
func (UnavailableAdapter) CaptureSerial(context.Context, SerialCaptureRequest) (SerialCaptureResult, error) {
	return SerialCaptureResult{}, errors.New("external LYNX Runner is not connected")
}
