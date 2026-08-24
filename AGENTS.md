# Forge repository instructions

## Product boundary

Forge is an independent multi-AI embedded-development Supervisor. Do not modify the LYNX source tree. Use LYNX only through the external loopback MCP Runner adapter and its registered project/board scope.

## Safety invariants

- One writable Worker per unique Worktree; review Workers are detached and read-only.
- No cross-project write, context, artifact, board, lease, or publication scope.
- AI output is never acceptance evidence by itself.
- Simulated results remain `authoritative=false`.
- Flash, power, production publication, production merge, and official release require the configured policy and approval path.
- Do not commit credentials, tokens, runtime databases, artifacts, logs, `data/`, dependency directories, or build outputs.

## Required verification

Run `go test -race ./...`, `go vet ./...`, frontend typecheck/build/audit, Rust test/check, and `git diff --check` before handoff. Run `scripts/functional-validation.sh` for orchestration or safety changes and keep its results explicitly simulated.

## Migration

Follow `docs/development/SYSTEM_MIGRATION.md`. The repository-local reusable Codex skill is `skills/forge-development/`.
