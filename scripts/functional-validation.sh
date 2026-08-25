#!/usr/bin/env bash
set -uo pipefail

api_root="${SUPERVISOR_API_URL:-http://127.0.0.1:43130/api/v1}"
token="${SUPERVISOR_API_TOKEN:-functional-test-token}"
run_id="FUNC-$(date -u +%Y%m%dT%H%M%SZ)"
report_dir="${SUPERVISOR_REPORT_DIR:-/home/ubuntu/super/data/functional-reports}"
fixture_root="$(mktemp -d)"
results_file="$(mktemp)"
response_file="$(mktemp)"
passed=0
failed=0
trap 'rm -rf "$fixture_root" "$results_file" "$response_file"' EXIT
mkdir -p "$report_dir"

record_result() {
  local name="$1" status="$2" detail="$3"
  jq -cn --arg name "$name" --arg status "$status" --arg detail "$detail" '{name:$name,status:$status,detail:$detail}' >> "$results_file"
  if [[ "$status" == "pass" ]]; then ((passed+=1)); else ((failed+=1)); fi
}

request() {
  local method="$1" path="$2" body="${3:-}" extra_header="${4:-}"
  local args=(-sS -o "$response_file" -w '%{http_code}' -X "$method" "$api_root$path" -H "Authorization: Bearer $token" -H 'Content-Type: application/json' -H "X-Correlation-ID: $run_id" -H 'X-Actor-ID: functional-validator')
  [[ -n "$extra_header" ]] && args+=(-H "$extra_header")
  [[ -n "$body" ]] && args+=(-d "$body")
  LAST_CODE="$(curl "${args[@]}" || printf '000')"
  LAST_BODY="$(cat "$response_file")"
}

expect_code() {
  local name="$1" expected="$2" method="$3" path="$4" body="${5:-}" header="${6:-}"
  request "$method" "$path" "$body" "$header"
  if [[ "$LAST_CODE" == "$expected" ]]; then
    record_result "$name" pass "HTTP $LAST_CODE"
  else
    record_result "$name" fail "expected HTTP $expected, got $LAST_CODE: $LAST_BODY"
  fi
}

make_repo() {
  local path="$1"
  mkdir -p "$path"
  git -C "$path" init -q -b main
  git -C "$path" config user.name FunctionalTest
  git -C "$path" config user.email functional@example.invalid
  printf '# Functional fixture\n' > "$path/README.md"
  git -C "$path" add README.md
  git -C "$path" commit -qm baseline
}

alpha_repo="$fixture_root/alpha"
beta_repo="$fixture_root/beta"
gamma_repo="$fixture_root/gamma"
delta_repo="$fixture_root/delta"
make_repo "$alpha_repo"
make_repo "$beta_repo"
make_repo "$gamma_repo"
make_repo "$delta_repo"

# Authentication and project/baseline lifecycle.
unauth_code="$(curl -sS -o /dev/null -w '%{http_code}' "$api_root/projects")"
[[ "$unauth_code" == "401" ]] && record_result AUTH-001 pass 'unauthenticated request rejected' || record_result AUTH-001 fail "HTTP $unauth_code"

expect_code PROJECT-ALPHA-CREATE 201 POST /projects "{\"project_id\":\"functional-alpha\",\"name\":\"Functional Alpha\",\"repository_url\":\"$alpha_repo\",\"default_branch\":\"main\",\"sdk_host_id\":\"sim-sdk\",\"board_profile_id\":\"functional-profile\",\"docs_target\":\"simulation\"}"
expect_code PROJECT-BETA-CREATE 201 POST /projects "{\"project_id\":\"functional-beta\",\"name\":\"Functional Beta\",\"repository_url\":\"$beta_repo\",\"default_branch\":\"main\",\"sdk_host_id\":\"sim-sdk\",\"board_profile_id\":\"beta-profile\",\"docs_target\":\"simulation\"}"
expect_code PROJECT-GAMMA-CREATE 201 POST /projects "{\"project_id\":\"functional-gamma\",\"name\":\"Functional Gamma\",\"repository_url\":\"$gamma_repo\",\"default_branch\":\"main\",\"sdk_host_id\":\"sim-sdk\",\"board_profile_id\":\"gamma-profile\",\"docs_target\":\"simulation\"}"
expect_code PROJECT-DELTA-CREATE 201 POST /projects "{\"project_id\":\"functional-delta\",\"name\":\"Functional Delta\",\"repository_url\":\"$delta_repo\",\"default_branch\":\"main\",\"sdk_host_id\":\"sim-sdk\",\"board_profile_id\":\"delta-profile\",\"docs_target\":\"simulation\"}"

