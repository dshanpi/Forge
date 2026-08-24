package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRunnerRegistrationBindsProjectBoardAndDetectsScopeChange(t *testing.T) {
	deviceID := float64(4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		var request struct {
			ID     int64  `json:"id"`
			Method string `json:"method"`
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatal(err)
		}
		if request.Method == "notifications/initialized" {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		var result any
		switch request.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2025-03-26", "serverInfo": map[string]string{"name": "LYNX", "version": "1"}}
		case "tools/list":
			names := []string{"lynx_workbench_status", "lynx_flash_capabilities", "lynx_scan_flash_devices", "lynx_start_flash", "lynx_workbench_task_status"}
			tools := make([]map[string]any, 0, len(names))
			for _, name := range names {
				tools = append(tools, map[string]any{"name": name, "inputSchema": map[string]string{"type": "object"}})
			}
			result = map[string]any{"tools": tools}
		case "tools/call":
			status, _ := json.Marshal(map[string]any{"online": true, "product": "LYNX", "gateway": "mcp", "transport": "streamable-http", "projectId": 22, "deviceId": deviceID, "mcpName": "board-4", "chipVendor": "Kendryte"})
			result = map[string]any{"content": []map[string]string{{"type": "text", "text": string(status)}}, "isError": false}
		default:
			t.Fatalf("unexpected method %s", request.Method)
		}
		if err := json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result}); err != nil {
			t.Fatal(err)
		}
	}))
	defer server.Close()

	o := testOrchestrator(t)
	seedProject(t, o, "alpha")
	ctx := context.Background()
	if err := o.SaveBoardInstance(ctx, BoardInstanceRequest{ID: "BOARD-1", BoardProfileID: "alpha-board", USBTopologyPath: "1-2", SerialNumber: "serial-1", AllowedProjectIDs: []string{"alpha"}}, "tester", ""); err != nil {
		t.Fatal(err)
	}
	channel, err := o.RegisterRunnerChannel(ctx, RegisterRunnerChannelRequest{RunnerID: "LYNX-LOCAL", Name: "K230 Runner", ProjectID: "alpha", BoardID: "BOARD-1", Domain: "linux", Endpoint: server.URL + "/mcp"}, "tester", "correlation")
	if err != nil {
		t.Fatal(err)
	}
	if channel.Status != "online" || channel.ScopeFingerprint == "" {
		t.Fatalf("channel=%+v", channel)
	}
	deviceID = 5
	checked, err := o.CheckRunnerChannel(ctx, channel.ID, "tester", "correlation")
	if err == nil || checked.Status != "scope_changed" {
		t.Fatalf("checked=%+v err=%v", checked, err)
	}
}
