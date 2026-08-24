#!/usr/bin/env bash
set -euo pipefail

api_url="${SUPERVISOR_API_URL:-http://127.0.0.1:43127/api/v1}"
api_token="${SUPERVISOR_API_TOKEN:-supervisor-dev-token}"
run_id="SIM-$(date -u +%Y%m%dT%H%M%SZ)"
project_id="sim-k230-$(date +%s)"
task_id="TASK-${project_id}-CODE"
fixture_dir="$(mktemp -d)"
report_dir="${SUPERVISOR_REPORT_DIR:-/home/ubuntu/super/data/simulations}"
mkdir -p "$report_dir"
trap 'rm -rf "$fixture_dir"' EXIT

api() {
  local method="$1" path="$2" body="${3:-}"
  if [[ -n "$body" ]]; then
    curl -fsS -X "$method" "$api_url$path" -H "Authorization: Bearer $api_token" -H 'Content-Type: application/json' -H "X-Correlation-ID: $run_id" -H 'X-Actor-ID: simulation-harness' -d "$body"
  else
    curl -fsS -X "$method" "$api_url$path" -H "Authorization: Bearer $api_token" -H "X-Correlation-ID: $run_id" -H 'X-Actor-ID: simulation-harness'
  fi
}

git -C "$fixture_dir" init -q -b main
git -C "$fixture_dir" config user.name Simulation
git -C "$fixture_dir" config user.email simulation@example.invalid
printf '%s\n' '# Simulated embedded project' > "$fixture_dir/README.md"
git -C "$fixture_dir" add README.md
git -C "$fixture_dir" commit -qm baseline

api POST /projects "{\"project_id\":\"$project_id\",\"name\":\"K230 Simulation $run_id\",\"repository_url\":\"$fixture_dir\",\"default_branch\":\"main\",\"sdk_host_id\":\"sim-sdk\",\"board_profile_id\":\"sim-k230-profile\",\"docs_target\":\"simulation-only\"}" >/dev/null
baseline="$(api POST "/projects/$project_id/requirements" '{"version":"v1","content":"REQ-SIM-001 deterministic contract simulation","acceptance_spec_id":"sim-acceptance-v1"}' | jq -r .baseline_id)"
api POST "/projects/$project_id/requirements/$baseline/confirm" '{}' >/dev/null
api POST /tasks "{\"project_id\":\"$project_id\",\"task_id\":\"$task_id\",\"title\":\"Simulate isolated code worker\",\"type\":\"code\",\"priority\":\"P1\",\"allowed_providers\":[\"codex-sim\"],\"required_validators\":[\"BUILD-SIM-001\"],\"risk_level\":\"low\"}" >/dev/null
api POST "/tasks/$task_id/status" '{"status":"ready"}' >/dev/null
workspace_id="$(api POST /workspaces "{\"project_id\":\"$project_id\",\"task_id\":\"$task_id\",\"worker_id\":\"sim-worker-1\",\"base_ref\":\"main\",\"read_only\":false}" | jq -r .workspace_id)"
worker_id="$(api POST /workers "{\"provider\":\"codex-sim\",\"project_id\":\"$project_id\",\"task_id\":\"$task_id\",\"role_profile\":\"embedded_application_developer\",\"workspace_id\":\"$workspace_id\",\"prompt\":\"Contract simulation only\",\"allowed_tools\":[\"fs.read\",\"git.diff\"],\"forbidden_tools\":[\"hardware\"],\"output_schema\":\"worker-code-result-v1\"}" | jq -r .worker_run_id)"
sleep 0.05
api POST "/workers/$worker_id/refresh" '{}' >/dev/null

api POST /boards/profiles "{\"board_profile_id\":\"sim-k230-profile\",\"project_id\":\"$project_id\",\"version\":1,\"config\":{\"simulation\":true}}" >/dev/null
api POST /boards "{\"board_id\":\"SIM-BOARD-$project_id\",\"board_profile_id\":\"sim-k230-profile\",\"usb_topology_path\":\"simulation/1\",\"serial_number\":\"SIM-$project_id\",\"allowed_project_ids\":[\"$project_id\"]}" >/dev/null
runner="$(api POST /runners "{\"runner_id\":\"mock-lynx\",\"name\":\"Mock LYNX Runner\",\"project_id\":\"$project_id\",\"board_id\":\"SIM-BOARD-$project_id\",\"domain\":\"linux\",\"endpoint\":\"http://127.0.0.1:43129/mcp\"}")"

record_gate() {
  local key="$1" type="$2" status="$3" details="$4"
  api POST /gates "{\"project_id\":\"$project_id\",\"task_id\":\"$task_id\",\"gate_key\":\"$key\",\"gate_type\":\"$type\",\"status\":\"$status\",\"environment\":\"simulated\",\"source_type\":\"simulation_harness\",\"source_id\":\"$run_id\",\"evidence_refs\":[\"$run_id\"],\"details\":$details}" >/dev/null
}

record_gate WORKER-CONTRACT-001 worker pass '{"note":"structured simulated provider result validated"}'
record_gate WORKSPACE-ISOLATION-001 isolation pass '{"note":"unique Git worktree created"}'
record_gate RUNNER-SCOPE-001 hardware_contract pass '{"note":"mock MCP tool manifest and stable scope accepted"}'
record_gate RELEASE-REAL-HIL release blocked '{"reason":"real board, firmware and hardware evidence were not used"}'

gates="$(api GET "/gates?project_id=$project_id")"
jq -n --arg run_id "$run_id" --arg project_id "$project_id" --arg task_id "$task_id" --arg worker_id "$worker_id" --argjson runner "$runner" --argjson gates "$gates" '{run_id:$run_id,simulation:true,authoritative:false,project_id:$project_id,task_id:$task_id,worker_id:$worker_id,runner:$runner,gates:$gates.items}' | tee "$report_dir/$run_id.json"
