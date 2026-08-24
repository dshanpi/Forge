package policy

import (
	"fmt"
	"slices"
)

type Request struct {
	ActorType    string
	ActorID      string
	ProjectID    string
	TaskID       string
	Tool         string
	RiskLevel    string
	AllowedTools []string
	Approved     bool
}

type Decision struct {
	Allowed          bool   `json:"allowed"`
	RequiresApproval bool   `json:"requires_approval"`
	Reason           string `json:"reason"`
}

type Engine struct {
	CriticalEnabled bool
}

func (e Engine) Evaluate(req Request) Decision {
	if req.ActorType == "worker" && !slices.Contains(req.AllowedTools, req.Tool) {
		return Decision{Reason: "tool is not present in worker allowed_tools"}
	}
	switch req.RiskLevel {
	case "low", "medium":
		return Decision{Allowed: true, Reason: "risk is permitted by confirmed baseline policy"}
	case "high":
		if !req.Approved {
			return Decision{RequiresApproval: true, Reason: "high-risk action requires explicit approval"}
		}
		return Decision{Allowed: true, Reason: "matching approval is present"}
	case "critical":
		if !e.CriticalEnabled {
			return Decision{Reason: "critical actions are disabled"}
		}
		if !req.Approved {
			return Decision{RequiresApproval: true, Reason: "critical action requires second confirmation"}
		}
		return Decision{Allowed: true, Reason: "critical action was explicitly enabled and approved"}
	default:
		return Decision{Reason: fmt.Sprintf("unknown risk level %q", req.RiskLevel)}
	}
}
