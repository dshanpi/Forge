# Forge project map

| Area | Location | Notes |
| --- | --- | --- |
| Go entrypoint | `cmd/lynx-orchestrator/` | Creates stores, providers, adapters, API server |
| Domain/state machines | `internal/domain/` | Project, Task, Worker states and transitions |
| Orchestration | `internal/service/` | Baselines, DAG, automation, Worker, policy-facing services |
| AI Providers | `internal/worker/` | Simulated and real Codex/Claude CLI providers |
| Git isolation | `internal/workspace/` | Mirror repositories and isolated Worktrees |
| LYNX boundary | `internal/lynx/`, `internal/mcpclient/` | External loopback MCP only |
| Persistence | `internal/store/` | SQLite schema, events, restart reconciliation |
| HTTP/events | `internal/api/` | REST and authenticated WebSocket |
| UI | `frontend/src/` | React/TypeScript Forge screens |
| Desktop | `desktop/` | Tauri shell, Go sidecar lifecycle and packaging |
| Contracts | `schemas/` | Supervisor and Worker JSON schemas |
| Tests/gates | `scripts/`, `docs/acceptance/` | Functional simulation and evidence reports |

Primary architectural references:

- `docs/architecture/EXTERNAL_LYNX_RUNNER.md`
- `docs/architecture/GATE_LEDGER.md`
- `docs/acceptance/REQUIREMENTS_TRACEABILITY.md`
- `docs/acceptance/FUNCTIONAL_VALIDATION_20260824.md`
