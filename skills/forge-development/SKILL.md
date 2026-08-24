---
name: forge-development
description: Develop, test, package, restore, or continue the Forge multi-AI embedded Supervisor repository. Use for Forge Go orchestration, React/Tauri UI, Worker Provider, isolated Worktree, LYNX Runner adapter, Validator, gate ledger, migration, release, and acceptance work.
---

# Forge Development

Work from the Forge repository root. Read `AGENTS.md`, `README.md`, and the files relevant to the requested subsystem before editing.

## Preserve the boundaries

- Keep Forge independent from LYNX. Never edit, embed, start, stop, or bypass LYNX; integrate only through the external loopback MCP Runner contract.
- Keep every writable Worker in a unique Git Worktree. Keep review workspaces detached and read-only.
- Never convert simulated evidence into an authoritative gate. Require persisted real Evidence for `authoritative=true`.
- Keep build, flash, power, hardware, production documentation, merge, and release actions behind the existing policy, lease, Validator, and approval controls.
- Never commit runtime databases, tokens, credentials, Worker logs, downloaded artifacts, build outputs, or `data/`.

## Follow the implementation workflow

1. Inspect the current Git state and preserve unrelated work.
2. Trace the requirement through domain state, service logic, API, frontend, and evidence/audit behavior.
3. Add or update deterministic tests before claiming the behavior works.
4. Use structured Worker output schemas from `schemas/`; do not accept free-form success claims.
5. Run focused tests during development, then run the full verification set before handoff.
6. Update acceptance and migration documentation when behavior, packaging, configuration, or safety boundaries change.

## Verify proportionally

Run at minimum:

```bash
gofmt -w cmd internal
go test -race ./...
go vet ./...
npm --prefix frontend run typecheck
npm --prefix frontend run build
npm --prefix frontend audit --audit-level=high
cargo test --manifest-path desktop/Cargo.toml
cargo check --manifest-path desktop/Cargo.toml
git diff --check
```

For orchestration, isolation, policy, gate, or automatic-development changes, also run `scripts/functional-validation.sh` against an isolated local Orchestrator and mock Runner. Keep all resulting gates explicitly non-authoritative unless real evidence exists.

For packaging changes, run `scripts/build-sidecar.sh` and the relevant Tauri bundle command. Build Windows installers on Windows and sign them there.

## Restore on another system

Read `references/project-map.md`, then follow `docs/development/SYSTEM_MIGRATION.md`. Validate Provider authentication without printing tokens. The app may discover `codex` and `claude` from `PATH`; otherwise set `FORGE_CODEX_BIN` and `FORGE_CLAUDE_BIN`.
