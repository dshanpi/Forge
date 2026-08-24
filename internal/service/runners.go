package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/dshanpi/Forge/internal/mcpclient"
	"github.com/dshanpi/Forge/internal/store"
	"github.com/google/uuid"
)

type RegisterRunnerChannelRequest struct {
	ID        string `json:"channel_id"`
	RunnerID  string `json:"runner_id"`
	Name      string `json:"name"`
	ProjectID string `json:"project_id"`
	BoardID   string `json:"board_id"`
	Domain    string `json:"domain"`
	Endpoint  string `json:"endpoint"`
}
type RunnerChannel struct {
	ID               string `json:"channel_id"`
	RunnerID         string `json:"runner_id"`
	Name             string `json:"name"`
	ProjectID        string `json:"project_id"`
	BoardID          string `json:"board_id"`
	Domain           string `json:"domain"`
	Endpoint         string `json:"endpoint"`
	Status           string `json:"status"`
	ScopeFingerprint string `json:"scope_fingerprint"`
	ToolManifestHash string `json:"tool_manifest_hash"`
	LastError        string `json:"last_error"`
	LastCheckedAt    string `json:"last_checked_at"`
}

func (o *Orchestrator) RegisterRunnerChannel(ctx context.Context, req RegisterRunnerChannelRequest, actor, correlation string) (RunnerChannel, error) {
	if req.RunnerID == "" || req.Name == "" || req.ProjectID == "" || req.BoardID == "" {
		return RunnerChannel{}, fmt.Errorf("%w: incomplete runner channel binding", ErrValidation)
	}
	if req.Domain != "linux" && req.Domain != "mcu" {
		return RunnerChannel{}, fmt.Errorf("%w: runner domain must be linux or mcu", ErrValidation)
	}
	if err := mcpclient.ValidateLoopbackEndpoint(req.Endpoint); err != nil {
		return RunnerChannel{}, fmt.Errorf("%w: %v", ErrValidation, err)
	}
	var allowedJSON string
	if err := o.Store.DB().QueryRowContext(ctx, `SELECT allowed_project_ids_json FROM board_instances WHERE board_id=?`, req.BoardID).Scan(&allowedJSON); err != nil {
		return RunnerChannel{}, fmt.Errorf("%w: board must be registered first", ErrNotFound)
	}
	var allowed []string
	_ = json.Unmarshal([]byte(allowedJSON), &allowed)
	if !slices.Contains(allowed, req.ProjectID) {
		return RunnerChannel{}, fmt.Errorf("%w: board does not allow project", ErrPolicyDenied)
	}
	var existingID string
	err := o.Store.DB().QueryRowContext(ctx, `SELECT channel_id FROM runner_channels WHERE project_id=? AND board_id=? AND domain=?`, req.ProjectID, req.BoardID, req.Domain).Scan(&existingID)
	if err != nil && err != sql.ErrNoRows {
		return RunnerChannel{}, err
	}
	if existingID != "" {
		if req.ID != "" && req.ID != existingID {
			return RunnerChannel{}, fmt.Errorf("%w: runner binding already exists; re-register using channel_id %s", ErrConflict, existingID)
		}
		req.ID = existingID
	} else if req.ID == "" {
		req.ID = "RUNNER-CHANNEL-" + uuid.NewString()
	}
	scopeHash, toolsHash, err := inspectRunner(ctx, req.Endpoint, req.Domain)
	if err != nil {
		return RunnerChannel{}, err
	}
	now := nowString()
	channel := RunnerChannel{ID: req.ID, RunnerID: req.RunnerID, Name: req.Name, ProjectID: req.ProjectID, BoardID: req.BoardID, Domain: req.Domain, Endpoint: req.Endpoint, Status: "online", ScopeFingerprint: scopeHash, ToolManifestHash: toolsHash, LastCheckedAt: now}
	_, err = o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		if _, err := tx.ExecContext(ctx, `INSERT INTO runner_channels(channel_id,runner_id,name,project_id,board_id,domain,endpoint,status,scope_fingerprint,tool_manifest_hash,last_error,last_checked_at,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(channel_id) DO UPDATE SET runner_id=excluded.runner_id,name=excluded.name,endpoint=excluded.endpoint,status=excluded.status,scope_fingerprint=excluded.scope_fingerprint,tool_manifest_hash=excluded.tool_manifest_hash,last_error='',last_checked_at=excluded.last_checked_at,updated_at=excluded.updated_at`, channel.ID, channel.RunnerID, channel.Name, channel.ProjectID, channel.BoardID, channel.Domain, channel.Endpoint, channel.Status, channel.ScopeFingerprint, channel.ToolManifestHash, "", now, now, now); err != nil {
			return store.EventInput{}, err
		}
		eventType := "runner.registered"
		if existingID != "" {
			eventType = "runner.reregistered"
		}
		return store.EventInput{AggregateType: "runner_channel", AggregateID: channel.ID, ProjectID: channel.ProjectID, Type: eventType, ActorType: "user", ActorID: actor, Payload: channel, CorrelationID: correlation}, nil
	})
	return channel, err
}