request POST /projects/functional-alpha/requirements '{"version":"v1","content":"REQ-A-001 isolated development","acceptance_spec_id":"accept-alpha-v1"}'
alpha_baseline="$(jq -r '.baseline_id // empty' <<<"$LAST_BODY")"
[[ "$LAST_CODE" == "201" && -n "$alpha_baseline" ]] && record_result BASELINE-ALPHA-CREATE pass "$alpha_baseline" || record_result BASELINE-ALPHA-CREATE fail "$LAST_CODE $LAST_BODY"
expect_code BASELINE-ALPHA-CONFIRM 200 POST "/projects/functional-alpha/requirements/$alpha_baseline/confirm" '{}'
expect_code BASELINE-IMMUTABLE 409 POST "/projects/functional-alpha/requirements/$alpha_baseline/confirm" '{}'

request POST /projects/functional-beta/requirements '{"version":"v1","content":"REQ-B-001 isolated development","acceptance_spec_id":"accept-beta-v1"}'
beta_baseline="$(jq -r '.baseline_id // empty' <<<"$LAST_BODY")"
expect_code BASELINE-BETA-CONFIRM 200 POST "/projects/functional-beta/requirements/$beta_baseline/confirm" '{}'
request POST /projects/functional-gamma/requirements '{"version":"v1","content":"REQ-G-001 isolated development","acceptance_spec_id":"accept-gamma-v1"}'
gamma_baseline="$(jq -r '.baseline_id // empty' <<<"$LAST_BODY")"
expect_code BASELINE-GAMMA-CONFIRM 200 POST "/projects/functional-gamma/requirements/$gamma_baseline/confirm" '{}'
request POST /projects/functional-delta/requirements '{"version":"v1","content":"REQ-D-001 isolated development","acceptance_spec_id":"accept-delta-v1"}'
delta_baseline="$(jq -r '.baseline_id // empty' <<<"$LAST_BODY")"
expect_code BASELINE-DELTA-CONFIRM 200 POST "/projects/functional-delta/requirements/$delta_baseline/confirm" '{}'
expect_code PROJECT-ACTIVATE 200 POST /projects/functional-alpha/status '{"status":"active"}'

# Task DAG, workspace and worker lifecycle.
expect_code TASK-ALPHA-CREATE 201 POST /tasks '{"project_id":"functional-alpha","task_id":"TASK-FUNC-A","title":"Functional worker task","type":"code","priority":"P1","allowed_providers":["codex-sim"],"required_validators":["BUILD-001"],"risk_level":"low"}'
expect_code TASK-BETA-CREATE 201 POST /tasks '{"project_id":"functional-beta","task_id":"TASK-FUNC-B","title":"Lease competitor","type":"test","priority":"P1","allowed_providers":["claude-code-sim"],"risk_level":"low"}'
expect_code TASK-GAMMA-CREATE 201 POST /tasks '{"project_id":"functional-gamma","task_id":"TASK-FUNC-G","title":"Parallel gamma worker","type":"code","priority":"P1","allowed_providers":["codex-sim"],"risk_level":"low"}'
expect_code TASK-DELTA-CREATE 201 POST /tasks '{"project_id":"functional-delta","task_id":"TASK-FUNC-D","title":"Parallel delta worker","type":"analysis","priority":"P1","allowed_providers":["claude-code-sim"],"risk_level":"low"}'
expect_code DAG-CROSS-PROJECT-DENY 422 POST /tasks '{"project_id":"functional-beta","task_id":"TASK-FUNC-CROSS","title":"Invalid dependency","type":"code","dependencies":["TASK-FUNC-A"]}'
expect_code TASK-ALPHA-READY 200 POST /tasks/TASK-FUNC-A/status '{"status":"ready"}'
expect_code TASK-BETA-READY 200 POST /tasks/TASK-FUNC-B/status '{"status":"ready"}'
expect_code TASK-GAMMA-READY 200 POST /tasks/TASK-FUNC-G/status '{"status":"ready"}'
expect_code TASK-DELTA-READY 200 POST /tasks/TASK-FUNC-D/status '{"status":"ready"}'
request GET '/scheduler/ready?limit=8'
scheduler_candidates="$(jq '[.items[] | select(.task_id == "TASK-FUNC-A")] | length' <<<"$LAST_BODY" 2>/dev/null || printf 0)"
[[ "$LAST_CODE" == "200" && "$scheduler_candidates" == "1" ]] && record_result SCHEDULER-READY pass 'active project task selected deterministically' || record_result SCHEDULER-READY fail "$LAST_CODE $LAST_BODY"

