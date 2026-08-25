PRAGMA foreign_keys = ON;
PRAGMA journal_mode = WAL;
PRAGMA synchronous = FULL;
PRAGMA busy_timeout = 5000;

CREATE TABLE IF NOT EXISTS schema_migrations (
    version INTEGER PRIMARY KEY,
    applied_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS projects (
    project_id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    status TEXT NOT NULL,
    repository_url TEXT NOT NULL,
    default_branch TEXT NOT NULL,
    sdk_host_id TEXT NOT NULL,
    board_profile_id TEXT NOT NULL,
    requirement_baseline_id TEXT NOT NULL DEFAULT '',
    acceptance_spec_id TEXT NOT NULL DEFAULT '',
    docs_target TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS requirement_baselines (
    baseline_id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL REFERENCES projects(project_id),
    version TEXT NOT NULL,
    source_file TEXT NOT NULL DEFAULT '',
    sha256 TEXT NOT NULL,
    content TEXT NOT NULL,
    feature_list_json TEXT NOT NULL DEFAULT '[]',
    constraints_json TEXT NOT NULL DEFAULT '[]',
    acceptance_spec_id TEXT NOT NULL DEFAULT '',
    supersedes TEXT NOT NULL DEFAULT '',
    confirmed_by TEXT NOT NULL DEFAULT '',
    confirmed_at TEXT,
    created_at TEXT NOT NULL,
    UNIQUE(project_id, version),
    UNIQUE(project_id, sha256)
);

CREATE TABLE IF NOT EXISTS change_requests (
    change_request_id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL REFERENCES projects(project_id),
    baseline_id TEXT NOT NULL REFERENCES requirement_baselines(baseline_id),
    description TEXT NOT NULL,
    title TEXT NOT NULL DEFAULT '',
    impact_snapshot_json TEXT NOT NULL DEFAULT '{}',
    proposed_baseline_json TEXT NOT NULL DEFAULT '{}',
    resulting_baseline_id TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL,
    created_by TEXT NOT NULL,
    created_at TEXT NOT NULL,
    decided_at TEXT
);

CREATE TABLE IF NOT EXISTS requirements (
    baseline_id TEXT NOT NULL REFERENCES requirement_baselines(baseline_id) ON DELETE CASCADE,
    requirement_id TEXT NOT NULL,
    project_id TEXT NOT NULL REFERENCES projects(project_id),
    text TEXT NOT NULL,
    required INTEGER NOT NULL DEFAULT 1 CHECK(required IN (0,1)),
    created_at TEXT NOT NULL,
    PRIMARY KEY(baseline_id,requirement_id)
);

CREATE TABLE IF NOT EXISTS requirement_traces (
    baseline_id TEXT NOT NULL,
    requirement_id TEXT NOT NULL,
    task_id TEXT NOT NULL REFERENCES tasks(task_id) ON DELETE CASCADE,
    project_id TEXT NOT NULL REFERENCES projects(project_id),
    disposition TEXT NOT NULL DEFAULT 'implementation' CHECK(disposition IN ('implementation','validation','documentation','hardware','not_applicable')),
    rationale TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    PRIMARY KEY(baseline_id,requirement_id,task_id,disposition),
    FOREIGN KEY(baseline_id,requirement_id) REFERENCES requirements(baseline_id,requirement_id)
);

CREATE INDEX IF NOT EXISTS idx_requirement_traces_project
ON requirement_traces(project_id,baseline_id,requirement_id);

CREATE TABLE IF NOT EXISTS tasks (
    task_id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL REFERENCES projects(project_id),
    baseline_id TEXT NOT NULL DEFAULT '',
    title TEXT NOT NULL,
    objective TEXT NOT NULL DEFAULT '',
    type TEXT NOT NULL,
    priority TEXT NOT NULL,
    status TEXT NOT NULL,
    write_scope_json TEXT NOT NULL DEFAULT '[]',
    expected_outputs_json TEXT NOT NULL DEFAULT '{}',
    requirement_refs_json TEXT NOT NULL DEFAULT '[]',
    allowed_providers_json TEXT NOT NULL DEFAULT '[]',
    required_validators_json TEXT NOT NULL DEFAULT '[]',
    risk_level TEXT NOT NULL,
    metadata_json TEXT NOT NULL DEFAULT '{}',
    max_attempts INTEGER NOT NULL DEFAULT 3 CHECK(max_attempts >= 0),
    attempt_count INTEGER NOT NULL DEFAULT 0 CHECK(attempt_count >= 0),
    no_progress_count INTEGER NOT NULL DEFAULT 0 CHECK(no_progress_count >= 0),
    due_at TEXT,
    version INTEGER NOT NULL DEFAULT 1,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS task_dependencies (
    task_id TEXT NOT NULL REFERENCES tasks(task_id) ON DELETE CASCADE,
    depends_on_task_id TEXT NOT NULL REFERENCES tasks(task_id),
    dependency_type TEXT NOT NULL DEFAULT 'finish_to_start' CHECK(dependency_type IN ('finish_to_start','evidence','soft','mutex','same_artifact')),
    PRIMARY KEY(task_id, depends_on_task_id),
    CHECK(task_id <> depends_on_task_id)
);

CREATE TABLE IF NOT EXISTS scheduler_project_state (
    project_id TEXT PRIMARY KEY REFERENCES projects(project_id) ON DELETE CASCADE,
    deficit INTEGER NOT NULL DEFAULT 0,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS supervisor_decisions (
    decision_id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL REFERENCES projects(project_id),
    task_id TEXT,
    action TEXT NOT NULL,
    provider TEXT NOT NULL DEFAULT '',
    role_profile TEXT NOT NULL DEFAULT '',
    reason TEXT NOT NULL,
    required_inputs_json TEXT NOT NULL DEFAULT '[]',
    allowed_tools_json TEXT NOT NULL DEFAULT '[]',
    completion_contract_json TEXT NOT NULL DEFAULT '{}',
    status TEXT NOT NULL,
    created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS supervisor_runs (
    supervisor_run_id TEXT PRIMARY KEY,
    scope TEXT NOT NULL CHECK(scope IN ('global','project')),
    project_id TEXT REFERENCES projects(project_id),
    trigger_type TEXT NOT NULL,
    trigger_ref TEXT NOT NULL DEFAULT '',
    snapshot_version INTEGER NOT NULL,
    snapshot_json TEXT NOT NULL,
    model_provider TEXT NOT NULL DEFAULT '',
    model_name TEXT NOT NULL DEFAULT '',
    prompt_template_version TEXT NOT NULL DEFAULT 'v1',
    status TEXT NOT NULL CHECK(status IN ('queued','running','validating','applied','rejected','failed')),
    decision_json TEXT,
    error_code TEXT NOT NULL DEFAULT '',
    error_message TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    CHECK((scope='global' AND project_id IS NULL) OR (scope='project' AND project_id IS NOT NULL))
);

CREATE TABLE IF NOT EXISTS supervisor_actions (
    action_id TEXT PRIMARY KEY,
    supervisor_run_id TEXT NOT NULL REFERENCES supervisor_runs(supervisor_run_id) ON DELETE CASCADE,
    ordinal INTEGER NOT NULL,
    action_type TEXT NOT NULL,
    project_id TEXT NOT NULL REFERENCES projects(project_id),
    task_id TEXT,
    reason TEXT NOT NULL,
    preconditions_json TEXT NOT NULL DEFAULT '[]',
    parameters_json TEXT NOT NULL DEFAULT '{}',
    status TEXT NOT NULL CHECK(status IN ('accepted','rejected','awaiting_approval')),
    result_code TEXT NOT NULL DEFAULT '',
    result_ref TEXT NOT NULL DEFAULT '',
    result_message TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    UNIQUE(supervisor_run_id, ordinal)
);

CREATE INDEX IF NOT EXISTS idx_supervisor_runs_project_status
ON supervisor_runs(project_id,status,created_at);

CREATE INDEX IF NOT EXISTS idx_supervisor_actions_run
ON supervisor_actions(supervisor_run_id,ordinal);

CREATE TABLE IF NOT EXISTS workspaces (
    workspace_id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL REFERENCES projects(project_id),
    task_id TEXT NOT NULL REFERENCES tasks(task_id),
    mode TEXT NOT NULL,
    path TEXT NOT NULL UNIQUE,
    base_commit TEXT NOT NULL,
    branch TEXT NOT NULL UNIQUE,
    write_owner TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL,
    created_at TEXT NOT NULL,
    destroyed_at TEXT
);

CREATE TABLE IF NOT EXISTS context_manifests (
    manifest_id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL REFERENCES projects(project_id),
    task_id TEXT NOT NULL REFERENCES tasks(task_id),
    baseline_id TEXT NOT NULL,
    source_commit TEXT NOT NULL,
    items_json TEXT NOT NULL DEFAULT '[]',
    omitted_items_json TEXT NOT NULL DEFAULT '[]',
    created_at TEXT NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS one_active_writer_per_workspace
ON workspaces(workspace_id, write_owner)
WHERE status = 'active' AND write_owner <> '';

CREATE TABLE IF NOT EXISTS worker_runs (
    worker_run_id TEXT PRIMARY KEY,
    provider TEXT NOT NULL,
    project_id TEXT NOT NULL REFERENCES projects(project_id),
    task_id TEXT NOT NULL REFERENCES tasks(task_id),
    role_profile TEXT NOT NULL,
    workspace_id TEXT NOT NULL REFERENCES workspaces(workspace_id),
    context_manifest_id TEXT NOT NULL DEFAULT '',
    input_prompt_hash TEXT NOT NULL,
	output_schema TEXT NOT NULL,
    allowed_tools_json TEXT NOT NULL,
    forbidden_tools_json TEXT NOT NULL DEFAULT '[]',
    status TEXT NOT NULL,
    process_id INTEGER,
    session_id TEXT NOT NULL DEFAULT '',
    structured_result_json TEXT,
    error TEXT NOT NULL DEFAULT '',
    retry_of TEXT NOT NULL DEFAULT '',
    attempt INTEGER NOT NULL DEFAULT 1,
    started_at TEXT,
    ended_at TEXT,
    created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS task_attempts (
    task_id TEXT NOT NULL REFERENCES tasks(task_id) ON DELETE CASCADE,
    attempt INTEGER NOT NULL,
    worker_run_id TEXT NOT NULL REFERENCES worker_runs(worker_run_id) ON DELETE CASCADE,
    provider TEXT NOT NULL,
    status TEXT NOT NULL,
    result_digest TEXT NOT NULL DEFAULT '',
    error_fingerprint TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY(task_id,attempt),
    UNIQUE(worker_run_id)
);

CREATE TABLE IF NOT EXISTS worker_messages (
    message_id TEXT PRIMARY KEY,
    worker_run_id TEXT NOT NULL REFERENCES worker_runs(worker_run_id) ON DELETE CASCADE,
    direction TEXT NOT NULL,
    body_json TEXT NOT NULL,
    created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS board_profiles (
    board_profile_id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL REFERENCES projects(project_id),
    config_json TEXT NOT NULL,
    version INTEGER NOT NULL,
    created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS build_profiles (
    build_profile_id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL REFERENCES projects(project_id),
    host_id TEXT NOT NULL,
    config_json TEXT NOT NULL,
    version INTEGER NOT NULL,
    created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS build_profile_versions (
    build_profile_id TEXT NOT NULL REFERENCES build_profiles(build_profile_id) ON DELETE CASCADE,
    version INTEGER NOT NULL,
    host_id TEXT NOT NULL,
    config_json TEXT NOT NULL,
    created_at TEXT NOT NULL,
    PRIMARY KEY(build_profile_id,version)
);

CREATE TABLE IF NOT EXISTS build_runs (
    build_run_id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL REFERENCES projects(project_id),
    task_id TEXT NOT NULL REFERENCES tasks(task_id),
    workspace_id TEXT NOT NULL REFERENCES workspaces(workspace_id),
    source_commit TEXT NOT NULL,
    build_profile_id TEXT NOT NULL REFERENCES build_profiles(build_profile_id),
    build_profile_version INTEGER NOT NULL,
    execution TEXT NOT NULL CHECK(execution IN ('local','ssh')),
    status TEXT NOT NULL CHECK(status IN ('queued','preparing','running','collecting','succeeded','failed','cancelled','lost')),
    exit_code INTEGER,
    log_artifact_id TEXT,
    environment_json TEXT NOT NULL DEFAULT '{}',
    error_code TEXT NOT NULL DEFAULT '',
    error_message TEXT NOT NULL DEFAULT '',
    correlation_id TEXT NOT NULL,
    started_at TEXT,
    finished_at TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS build_steps (
    build_run_id TEXT NOT NULL REFERENCES build_runs(build_run_id) ON DELETE CASCADE,
    ordinal INTEGER NOT NULL,
    label TEXT NOT NULL,
    argv_json TEXT NOT NULL,
    status TEXT NOT NULL CHECK(status IN ('queued','running','succeeded','failed','cancelled')),
    exit_code INTEGER,
    started_at TEXT,
    finished_at TEXT,
    PRIMARY KEY(build_run_id, ordinal)
);

CREATE INDEX IF NOT EXISTS idx_build_runs_project_status
ON build_runs(project_id,status,created_at);

CREATE TABLE IF NOT EXISTS acceptance_specs (
    acceptance_spec_id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL REFERENCES projects(project_id),
    baseline_id TEXT NOT NULL REFERENCES requirement_baselines(baseline_id),
    version INTEGER NOT NULL,
    rules_json TEXT NOT NULL,
    confirmed_by TEXT NOT NULL DEFAULT '',
    confirmed_at TEXT,
    created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS board_instances (
    board_id TEXT PRIMARY KEY,
    board_profile_id TEXT NOT NULL,
    usb_vid TEXT NOT NULL DEFAULT '', usb_pid TEXT NOT NULL DEFAULT '',
    usb_topology_path TEXT NOT NULL DEFAULT '', serial_number TEXT NOT NULL DEFAULT '',
    flasher_id TEXT NOT NULL DEFAULT '', power_channel TEXT NOT NULL DEFAULT '',
    mac_address TEXT NOT NULL DEFAULT '', device_uuid TEXT NOT NULL DEFAULT '',
    allowed_project_ids_json TEXT NOT NULL,
    created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS runner_channels (
    channel_id TEXT PRIMARY KEY,
    runner_id TEXT NOT NULL,
    name TEXT NOT NULL,
    project_id TEXT NOT NULL REFERENCES projects(project_id),
    board_id TEXT NOT NULL REFERENCES board_instances(board_id),
    domain TEXT NOT NULL CHECK(domain IN ('linux','mcu')),
    endpoint TEXT NOT NULL UNIQUE,
    status TEXT NOT NULL,
    scope_fingerprint TEXT NOT NULL,
    tool_manifest_hash TEXT NOT NULL,
    last_error TEXT NOT NULL DEFAULT '',
    last_checked_at TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    UNIQUE(project_id,board_id,domain)
);

CREATE TABLE IF NOT EXISTS resource_leases (
    lease_id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL REFERENCES projects(project_id),
    task_id TEXT NOT NULL REFERENCES tasks(task_id),
    resource_type TEXT NOT NULL,
    resource_id TEXT NOT NULL,
    purpose TEXT NOT NULL,
    status TEXT NOT NULL,
    fencing_token INTEGER NOT NULL DEFAULT 0,
    expires_at TEXT NOT NULL,
    heartbeat_at TEXT,
    released_at TEXT,
    created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS resource_fencing_counters (
    resource_type TEXT NOT NULL,
    resource_id TEXT NOT NULL,
    last_token INTEGER NOT NULL CHECK(last_token >= 0),
    updated_at TEXT NOT NULL,
    PRIMARY KEY(resource_type, resource_id)
);

CREATE UNIQUE INDEX IF NOT EXISTS one_active_resource_lease
ON resource_leases(resource_type, resource_id)
WHERE status = 'active';

CREATE TABLE IF NOT EXISTS operations (
    operation_id TEXT PRIMARY KEY,
    kind TEXT NOT NULL,
    project_id TEXT NOT NULL DEFAULT '',
    task_id TEXT NOT NULL DEFAULT '',
    risk_level TEXT NOT NULL,
    status TEXT NOT NULL,
    parameters_json TEXT NOT NULL,
    parameters_hash TEXT NOT NULL,
    correlation_id TEXT NOT NULL,
    idempotency_key TEXT NOT NULL UNIQUE,
    error TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS hardware_test_plans (
    hardware_test_plan_id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL REFERENCES projects(project_id),
    task_id TEXT NOT NULL REFERENCES tasks(task_id),
    board_id TEXT NOT NULL REFERENCES board_instances(board_id),
    artifact_id TEXT NOT NULL REFERENCES artifacts(artifact_id),
    lease_id TEXT NOT NULL REFERENCES resource_leases(lease_id),
    fencing_token INTEGER NOT NULL CHECK(fencing_token > 0),
    status TEXT NOT NULL CHECK(status IN ('queued','running','awaiting_approval','completed','blocked','cancelled')),
    current_step INTEGER NOT NULL DEFAULT 0,
    correlation_id TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS hardware_test_steps (
    hardware_test_plan_id TEXT NOT NULL REFERENCES hardware_test_plans(hardware_test_plan_id) ON DELETE CASCADE,
    ordinal INTEGER NOT NULL,
    kind TEXT NOT NULL CHECK(kind IN ('flash','power_cycle','serial_capture','validator')),
    config_json TEXT NOT NULL DEFAULT '{}',
    status TEXT NOT NULL CHECK(status IN ('queued','running','awaiting_approval','passed','failed','blocked','cancelled')),
    operation_id TEXT REFERENCES operations(operation_id),
    result_ref TEXT NOT NULL DEFAULT '',
    error TEXT NOT NULL DEFAULT '',
    started_at TEXT,
    finished_at TEXT,
    PRIMARY KEY(hardware_test_plan_id,ordinal)
);

CREATE INDEX IF NOT EXISTS idx_hardware_test_plans_project_status
ON hardware_test_plans(project_id,status,created_at);

CREATE TABLE IF NOT EXISTS user_approvals (
    approval_id TEXT PRIMARY KEY,
    operation_id TEXT NOT NULL REFERENCES operations(operation_id),
    action_hash TEXT NOT NULL,
    status TEXT NOT NULL,
    requested_at TEXT NOT NULL,
    expires_at TEXT NOT NULL,
    decided_by TEXT NOT NULL DEFAULT '',
    decided_at TEXT,
    reason TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS artifacts (
    artifact_id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL REFERENCES projects(project_id),
    task_id TEXT NOT NULL DEFAULT '',
    type TEXT NOT NULL,
    path TEXT NOT NULL,
    sha256 TEXT NOT NULL,
    size_bytes INTEGER NOT NULL,
    source_commit TEXT NOT NULL DEFAULT '',
    build_run_id TEXT REFERENCES build_runs(build_run_id),
    logical_name TEXT NOT NULL DEFAULT '',
    build_profile_version TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'candidate',
    metadata_json TEXT NOT NULL DEFAULT '{}',
    created_at TEXT NOT NULL,
    UNIQUE(project_id, sha256, type)
);

CREATE TABLE IF NOT EXISTS evidence (
    evidence_id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL REFERENCES projects(project_id),
    task_id TEXT NOT NULL DEFAULT '',
    artifact_id TEXT REFERENCES artifacts(artifact_id),
    type TEXT NOT NULL,
    summary TEXT NOT NULL,
    authoritative INTEGER NOT NULL DEFAULT 0 CHECK(authoritative IN (0,1)),
    metadata_json TEXT NOT NULL DEFAULT '{}',
    created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS validator_runs (
    validator_run_id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL REFERENCES projects(project_id),
    task_id TEXT NOT NULL DEFAULT '',
    acceptance_spec_id TEXT NOT NULL,
    status TEXT NOT NULL,
    target_type TEXT NOT NULL DEFAULT '',
    target_id TEXT NOT NULL DEFAULT '',
    target_digest TEXT NOT NULL DEFAULT '',
    validator_version TEXT NOT NULL DEFAULT 'v1',
    environment TEXT NOT NULL DEFAULT 'unspecified',
    authoritative INTEGER NOT NULL DEFAULT 0 CHECK(authoritative IN (0,1)),
    evidence_refs_json TEXT NOT NULL DEFAULT '[]',
    result_key TEXT NOT NULL DEFAULT '',
    started_at TEXT NOT NULL,
    ended_at TEXT
);

CREATE TABLE IF NOT EXISTS validator_results (
    validator_run_id TEXT NOT NULL REFERENCES validator_runs(validator_run_id) ON DELETE CASCADE,
    rule_id TEXT NOT NULL,
    status TEXT NOT NULL,
    message TEXT NOT NULL,
    evidence_refs_json TEXT NOT NULL DEFAULT '[]',
    details_json TEXT NOT NULL DEFAULT '{}',
    PRIMARY KEY(validator_run_id, rule_id)
);

CREATE TABLE IF NOT EXISTS gate_records (
    gate_record_id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL REFERENCES projects(project_id),
    task_id TEXT NOT NULL DEFAULT '',
    gate_key TEXT NOT NULL,
    gate_type TEXT NOT NULL,
    status TEXT NOT NULL CHECK(status IN ('pass','fail','blocked','inconclusive')),
    environment TEXT NOT NULL CHECK(environment IN ('simulated','real','unspecified')),
    authoritative INTEGER NOT NULL CHECK(authoritative IN (0,1)),
    source_type TEXT NOT NULL,
    source_id TEXT NOT NULL DEFAULT '',
    evidence_refs_json TEXT NOT NULL DEFAULT '[]',
    details_json TEXT NOT NULL DEFAULT '{}',
    recorded_by TEXT NOT NULL,
    recorded_at TEXT NOT NULL,
    correlation_id TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS gate_records_project_time ON gate_records(project_id, recorded_at);
CREATE INDEX IF NOT EXISTS gate_records_source ON gate_records(source_type, source_id);

CREATE TABLE IF NOT EXISTS doc_jobs (
    doc_job_id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL REFERENCES projects(project_id),
    task_id TEXT NOT NULL DEFAULT '',
    type TEXT NOT NULL,
    status TEXT NOT NULL,
    facts_json TEXT NOT NULL,
    result_json TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS doc_versions (
    doc_version_id TEXT PRIMARY KEY,
    doc_job_id TEXT NOT NULL REFERENCES doc_jobs(doc_job_id) ON DELETE CASCADE,
    project_id TEXT NOT NULL REFERENCES projects(project_id),
    version_label TEXT NOT NULL,
    source_commit TEXT NOT NULL DEFAULT '',
    object_id TEXT NOT NULL,
    content_sha256 TEXT NOT NULL,
    dependency_refs_json TEXT NOT NULL DEFAULT '[]',
    validation_summary_json TEXT NOT NULL DEFAULT '{}',
    status TEXT NOT NULL CHECK(status IN ('draft','validated','approved','published','stale','superseded')),
    created_at TEXT NOT NULL,
    UNIQUE(doc_job_id,version_label),
    UNIQUE(project_id,content_sha256)
);

CREATE TABLE IF NOT EXISTS doc_publications (
    publication_id TEXT PRIMARY KEY,
    doc_job_id TEXT NOT NULL REFERENCES doc_jobs(doc_job_id),
    doc_version_id TEXT REFERENCES doc_versions(doc_version_id),
    operation_id TEXT REFERENCES operations(operation_id),
    target TEXT NOT NULL,
    version TEXT NOT NULL,
    status TEXT NOT NULL,
    approval_id TEXT NOT NULL DEFAULT '',
    target_digest TEXT NOT NULL DEFAULT '',
    public_url TEXT NOT NULL DEFAULT '',
    previous_publication_id TEXT NOT NULL DEFAULT '',
    authoritative INTEGER NOT NULL DEFAULT 0 CHECK(authoritative IN (0,1)),
    created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS deliveries (
    delivery_id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL REFERENCES projects(project_id),
    requirement_baseline_id TEXT NOT NULL REFERENCES requirement_baselines(baseline_id),
    source_commit TEXT NOT NULL,
    firmware_hash TEXT NOT NULL,
    acceptance_run_id TEXT NOT NULL REFERENCES validator_runs(validator_run_id),
    documentation_version TEXT NOT NULL,
    known_issues_json TEXT NOT NULL DEFAULT '[]',
    evidence_index_json TEXT NOT NULL,
    manifest_json TEXT NOT NULL,
    delivery_status TEXT NOT NULL,
    user_decision TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS events (
    sequence INTEGER PRIMARY KEY AUTOINCREMENT,
    event_id TEXT NOT NULL UNIQUE,
    aggregate_type TEXT NOT NULL,
    aggregate_id TEXT NOT NULL,
    aggregate_version INTEGER NOT NULL DEFAULT 0,
    project_id TEXT NOT NULL DEFAULT '',
    task_id TEXT NOT NULL DEFAULT '',
    event_type TEXT NOT NULL,
    actor_type TEXT NOT NULL,
    actor_id TEXT NOT NULL,
    payload_json TEXT NOT NULL,
    created_at TEXT NOT NULL,
    correlation_id TEXT NOT NULL,
    causation_id TEXT NOT NULL DEFAULT '',
    payload_schema_version INTEGER NOT NULL DEFAULT 1
);

CREATE INDEX IF NOT EXISTS events_project_sequence ON events(project_id, sequence);
CREATE INDEX IF NOT EXISTS events_correlation ON events(correlation_id);
CREATE TABLE IF NOT EXISTS outbox (
    outbox_id INTEGER PRIMARY KEY AUTOINCREMENT,
    event_id TEXT NOT NULL UNIQUE REFERENCES events(event_id) ON DELETE CASCADE,
    topic TEXT NOT NULL DEFAULT 'domain_event',
    status TEXT NOT NULL DEFAULT 'pending' CHECK(status IN ('pending','delivered')),
    attempts INTEGER NOT NULL DEFAULT 0,
    available_at TEXT NOT NULL,
    delivered_at TEXT,
    last_error TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS outbox_pending
ON outbox(status,available_at,outbox_id);
