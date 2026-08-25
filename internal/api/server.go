package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/dshanpi/Forge/internal/domain"
	"github.com/dshanpi/Forge/internal/service"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

type Server struct {
	Orchestrator *service.Orchestrator
	Token        string
	upgrader     websocket.Upgrader
}

func New(orchestrator *service.Orchestrator, token string) *Server {
	protocols := []string(nil)
	if token != "" {
		protocols = []string{token}
	}
	return &Server{Orchestrator: orchestrator, Token: token, upgrader: websocket.Upgrader{CheckOrigin: func(r *http.Request) bool {
		return originAllowed(r)
	}, Subprotocols: protocols, Error: func(w http.ResponseWriter, r *http.Request, status int, reason error) {
		log.Printf("event websocket upgrade rejected: status=%d origin=%q host=%q reason=%v", status, r.Header.Get("Origin"), r.Host, reason)
		http.Error(w, http.StatusText(status), status)
	}}}
}

func originAllowed(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	parsed, err := url.Parse(origin)
	if err != nil {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	return host == "localhost" || host == "tauri.localhost" || host == "127.0.0.1" || host == "::1"
}

func (s *Server) Handler() http.Handler { return s.withMiddleware(http.HandlerFunc(s.route)) }

func (s *Server) withMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		correlation := r.Header.Get("X-Correlation-ID")
		if correlation == "" {
			correlation = uuid.NewString()
		}
		w.Header().Set("X-Correlation-ID", correlation)
		w.Header().Set("Cache-Control", "no-store")
		if originAllowed(r) && r.Header.Get("Origin") != "" {
			w.Header().Set("Access-Control-Allow-Origin", r.Header.Get("Origin"))
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Idempotency-Key, X-Actor-ID, X-Correlation-ID")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		ctx := context.WithValue(r.Context(), correlationKey{}, correlation)
		authorized := r.Header.Get("Authorization") == "Bearer "+s.Token
		if r.URL.Path == "/api/v1/ws" && s.Token != "" {
			for _, protocol := range websocket.Subprotocols(r) {
				if protocol == s.Token {
					authorized = true
					break
				}
			}
		}
		if r.URL.Path != "/healthz" && s.Token != "" && !authorized {
			writeError(w, ctx, http.StatusUnauthorized, errors.New("authentication required"))
			return
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

type correlationKey struct{}

func correlation(ctx context.Context) string {
	value, _ := ctx.Value(correlationKey{}).(string)
	return value
}
func actor(r *http.Request) string {
	if value := r.Header.Get("X-Actor-ID"); value != "" {
		return value
	}
	return "local-user"
}

func (s *Server) route(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1"), "/")
	parts := []string{}
	if path != "" {
		parts = strings.Split(path, "/")
	}
	if r.URL.Path == "/healthz" {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "time": time.Now().UTC()})
		return
	}
	if r.URL.Path == "/api/v1/ws" {
		s.eventsWebSocket(w, r)
		return
	}
	switch {
	case len(parts) == 1 && parts[0] == "projects" && r.Method == http.MethodPost:
		s.createProject(w, r)
	case len(parts) == 1 && parts[0] == "projects" && r.Method == http.MethodGet:
		s.listProjects(w, r)
	case len(parts) == 2 && parts[0] == "supervisor" && parts[1] == "overview" && r.Method == http.MethodGet:
		s.supervisorOverview(w, r)
	case len(parts) == 2 && parts[0] == "supervisor" && parts[1] == "decisions" && r.Method == http.MethodPost:
		s.recordSupervisorDecision(w, r)
	case len(parts) == 2 && parts[0] == "supervisor" && parts[1] == "runs" && r.Method == http.MethodPost:
		s.startSupervisorRun(w, r)
	case len(parts) == 3 && parts[0] == "supervisor" && parts[1] == "runs" && r.Method == http.MethodGet:
		s.getSupervisorRun(w, r, parts[2])
	case len(parts) == 4 && parts[0] == "supervisor" && parts[1] == "runs" && parts[3] == "decisions" && r.Method == http.MethodPost:
		s.applySupervisorDecision(w, r, parts[2])
	case len(parts) == 2 && parts[0] == "supervisor" && parts[1] == "plan" && r.Method == http.MethodPost:
		s.planRequirement(w, r)
	case len(parts) == 2 && parts[0] == "supervisor" && parts[1] == "execute" && r.Method == http.MethodPost:
		s.executeRequirement(w, r)
	case len(parts) == 2 && parts[0] == "scheduler" && parts[1] == "ready" && r.Method == http.MethodGet:
		s.readyCandidates(w, r)
	case len(parts) == 2 && parts[0] == "projects" && r.Method == http.MethodGet:
		s.getProject(w, r, parts[1])
	case len(parts) == 3 && parts[0] == "projects" && parts[2] == "acceptance-gaps" && r.Method == http.MethodGet:
		s.acceptanceGaps(w, r, parts[1])
	case len(parts) == 3 && parts[0] == "projects" && parts[2] == "change-requests" && r.Method == http.MethodPost:
		s.createChangeRequest(w, r, parts[1])
	case len(parts) == 3 && parts[0] == "change-requests" && parts[2] == "analyze" && r.Method == http.MethodPost:
		s.analyzeChangeRequest(w, r, parts[1])
	case len(parts) == 3 && parts[0] == "change-requests" && parts[2] == "approve" && r.Method == http.MethodPost:
		s.approveChangeRequest(w, r, parts[1])
	case len(parts) == 3 && parts[0] == "projects" && parts[2] == "status" && r.Method == http.MethodPost:
		s.transitionProject(w, r, parts[1])
	case len(parts) == 3 && parts[0] == "projects" && parts[2] == "requirements" && r.Method == http.MethodPost:
		s.createBaseline(w, r, parts[1])
	case len(parts) == 5 && parts[0] == "projects" && parts[2] == "requirements" && parts[4] == "confirm" && r.Method == http.MethodPost:
		s.confirmBaseline(w, r, parts[1], parts[3])
	case len(parts) == 1 && parts[0] == "tasks" && r.Method == http.MethodPost:
		s.createTask(w, r)
	case len(parts) == 1 && parts[0] == "tasks" && r.Method == http.MethodGet:
		s.listTasks(w, r)
	case len(parts) == 3 && parts[0] == "tasks" && parts[2] == "status" && r.Method == http.MethodPost:
		s.transitionTask(w, r, parts[1])
	case len(parts) == 1 && parts[0] == "workspaces" && r.Method == http.MethodPost:
		s.createManagedWorkspace(w, r)
	case len(parts) == 1 && parts[0] == "providers" && r.Method == http.MethodGet:
		writeJSON(w, http.StatusOK, s.Orchestrator.Workers.List(r.Context()))
	case len(parts) == 1 && parts[0] == "workers" && r.Method == http.MethodPost:
		s.spawnWorker(w, r)
	case len(parts) == 2 && parts[0] == "builds" && parts[1] == "profiles" && r.Method == http.MethodPost:
		s.saveBuildProfile(w, r)
	case len(parts) == 2 && parts[0] == "builds" && parts[1] == "runs" && r.Method == http.MethodPost:
		s.createBuildRun(w, r)
	case len(parts) == 3 && parts[0] == "builds" && parts[1] == "runs" && r.Method == http.MethodGet:
		s.getBuildRun(w, r, parts[2])
	case len(parts) == 2 && parts[0] == "builds" && parts[1] == "runs" && r.Method == http.MethodGet:
		s.listBuildRuns(w, r)
	case len(parts) == 1 && parts[0] == "operations" && r.Method == http.MethodGet:
		s.listOperations(w, r)
	case len(parts) == 1 && parts[0] == "workers" && r.Method == http.MethodGet:
		s.listWorkflowRows(w, r, "worker_runs")
	case len(parts) == 2 && parts[0] == "docs" && parts[1] == "jobs" && r.Method == http.MethodGet:
		s.listWorkflowRows(w, r, "doc_jobs")
	case len(parts) == 1 && parts[0] == "deliveries" && r.Method == http.MethodGet:
		s.listWorkflowRows(w, r, "deliveries")
	case len(parts) == 3 && parts[0] == "workers" && parts[2] == "refresh" && r.Method == http.MethodPost:
		s.refreshWorker(w, r, parts[1])
	case len(parts) == 3 && parts[0] == "workers" && parts[2] == "control" && r.Method == http.MethodPost:
		s.controlWorker(w, r, parts[1])
	case len(parts) == 2 && parts[0] == "context-manifests" && r.Method == http.MethodGet:
		s.getContextManifest(w, r, parts[1])
	case len(parts) == 1 && parts[0] == "leases" && r.Method == http.MethodPost:
		s.acquireLease(w, r)
	case len(parts) == 1 && parts[0] == "runners" && r.Method == http.MethodPost:
		s.registerRunner(w, r)
	case len(parts) == 1 && parts[0] == "runners" && r.Method == http.MethodGet:
		s.listRunners(w, r)
	case len(parts) == 3 && parts[0] == "runners" && parts[2] == "check" && r.Method == http.MethodPost:
		s.checkRunner(w, r, parts[1])
	case len(parts) == 2 && parts[0] == "leases" && r.Method == http.MethodDelete:
		s.releaseLease(w, r, parts[1])
	case len(parts) == 3 && parts[0] == "leases" && parts[2] == "heartbeat" && r.Method == http.MethodPost:
		s.renewLease(w, r, parts[1])
	case len(parts) == 1 && parts[0] == "operations" && r.Method == http.MethodPost:
		s.createOperation(w, r)
	case len(parts) == 3 && parts[0] == "operations" && parts[2] == "approve" && r.Method == http.MethodPost:
		s.approveOperation(w, r, parts[1])
	case len(parts) == 3 && parts[0] == "operations" && parts[2] == "execute" && r.Method == http.MethodPost:
		s.executeOperation(w, r, parts[1])
	case len(parts) == 1 && parts[0] == "hardware-test-plans" && r.Method == http.MethodPost:
		s.createHardwareTestPlan(w, r)
	case len(parts) == 1 && parts[0] == "hardware-test-plans" && r.Method == http.MethodGet:
		s.listWorkflowRows(w, r, "hardware_test_plans")
	case len(parts) == 2 && parts[0] == "hardware-test-plans" && r.Method == http.MethodGet:
		s.getHardwareTestPlan(w, r, parts[1])
	case len(parts) == 3 && parts[0] == "hardware-test-plans" && parts[2] == "advance" && r.Method == http.MethodPost:
		s.advanceHardwareTestPlan(w, r, parts[1])
	case len(parts) == 2 && parts[0] == "validators" && parts[1] == "runs" && r.Method == http.MethodPost:
		s.runValidator(w, r)
	case len(parts) == 2 && parts[0] == "boards" && parts[1] == "profiles" && r.Method == http.MethodPost:
		s.saveBoardProfile(w, r)
	case len(parts) == 1 && parts[0] == "boards" && r.Method == http.MethodPost:
		s.saveBoard(w, r)
	case len(parts) == 2 && parts[0] == "docs" && parts[1] == "jobs" && r.Method == http.MethodPost:
		s.createDocJob(w, r)
	case len(parts) == 4 && parts[0] == "docs" && parts[1] == "jobs" && parts[3] == "status" && r.Method == http.MethodPost:
		s.updateDocJob(w, r, parts[2])
	case len(parts) == 4 && parts[0] == "docs" && parts[1] == "versions" && parts[3] == "publish" && r.Method == http.MethodPost:
		s.requestDocPublication(w, r, parts[2])
	case len(parts) == 3 && parts[0] == "publications" && parts[2] == "reconcile-simulated" && r.Method == http.MethodPost:
		s.reconcileSimulatedPublication(w, r, parts[1])
	case len(parts) == 3 && parts[0] == "publications" && parts[2] == "rollback" && r.Method == http.MethodPost:
		s.requestPublicationRollback(w, r, parts[1])
	case len(parts) == 3 && parts[0] == "publications" && parts[2] == "reconcile-rollback-simulated" && r.Method == http.MethodPost:
		s.reconcileSimulatedRollback(w, r, parts[1])
	case len(parts) == 3 && parts[0] == "projects" && parts[2] == "docs-stale" && r.Method == http.MethodPost:
		s.markDocsStale(w, r, parts[1])
	case len(parts) == 1 && parts[0] == "deliveries" && r.Method == http.MethodPost:
		s.createDelivery(w, r)
	case len(parts) == 3 && parts[0] == "deliveries" && parts[2] == "decision" && r.Method == http.MethodPost:
		s.decideDelivery(w, r, parts[1])
	case len(parts) == 1 && parts[0] == "evidence" && r.Method == http.MethodPost:
		s.recordEvidence(w, r)
	case len(parts) == 3 && parts[0] == "artifacts" && parts[2] == "verify" && r.Method == http.MethodPost:
		s.verifyArtifact(w, r, parts[1])
	case len(parts) == 1 && parts[0] == "gates" && r.Method == http.MethodPost:
		s.recordGate(w, r)
	case len(parts) == 1 && parts[0] == "gates" && r.Method == http.MethodGet:
		s.listGates(w, r)
	case len(parts) == 1 && parts[0] == "events" && r.Method == http.MethodGet:
		s.listEvents(w, r)
	default:
		writeError(w, r.Context(), http.StatusNotFound, service.ErrNotFound)
	}
}

func decode(r *http.Request, dst any) error {
	decoder := json.NewDecoder(io.LimitReader(r.Body, 2<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return fmt.Errorf("invalid JSON request: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return fmt.Errorf("invalid JSON request: multiple values")
	}
	return nil
}
func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
func writeError(w http.ResponseWriter, ctx context.Context, status int, err error) {
	switch {
	case errors.Is(err, service.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, service.ErrConflict):
		status = http.StatusConflict
	case errors.Is(err, service.ErrPolicyDenied):
		status = http.StatusForbidden
	case errors.Is(err, service.ErrValidation):
		status = http.StatusUnprocessableEntity
	}
	writeJSON(w, status, map[string]any{"error": map[string]any{"message": err.Error(), "correlation_id": correlation(ctx)}})
}
func decodeOrError(w http.ResponseWriter, r *http.Request, dst any) bool {
	if err := decode(r, dst); err != nil {
		writeError(w, r.Context(), http.StatusBadRequest, err)
		return false
	}
	return true
}

func (s *Server) createProject(w http.ResponseWriter, r *http.Request) {
	var req service.CreateProjectRequest
	if !decodeOrError(w, r, &req) {
		return
	}
	result, err := s.Orchestrator.CreateProject(r.Context(), req, actor(r), correlation(r.Context()))
	if err != nil {
		writeError(w, r.Context(), http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusCreated, result)
}
func (s *Server) listProjects(w http.ResponseWriter, r *http.Request) {
	result, err := s.Orchestrator.ListProjects(r.Context())
	if err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": result})
}
func (s *Server) supervisorOverview(w http.ResponseWriter, r *http.Request) {
	result, err := s.Orchestrator.Overview(r.Context())
	if err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, 200, result)
}
func (s *Server) recordSupervisorDecision(w http.ResponseWriter, r *http.Request) {
	var decision domain.SupervisorDecision
	if !decodeOrError(w, r, &decision) {
		return
	}
	if err := s.Orchestrator.RecordSupervisorDecision(r.Context(), decision, "configured-supervisor", correlation(r.Context())); err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, 202, map[string]string{"decision_id": decision.ID, "status": "accepted"})
}
func (s *Server) startSupervisorRun(w http.ResponseWriter, r *http.Request) {
	var request service.StartSupervisorRunRequest
	if !decodeOrError(w, r, &request) {
		return
	}
	run, err := s.Orchestrator.StartSupervisorRun(r.Context(), request, actor(r), correlation(r.Context()))
	if err != nil {
		writeError(w, r.Context(), http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusAccepted, run)
}
func (s *Server) getSupervisorRun(w http.ResponseWriter, r *http.Request, id string) {
	run, results, err := s.Orchestrator.GetSupervisorRun(r.Context(), id)
	if err != nil {
		writeError(w, r.Context(), http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"run": run, "action_results": results})
}
func (s *Server) applySupervisorDecision(w http.ResponseWriter, r *http.Request, id string) {
	var decision domain.StructuredSupervisorDecision
	if !decodeOrError(w, r, &decision) {
		return
	}
	results, err := s.Orchestrator.ApplySupervisorDecision(r.Context(), id, decision, "configured-supervisor", correlation(r.Context()))
	if err != nil {
		writeError(w, r.Context(), http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"supervisor_run_id": id, "status": "applied", "action_results": results})
}
func (s *Server) saveBuildProfile(w http.ResponseWriter, r *http.Request) {
	var request service.SaveBuildProfileRequest
	if !decodeOrError(w, r, &request) {
		return
	}
	profile, err := s.Orchestrator.SaveBuildProfile(r.Context(), request, actor(r), correlation(r.Context()))
	if err != nil {
		writeError(w, r.Context(), http.StatusUnprocessableEntity, err)
		return
	}
	writeJSON(w, http.StatusCreated, profile)
}
func (s *Server) createBuildRun(w http.ResponseWriter, r *http.Request) {
	var request service.CreateBuildRunRequest
	if !decodeOrError(w, r, &request) {
		return
	}
	run, err := s.Orchestrator.CreateBuildRun(r.Context(), request, actor(r), correlation(r.Context()))
	if err != nil {
		writeError(w, r.Context(), http.StatusUnprocessableEntity, err)
		return
	}
	go func() { _ = s.Orchestrator.ExecuteBuildRun(context.Background(), run.ID, "build-executor") }()
	writeJSON(w, http.StatusAccepted, run)
}
func (s *Server) getBuildRun(w http.ResponseWriter, r *http.Request, id string) {
	run, err := s.Orchestrator.GetBuildRun(r.Context(), id)
	if err != nil {
		writeError(w, r.Context(), http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, run)
}
func (s *Server) listBuildRuns(w http.ResponseWriter, r *http.Request) {
	items, err := s.Orchestrator.ListBuildRuns(r.Context(), r.URL.Query().Get("project_id"))
	if err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}
func (s *Server) listOperations(w http.ResponseWriter, r *http.Request) {
	items, err := s.Orchestrator.ListOperations(r.Context(), r.URL.Query().Get("project_id"))
	if err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}
func (s *Server) listWorkflowRows(w http.ResponseWriter, r *http.Request, table string) {
	items, err := s.Orchestrator.ListWorkflowRows(r.Context(), table, r.URL.Query().Get("project_id"))
	if err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}
func (s *Server) requestDocPublication(w http.ResponseWriter, r *http.Request, versionID string) {
	var request service.RequestPublicationRequest
	if !decodeOrError(w, r, &request) {
		return
	}
	request.DocVersionID = versionID
	publicationID, operationID, err := s.Orchestrator.RequestDocPublication(r.Context(), request, actor(r), correlation(r.Context()))
	if err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"publication_id": publicationID, "operation_id": operationID, "status": "pending_approval"})
}
func (s *Server) reconcileSimulatedPublication(w http.ResponseWriter, r *http.Request, id string) {
	var body struct {
		ObservedDigest string `json:"observed_digest"`
		PublicURL      string `json:"public_url"`
	}
	if !decodeOrError(w, r, &body) {
		return
	}
	if err := s.Orchestrator.ReconcileSimulatedPublication(r.Context(), id, body.ObservedDigest, body.PublicURL, "simulated-docs-adapter", correlation(r.Context())); err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"publication_id": id, "status": "published", "authoritative": false})
}
func (s *Server) markDocsStale(w http.ResponseWriter, r *http.Request, projectID string) {
	var body struct {
		DependencyRef string `json:"dependency_ref"`
	}
	if !decodeOrError(w, r, &body) {
		return
	}
	count, err := s.Orchestrator.MarkDocumentationStale(r.Context(), projectID, body.DependencyRef, actor(r), correlation(r.Context()))
	if err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"affected": count})
}
func (s *Server) requestPublicationRollback(w http.ResponseWriter, r *http.Request, id string) {
	operationID, err := s.Orchestrator.RequestPublicationRollback(r.Context(), id, actor(r), correlation(r.Context()))
	if err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"publication_id": id, "operation_id": operationID, "status": "pending_approval"})
}
func (s *Server) reconcileSimulatedRollback(w http.ResponseWriter, r *http.Request, id string) {
	if err := s.Orchestrator.ReconcileSimulatedRollback(r.Context(), id, "simulated-docs-adapter", correlation(r.Context())); err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"publication_id": id, "status": "rolled_back", "authoritative": false})
}
func (s *Server) planRequirement(w http.ResponseWriter, r *http.Request) {
	var req service.SupervisorPlanRequest
	if !decodeOrError(w, r, &req) {
		return
	}
	result, err := s.Orchestrator.PlanRequirement(r.Context(), req)
	if err != nil {
		writeError(w, r.Context(), http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}
func (s *Server) executeRequirement(w http.ResponseWriter, r *http.Request) {
	var req service.SupervisorPlanRequest
	if !decodeOrError(w, r, &req) {
		return
	}
	result, err := s.Orchestrator.ExecuteRequirement(r.Context(), req, actor(r), correlation(r.Context()))
	if err != nil {
		writeError(w, r.Context(), http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusCreated, result)
}
func (s *Server) readyCandidates(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	items, err := s.Orchestrator.ReadyCandidates(r.Context(), limit)
	if err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}
func (s *Server) getProject(w http.ResponseWriter, r *http.Request, id string) {
	result, err := s.Orchestrator.GetProject(r.Context(), id)
	if err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, 200, result)
}
func (s *Server) acceptanceGaps(w http.ResponseWriter, r *http.Request, id string) {
	items, err := s.Orchestrator.AcceptanceGaps(r.Context(), id, r.URL.Query().Get("passed") == "true")
	if err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}
func (s *Server) createChangeRequest(w http.ResponseWriter, r *http.Request, projectID string) {
	var request service.CreateChangeRequestRequest
	if !decodeOrError(w, r, &request) {
		return
	}
	request.ProjectID = projectID
	id, err := s.Orchestrator.CreateChangeRequest(r.Context(), request, actor(r), correlation(r.Context()))
	if err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"change_request_id": id, "status": "draft"})
}
func (s *Server) analyzeChangeRequest(w http.ResponseWriter, r *http.Request, id string) {
	impact, err := s.Orchestrator.AnalyzeChangeRequest(r.Context(), id, "configured-supervisor", correlation(r.Context()))
	if err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"change_request_id": id, "status": "awaiting_approval", "impact_snapshot": impact})
}
func (s *Server) approveChangeRequest(w http.ResponseWriter, r *http.Request, id string) {
	baselineID, err := s.Orchestrator.ApproveChangeRequest(r.Context(), id, actor(r), correlation(r.Context()))
	if err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"change_request_id": id, "status": "implemented", "resulting_baseline_id": baselineID})
}
func (s *Server) transitionProject(w http.ResponseWriter, r *http.Request, id string) {
	var body struct {
		Status domain.ProjectStatus `json:"status"`
	}
	if !decodeOrError(w, r, &body) {
		return
	}
	if err := s.Orchestrator.TransitionProject(r.Context(), id, body.Status, "user", actor(r), correlation(r.Context())); err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, 200, map[string]any{"project_id": id, "status": body.Status})
}
func (s *Server) createBaseline(w http.ResponseWriter, r *http.Request, project string) {
	var req service.CreateBaselineRequest
	if !decodeOrError(w, r, &req) {
		return
	}
	result, err := s.Orchestrator.CreateBaseline(r.Context(), project, req, actor(r), correlation(r.Context()))
	if err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, 201, result)
}
func (s *Server) confirmBaseline(w http.ResponseWriter, r *http.Request, project, baseline string) {
	if err := s.Orchestrator.ConfirmBaseline(r.Context(), project, baseline, actor(r), correlation(r.Context())); err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, 200, map[string]string{"status": "confirmed"})
}
func (s *Server) createTask(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ProjectID string `json:"project_id"`
		service.CreateTaskRequest
	}
	if !decodeOrError(w, r, &body) {
		return
	}
	result, err := s.Orchestrator.CreateTask(r.Context(), body.ProjectID, body.CreateTaskRequest, actor(r), correlation(r.Context()))
	if err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, 201, result)
}
func (s *Server) listTasks(w http.ResponseWriter, r *http.Request) {
	result, err := s.Orchestrator.ListTasks(r.Context(), r.URL.Query().Get("project_id"))
	if err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": result})
}
func (s *Server) transitionTask(w http.ResponseWriter, r *http.Request, id string) {
	var body struct {
		Status domain.TaskStatus `json:"status"`
	}
	if !decodeOrError(w, r, &body) {
		return
	}
	if err := s.Orchestrator.TransitionTask(r.Context(), id, body.Status, "user", actor(r), correlation(r.Context())); err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, 200, map[string]any{"task_id": id, "status": body.Status})
}
func (s *Server) createManagedWorkspace(w http.ResponseWriter, r *http.Request) {
	var req service.CreateManagedWorkspaceRequest
	if !decodeOrError(w, r, &req) {
		return
	}
	result, err := s.Orchestrator.CreateManagedWorkspace(r.Context(), req, actor(r), correlation(r.Context()))
	if err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, 201, result)
}
func (s *Server) spawnWorker(w http.ResponseWriter, r *http.Request) {
	var req service.SpawnWorkerRequest
	if !decodeOrError(w, r, &req) {
		return
	}
	result, err := s.Orchestrator.SpawnWorker(r.Context(), req, actor(r), correlation(r.Context()))
	if err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, 202, result)
}
func (s *Server) refreshWorker(w http.ResponseWriter, r *http.Request, id string) {
	status, err := s.Orchestrator.RefreshWorker(r.Context(), id, correlation(r.Context()))
	if err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, 200, map[string]any{"worker_run_id": id, "status": status})
}
func (s *Server) controlWorker(w http.ResponseWriter, r *http.Request, id string) {
	var body struct {
		Action  string `json:"action"`
		Message string `json:"message"`
	}
	if !decodeOrError(w, r, &body) {
		return
	}
	if err := s.Orchestrator.ControlWorker(r.Context(), id, body.Action, body.Message, correlation(r.Context())); err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, 200, map[string]string{"status": "accepted"})
}
func (s *Server) getContextManifest(w http.ResponseWriter, r *http.Request, id string) {
	result, err := s.Orchestrator.GetContextManifest(r.Context(), id)
	if err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}