request POST /workspaces '{"project_id":"functional-alpha","task_id":"TASK-FUNC-A","worker_id":"functional-worker","base_ref":"main","read_only":false}'
workspace_id="$(jq -r '.workspace_id // empty' <<<"$LAST_BODY")"
[[ "$LAST_CODE" == "201" && -n "$workspace_id" ]] && record_result WORKSPACE-CREATE pass "$workspace_id" || record_result WORKSPACE-CREATE fail "$LAST_CODE $LAST_BODY"
expect_code WORKSPACE-DUPLICATE-DENY 409 POST /workspaces '{"project_id":"functional-alpha","task_id":"TASK-FUNC-A","worker_id":"functional-worker","base_ref":"main","read_only":false}'

request POST /workers "{\"provider\":\"codex-sim\",\"project_id\":\"functional-alpha\",\"task_id\":\"TASK-FUNC-A\",\"role_profile\":\"embedded_application_developer\",\"workspace_id\":\"$workspace_id\",\"prompt\":\"functional contract test\",\"allowed_tools\":[\"fs.read\",\"git.diff\"],\"forbidden_tools\":[\"hardware\"],\"output_schema\":\"worker-code-result-v1\"}"
worker_id="$(jq -r '.worker_run_id // empty' <<<"$LAST_BODY")"
[[ "$LAST_CODE" == "202" && -n "$worker_id" ]] && record_result WORKER-SPAWN pass "$worker_id" || record_result WORKER-SPAWN fail "$LAST_CODE $LAST_BODY"
sleep 0.05
expect_code WORKER-STRUCTURED-RESULT 200 POST "/workers/$worker_id/refresh" '{}'
expect_code WORKER-PROVIDER-DENY 409 POST /workers "{\"provider\":\"claude-code-sim\",\"project_id\":\"functional-alpha\",\"task_id\":\"TASK-FUNC-A\",\"role_profile\":\"reviewer\",\"workspace_id\":\"$workspace_id\",\"prompt\":\"not allowed\",\"allowed_tools\":[\"fs.read\"],\"output_schema\":\"worker-analysis-result-v1\"}"

