package validator

import (
	"context"
	"testing"
)

func TestInconclusiveIsNeverPass(t *testing.T) {
	results := (Engine{}).Run(context.Background(), []Rule{{ID: "BUILD-001", Type: "exit_code"}}, Facts{})
	if got := Aggregate(results); got != "inconclusive" {
		t.Fatalf("got %q", got)
	}
}
func TestUARTFailureWins(t *testing.T) {
	zero := 0
	results := (Engine{}).Run(context.Background(), []Rule{{ID: "BUILD", Type: "exit_code"}, {ID: "UART", Type: "uart_not_contains", Values: []string{"Kernel panic"}}}, Facts{BuildExitCode: &zero, UART: "boot\nKernel panic"})
	if got := Aggregate(results); got != "fail" {
		t.Fatalf("got %q", got)
	}
}
