package mcpclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestClientNegotiatesSessionAndCallsTool(t *testing.T) {
	var initialized, deleted bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mcp" {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodDelete {
			deleted = true
			w.WriteHeader(http.StatusNoContent)
			return
		}
		var request struct {
			ID     int64           `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatal(err)
		}
		if request.Method == "notifications/initialized" {
			initialized = true
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if request.Method == "initialize" {
			w.Header().Set("Mcp-Session-Id", "test-session")
			writeRPC(t, w, request.ID, map[string]any{"protocolVersion": protocolVersion, "serverInfo": map[string]string{"name": "LYNX", "version": "1"}})
			return
		}
		if r.Header.Get("Mcp-Session-Id") != "test-session" {
			t.Error("session header missing")
		}
		switch request.Method {
		case "tools/list":
			writeRPC(t, w, request.ID, map[string]any{"tools": []map[string]any{{"name": "lynx_workbench_status", "description": "status", "inputSchema": map[string]any{"type": "object"}}}})
		case "tools/call":
			writeRPC(t, w, request.ID, map[string]any{"content": []map[string]string{{"type": "text", "text": `{"online":true}`}}, "isError": false})
		default:
			t.Fatalf("unexpected method %s", request.Method)
		}
	}))
	defer server.Close()

	client := &Client{Endpoint: server.URL + "/mcp"}
	if err := client.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	tools, err := client.ListTools(context.Background())
	if err != nil || len(tools) != 1 {
		t.Fatalf("tools=%v err=%v", tools, err)
	}
	result, err := client.CallTool(context.Background(), "lynx_workbench_status", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	var status map[string]any
	if err := TextJSON(result, &status); err != nil || status["online"] != true {
		t.Fatalf("status=%v err=%v", status, err)
	}
	if err := client.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !initialized || !deleted {
		t.Fatalf("initialized=%v deleted=%v", initialized, deleted)
	}
}

func TestScopeFingerprintIgnoresRuntimeVersionButDetectsBoardChange(t *testing.T) {
	base := map[string]any{"online": true, "product": "LYNX", "gateway": "mcp", "transport": "streamable-http", "appVersion": "1", "projectId": float64(2), "deviceId": float64(4), "mcpName": "board", "chipVendor": "Kendryte"}
	first, err := ScopeFingerprint("linux", base)
	if err != nil {
		t.Fatal(err)
	}
	base["appVersion"] = "2"
	second, _ := ScopeFingerprint("linux", base)
	if first != second {
		t.Fatal("application version changed stable scope")
	}
	base["deviceId"] = float64(5)
	third, _ := ScopeFingerprint("linux", base)
	if first == third {
		t.Fatal("device change was not detected")
	}
}

func TestRejectsNonLoopbackEndpoint(t *testing.T) {
	for _, endpoint := range []string{"http://192.0.2.1:1234/mcp", "https://127.0.0.1:1234/mcp", "http://127.0.0.1:1234/other", "http://127.0.0.1/mcp", "http://user@127.0.0.1:1234/mcp", "http://127.0.0.1:1234/mcp?target=other"} {
		if err := ValidateLoopbackEndpoint(endpoint); err == nil {
			t.Fatalf("accepted %s", endpoint)
		}
	}
}

func TestDecodesStreamableHTTPEvent(t *testing.T) {
	response := httptest.NewRecorder()
	response.Header().Set("Content-Type", "text/event-stream")
	_, _ = response.WriteString("event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":7,\"result\":{\"ok\":true}}\n\n")
	value, err := decodeResponse(response.Result())
	if err != nil || value.ID != 7 {
		t.Fatalf("value=%+v err=%v", value, err)
	}
}

func writeRPC(t *testing.T, w http.ResponseWriter, id int64, result any) {
	t.Helper()
	if err := json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": result}); err != nil {
		t.Fatal(err)
	}
}