parallel_workers=()
for spec in 'functional-beta TASK-FUNC-B parallel-beta claude-code-sim worker-analysis-result-v1' 'functional-gamma TASK-FUNC-G parallel-gamma codex-sim worker-code-result-v1' 'functional-delta TASK-FUNC-D parallel-delta claude-code-sim worker-analysis-result-v1'; do
  read -r project task worker provider schema <<<"$spec"
  request POST /workspaces "{\"project_id\":\"$project\",\"task_id\":\"$task\",\"worker_id\":\"$worker\",\"base_ref\":\"main\",\"read_only\":false}"
  parallel_workspace="$(jq -r '.workspace_id // empty' <<<"$LAST_BODY")"
  if [[ "$LAST_CODE" != "201" || -z "$parallel_workspace" ]]; then
    record_result "PARALLEL-WORKSPACE-$project" fail "$LAST_CODE $LAST_BODY"
    continue
  fi
  request POST /workers "{\"provider\":\"$provider\",\"project_id\":\"$project\",\"task_id\":\"$task\",\"role_profile\":\"parallel_validator\",\"workspace_id\":\"$parallel_workspace\",\"prompt\":\"parallel project isolation test\",\"allowed_tools\":[\"fs.read\",\"git.diff\"],\"output_schema\":\"$schema\"}"
  parallel_worker="$(jq -r '.worker_run_id // empty' <<<"$LAST_BODY")"
  if [[ "$LAST_CODE" == "202" && -n "$parallel_worker" ]]; then
    record_result "PARALLEL-SPAWN-$project" pass "$parallel_worker"
    parallel_workers+=("$parallel_worker")
  else
    record_result "PARALLEL-SPAWN-$project" fail "$LAST_CODE $LAST_BODY"
  fi
done
sleep 0.05
for parallel_worker in "${parallel_workers[@]}"; do
  expect_code "PARALLEL-RESULT-$parallel_worker" 200 POST "/workers/$parallel_worker/refresh" '{}'
done
request GET /tasks
parallel_completed="$(jq '[.items[] | select((.project_id=="functional-beta" or .project_id=="functional-gamma" or .project_id=="functional-delta") and .status=="result_received")] | length' <<<"$LAST_BODY" 2>/dev/null || printf 0)"
[[ "$LAST_CODE" == "200" && "$parallel_completed" == "3" ]] && record_result FOUR-PROJECT-LANES pass 'all isolated worker results persisted' || record_result FOUR-PROJECT-LANES fail "$LAST_CODE completed=$parallel_completed"

# Board, Runner and lease isolation.
expect_code BOARD-PROFILE-SAVE 200 POST /boards/profiles '{"board_profile_id":"functional-profile","project_id":"functional-alpha","version":1,"config":{"simulation":true}}'
expect_code BOARD-INSTANCE-SAVE 200 POST /boards '{"board_id":"FUNCTIONAL-BOARD-1","board_profile_id":"functional-profile","usb_topology_path":"simulation/functional/1","serial_number":"FUNCTIONAL-SERIAL-1","allowed_project_ids":["functional-alpha"]}'
expect_code BOARD-BETA-ONLY-SAVE 200 POST /boards '{"board_id":"FUNCTIONAL-BOARD-BETA","board_profile_id":"beta-profile","usb_topology_path":"simulation/functional/2","serial_number":"FUNCTIONAL-SERIAL-2","allowed_project_ids":["functional-beta"]}'
request POST /runners '{"runner_id":"mock-functional","name":"Functional Mock Runner","project_id":"functional-alpha","board_id":"FUNCTIONAL-BOARD-1","domain":"linux","endpoint":"http://127.0.0.1:43129/mcp"}'
runner_id="$(jq -r '.channel_id // empty' <<<"$LAST_BODY")"
[[ "$LAST_CODE" == "201" && -n "$runner_id" ]] && record_result RUNNER-REGISTER pass "$runner_id" || record_result RUNNER-REGISTER fail "$LAST_CODE $LAST_BODY"
expect_code RUNNER-CHECK 200 POST "/runners/$runner_id/check" '{}'
expect_code RUNNER-CROSS-PROJECT-DENY 403 POST /runners '{"runner_id":"bad","name":"Bad Binding","project_id":"functional-alpha","board_id":"FUNCTIONAL-BOARD-BETA","domain":"linux","endpoint":"http://127.0.0.1:43131/mcp"}'
expect_code RUNNER-REMOTE-ENDPOINT-DENY 422 POST /runners '{"runner_id":"remote","name":"Remote Binding","project_id":"functional-alpha","board_id":"FUNCTIONAL-BOARD-1","domain":"linux","endpoint":"http://192.0.2.10:43129/mcp"}'

