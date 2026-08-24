package validator

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/dshanpi/Forge/internal/domain"
)

type Rule struct {
	ID       string          `json:"id"`
	Type     string          `json:"type"`
	Expected json.RawMessage `json:"expected,omitempty"`
	Value    string          `json:"value,omitempty"`
	Values   []string        `json:"values,omitempty"`
}

type Facts struct {
	BuildExitCode *int              `json:"build_exit_code,omitempty"`
	FlashResult   string            `json:"flash_result,omitempty"`
	UART          string            `json:"uart,omitempty"`
	TestCases     map[string]string `json:"test_cases,omitempty"`
	Documents     map[string]bool   `json:"documents,omitempty"`
}

type Engine struct{}

func (Engine) Run(_ context.Context, rules []Rule, facts Facts) []domain.ValidatorResult {
	results := make([]domain.ValidatorResult, 0, len(rules))
	for _, rule := range rules {
		result := domain.ValidatorResult{RuleID: rule.ID, Status: "inconclusive"}
		switch rule.Type {
		case "exit_code":
			if facts.BuildExitCode == nil {
				result.Message = "build exit code evidence is missing"
			} else if *facts.BuildExitCode == 0 {
				result.Status = "pass"
				result.Message = "build exited with code 0"
			} else {
				result.Status = "fail"
				result.Message = fmt.Sprintf("build exited with code %d", *facts.BuildExitCode)
			}
		case "flash_result":
			if facts.FlashResult == "" {
				result.Message = "flash evidence is missing"
			} else if facts.FlashResult == "success" {
				result.Status = "pass"
				result.Message = "flash result is success"
			} else {
				result.Status = "fail"
				result.Message = "flash result is " + facts.FlashResult
			}
		case "uart_contains":
			if facts.UART == "" {
				result.Message = "UART evidence is missing"
			} else if strings.Contains(facts.UART, rule.Value) {
				result.Status = "pass"
				result.Message = "required UART text found"
			} else {
				result.Status = "fail"
				result.Message = "required UART text not found"
			}
		case "uart_not_contains":
			if facts.UART == "" {
				result.Message = "UART evidence is missing"
				break
			}
			result.Status = "pass"
			result.Message = "forbidden UART patterns absent"
			for _, value := range rule.Values {
				if strings.Contains(facts.UART, value) {
					result.Status = "fail"
					result.Message = "forbidden UART pattern found: " + value
					break
				}
			}
		case "test_case":
			status, ok := facts.TestCases[rule.Value]
			if !ok {
				result.Message = "test case evidence is missing"
			} else if status == "pass" {
				result.Status = "pass"
				result.Message = "test case passed"
			} else {
				result.Status = "fail"
				result.Message = "test case status is " + status
			}
		case "documentation_required":
			result.Status = "pass"
			result.Message = "all required documents are present"
			for _, name := range rule.Values {
				if !facts.Documents[name] {
					result.Status = "fail"
					result.Message = "required document is missing: " + name
					break
				}
			}
		default:
			result.Status = "blocked"
			result.Message = "validator type is not installed: " + rule.Type
		}
		results = append(results, result)
	}
	return results
}

func Aggregate(results []domain.ValidatorResult) string {
	status := "pass"
	for _, result := range results {
		switch result.Status {
		case "fail":
			return "fail"
		case "blocked":
			status = "blocked"
		case "inconclusive":
			if status != "blocked" {
				status = "inconclusive"
			}
		}
	}
	return status
}
