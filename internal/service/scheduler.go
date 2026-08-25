package service

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"
)

type ScheduleCandidate struct {
	TaskID    string `json:"task_id"`
	ProjectID string `json:"project_id"`
	Priority  string `json:"priority"`
	Score     int    `json:"score"`
	Reason    string `json:"reason"`
}

type schedulerTask struct {
	id, projectID, priority, scopesJSON, providersJSON, created string
	maxAttempts, attempts                                       int
	scopes, providers                                           []string
}

func scopePrefix(value string) string {
	value = strings.TrimSpace(strings.ReplaceAll(value, "\\", "/"))
	value = strings.TrimSuffix(value, "/**")
	return strings.TrimSuffix(value, "/")
}

func writeScopesConflict(left, right []string) bool {
	if len(left) == 0 || len(right) == 0 {
		return true
	}
	for _, a := range left {
		for _, b := range right {
			a, b = scopePrefix(a), scopePrefix(b)
			if a == "" || b == "" || a == "**" || b == "**" || a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/") {
				return true
			}
		}
	}
	return false
}

func priorityWeight(priority string) int {
	switch priority {
	case "P0":
		return 1000
	case "P1":
		return 600
	case "P3":
		return 100
	default:
		return 300
	}
}

// ReadyCandidates applies hard eligibility, provider health, project quotas,
// path exclusion and persisted deficit fairness without starting side effects.
func (o *Orchestrator) ReadyCandidates(ctx context.Context, limit int) ([]ScheduleCandidate, error) {
	if limit <= 0 || limit > o.Limits.GlobalMaxRunning {
		limit = o.Limits.GlobalMaxRunning
	}
	rows, err := o.Store.DB().QueryContext(ctx, `SELECT t.task_id,t.project_id,t.priority,t.write_scope_json,t.allowed_providers_json,t.created_at,t.max_attempts,t.attempt_count FROM tasks t JOIN projects p ON p.project_id=t.project_id WHERE t.status='ready' AND p.status='active' AND t.baseline_id=p.requirement_baseline_id AND t.attempt_count<t.max_attempts`)
	if err != nil {
		return nil, err
	}
	var ready []schedulerTask
	for rows.Next() {
		var task schedulerTask
		if err := rows.Scan(&task.id, &task.projectID, &task.priority, &task.scopesJSON, &task.providersJSON, &task.created, &task.maxAttempts, &task.attempts); err != nil {
			rows.Close()
			return nil, err
		}
		_ = json.Unmarshal([]byte(task.scopesJSON), &task.scopes)
		_ = json.Unmarshal([]byte(task.providersJSON), &task.providers)
		ready = append(ready, task)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	providerHealth := o.Workers.List(ctx)
	activeScopes := map[string][][]string{}
	activeCounts := map[string]int{}
	activeRows, err := o.Store.DB().QueryContext(ctx, `SELECT project_id,write_scope_json FROM tasks WHERE status IN ('assigned','running')`)
	if err != nil {
		return nil, err
	}
	for activeRows.Next() {
		var projectID, raw string
		if err := activeRows.Scan(&projectID, &raw); err != nil {
			activeRows.Close()
			return nil, err
		}
		var scopes []string
		_ = json.Unmarshal([]byte(raw), &scopes)
		activeScopes[projectID] = append(activeScopes[projectID], scopes)
		activeCounts[projectID]++
	}
	if err := activeRows.Close(); err != nil {
		return nil, err
	}
	type scored struct {
		task  schedulerTask
		score int
	}
	var eligible []scored
	for _, task := range ready {
		if activeCounts[task.projectID] >= o.Limits.PerProjectMaxRunning {
			continue
		}
		providerAvailable := len(task.providers) == 0
		for _, provider := range task.providers {
			if health, ok := providerHealth[provider]; ok && health.Available {
				providerAvailable = true
			}
		}
		if !providerAvailable {
			continue
		}
		conflict := false
		for _, scopes := range activeScopes[task.projectID] {
			if writeScopesConflict(task.scopes, scopes) {
				conflict = true
				break
			}
		}
		if conflict {
			continue
		}
		created, _ := time.Parse(time.RFC3339Nano, task.created)
		aging := int(time.Since(created).Hours() * 5)
		if aging < 0 {
			aging = 0
		}
		if aging > 150 {
			aging = 150
		}
		var deficit int
		_ = o.Store.DB().QueryRowContext(ctx, `SELECT deficit FROM scheduler_project_state WHERE project_id=?`, task.projectID).Scan(&deficit)
		eligible = append(eligible, scored{task: task, score: priorityWeight(task.priority) + aging + deficit})
	}
	sort.SliceStable(eligible, func(i, j int) bool {
		if eligible[i].score == eligible[j].score {
			return eligible[i].task.id < eligible[j].task.id
		}
		return eligible[i].score > eligible[j].score
	})
	selected := make([]ScheduleCandidate, 0, min(limit, len(eligible)))
	selectedByProject := map[string]int{}
	for _, item := range eligible {
		if len(selected) >= limit || activeCounts[item.task.projectID]+selectedByProject[item.task.projectID] >= o.Limits.PerProjectMaxRunning {
			continue
		}
		selected = append(selected, ScheduleCandidate{TaskID: item.task.id, ProjectID: item.task.projectID, Priority: item.task.priority, Score: item.score, Reason: "ready, provider healthy, quota and write scope available"})
		selectedByProject[item.task.projectID]++
	}
	return selected, nil
}