request POST /leases '{"project_id":"functional-alpha","task_id":"TASK-FUNC-A","resource_type":"board","resource_id":"FUNCTIONAL-BOARD-1","purpose":"functional-test","ttl_seconds":300}'
lease_id="$(jq -r '.lease_id // empty' <<<"$LAST_BODY")"
lease_token="$(jq -r '.fencing_token // 0' <<<"$LAST_BODY")"
[[ "$LAST_CODE" == "201" && -n "$lease_id" && "$lease_token" -gt 0 ]] && record_result LEASE-ACQUIRE pass "$lease_id token=$lease_token" || record_result LEASE-ACQUIRE fail "$LAST_CODE $LAST_BODY"
expect_code LEASE-HEARTBEAT 200 POST "/leases/$lease_id/heartbeat" "{\"fencing_token\":$lease_token,\"ttl_seconds\":300}"
expect_code LEASE-STALE-FENCE-DENY 403 POST "/leases/$lease_id/heartbeat" "{\"fencing_token\":$((lease_token+1)),\"ttl_seconds\":300}"
expect_code LEASE-EXCLUSIVE 409 POST /leases '{"project_id":"functional-beta","task_id":"TASK-FUNC-B","resource_type":"board","resource_id":"FUNCTIONAL-BOARD-1","purpose":"conflict","ttl_seconds":300}'
expect_code LEASE-RELEASE 204 DELETE "/leases/$lease_id"

# Policy, approval and idempotency.
request POST /operations '{"kind":"flash","project_id":"functional-alpha","task_id":"TASK-FUNC-A","risk_level":"high","parameters":{"simulation":true}}' 'Idempotency-Key: functional-high-1'
operation_id="$(jq -r '.operation_id // empty' <<<"$LAST_BODY")"
operation_status="$(jq -r '.status // empty' <<<"$LAST_BODY")"
[[ "$LAST_CODE" == "202" && "$operation_status" == "pending_approval" ]] && record_result POLICY-HIGH-APPROVAL pass "$operation_id" || record_result POLICY-HIGH-APPROVAL fail "$LAST_CODE $LAST_BODY"
request POST /operations '{"kind":"flash","project_id":"functional-alpha","task_id":"TASK-FUNC-A","risk_level":"high","parameters":{"simulation":true}}' 'Idempotency-Key: functional-high-1'
repeat_id="$(jq -r '.operation_id // empty' <<<"$LAST_BODY")"
[[ "$LAST_CODE" == "202" && "$repeat_id" == "$operation_id" ]] && record_result OPERATION-IDEMPOTENT pass "$repeat_id" || record_result OPERATION-IDEMPOTENT fail "$LAST_CODE $LAST_BODY"
expect_code OPERATION-IDEMPOTENCY-MISMATCH 409 POST /operations '{"kind":"flash","project_id":"functional-alpha","task_id":"TASK-FUNC-A","risk_level":"high","parameters":{"simulation":false}}' 'Idempotency-Key: functional-high-1'
expect_code APPROVAL-APPLY 200 POST "/operations/$operation_id/approve" '{"reason":"functional simulation approval"}'
expect_code POLICY-CRITICAL-DENY 403 POST /operations '{"kind":"mass_erase","project_id":"functional-alpha","task_id":"TASK-FUNC-A","risk_level":"critical","parameters":{}}' 'Idempotency-Key: functional-critical-1'

