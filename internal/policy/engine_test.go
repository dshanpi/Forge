package policy

import "testing"

func TestWorkerToolWhitelist(t *testing.T) {
	decision := (Engine{}).Evaluate(Request{ActorType: "worker", Tool: "lynx.flash.start", RiskLevel: "medium", AllowedTools: []string{"fs.read"}})
	if decision.Allowed || decision.RequiresApproval {
		t.Fatalf("unexpected decision: %+v", decision)
	}
}

func TestHighRiskRequiresApproval(t *testing.T) {
	engine := Engine{}
	if decision := engine.Evaluate(Request{ActorType: "user", RiskLevel: "high"}); !decision.RequiresApproval || decision.Allowed {
		t.Fatalf("unexpected decision: %+v", decision)
	}
	if decision := engine.Evaluate(Request{ActorType: "user", RiskLevel: "high", Approved: true}); !decision.Allowed {
		t.Fatalf("approval should allow action: %+v", decision)
	}
}
