package domain

import (
	"encoding/json"
	"time"
)

type ProjectStatus string

const (
	ProjectCreated         ProjectStatus = "created"
	ProjectBaselinePending ProjectStatus = "baseline_pending"
	ProjectReady           ProjectStatus = "ready"
	ProjectActive          ProjectStatus = "active"
	ProjectValidating      ProjectStatus = "validating"
	ProjectDeliveryReady   ProjectStatus = "delivery_ready"
	ProjectAwaitingUser    ProjectStatus = "awaiting_user_acceptance"
	ProjectAccepted        ProjectStatus = "accepted"
	ProjectReleased        ProjectStatus = "released"
	ProjectPaused          ProjectStatus = "paused"
	ProjectBlocked         ProjectStatus = "blocked"
)

type TaskStatus string

const (
	TaskDraft          TaskStatus = "draft"
	TaskReady          TaskStatus = "ready"
	TaskAssigned       TaskStatus = "assigned"
	TaskRunning        TaskStatus = "running"
	TaskResultReceived TaskStatus = "result_received"
	TaskValidating     TaskStatus = "validating"
	TaskPassed         TaskStatus = "passed"
	TaskCompleted      TaskStatus = "completed"
	TaskRetryWaiting   TaskStatus = "retry_waiting"
	TaskBlocked        TaskStatus = "blocked"
	TaskFailed         TaskStatus = "failed"
	TaskPaused         TaskStatus = "paused"
	TaskCancelled      TaskStatus = "cancelled"
)

type WorkerStatus string

const (
	WorkerCreated          WorkerStatus = "created"
	WorkerStarting         WorkerStatus = "starting"
	WorkerRunning          WorkerStatus = "running"
	WorkerWaitingTool      WorkerStatus = "waiting_tool"
	WorkerResultReady      WorkerStatus = "result_ready"
	WorkerCompleted        WorkerStatus = "completed"
	WorkerInterrupted      WorkerStatus = "interrupted"
	WorkerTimedOut         WorkerStatus = "timed_out"
	WorkerProviderError    WorkerStatus = "provider_error"
	WorkerPermissionDenied WorkerStatus = "permission_denied"
	WorkerTerminated       WorkerStatus = "terminated"
	WorkerOrphaned         WorkerStatus = "orphaned"
	WorkerRecoveryRequired WorkerStatus = "recovery_required"
)

type Project struct {
	ID                    string        `json:"project_id"`
	Name                  string        `json:"name"`
	Status                ProjectStatus `json:"status"`
	RepositoryURL         string        `json:"repository_url"`
	DefaultBranch         string        `json:"default_branch"`
	SDKHostID             string        `json:"sdk_host_id"`
	BoardProfileID        string        `json:"board_profile_id"`
	RequirementBaselineID string        `json:"requirement_baseline_id,omitempty"`
	AcceptanceSpecID      string        `json:"acceptance_spec_id,omitempty"`
	DocsTarget            string        `json:"docs_target,omitempty"`
	CreatedAt             time.Time     `json:"created_at"`
	UpdatedAt             time.Time     `json:"updated_at"`
}

type RequirementBaseline struct {
	ID               string          `json:"baseline_id"`
	ProjectID        string          `json:"project_id"`
	Version          string          `json:"version"`
	SourceFile       string          `json:"source_file,omitempty"`
	SHA256           string          `json:"sha256"`
	Content          string          `json:"content"`
	FeatureList      json.RawMessage `json:"feature_list,omitempty"`
	Constraints      json.RawMessage `json:"constraints,omitempty"`
	AcceptanceSpecID string          `json:"acceptance_spec_id,omitempty"`
	Supersedes       string          `json:"supersedes,omitempty"`
	ConfirmedBy      string          `json:"confirmed_by,omitempty"`
	ConfirmedAt      *time.Time      `json:"confirmed_at,omitempty"`
	CreatedAt        time.Time       `json:"created_at"`
}

type Task struct {
	ID                 string          `json:"task_id"`
	ProjectID          string          `json:"project_id"`
	Title              string          `json:"title"`
	Type               string          `json:"type"`
	Priority           string          `json:"priority"`
	Status             TaskStatus      `json:"status"`
	RequirementRefs    []string        `json:"requirement_refs,omitempty"`
	Dependencies       []string        `json:"dependencies,omitempty"`
	AllowedProviders   []string        `json:"allowed_providers,omitempty"`
	RequiredValidators []string        `json:"required_validators,omitempty"`
	RiskLevel          string          `json:"risk_level"`
	Metadata           json.RawMessage `json:"metadata,omitempty"`
	CreatedAt          time.Time       `json:"created_at"`
	UpdatedAt          time.Time       `json:"updated_at"`
}

