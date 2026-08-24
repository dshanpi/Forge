# Forge 源码备份清单

## 仓库包含

- Go Orchestrator、SQLite schema、REST/WebSocket API；
- Supervisor 自动需求分解和执行闭环；
- Codex/Claude CLI 与模拟 Worker Provider；
- Git Worktree 隔离、外部 LYNX Runner、租约、Policy、Validator、Gate、Docs 与 Delivery 服务；
- React/TypeScript UI 和 Tauri 2 桌面壳；
- JSON Schema、示例配置、测试脚本和验收文档；
- `skills/forge-development` 和根目录 `AGENTS.md`；
- Go、npm、Cargo 锁定文件。

## 明确排除

- `data/` 下的 SQLite、仓库镜像、Worktree、证据、固件和功能测试结果；
- `frontend/node_modules`、`frontend/dist`；
- `desktop/target`、sidecar 二进制和生成 schema；
- `.env`、API Key、OAuth Token、SSH/Git/发布凭据；
- LYNX 源码和 LYNX 运行数据；
- 用户项目源码及其 AI Worker 工作区。

## 最后验证基线

- 模拟功能回归：`FUNC-20260824T025719Z`，63 PASS / 0 FAIL；
- 提交前工程门禁：`go test -race ./...`、`go vet ./...`、前端 typecheck/build/audit、`cargo test`、`cargo check` 全部通过；
- Codex CLI 与 Claude Code CLI：已发现并验证登录状态；
- DocsAgent：模拟；
- 真实硬件/HIL：未验证，发布门禁保持阻塞；
- Linux Forge DEB：已成功构建，安装/卸载仍需干净系统验证。
