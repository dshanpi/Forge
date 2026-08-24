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
    status TEXT NOT NULL,
    created_by TEXT NOT NULL,
    created_at TEXT NOT NULL,
    decided_at TEXT
);

CREATE TABLE IF NOT EXISTS tasks (
    task_id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL REFERENCES projects(project_id),
    title TEXT NOT NULL,
    type TEXT NOT NULL,
    priority TEXT NOT NULL,
    status TEXT NOT NULL,
    requirement_refs_json TEXT NOT NULL DEFAULT '[]',
    allowed_providers_json TEXT NOT NULL DEFAULT '[]',
    required_validators_json TEXT NOT NULL DEFAULT '[]',
    risk_level TEXT NOT NULL,
    metadata_json TEXT NOT NULL DEFAULT '{}',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS task_dependencies (
    task_id TEXT NOT NULL REFERENCES tasks(task_id) ON DELETE CASCADE,
    depends_on_task_id TEXT NOT NULL REFERENCES tasks(task_id),
    PRIMARY KEY(task_id, depends_on_task_id),
    CHECK(task_id <> depends_on_task_id)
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
    started_at TEXT,
    ended_at TEXT,
    created_at TEXT NOT NULL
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
    expires_at TEXT NOT NULL,
    released_at TEXT,
    created_at TEXT NOT NULL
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
    metadata_json TEXT NOT NULL DEFAULT '{}',
    created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS validator_runs (
    validator_run_id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL REFERENCES projects(project_id),
    task_id TEXT NOT NULL DEFAULT '',
    acceptance_spec_id TEXT NOT NULL,
    status TEXT NOT NULL,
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

CREATE TABLE IF NOT EXISTS doc_publications (
    publication_id TEXT PRIMARY KEY,
    doc_job_id TEXT NOT NULL REFERENCES doc_jobs(doc_job_id),
    target TEXT NOT NULL,
    version TEXT NOT NULL,
    status TEXT NOT NULL,
    approval_id TEXT NOT NULL DEFAULT '',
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
    project_id TEXT NOT NULL DEFAULT '',
    task_id TEXT NOT NULL DEFAULT '',
    event_type TEXT NOT NULL,
    actor_type TEXT NOT NULL,
    actor_id TEXT NOT NULL,
    payload_json TEXT NOT NULL,
    created_at TEXT NOT NULL,
    correlation_id TEXT NOT NULL,
    causation_id TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS events_project_sequence ON events(project_id, sequence);
CREATE INDEX IF NOT EXISTS events_correlation ON events(correlation_id);