func inspectRunner(ctx context.Context, endpoint, domain string) (string, string, error) {
	client := &mcpclient.Client{Endpoint: endpoint}
	if err := client.Connect(ctx); err != nil {
		return "", "", fmt.Errorf("connect external LYNX Runner: %w", err)
	}
	defer client.Close(context.Background())
	tools, err := client.ListTools(ctx)
	if err != nil {
		return "", "", err
	}
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		names = append(names, tool.Name)
	}
	sort.Strings(names)
	required := []string{"lynx_workbench_status", "lynx_flash_capabilities", "lynx_scan_flash_devices", "lynx_start_flash", "lynx_workbench_task_status"}
	statusTool := "lynx_workbench_status"
	if domain == "mcu" {
		required = []string{"lynx_mcu_capabilities", "lynx_mcu_board_info"}
		statusTool = "lynx_mcu_capabilities"
		for _, name := range names {
			if !strings.HasPrefix(name, "lynx_mcu_") {
				return "", "", fmt.Errorf("%w: MCU runner exposes non-MCU tool %s", ErrPolicyDenied, name)
			}
		}
	} else {
		for _, name := range names {
			if strings.HasPrefix(name, "lynx_mcu_") {
				return "", "", fmt.Errorf("%w: Linux runner exposes MCU tool %s", ErrPolicyDenied, name)
			}
		}
	}
	for _, name := range required {
		if !slices.Contains(names, name) {
			return "", "", fmt.Errorf("%w: LYNX Runner is missing required tool %s", ErrValidation, name)
		}
	}
	result, err := client.CallTool(ctx, statusTool, map[string]any{})
	if err != nil {
		return "", "", err
	}
	var scope map[string]any
	if err := mcpclient.TextJSON(result, &scope); err != nil {
		return "", "", err
	}
	scopeHash, err := mcpclient.ScopeFingerprint(domain, scope)
	if err != nil {
		return "", "", fmt.Errorf("%w: %v", ErrValidation, err)
	}
	return scopeHash, digest([]byte(strings.Join(names, "\n"))), nil
}
func digest(value []byte) string { sum := sha256.Sum256(value); return hex.EncodeToString(sum[:]) }

func (o *Orchestrator) CheckRunnerChannel(ctx context.Context, id, actor, correlation string) (RunnerChannel, error) {
	channel, err := o.getRunnerChannel(ctx, id)
	if err != nil {
		return channel, err
	}
	scope, tools, checkErr := inspectRunner(ctx, channel.Endpoint, channel.Domain)
	status := "online"
	lastError := ""
	if checkErr != nil {
		status = "offline"
		lastError = checkErr.Error()
	} else if scope != channel.ScopeFingerprint || tools != channel.ToolManifestHash {
		status = "scope_changed"
		lastError = "LYNX channel scope or tool manifest changed; explicit re-registration is required"
	}
	_, persistErr := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		if _, err := tx.ExecContext(ctx, `UPDATE runner_channels SET status=?,last_error=?,last_checked_at=?,updated_at=? WHERE channel_id=?`, status, lastError, nowString(), nowString(), id); err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "runner_channel", AggregateID: id, ProjectID: channel.ProjectID, Type: "runner.checked", ActorType: "orchestrator", ActorID: actor, Payload: map[string]string{"status": status, "error": lastError}, CorrelationID: correlation}, nil
	})
	if persistErr != nil {
		return channel, persistErr
	}
	channel.Status = status
	channel.LastError = lastError
	channel.LastCheckedAt = nowString()
	if checkErr != nil {
		return channel, checkErr
	}
	if status != "online" {
		return channel, fmt.Errorf("%w: %s", ErrPolicyDenied, lastError)
	}
	return channel, nil
}
func (o *Orchestrator) getRunnerChannel(ctx context.Context, id string) (RunnerChannel, error) {
	var c RunnerChannel
	err := o.Store.DB().QueryRowContext(ctx, `SELECT channel_id,runner_id,name,project_id,board_id,domain,endpoint,status,scope_fingerprint,tool_manifest_hash,last_error,last_checked_at FROM runner_channels WHERE channel_id=?`, id).Scan(&c.ID, &c.RunnerID, &c.Name, &c.ProjectID, &c.BoardID, &c.Domain, &c.Endpoint, &c.Status, &c.ScopeFingerprint, &c.ToolManifestHash, &c.LastError, &c.LastCheckedAt)
	if err == sql.ErrNoRows {
		return c, ErrNotFound
	}
	return c, err
}
func (o *Orchestrator) ListRunnerChannels(ctx context.Context) ([]RunnerChannel, error) {
	rows, err := o.Store.DB().QueryContext(ctx, `SELECT channel_id,runner_id,name,project_id,board_id,domain,endpoint,status,scope_fingerprint,tool_manifest_hash,last_error,last_checked_at FROM runner_channels ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]RunnerChannel, 0)
	for rows.Next() {
		var c RunnerChannel
		if err := rows.Scan(&c.ID, &c.RunnerID, &c.Name, &c.ProjectID, &c.BoardID, &c.Domain, &c.Endpoint, &c.Status, &c.ScopeFingerprint, &c.ToolManifestHash, &c.LastError, &c.LastCheckedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
