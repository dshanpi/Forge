export type ProjectStatus = "created" | "baseline_pending" | "ready" | "active" | "validating" | "delivery_ready" | "awaiting_user_acceptance" | "accepted" | "released" | "paused" | "blocked";

export interface Project {
  project_id: string;
  name: string;
  status: ProjectStatus;
  repository_url: string;
  default_branch: string;
  sdk_host_id: string;
  board_profile_id: string;
  requirement_baseline_id?: string;
  acceptance_spec_id?: string;
  docs_target?: string;
  created_at: string;
  updated_at: string;
}

export interface Task {
  task_id: string;
  project_id: string;
  baseline_id: string;
  title: string;
  objective: string;
  type: string;
  priority: string;
  status: string;
  write_scope: string[];
  expected_outputs: Record<string, unknown>;
  risk_level: string;
  allowed_providers: string[];
  required_validators: string[];
  max_attempts: number;
  attempt_count: number;
  no_progress_count: number;
  version: number;
}

export interface LynxEvent {
  sequence: number;
  event_id: string;
  project_id?: string;
  task_id?: string;
  event_type: string;
  actor_type: string;
  actor_id: string;
  created_at: string;
  correlation_id: string;
  payload: unknown;
}

export interface ProviderCapabilities {
  available: boolean;
  mode: "simulation" | "cli" | "remote";
  streaming: boolean;
  interrupt: boolean;
  continue: boolean;
  structured_output: boolean;
  tools: string[];
}

export interface RunnerChannel {
  channel_id: string;
  runner_id: string;
  name: string;
  project_id: string;
  board_id: string;
  domain: "linux" | "mcu";
  endpoint: string;
  status: "online" | "offline" | "scope_changed" | "unchecked";
  last_error: string;
  last_checked_at: string;
}

export interface GateRecord {
  gate_record_id: string;
  project_id: string;
  task_id: string;
  gate_key: string;
  gate_type: string;
  status: "pass" | "fail" | "blocked" | "inconclusive";
  environment: "simulated" | "real" | "unspecified";
  authoritative: boolean;
  source_type: string;
  source_id: string;
  recorded_at: string;
}

export interface PlannedTask {
  key: string;
  title: string;
  type: string;
  priority: string;
  provider?: string;
  role_profile?: string;
  risk_level: string;
  read_only: boolean;
  auto_start: boolean;
  dependencies?: string[];
  required_validators?: string[];
}

export interface SupervisorPlan {
  project_id: string;
  requirement: string;
  features: string[];
  constraints: string[];
  acceptance_criteria: string[];
  tasks: PlannedTask[];
  provider_modes: Record<string, string>;
}

export interface AutomationTaskResult {
  task_id: string;
  key: string;
  title: string;
  status: string;
  workspace_id?: string;
  worker_run_id?: string;
  error?: string;
}

export interface AutomationResult {
  automation_id: string;
  project_id: string;
  baseline_id: string;
  status: "running" | "partial";
  simulation: boolean;
  tasks: AutomationTaskResult[];
  next_gate: string;
}

export interface BuildRun {
  build_run_id: string;
  project_id: string;
  task_id: string;
  source_commit: string;
  build_profile_id: string;
  build_profile_version: number;
  execution: "local" | "ssh";
  status: string;
  exit_code?: number;
  log_artifact_id?: string;
  error_code?: string;
  error_message?: string;
  created_at: string;
}

export interface Operation {
  operation_id: string;
  kind: string;
  project_id: string;
  task_id?: string;
  risk_level: string;
  status: string;
  parameters_hash: string;
  error?: string;
  created_at: string;
}

export interface WorkflowRow {
  id: string;
  project_id: string;
  task_id?: string;
  kind: string;
  status: string;
  detail: string;
  payload: Record<string, unknown>;
  created_at: string;
  updated_at?: string;
}

export interface StructuredSupervisorRun {
  supervisor_run_id: string;
  scope: "global" | "project";
  project_id?: string;
  snapshot_version: number;
  status: string;
  snapshot?: { snapshot_id: string; projects: unknown[]; global: Record<string, unknown>; policies: Record<string, unknown> };
}
