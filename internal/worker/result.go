package worker

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
)

type CodeResult struct {
	Status              string   `json:"status"`
	Summary             string   `json:"summary"`
	ChangedFiles        []string `json:"changed_files"`
	GitDiffStat         string   `json:"git_diff_stat"`
	CommandsExecuted    []string `json:"commands_executed"`
	Assumptions         []string `json:"assumptions"`
	Risks               []string `json:"risks"`
	VerificationRequest struct {
		BuildProfile string   `json:"build_profile"`
		Validators   []string `json:"validators"`
	} `json:"verification_request"`
}
type AnalysisResult struct {
	Status              string            `json:"status"`
	Finding             string            `json:"finding"`
	EvidenceRefs        []string          `json:"evidence_refs"`
	Confidence          float64           `json:"confidence"`
	RecommendedActions  []json.RawMessage `json:"recommended_actions"`
	UnresolvedQuestions []string          `json:"unresolved_questions"`
}

func ValidateResult(schemaID string, data json.RawMessage) error {
	if len(data) == 0 || !json.Valid(data) {
		return errors.New("worker result is not valid JSON")
	}
	switch schemaID {
	case "worker-code-result-v1":
		var result CodeResult
		if err := strictUnmarshal(data, &result); err != nil {
			return err
		}
		if !slices.Contains([]string{"completed", "blocked", "failed"}, result.Status) || result.Summary == "" || result.ChangedFiles == nil || result.CommandsExecuted == nil || result.Assumptions == nil || result.Risks == nil || result.VerificationRequest.Validators == nil {
			return errors.New("worker code result does not satisfy worker-code-result-v1")
		}
	case "worker-analysis-result-v1":
		var result AnalysisResult
		if err := strictUnmarshal(data, &result); err != nil {
			return err
		}
		if !slices.Contains([]string{"completed", "blocked", "failed"}, result.Status) || result.Finding == "" || result.EvidenceRefs == nil || result.Confidence < 0 || result.Confidence > 1 || result.RecommendedActions == nil || result.UnresolvedQuestions == nil {
			return errors.New("worker analysis result does not satisfy worker-analysis-result-v1")
		}
	default:
		return fmt.Errorf("unknown worker result schema %q", schemaID)
	}
	return nil
}
func strictUnmarshal(data []byte, dst any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	return decoder.Decode(dst)
}