func (s *Server) acquireLease(w http.ResponseWriter, r *http.Request) {
	var req service.AcquireLeaseRequest
	if !decodeOrError(w, r, &req) {
		return
	}
	result, err := s.Orchestrator.AcquireLease(r.Context(), req, actor(r), correlation(r.Context()))
	if err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, 201, result)
}
func (s *Server) releaseLease(w http.ResponseWriter, r *http.Request, id string) {
	if err := s.Orchestrator.ReleaseLease(r.Context(), id, actor(r), correlation(r.Context())); err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
func (s *Server) renewLease(w http.ResponseWriter, r *http.Request, id string) {
	var req service.RenewLeaseRequest
	if !decodeOrError(w, r, &req) {
		return
	}
	result, err := s.Orchestrator.RenewLease(r.Context(), id, req, actor(r), correlation(r.Context()))
	if err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}
func (s *Server) registerRunner(w http.ResponseWriter, r *http.Request) {
	var req service.RegisterRunnerChannelRequest
	if !decodeOrError(w, r, &req) {
		return
	}
	result, err := s.Orchestrator.RegisterRunnerChannel(r.Context(), req, actor(r), correlation(r.Context()))
	if err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, http.StatusCreated, result)
}
func (s *Server) listRunners(w http.ResponseWriter, r *http.Request) {
	result, err := s.Orchestrator.ListRunnerChannels(r.Context())
	if err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": result})
}
func (s *Server) checkRunner(w http.ResponseWriter, r *http.Request, id string) {
	result, err := s.Orchestrator.CheckRunnerChannel(r.Context(), id, actor(r), correlation(r.Context()))
	if err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, 200, result)
}
func (s *Server) createOperation(w http.ResponseWriter, r *http.Request) {
	var req service.CreateOperationRequest
	if !decodeOrError(w, r, &req) {
		return
	}
	req.IdempotencyKey = r.Header.Get("Idempotency-Key")
	result, err := s.Orchestrator.CreateOperation(r.Context(), req, actor(r), correlation(r.Context()))
	if err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, 202, result)
}
func (s *Server) approveOperation(w http.ResponseWriter, r *http.Request, id string) {
	var body struct {
		Reason string `json:"reason"`
	}
	if !decodeOrError(w, r, &body) {
		return
	}
	approval, err := s.Orchestrator.ApproveOperation(r.Context(), id, actor(r), body.Reason, correlation(r.Context()))
	if err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, 200, map[string]string{"approval_id": approval, "status": "approved"})
}
func (s *Server) executeOperation(w http.ResponseWriter, r *http.Request, id string) {
	result, err := s.Orchestrator.ExecuteHardwareOperation(r.Context(), id, actor(r))
	if err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, 200, result)
}
func (s *Server) createHardwareTestPlan(w http.ResponseWriter, r *http.Request) {
	var req service.CreateHardwareTestPlanRequest
	if !decodeOrError(w, r, &req) {
		return
	}
	id, err := s.Orchestrator.CreateHardwareTestPlan(r.Context(), req, actor(r), correlation(r.Context()))
	if err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"hardware_test_plan_id": id, "status": "queued"})
}
func (s *Server) getHardwareTestPlan(w http.ResponseWriter, r *http.Request, id string) {
	result, err := s.Orchestrator.GetHardwareTestPlan(r.Context(), id)
	if err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}
