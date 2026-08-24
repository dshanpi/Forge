package service

import (
	"context"
	"errors"
	"testing"
)

func TestSimulatedGateCanPassButIsNeverAuthoritative(t *testing.T) {
	o := testOrchestrator(t)
	seedProject(t, o, "alpha")
	gate, err := o.RecordGate(context.Background(), RecordGateRequest{ProjectID: "alpha", GateKey: "BUILD-001", GateType: "build", Status: "pass", Environment: "simulated", SourceType: "simulation", SourceID: "run-1", EvidenceRefs: []string{"simulated-build.log"}}, "tester", "correlation")
	if err != nil {
		t.Fatal(err)
	}
	if gate.Authoritative {
		t.Fatal("simulated gate became authoritative")
	}
	gates, err := o.ListGates(context.Background(), "alpha")
	if err != nil || len(gates) != 1 || gates[0].Environment != "simulated" {
		t.Fatalf("gates=%+v err=%v", gates, err)
	}
}

func TestRealPassRequiresPersistedProjectEvidence(t *testing.T) {
	o := testOrchestrator(t)
	seedProject(t, o, "alpha")
	_, err := o.RecordGate(context.Background(), RecordGateRequest{ProjectID: "alpha", GateKey: "HIL-001", GateType: "hardware", Status: "pass", Environment: "real", SourceType: "validator", SourceID: "run-1", EvidenceRefs: []string{"missing"}}, "tester", "")
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("expected evidence rejection, got %v", err)
	}
}
