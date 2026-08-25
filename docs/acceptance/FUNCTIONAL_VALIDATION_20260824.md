# Project Supervisor 功能验证报告

## 结论

最终模拟功能回归运行 `FUNC-20260824T121451Z` 共执行 66 项检查，结果为 66 PASS、0 FAIL。覆盖需求生成五节点任务 DAG、确认基线并自动启动三个隔离 Worker、结构化结果进入确定性验证门禁，以及调度 Ready 判定。Go、React/TypeScript、Rust/Tauri 的静态检查、单元测试和构建均通过。

本报告中的功能门禁均为 `simulated`、`authoritative=false`。没有真实开发板、SDK Host 和外部 LYNX Runner 证据，因此 `RELEASE-REAL-HIL` 保持 `blocked`，当前版本不得作为正式硬件交付通过。

## 验证覆盖

| 分组 | 结果 | 主要检查 |
| --- | --- | --- |
| 鉴权与 API | PASS | 未授权拒绝、Token 鉴权、事件查询 |
| 四项目隔离 | PASS | Alpha/Beta/Gamma/Delta 独立 Project Lane、跨项目依赖拒绝 |
| 需求基线 | PASS | 创建、确认、确认后不可静默覆盖 |
| Task/Worker/Workspace | PASS | DAG、状态变更、Codex/Claude 模拟 Worker、结构化结果、独立 Worktree |
| Runner 与租约 | PASS | Runner 注册/检查、项目作用域拒绝、远端 endpoint 拒绝、租约互斥与释放 |
| HardwareTestPlan | PASS | 固定 Artifact/Board/Lease/fencing，逐步执行、审批暂停、原始日志 Evidence、模拟证据非权威 |
| Policy 与审批 | PASS | High 风险待审批、幂等重放、幂等参数冲突、Critical 默认拒绝 |
| Validator | PASS | pass、fail、inconclusive 分支 |
| Docs | PASS | 文档状态机、非法状态转换拒绝 |
| Delivery | PASS | 验证未齐时拒绝创建交付 |
| 门禁台账 | PASS | 模拟结果非权威、真实门禁缺证据拒绝、HIL 门禁阻塞 |
| Desktop | PASS | App 启动/停止/重启、sidecar 随 App 生命周期退出、四项目 UI、实时 WebSocket |
| Supervisor 自动开发 | PASS | 计划预览无副作用、确认后创建基线、五节点 DAG、一个可写与两个只读 Worktree、三个 Worker 自动启动 |
| CLI Provider 探测 | PASS | 已发现并注册本机 Codex 与 Claude Code，均已登录；默认计划优先真实 CLI，显式 `-sim` 保持全链路模拟 |

完整逐项结果由本次隔离测试写入 `/tmp/forge-functional-final-v14-reports/FUNC-20260824T121451Z.json`，不提交运行数据到仓库。

## 本轮发现并修复

1. 重复创建同一 Worktree 原返回 HTTP 500。现使用明确冲突错误并返回 HTTP 409，同时增加回归测试。
2. Tauri WebView 的 `tauri.localhost` Origin 原未被实时事件 WebSocket 白名单接受。现仅精确放行该桌面 Origin，并增加真实 WebSocket 握手测试。
3. 前端替换订阅时，旧 WebSocket 的延迟关闭事件可能覆盖新连接成功状态，导致界面错误显示“Orchestrator 离线”。现清理旧订阅前解除状态回调；最终截图显示“Orchestrator 已连接”。

## 自动化检查

- `go test -race ./...`：PASS。
- `go vet ./...`：PASS。
- `npm --prefix frontend run typecheck`：PASS。
- `npm --prefix frontend run build`：PASS。
- `npm --prefix frontend audit --audit-level=high`：PASS，0 vulnerabilities。
- `cargo test --manifest-path desktop/Cargo.toml`：PASS。
- `cargo check --manifest-path desktop/Cargo.toml`：PASS。
- Tauri Linux DEB 构建：PASS。

## 证据与产物

- 最终功能回归：`/tmp/forge-functional-final-v14-reports/FUNC-20260824T121451Z.json`（模拟、非权威、仓库外临时数据）
- 桌面生命周期运行：`data/functional-reports/FUNC-20260824T015003Z.json`
- Supervisor 页面截图：`data/functional-reports/FORGE-SUPERVISOR-PAGE-20260824.png`
- Linux 安装包：`desktop/target/release/bundle/deb/Forge_0.1.0_amd64.deb`
- 安装包 SHA256：`c035e4752991e560ba3c2b4c32f7f4b00d1a83b093285aeb7ab7f11734c499d7`

## 未验证项

- 真实 Codex、Claude Code 会话已完成二进制发现、登录状态和调度计划验证，但尚未在本报告中执行计费模型任务；DocsAgent 仍为模拟 Provider。
- 外部 LYNX MCP Runner、真实板卡、USB/串口/ADB/SWD、电源和烧录。
- 真实 Ubuntu SDK Host 编译及固件下载、Hash 绑定与板上功能测试。
- 四个真实 Git 仓库和真实 Requirement Baseline。
- docs.100ask.net 正式发布流程。
- Windows 10/11 安装、签名、升级和卸载。
- Linux DEB 在干净系统上的安装/卸载测试。

以上项目必须获得对应真实环境与证据后才能把门禁标记为 `authoritative=true`。