func (s *Server) advanceHardwareTestPlan(w http.ResponseWriter, r *http.Request, id string) {
	result, err := s.Orchestrator.AdvanceHardwareTestPlan(r.Context(), id, actor(r))
	if err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}
func (s *Server) runValidator(w http.ResponseWriter, r *http.Request) {
	var req service.RunValidatorRequest
	if !decodeOrError(w, r, &req) {
		return
	}
	id, results, status, err := s.Orchestrator.RunValidator(r.Context(), req, actor(r), correlation(r.Context()))
	if err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, 200, map[string]any{"validator_run_id": id, "status": status, "results": results})
}
func (s *Server) verifyArtifact(w http.ResponseWriter, r *http.Request, id string) {
	if err := s.Orchestrator.VerifyArtifact(r.Context(), id, actor(r), correlation(r.Context())); err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"artifact_id": id, "status": "verified"})
}
func (s *Server) listEvents(w http.ResponseWriter, r *http.Request) {
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	result, err := s.Orchestrator.Store.ListEvents(r.Context(), after, r.URL.Query().Get("project_id"), limit)
	if err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": result})
}
func (s *Server) saveBoardProfile(w http.ResponseWriter, r *http.Request) {
	var req service.BoardProfileRequest
	if !decodeOrError(w, r, &req) {
		return
	}
	if err := s.Orchestrator.SaveBoardProfile(r.Context(), req, actor(r), correlation(r.Context())); err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, 200, map[string]string{"status": "saved"})
}
func (s *Server) saveBoard(w http.ResponseWriter, r *http.Request) {
	var req service.BoardInstanceRequest
	if !decodeOrError(w, r, &req) {
		return
	}
	if err := s.Orchestrator.SaveBoardInstance(r.Context(), req, actor(r), correlation(r.Context())); err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, 200, map[string]string{"status": "saved"})
}
func (s *Server) createDocJob(w http.ResponseWriter, r *http.Request) {
	var req service.DocJobRequest
	if !decodeOrError(w, r, &req) {
		return
	}
	id, err := s.Orchestrator.CreateDocJob(r.Context(), req, actor(r), correlation(r.Context()))
	if err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, 201, map[string]string{"doc_job_id": id, "status": "collecting"})
}
func (s *Server) updateDocJob(w http.ResponseWriter, r *http.Request, id string) {
	var body struct {
		Status string          `json:"status"`
		Result json.RawMessage `json:"result"`
	}
	if !decodeOrError(w, r, &body) {
		return
	}
	if err := s.Orchestrator.UpdateDocJob(r.Context(), id, body.Status, body.Result, actor(r), correlation(r.Context())); err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, 200, map[string]string{"doc_job_id": id, "status": body.Status})
}
func (s *Server) createDelivery(w http.ResponseWriter, r *http.Request) {
	var req service.CreateDeliveryRequest
	if !decodeOrError(w, r, &req) {
		return
	}
	id, manifest, err := s.Orchestrator.CreateDelivery(r.Context(), req, actor(r), correlation(r.Context()))
	if err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, 201, map[string]any{"delivery_id": id, "manifest": manifest, "status": "awaiting_user_acceptance"})
}
func (s *Server) decideDelivery(w http.ResponseWriter, r *http.Request, id string) {
	var body struct {
		Decision string `json:"decision"`
		Reason   string `json:"reason"`
	}
	if !decodeOrError(w, r, &body) {
		return
	}
	if err := s.Orchestrator.DecideDelivery(r.Context(), id, body.Decision, actor(r), body.Reason, correlation(r.Context())); err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, 200, map[string]string{"delivery_id": id, "decision": body.Decision})
}
func (s *Server) recordEvidence(w http.ResponseWriter, r *http.Request) {
	var req service.RecordEvidenceRequest
	if !decodeOrError(w, r, &req) {
		return
	}
	id, err := s.Orchestrator.RecordEvidence(r.Context(), req, actor(r), correlation(r.Context()))
	if err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, 201, map[string]string{"evidence_id": id})
}

