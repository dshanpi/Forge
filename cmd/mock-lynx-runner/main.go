// Command mock-lynx-runner is a deterministic development fixture. It never
// touches hardware and must never be used as real acceptance evidence.
package main

import (
	"encoding/json"
	"log"
	"net/http"
)

type request struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id"`
	Method  string `json:"method"`
	Params  struct {
		Name string `json:"name"`
	} `json:"params"`
}

func main() {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { write(w, 0, map[string]any{"status": "simulated"}) })
	mux.HandleFunc("/mcp", handleMCP)
	log.Println("SIMULATION ONLY: mock LYNX Runner on http://127.0.0.1:43129/mcp")
	log.Fatal(http.ListenAndServe("127.0.0.1:43129", mux))
}

func handleMCP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodDelete {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var req request
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if req.Method == "notifications/initialized" {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	var result any
	switch req.Method {
	case "initialize":
		w.Header().Set("Mcp-Session-Id", "simulation-session")
		result = map[string]any{"protocolVersion": "2025-03-26", "serverInfo": map[string]string{"name": "LYNX-SIMULATION", "version": "0.1"}}
	case "tools/list":
		names := []string{"lynx_workbench_status", "lynx_flash_capabilities", "lynx_scan_flash_devices", "lynx_start_flash", "lynx_workbench_task_status"}
		tools := make([]map[string]any, 0, len(names))
		for _, name := range names {
			tools = append(tools, map[string]any{"name": name, "description": "SIMULATION ONLY", "inputSchema": map[string]string{"type": "object"}})
		}
		result = map[string]any{"tools": tools}
	case "tools/call":
		var payload any
		switch req.Params.Name {
		case "lynx_workbench_status":
			payload = map[string]any{"online": true, "product": "LYNX", "gateway": "mcp", "transport": "streamable-http", "projectId": 1001, "projectName": "SIMULATION", "mcpName": "SIMULATION-BOARD", "deviceId": 1, "chipVendor": "SIMULATED", "flasherKind": "simulated", "usbBinding": "simulation-only"}
		case "lynx_start_flash":
			payload = map[string]any{"taskId": "sim-flash-1", "state": "running", "flasherKind": "simulated"}
		case "lynx_workbench_task_status":
			payload = map[string]any{"taskId": "sim-flash-1", "state": "success", "exitCode": 0, "simulation": true}
		default:
			payload = map[string]any{"available": true, "simulation": true}
		}
		text, _ := json.Marshal(payload)
		result = map[string]any{"content": []map[string]string{{"type": "text", "text": string(text)}}, "isError": false}
	default:
		w.WriteHeader(http.StatusNotFound)
		return
	}
	write(w, req.ID, result)
}

func write(w http.ResponseWriter, id int64, result any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}