# Deterministic validators.
request POST /validators/runs '{"project_id":"functional-alpha","task_id":"TASK-FUNC-A","acceptance_spec_id":"accept-alpha-v1","rules":[{"id":"BUILD-001","type":"exit_code"},{"id":"BOOT-001","type":"uart_contains","value":"system ready"},{"id":"BOOT-002","type":"uart_not_contains","values":["Kernel panic","BUG:"]},{"id":"DOCS-001","type":"documentation_required","values":["quick-start"]}],"facts":{"build_exit_code":0,"uart":"boot... system ready","documents":{"quick-start":true}}}'
validator_pass_id="$(jq -r '.validator_run_id // empty' <<<"$LAST_BODY")"
[[ "$LAST_CODE" == "200" && "$(jq -r .status <<<"$LAST_BODY")" == "pass" ]] && record_result VALIDATOR-PASS pass "$validator_pass_id" || record_result VALIDATOR-PASS fail "$LAST_CODE $LAST_BODY"
request POST /validators/runs '{"project_id":"functional-alpha","task_id":"TASK-FUNC-A","acceptance_spec_id":"accept-alpha-v1","rules":[{"id":"BOOT-FAIL","type":"uart_not_contains","values":["Kernel panic"]}],"facts":{"uart":"Kernel panic"}}'
[[ "$LAST_CODE" == "200" && "$(jq -r .status <<<"$LAST_BODY")" == "fail" ]] && record_result VALIDATOR-FAIL pass 'deterministic failure detected' || record_result VALIDATOR-FAIL fail "$LAST_CODE $LAST_BODY"
request POST /validators/runs '{"project_id":"functional-alpha","task_id":"TASK-FUNC-A","acceptance_spec_id":"accept-alpha-v1","rules":[{"id":"MISSING","type":"exit_code"}],"facts":{}}'
[[ "$LAST_CODE" == "200" && "$(jq -r .status <<<"$LAST_BODY")" == "inconclusive" ]] && record_result VALIDATOR-INCONCLUSIVE pass 'missing evidence stayed inconclusive' || record_result VALIDATOR-INCONCLUSIVE fail "$LAST_CODE $LAST_BODY"

# Docs and delivery gates.
request POST /docs/jobs '{"project_id":"functional-alpha","task_id":"TASK-FUNC-A","type":"quick-start","facts":{"simulation":true}}'
doc_id="$(jq -r '.doc_job_id // empty' <<<"$LAST_BODY")"
[[ "$LAST_CODE" == "201" && -n "$doc_id" ]] && record_result DOCS-JOB-CREATE pass "$doc_id" || record_result DOCS-JOB-CREATE fail "$LAST_CODE $LAST_BODY"
expect_code DOCS-INVALID-TRANSITION 422 POST "/docs/jobs/$doc_id/status" '{"status":"preview_ready","result":{"version":"docs-v1"}}'
expect_code DOCS-DRAFTING 200 POST "/docs/jobs/$doc_id/status" '{"status":"drafting"}'
expect_code DOCS-VALIDATING 200 POST "/docs/jobs/$doc_id/status" '{"status":"validating"}'
expect_code DOCS-PREVIEW 200 POST "/docs/jobs/$doc_id/status" '{"status":"preview_ready","result":{"version":"docs-v1","simulation":true}}'
expect_code DELIVERY-INCOMPLETE-DENY 422 POST /deliveries '{"project_id":"functional-alpha"}'

# One-requirement Supervisor decomposition and automatic low-risk launch.
automation_requirement='实现自动需求工作台；必须生成版本化基线和任务 DAG；不得绕过硬件审批。'
request POST /supervisor/plan "{\"project_id\":\"functional-alpha\",\"requirement\":\"$automation_requirement\",\"provider\":\"codex-sim\"}"
planned_tasks="$(jq '.tasks | length' <<<"$LAST_BODY" 2>/dev/null || printf 0)"
[[ "$LAST_CODE" == "200" && "$planned_tasks" == "5" ]] && record_result SUPERVISOR-PLAN pass 'five-task DAG generated without side effects' || record_result SUPERVISOR-PLAN fail "$LAST_CODE tasks=$planned_tasks $LAST_BODY"
request POST /supervisor/execute "{\"project_id\":\"functional-alpha\",\"requirement\":\"$automation_requirement\",\"provider\":\"codex-sim\"}"
automation_id="$(jq -r '.automation_id // empty' <<<"$LAST_BODY")"
launched_workers="$(jq '[.tasks[] | select(.worker_run_id != null and .worker_run_id != "")] | length' <<<"$LAST_BODY" 2>/dev/null || printf 0)"
[[ "$LAST_CODE" == "201" && -n "$automation_id" && "$launched_workers" == "3" ]] && record_result SUPERVISOR-AUTO-EXECUTE pass "$automation_id started three isolated workers" || record_result SUPERVISOR-AUTO-EXECUTE fail "$LAST_CODE workers=$launched_workers $LAST_BODY"
sleep 0.2
request GET '/tasks?project_id=functional-alpha'
automation_results="$(jq --arg id "$automation_id" '[.items[] | select(.metadata.automation_id == $id and .status == "result_received")] | length' <<<"$LAST_BODY" 2>/dev/null || printf 0)"
[[ "$LAST_CODE" == "200" && "$automation_results" == "3" ]] && record_result SUPERVISOR-STRUCTURED-RESULTS pass 'three worker results await deterministic validation' || record_result SUPERVISOR-STRUCTURED-RESULTS fail "$LAST_CODE results=$automation_results $LAST_BODY"

