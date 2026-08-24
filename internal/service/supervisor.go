package service

import (
	"context"
	"database/sql"
	"fmt"
	"slices"

	"github.com/dshanpi/Forge/internal/domain"
	"github.com/dshanpi/Forge/internal/store"
)

var supervisorActions = []string{"create_task", "spawn_worker", "request_build", "acquire_board", "request_flash", "request_test", "run_validator", "create_docs_job", "create_delivery", "block"}
var supervisorTools = []string{"project.list", "project.get_state", "requirement.get_baseline", "requirement.create_change_request", "task.create", "task.update", "task.list", "worker.spawn", "worker.send_message", "worker.get_status", "worker.get_result", "worker.interrupt", "worker.continue", "worker.terminate", "workspace.create", "workspace.get_diff", "workspace.merge_request", "lynx.request_build", "lynx.acquire_board", "lynx.request_flash", "lynx.request_test", "lynx.release_board", "validator.run", "docs.create_job", "docs.get_result", "docs.request_preview", "docs.request_publish", "delivery.create", "delivery.submit_for_user_acceptance"}

func (o *Orchestrator) RecordSupervisorDecision(ctx context.Context, decision domain.SupervisorDecision, actor, correlation string) error {
	if decision.ID == "" || decision.ProjectID == "" || decision.Action == "" || decision.Reason == "" {
		return fmt.Errorf("%w: incomplete supervisor decision", ErrValidation)
	}
	if !slices.Contains(supervisorActions, decision.Action) {
		return fmt.Errorf("%w: supervisor action is not enumerated", ErrPolicyDenied)
	}
	for _, tool := range decision.AllowedTools {
		if !slices.Contains(supervisorTools, tool) {
			return fmt.Errorf("%w: supervisor tool %q is not available", ErrPolicyDenied, tool)
		}
	}
	if decision.Action == "spawn_worker" && (decision.TaskID == "" || decision.Provider == "" || decision.RoleProfile == "") {
		return fmt.Errorf("%w: spawn_worker requires task, provider and role profile", ErrValidation)
	}
	_, err := o.commit(ctx, func(tx *sql.Tx) (store.EventInput, error) {
		var projectCount int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM projects WHERE project_id=?`, decision.ProjectID).Scan(&projectCount); err != nil || projectCount != 1 {
			return store.EventInput{}, ErrNotFound
		}
		if decision.TaskID != "" {
			var taskProject string
			if err := tx.QueryRowContext(ctx, `SELECT project_id FROM tasks WHERE task_id=?`, decision.TaskID).Scan(&taskProject); err != nil {
				return store.EventInput{}, ErrNotFound
			}
			if taskProject != decision.ProjectID {
				return store.EventInput{}, fmt.Errorf("%w: supervisor decision crosses project boundary", ErrPolicyDenied)
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO supervisor_decisions(decision_id,project_id,task_id,action,provider,role_profile,reason,required_inputs_json,allowed_tools_json,completion_contract_json,status,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, decision.ID, decision.ProjectID, decision.TaskID, decision.Action, decision.Provider, decision.RoleProfile, decision.Reason, jsonString(decision.RequiredInputs), jsonString(decision.AllowedTools), string(decision.CompletionContract), "accepted", nowString()); err != nil {
			return store.EventInput{}, err
		}
		return store.EventInput{AggregateType: "supervisor_decision", AggregateID: decision.ID, ProjectID: decision.ProjectID, TaskID: decision.TaskID, Type: "supervisor.decision", ActorType: "supervisor", ActorID: actor, Payload: decision, CorrelationID: correlation}, nil
	})
	return err
}

func (o *Orchestrator) Overview(ctx context.Context) (map[string]any, error) {
	projects, err := o.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := o.Store.DB().QueryContext(ctx, `SELECT project_id,status,count(*) FROM tasks GROUP BY project_id,status`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := map[string]map[string]int{}
	for rows.Next() {
		var project, status string
		var count int
		if err := rows.Scan(&project, &status, &count); err != nil {
			return nil, err
		}
		if counts[project] == nil {
			counts[project] = map[string]int{}
		}
		counts[project][status] = count
	}
	var workers, leases, approvals int
	_ = o.Store.DB().QueryRowContext(ctx, `SELECT count(*) FROM worker_runs WHERE status IN ('starting','running','waiting_tool')`).Scan(&workers)
	_ = o.Store.DB().QueryRowContext(ctx, `SELECT count(*) FROM resource_leases WHERE status='active'`).Scan(&leases)
	_ = o.Store.DB().QueryRowContext(ctx, `SELECT count(*) FROM operations WHERE status='pending_approval'`).Scan(&approvals)
	return map[string]any{"projects": projects, "task_counts": counts, "running_workers": workers, "active_leases": leases, "pending_approvals": approvals, "worker_limits": o.Limits, "providers": o.Workers.List(ctx)}, rows.Err()
}
