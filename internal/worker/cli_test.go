package worker

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCLIOutputSchemasMatchResultContracts(t *testing.T) {
	for _, id := range []string{"worker-code-result-v1", "worker-analysis-result-v1"} {
		schema, err := outputSchema(id)
		if err != nil || !json.Valid([]byte(schema)) {
			t.Fatalf("schema %s is invalid: %v", id, err)
		}
	}
}

func TestNormalizeCLIResults(t *testing.T) {
	plain, err := normalizeStructuredResult([]byte("```json\n{\"status\":\"completed\"}\n```"))
	if err != nil || !json.Valid(plain) {
		t.Fatalf("plain=%s err=%v", plain, err)
	}
	envelope := []byte(`{"structured_output":{"status":"completed","finding":"ok","evidence_refs":[],"confidence":1,"recommended_actions":[],"unresolved_questions":[]}}`)
	result, err := normalizeClaudeResult(envelope)
	if err != nil || !strings.Contains(string(result), `"finding":"ok"`) {
		t.Fatalf("result=%s err=%v", result, err)
	}
}

func TestClaudeAllowedToolsAreExplicit(t *testing.T) {
	allowed := claudeAllowedTools([]string{"fs.read", "git.diff"})
	if strings.Contains(allowed, "Edit") || !strings.Contains(allowed, "Read") || !strings.Contains(allowed, "Bash(git diff *)") {
		t.Fatalf("unexpected tool mapping: %s", allowed)
	}
}