type WorkerRun struct {
	ID               string          `json:"worker_run_id"`
	Provider         string          `json:"provider"`
	ProjectID        string          `json:"project_id"`
	TaskID           string          `json:"task_id"`
	RoleProfile      string          `json:"role_profile"`
	WorkspaceID      string          `json:"workspace_id"`
	InputPromptHash  string          `json:"input_prompt_hash"`
	AllowedTools     []string        `json:"allowed_tools"`
	ForbiddenTools   []string        `json:"forbidden_tools,omitempty"`
	Status           WorkerStatus    `json:"status"`
	SessionID        string          `json:"session_id,omitempty"`
	StructuredResult json.RawMessage `json:"structured_result,omitempty"`
	Error            string          `json:"error,omitempty"`
	RetryOf          string          `json:"retry_of,omitempty"`
	StartedAt        *time.Time      `json:"started_at,omitempty"`
	EndedAt          *time.Time      `json:"ended_at,omitempty"`
	CreatedAt        time.Time       `json:"created_at"`
}

type Workspace struct {
	ID          string     `json:"workspace_id"`
	ProjectID   string     `json:"project_id"`
	TaskID      string     `json:"task_id"`
	Mode        string     `json:"mode"`
	Path        string     `json:"path"`
	BaseCommit  string     `json:"base_commit"`
	Branch      string     `json:"branch"`
	WriteOwner  string     `json:"write_owner,omitempty"`
	Status      string     `json:"status"`
	CreatedAt   time.Time  `json:"created_at"`
	DestroyedAt *time.Time `json:"destroyed_at,omitempty"`
}

type Event struct {
	Sequence      int64           `json:"sequence"`
	ID            string          `json:"event_id"`
	AggregateType string          `json:"aggregate_type"`
	AggregateID   string          `json:"aggregate_id"`
	ProjectID     string          `json:"project_id,omitempty"`
	TaskID        string          `json:"task_id,omitempty"`
	Type          string          `json:"event_type"`
	ActorType     string          `json:"actor_type"`
	ActorID       string          `json:"actor_id"`
	Payload       json.RawMessage `json:"payload"`
	CreatedAt     time.Time       `json:"created_at"`
	CorrelationID string          `json:"correlation_id"`
	CausationID   string          `json:"causation_id,omitempty"`
}

type Lease struct {
	ID           string     `json:"lease_id"`
	ProjectID    string     `json:"project_id"`
	TaskID       string     `json:"task_id"`
	ResourceType string     `json:"resource_type"`
	ResourceID   string     `json:"resource_id"`
	Purpose      string     `json:"purpose"`
	Status       string     `json:"status"`
	ExpiresAt    time.Time  `json:"expires_at"`
	ReleasedAt   *time.Time `json:"released_at,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
}

type ValidatorResult struct {
	RuleID       string          `json:"rule_id"`
	Status       string          `json:"status"`
	Message      string          `json:"message"`
	EvidenceRefs []string        `json:"evidence_refs,omitempty"`
	Details      json.RawMessage `json:"details,omitempty"`
}

type SupervisorDecision struct {
	ID                 string          `json:"decision_id"`
	ProjectID          string          `json:"project_id"`
	TaskID             string          `json:"task_id,omitempty"`
	Action             string          `json:"action"`
	Provider           string          `json:"provider,omitempty"`
	RoleProfile        string          `json:"role_profile,omitempty"`
	Reason             string          `json:"reason"`
	RequiredInputs     []string        `json:"required_inputs,omitempty"`
	AllowedTools       []string        `json:"allowed_tools,omitempty"`
	CompletionContract json.RawMessage `json:"completion_contract,omitempty"`
}

type Operation struct {
	ID             string          `json:"operation_id"`
	Kind           string          `json:"kind"`
	ProjectID      string          `json:"project_id,omitempty"`
	TaskID         string          `json:"task_id,omitempty"`
	RiskLevel      string          `json:"risk_level"`
	Status         string          `json:"status"`
	Parameters     json.RawMessage `json:"parameters"`
	ParametersHash string          `json:"parameters_hash"`
	CorrelationID  string          `json:"correlation_id"`
	Error          string          `json:"error,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
}
