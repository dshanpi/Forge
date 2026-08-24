package lynx

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/dshanpi/Forge/internal/mcpclient"
	"github.com/dshanpi/Forge/internal/store"
)

func TestMCPAdapterUsesRegisteredScopeAndPollsFlash(t *testing.T) {
	status := map[string]any{"online": true, "product": "LYNX", "gateway": "mcp", "transport": "streamable-http", "projectId": 22, "deviceId": 4, "mcpName": "K230", "chipVendor": "Kendryte", "flasherKind": "k230"}
	toolNames := []string{"lynx_workbench_status", "lynx_flash_capabilities", "lynx_scan_flash_devices", "lynx_start_flash", "lynx_workbench_task_status"}
	sort.Strings(toolNames)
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
		var result any
		switch request.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2025-03-26", "serverInfo": map[string]string{"name": "LYNX", "version": "1"}}
		case "tools/list":
			tools := make([]map[string]any, 0, len(toolNames))
			for _, name := range toolNames {
				tools = append(tools, map[string]any{"name": name, "inputSchema": map[string]string{"type": "object"}})
			}
			result = map[string]any{"tools": tools}
		case "tools/call":
			var text []byte
			switch request.Params.Name {
			case "lynx_workbench_status":
				text, _ = json.Marshal(status)
			case "lynx_start_flash":
				text = []byte(`{"taskId":"flash-1","state":"running","flasherKind":"k230"}`)
			case "lynx_workbench_task_status":
				text = []byte(`{"taskId":"flash-1","state":"success","exitCode":0}`)
			default:
				text = []byte(`{"available":true}`)
			}
			result = map[string]any{"content": []map[string]string{{"type": "text", "text": string(text)}}, "isError": false}
		default:
			t.Fatalf("unexpected method %s", request.Method)
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result}); err != nil {
			t.Fatal(err)
		}
	}))
	defer server.Close()

	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := db.DB().Exec(`INSERT INTO projects(project_id,name,status,repository_url,default_branch,sdk_host_id,board_profile_id,created_at,updated_at) VALUES('alpha','alpha','ready','repo','main','','profile',?,?)`, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.DB().Exec(`INSERT INTO board_instances(board_id,board_profile_id,usb_topology_path,serial_number,allowed_project_ids_json,created_at) VALUES('BOARD-1','profile','1-2','serial','["alpha"]',?)`, now); err != nil {
		t.Fatal(err)
	}
	scopeHash, err := mcpclient.ScopeFingerprint("linux", status)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.DB().Exec(`INSERT INTO runner_channels(channel_id,runner_id,name,project_id,board_id,domain,endpoint,status,scope_fingerprint,tool_manifest_hash,last_checked_at,created_at,updated_at) VALUES('channel','runner','runner','alpha','BOARD-1','linux',?,'online',?,?,?, ?, ?)`, server.URL+"/mcp", scopeHash, hashBytes([]byte(strings.Join(toolNames, "\n"))), now, now, now); err != nil {
		t.Fatal(err)
	}
	firmware := filepath.Join(t.TempDir(), "firmware.bin")
	if err := os.WriteFile(firmware, []byte("firmware"), 0o600); err != nil {
		t.Fatal(err)
	}
	adapter := &MCPAdapter{DB: db.DB(), PollInterval: time.Millisecond}
	result, err := adapter.StartFlash(context.Background(), FlashRequest{ProjectID: "alpha", BoardID: "BOARD-1", ArtifactPath: firmware})
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "success" || result.Tool != "k230" {
		t.Fatalf("result=%+v", result)
	}
}
