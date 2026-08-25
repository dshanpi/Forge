# Forge

面向嵌入式多项目 AI 开发、硬件验证、文档和交付的独立本地系统。后端使用 Go，前端使用 React/TypeScript。现有 LYNX 仅作为外部 Hardware Runner：Supervisor 不修改、不嵌入、不启动或停止 LYNX，也不重新实现设备协议。

## 当前可运行能力

- Project、不可变 Requirement Baseline、Task DAG 和状态机；
- SQLite WAL、事务内追加事件与 Outbox、correlation ID、幂等 Operation、重启 reconciliation；
- 公平调度、独占资源租约、fencing token、Worker 并发/重试/no-progress 和 Provider 生命周期合同；
- Low/Medium 自动策略、High 审批、Critical 默认拒绝；
- 自动需求工作台：需求预览、版本化基线确认、五节点 Task DAG、隔离 Worktree 和 Worker 自动启动；
- 本机 Codex CLI 与 Claude Code Provider 自动发现；模拟 Provider保留用于合同测试，模拟结果不构成验收证据；
- 固定 Commit 的本地/SSH BuildRun、内容寻址 Artifact、Hash 校验和 provenance；
- 确定性 Validator/Evidence，以及 `pass/fail/blocked/inconclusive` 聚合和来源权威性约束；
- 板卡多特征登记、烧录九项预检、外部 LYNX MCP Runner、原始日志证据与逐步 HardwareTestPlan；
- 不可变 DocVersion、stale 传播、审批发布/回滚、Requirement Trace 与 Delivery Manifest；
- REST API、带游标补放的 WebSocket 事件流和完整 React/Tauri 运维工作区。

## 启动

```bash
export LYNX_AI_TOKEN="$(openssl rand -hex 32)"
export LYNX_AI_DATA="$PWD/data"
go run ./cmd/lynx-orchestrator
```

另一个终端启动 UI：

```bash
cd frontend
npm install
VITE_LYNX_AI_TOKEN="$LYNX_AI_TOKEN" npm run dev
```

## 直接输入需求自动开发

启动 Forge 后进入默认的“Supervisor 自动开发”页面：

1. 选择目标项目和实现 Provider；
2. 输入需求，点击“生成任务方案”（该步骤无写入副作用）；
3. 审查特性、验收条件和任务 DAG；
4. 勾选基线确认，点击“确认基线并自动启动”；
5. Forge 创建一个可写实现 Worktree、两个只读审查 Worktree，并启动 Codex/Claude Worker；
6. 构建、硬件和正式发布仍受确定性 Validator、资源租约与用户审批门禁控制。

可用 `FORGE_CODEX_BIN`、`FORGE_CLAUDE_BIN` 显式指定 CLI 路径。未配置真实 Provider时，页面会清楚标记为模拟模式。

## 桌面 App

Forge 使用自己的 Tauri 2 桌面壳、应用 ID 和数据目录，不属于 LYNX，也不会启动或修改 LYNX。桌面壳负责启动 Go sidecar、生成临时认证 Token，并在退出时终止自己的 sidecar：

```bash
./scripts/build-sidecar.sh
npm --prefix frontend run desktop:build -- --bundles deb
```

Linux 安装包输出到 `desktop/target/release/bundle/deb/`。Windows 构建时使用相同 Tauri 配置生成 MSI/NSIS，但仍需在 Windows 构建机执行并完成签名验证。

开发环境可用 `SUPERVISOR_DATA_DIR` 指定独立测试数据目录；正式运行默认使用操作系统分配的 App Data 目录。

## 模拟闭环与门禁

启动后端和 `go run ./cmd/mock-lynx-runner` 后执行：

```bash
SUPERVISOR_API_TOKEN="$LYNX_AI_TOKEN" ./scripts/simulate-e2e.sh
```

测试会建立临时 Git 仓库、独立 Worktree、模拟 Worker、模拟 LYNX Runner，并把门禁写入 SQLite 和 `data/simulations/`。模拟门禁即使状态是 `pass`，`authoritative` 也固定为 `false`；真实 PASS 必须引用同项目已经持久化且来源权威的 Evidence。门禁 API 为 `GET/POST /api/v1/gates`。

服务只监听 `127.0.0.1:43127`。Token 应由启动器从系统密钥环注入，不能写入普通配置、日志或前端持久化存储。

## 验证

```bash
make verify
```

无真实板卡或已启动的 LYNX MCP 通道时，硬件与 HIL 均为 `NOT VERIFIED`，不得据此声明发布就绪。

## 现有 LYNX 集成边界

用户在现有 LYNX 中为指定项目和设备启动板卡作用域 MCP 通道，再通过 `POST /api/v1/runners` 将其回环地址注册到 Supervisor。Supervisor 在每次硬件动作前重新验证工具清单与项目/设备作用域指纹，只调用 LYNX 已公开的 `lynx_*` 工具。Linux 和 MCU 通道分别注册、严格隔离；不存在直接 USB、串口、ADB、探针或任意 Shell 的回退路径。详见 [外部 Runner 合同](docs/architecture/EXTERNAL_LYNX_RUNNER.md)。

板卡已在 Supervisor 登记且允许该项目后，可显式注册通道：

```bash
curl -X POST http://127.0.0.1:43127/api/v1/runners \
  -H "Authorization: Bearer $LYNX_AI_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"runner_id":"lynx-local","name":"K230 V3","project_id":"k230-v3","board_id":"K230-V3-01","domain":"linux","endpoint":"http://127.0.0.1:8765/mcp"}'
```

Supervisor 重启后通道会变为 `unchecked`。调用 `POST /api/v1/runners/{channel_id}/check` 完成只读健康和作用域复核后，才允许新的硬件动作。