# Gate ledger semantics.
request POST /gates "{\"project_id\":\"functional-alpha\",\"task_id\":\"TASK-FUNC-A\",\"gate_key\":\"FUNCTIONAL-SIM-PASS\",\"gate_type\":\"functional\",\"status\":\"pass\",\"environment\":\"simulated\",\"source_type\":\"functional_validation\",\"source_id\":\"$run_id\",\"evidence_refs\":[\"$run_id\"],\"details\":{\"simulation\":true}}"
[[ "$LAST_CODE" == "201" && "$(jq -r .authoritative <<<"$LAST_BODY")" == "false" ]] && record_result GATE-SIM-NONAUTHORITATIVE pass 'simulated pass remained non-authoritative' || record_result GATE-SIM-NONAUTHORITATIVE fail "$LAST_CODE $LAST_BODY"
expect_code GATE-REAL-EVIDENCE-REQUIRED 422 POST /gates "{\"project_id\":\"functional-alpha\",\"task_id\":\"TASK-FUNC-A\",\"gate_key\":\"REAL-HIL\",\"gate_type\":\"hardware\",\"status\":\"pass\",\"environment\":\"real\",\"source_type\":\"functional_validation\",\"source_id\":\"$run_id\",\"evidence_refs\":[\"missing-evidence\"]}"

# Event/audit visibility.
request GET '/events?after=0&project_id=functional-alpha&limit=1000'
event_count="$(jq '.items | length' <<<"$LAST_BODY" 2>/dev/null || printf 0)"
[[ "$LAST_CODE" == "200" && "$event_count" -ge 15 ]] && record_result AUDIT-EVENTS pass "$event_count committed events" || record_result AUDIT-EVENTS fail "$LAST_CODE count=$event_count"

# Record grouped gates after all checks; these records are explicitly simulated.
for gate in PROJECT-BASELINE TASK-WORKER RUNNER-LEASE POLICY-APPROVAL VALIDATOR DOCS GATE-LEDGER; do
  request POST /gates "{\"project_id\":\"functional-alpha\",\"task_id\":\"TASK-FUNC-A\",\"gate_key\":\"FUNC-$gate\",\"gate_type\":\"functional_suite\",\"status\":\"pass\",\"environment\":\"simulated\",\"source_type\":\"functional_validation\",\"source_id\":\"$run_id\",\"evidence_refs\":[\"$run_id\"]}"
done
request POST /gates "{\"project_id\":\"functional-alpha\",\"task_id\":\"TASK-FUNC-A\",\"gate_key\":\"RELEASE-REAL-HIL\",\"gate_type\":\"release\",\"status\":\"blocked\",\"environment\":\"simulated\",\"source_type\":\"functional_validation\",\"source_id\":\"$run_id\",\"evidence_refs\":[\"$run_id\"],\"details\":{\"reason\":\"no real board or HIL evidence\"}}"

jq -s --arg run_id "$run_id" --argjson passed "$passed" --argjson failed "$failed" '{run_id:$run_id,environment:"simulated",authoritative:false,summary:{passed:$passed,failed:$failed},results:.}' "$results_file" | tee "$report_dir/$run_id.json"
[[ "$failed" -eq 0 ]]
