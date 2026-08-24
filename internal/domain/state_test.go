package domain

import "testing"

func TestTaskTransitionsRejectSkippingValidation(t *testing.T) {
	if err := ValidateTaskTransition(TaskRunning, TaskCompleted); err == nil {
		t.Fatal("running task must not skip result and validation states")
	}
	if err := ValidateTaskTransition(TaskValidating, TaskPassed); err != nil {
		t.Fatalf("expected validating -> passed: %v", err)
	}
}

func TestProjectTransitionsRequireAcceptance(t *testing.T) {
	if err := ValidateProjectTransition(ProjectDeliveryReady, ProjectAccepted); err == nil {
		t.Fatal("delivery must enter awaiting_user_acceptance before accepted")
	}
}
