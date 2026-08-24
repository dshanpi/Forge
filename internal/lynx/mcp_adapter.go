package lynx

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/dshanpi/Forge/internal/mcpclient"
)

// MCPAdapter keeps Supervisor and LYNX as independent processes. It uses only
// a board-scoped MCP endpoint explicitly started and registered by the user.
type MCPAdapter struct {
	DB           *sql.DB
	PollInterval time.Duration
}
type channel struct{ Endpoint, ScopeFingerprint, ToolManifestHash string }

func (a *MCPAdapter) resolve(ctx context.Context, projectID, boardID, domain string) (channel, error) {
	var c channel
	var status string
	err := a.DB.QueryRowContext(ctx, `SELECT endpoint,status,scope_fingerprint,tool_manifest_hash FROM runner_channels WHERE project_id=? AND board_id=? AND domain=?`, projectID, boardID, domain).Scan(&c.Endpoint, &status, &c.ScopeFingerprint, &c.ToolManifestHash)
	if err == sql.ErrNoRows {
		return c, errors.New("no external LYNX Runner channel is registered for this project and board")
	}
	if err != nil {
		return c, err
	}
	if status != "online" {
		return c, fmt.Errorf("LYNX Runner channel is %s", status)
	}
	return c, nil
}
func (a *MCPAdapter) connect(ctx context.Context, projectID, boardID string) (*mcpclient.Client, error) {
	binding, err := a.resolve(ctx, projectID, boardID, "linux")
	if err != nil {
		return nil, err
	}
	client := &mcpclient.Client{Endpoint: binding.Endpoint}
	if err := client.Connect(ctx); err != nil {
		return nil, err
	}
	tools, err := client.ListTools(ctx)
	if err != nil {
		client.Close(context.Background())
		return nil, err
	}
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		names = append(names, tool.Name)
	}
	sort.Strings(names)
	if hashBytes([]byte(strings.Join(names, "\n"))) != binding.ToolManifestHash {
		client.Close(context.Background())
		return nil, errors.New("LYNX Runner tool manifest changed; re-registration required")
	}
	result, err := client.CallTool(ctx, "lynx_workbench_status", map[string]any{})
	if err != nil {
		client.Close(context.Background())
		return nil, err
	}
	var scope map[string]any
	if err := mcpclient.TextJSON(result, &scope); err != nil {
		client.Close(context.Background())
		return nil, err
	}
	fingerprint, err := mcpclient.ScopeFingerprint("linux", scope)
	if err != nil {
		client.Close(context.Background())
		return nil, err
	}
	if fingerprint != binding.ScopeFingerprint {
		client.Close(context.Background())
		return nil, errors.New("LYNX Runner board scope changed; re-registration required")
	}
	return client, nil
}
func hashBytes(value []byte) string { sum := sha256.Sum256(value); return hex.EncodeToString(sum[:]) }

func (a *MCPAdapter) HardwareSafetyStatus(ctx context.Context, projectID, boardID string) (HardwareSafetyStatus, error) {
	client, err := a.connect(ctx, projectID, boardID)
	if err != nil {
		return HardwareSafetyStatus{}, err
	}
	defer client.Close(context.Background())
	return HardwareSafetyStatus{Busy: false, Activities: []string{"external LYNX MCP online; final hardware arbitration remains authoritative inside LYNX"}}, nil
}
func (a *MCPAdapter) StartBuild(context.Context, BuildRequest) (BuildResult, error) {
	return BuildResult{}, errors.New("build profiles execute in the independent Supervisor build runner, not through LYNX MCP")
}
func (a *MCPAdapter) StartFlash(ctx context.Context, req FlashRequest) (FlashResult, error) {
	info, err := os.Stat(req.ArtifactPath)
	if err != nil || !info.Mode().IsRegular() {
		return FlashResult{}, errors.New("firmware artifact is not a regular local file")
	}
	client, err := a.connect(ctx, req.ProjectID, req.BoardID)
	if err != nil {
		return FlashResult{}, err
	}
	defer client.Close(context.Background())
	if _, err := client.CallTool(ctx, "lynx_flash_capabilities", map[string]any{}); err != nil {
		return FlashResult{}, fmt.Errorf("read LYNX flash capabilities: %w", err)
	}
	if _, err := client.CallTool(ctx, "lynx_scan_flash_devices", map[string]any{}); err != nil {
		return FlashResult{}, fmt.Errorf("scan scoped LYNX flash target: %w", err)
	}
	start, err := client.CallTool(ctx, "lynx_start_flash", map[string]any{"firmwarePath": req.ArtifactPath, "confirmDestructive": true})
	if err != nil {
		return FlashResult{}, err
	}
	var started struct {
		TaskID      string `json:"taskId"`
		State       string `json:"state"`
		FlasherKind string `json:"flasherKind"`
	}
	if err := mcpclient.TextJSON(start, &started); err != nil {
		return FlashResult{}, err
	}
	if started.TaskID == "" || started.State != "running" {
		return FlashResult{}, errors.New("LYNX did not return a running flash task")
	}
	interval := a.PollInterval
	if interval <= 0 {
		interval = time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return FlashResult{Status: "inconclusive", Tool: started.FlasherKind, Details: json.RawMessage(`{"taskId":"` + started.TaskID + `"}`)}, ctx.Err()
		case <-ticker.C:
			result, err := client.CallTool(ctx, "lynx_workbench_task_status", map[string]any{"taskId": started.TaskID})
			if err != nil {
				return FlashResult{}, err
			}
			var status map[string]any
			if err := mcpclient.TextJSON(result, &status); err != nil {
				return FlashResult{}, err
			}
			state, _ := status["state"].(string)
			if state == "running" || state == "queued" {
				continue
			}
			details, _ := json.Marshal(status)
			exitCode := 0
			if value, ok := status["exitCode"].(float64); ok {
				exitCode = int(value)
			}
			if state != "success" {
				return FlashResult{Status: state, Tool: started.FlasherKind, ExitCode: exitCode, Details: details}, nil
			}
			return FlashResult{Status: "success", Tool: started.FlasherKind, ExitCode: exitCode, Details: details}, nil
		}
	}
}
func (a *MCPAdapter) PowerCycle(ctx context.Context, req PowerCycleRequest) (ActionResult, error) {
	client, err := a.connect(ctx, req.ProjectID, req.BoardID)
	if err != nil {
		return ActionResult{}, err
	}
	defer client.Close(context.Background())
	if _, err := client.CallTool(ctx, "lynx_power_capabilities", map[string]any{}); err != nil {
		return ActionResult{}, err
	}
	result, err := client.CallTool(ctx, "lynx_power_control", map[string]any{"action": "cycle"})
	if err != nil {
		return ActionResult{}, err
	}
	var state map[string]any
	if err := mcpclient.TextJSON(result, &state); err != nil {
		return ActionResult{}, err
	}
	if state["state"] != "on" {
		return ActionResult{Status: "failed"}, nil
	}
	return ActionResult{Status: "success"}, nil
}
func (a *MCPAdapter) CaptureSerial(context.Context, SerialCaptureRequest) (SerialCaptureResult, error) {
	return SerialCaptureResult{}, errors.New("serial capture requires a configured capture artifact sink and is not yet enabled")
}
