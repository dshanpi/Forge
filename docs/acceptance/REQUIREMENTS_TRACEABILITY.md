# Project Supervisor 需求追踪

| REQ-ID | 状态 | 实现 | 自动证据 | 真实环境证据 |
| --- | --- | --- | --- | --- |
| REQ-AI-101 | 开发中 | 四项目 Project、Baseline、Task DAG、Supervisor Decision | `internal/service/orchestrator_test.go` | NOT VERIFIED：尚未导入四个真实项目 |
| REQ-AI-102 | 开发中 | Worker Provider 合同、独立 Workspace、并发配额、结构化结果 | Service/Workspace tests | NOT VERIFIED：真实 Codex/Claude Provider 未启用 |
| REQ-SEC-101 | 待验收 | Allowed tools、风险策略、审批 Hash、幂等 Operation | Policy/API tests | Windows 低权限身份沙箱 NOT VERIFIED |
| REQ-HIL-101 | 开发中 | Board/Profile/Lease/Firmware/Approval 预检、外部 MCP Runner 作用域校验 | 烧录绑定与 Runner 合同测试 | NOT VERIFIED：外部 LYNX MCP 与实板未连接 |
| REQ-VAL-101 | 待验收 | 确定性 Validator 与 inconclusive 非通过语义 | Validator tests | 自定义项目测试待导入 |
| REQ-DOC-101 | 待验收 | Docs Job 状态机、预览版本门禁 | `TestDeliveryRequiresAndBindsAllFacts` | docs.100ask.net Provider NOT VERIFIED |
| REQ-DEL-101 | 待验收 | Delivery 对 Baseline、commit、固件、Validator、文档、Evidence、租约的绑定 | `TestDeliveryRequiresAndBindsAllFacts` | 正式 Release/发布 NOT VERIFIED |
| REQ-NFR-101 | 待验收 | SQLite WAL、事务事件、WebSocket 游标、重启协调 | API/Service tests | Windows 重启和压力测试 NOT VERIFIED |
| REQ-UI-101 | 待验收 | React/TypeScript 四项目总览、任务、Provider、Runner、事件和离线状态 | `npm run build` | 桌面打包与视觉截图 NOT VERIFIED |

## 受保护的现有 LYNX 基线

- `BASE-HW-001`：硬件动作继续经过现有进程级 `hardware_safety`，失败不自动重试。
- `BASE-ARCH-001`：Linux/SDK 与 MCU 领域不合并。
- `BASE-AI-001`：AI 只提出枚举动作，Policy 与 Validator 决定执行和成功。
- `BASE-CRED-001`：凭据不进入 SQLite、事件或普通配置。
- `BASE-TASK-001`：task/run/session/correlation 因果链可查询。
- `BASE-REL-001`：开发运行不能表述为正式发布就绪。

本文件中的“待验收”只表示软件实现已具备相应合同，不表示真实硬件、安装包、发布渠道或 HIL 已通过。
