package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dshanpi/Forge/internal/events"
	"github.com/dshanpi/Forge/internal/service"
	"github.com/dshanpi/Forge/internal/store"
	"github.com/dshanpi/Forge/internal/worker"
	"github.com/gorilla/websocket"
)

func testServer(t *testing.T, token string) *Server {
	t.Helper()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return New(service.New(db, events.NewHub(32), worker.NewRegistry(worker.NewSimulatedProvider("codex"))), token)
}

func TestAuthenticationAndLoopbackCORS(t *testing.T) {
	server := testServer(t, "test-token")
	request := httptest.NewRequest(http.MethodGet, "/api/v1/projects", nil)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("status=%d", response.Code)
	}
	request = httptest.NewRequest(http.MethodOptions, "/api/v1/projects", nil)
	request.Header.Set("Origin", "http://localhost:43128")
	response = httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusNoContent || response.Header().Get("Access-Control-Allow-Origin") == "" {
		t.Fatalf("preflight status=%d headers=%v", response.Code, response.Header())
	}
	request = httptest.NewRequest(http.MethodOptions, "/api/v1/projects", nil)
	request.Header.Set("Origin", "https://evil-localhost.com")
	response = httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("non-loopback origin was allowed")
	}
	request = httptest.NewRequest(http.MethodOptions, "/api/v1/projects", nil)
	request.Header.Set("Origin", "http://tauri.localhost")
	response = httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusNoContent || response.Header().Get("Access-Control-Allow-Origin") != "http://tauri.localhost" {
		t.Fatalf("Tauri desktop origin rejected: status=%d headers=%v", response.Code, response.Header())
	}
}

func TestTauriOriginCanOpenEventWebSocket(t *testing.T) {
	server := testServer(t, "test-token")
	httpServer := httptest.NewServer(server.Handler())
	defer httpServer.Close()

	wsURL := "ws" + strings.TrimPrefix(httpServer.URL, "http") + "/api/v1/ws?after=0"
	dialer := websocket.Dialer{Subprotocols: []string{"test-token"}}
	header := http.Header{"Origin": []string{"http://tauri.localhost"}}
	connection, response, err := dialer.Dial(wsURL, header)
	if err != nil {
		if response != nil {
			t.Fatalf("websocket handshake failed with status %d: %v", response.StatusCode, err)
		}
		t.Fatalf("websocket handshake failed: %v", err)
	}
	defer connection.Close()
	if got := connection.Subprotocol(); got != "test-token" {
		t.Fatalf("expected negotiated token subprotocol, got %q", got)
	}
}

func TestProjectLifecycleAPI(t *testing.T) {
	server := testServer(t, "")
	call := func(method, path string, body any) *httptest.ResponseRecorder {
		var data []byte
		if body != nil {
			data, _ = json.Marshal(body)
		}
		request := httptest.NewRequest(method, path, bytes.NewReader(data))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, request)
		return response
	}
	response := call(http.MethodPost, "/api/v1/projects", map[string]any{"project_id": "alpha", "name": "Alpha", "repository_url": "https://example.invalid/alpha.git", "default_branch": "main", "sdk_host_id": "sdk", "board_profile_id": "alpha-board", "docs_target": "docs"})
	if response.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", response.Code, response.Body.String())
	}
	response = call(http.MethodPost, "/api/v1/projects/alpha/requirements", map[string]any{"version": "v1", "content": "REQ-1", "acceptance_spec_id": "acceptance-v1"})
	if response.Code != http.StatusCreated {
		t.Fatalf("baseline status=%d body=%s", response.Code, response.Body.String())
	}
	var baseline map[string]any
	_ = json.Unmarshal(response.Body.Bytes(), &baseline)
	response = call(http.MethodPost, "/api/v1/projects/alpha/requirements/"+baseline["baseline_id"].(string)+"/confirm", map[string]any{})
	if response.Code != http.StatusOK {
		t.Fatalf("confirm status=%d body=%s", response.Code, response.Body.String())
	}
	response = call(http.MethodGet, "/api/v1/events?after=0", nil)
	if response.Code != http.StatusOK || !bytes.Contains(response.Body.Bytes(), []byte("requirement.baseline_confirmed")) {
		t.Fatalf("events status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestSupervisorPlanAPI(t *testing.T) {
	server := testServer(t, "")
	call := func(path string, body any) *httptest.ResponseRecorder {
		data, _ := json.Marshal(body)
		request := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(data))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, request)
		return response
	}
	response := call("/api/v1/projects", map[string]any{"project_id": "auto", "name": "Auto", "repository_url": "/tmp/auto", "board_profile_id": "auto-board"})
	if response.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", response.Code, response.Body.String())
	}
	response = call("/api/v1/supervisor/plan", map[string]any{"project_id": "auto", "provider": "codex", "requirement": "实现自动开发页面，必须生成任务 DAG，不得绕过审批。"})
	if response.Code != http.StatusOK {
		t.Fatalf("plan status=%d body=%s", response.Code, response.Body.String())
	}
	var plan service.SupervisorPlan
	if err := json.Unmarshal(response.Body.Bytes(), &plan); err != nil {
		t.Fatal(err)
	}
	if len(plan.Tasks) != 5 || len(plan.AcceptanceCriteria) == 0 {
		t.Fatalf("unexpected plan: %+v", plan)
	}
}

func TestStructuredSupervisorRunAPI(t *testing.T) {
	server := testServer(t, "")
	call := func(method, path string, body any) *httptest.ResponseRecorder {
		data, _ := json.Marshal(body)
		request := httptest.NewRequest(method, path, bytes.NewReader(data))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, request)
		return response
	}
	if response := call(http.MethodPost, "/api/v1/projects", map[string]any{"project_id": "structured", "name": "Structured", "repository_url": "/tmp/structured", "board_profile_id": "board"}); response.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", response.Code, response.Body.String())
	}
	response := call(http.MethodPost, "/api/v1/supervisor/runs", map[string]any{"project_id": "structured", "trigger_type": "user", "trigger_ref": "api-test"})
	if response.Code != http.StatusAccepted {
		t.Fatalf("run status=%d body=%s", response.Code, response.Body.String())
	}
	var run map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &run); err != nil {
		t.Fatal(err)
	}
	runID := run["supervisor_run_id"].(string)
	decision := map[string]any{"decision_version": "1.0", "summary": "wait for baseline", "observations": []any{}, "hypotheses": []any{}, "actions": []any{map[string]any{"action_id": "ACTION-ASK", "type": "ASK_USER", "project_id": "structured", "reason": "baseline is missing"}}, "completion_assessment": map[string]any{"can_deliver": false}, "confidence": 0.9}
	response = call(http.MethodPost, "/api/v1/supervisor/runs/"+runID+"/decisions", decision)
	if response.Code != http.StatusAccepted || !bytes.Contains(response.Body.Bytes(), []byte(`"status":"accepted"`)) {
		t.Fatalf("decision status=%d body=%s", response.Code, response.Body.String())
	}
	response = call(http.MethodGet, "/api/v1/supervisor/runs/"+runID, nil)
	if response.Code != http.StatusOK || !bytes.Contains(response.Body.Bytes(), []byte(`"status":"applied"`)) {
		t.Fatalf("get status=%d body=%s", response.Code, response.Body.String())
	}
}
