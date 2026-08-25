package service

import (
	"context"
)

type AcceptanceGap struct {
	RequirementID string `json:"requirement_id"`
	Text          string `json:"text"`
	Reason        string `json:"reason"`
}

func (o *Orchestrator) AcceptanceGaps(ctx context.Context, projectID string, requirePassed bool) ([]AcceptanceGap, error) {
	statusClause := `t.status NOT IN ('cancelled','failed')`
	if requirePassed {
		statusClause = `t.status IN ('passed','completed')`
	}
	rows, err := o.Store.DB().QueryContext(ctx, `SELECT r.requirement_id,r.text FROM requirements r JOIN projects p ON p.requirement_baseline_id=r.baseline_id AND p.project_id=r.project_id WHERE r.project_id=? AND r.required=1 AND NOT EXISTS (SELECT 1 FROM requirement_traces rt JOIN tasks t ON t.task_id=rt.task_id WHERE rt.baseline_id=r.baseline_id AND rt.requirement_id=r.requirement_id AND rt.disposition<>'not_applicable' AND `+statusClause+`) ORDER BY r.requirement_id`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]AcceptanceGap, 0)
	for rows.Next() {
		var item AcceptanceGap
		if err := rows.Scan(&item.RequirementID, &item.Text); err != nil {
			return nil, err
		}
		if requirePassed {
			item.Reason = "no passed task traces this requirement"
		} else {
			item.Reason = "no active task traces this requirement"
		}
		items = append(items, item)
	}
	return items, rows.Err()
}