func (s *Server) recordGate(w http.ResponseWriter, r *http.Request) {
	var req service.RecordGateRequest
	if !decodeOrError(w, r, &req) {
		return
	}
	gate, err := s.Orchestrator.RecordGate(r.Context(), req, actor(r), correlation(r.Context()))
	if err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, http.StatusCreated, gate)
}

func (s *Server) listGates(w http.ResponseWriter, r *http.Request) {
	gates, err := s.Orchestrator.ListGates(r.Context(), r.URL.Query().Get("project_id"))
	if err != nil {
		writeError(w, r.Context(), 500, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": gates})
}

func (s *Server) eventsWebSocket(w http.ResponseWriter, r *http.Request) {
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	project := r.URL.Query().Get("project_id")
	history, err := s.Orchestrator.Store.ListEvents(r.Context(), after, project, 1000)
	if err != nil {
		_ = conn.WriteJSON(map[string]string{"error": err.Error()})
		return
	}
	for _, event := range history {
		if err := conn.WriteJSON(event); err != nil {
			return
		}
	}
	ch, unsubscribe := s.Orchestrator.Hub.Subscribe()
	defer unsubscribe()
	for {
		select {
		case <-r.Context().Done():
			return
		case event, ok := <-ch:
			if !ok {
				return
			}
			if project != "" && event.ProjectID != project {
				continue
			}
			_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if err := conn.WriteJSON(event); err != nil {
				return
			}
		}
	}
}
