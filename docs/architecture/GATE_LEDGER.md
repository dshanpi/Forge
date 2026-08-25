# 门禁账本

门禁账本是追加式事实记录，不覆盖历史结果。每条记录绑定项目、可选任务、门禁键、来源、环境、证据引用和 correlation ID。

## 权威规则

- `simulated`：允许记录 pass/fail/blocked/inconclusive，但永远 `authoritative=false`。
- `unspecified`：永远非权威，用于尚未分类的诊断事实。
- `real`：只有 `status=pass` 且每个 Evidence ID 已经在同一项目持久化、并由其可信生产者显式标记为权威来源时，系统才计算为 `authoritative=true`。
- 客户端不能直接提交 authoritative 字段；该值由后端计算。
- 模拟 Runner、模拟 Provider 或模拟构建不得解除真实 HIL、正式发布、正式文档发布门禁。

## 当前门禁键

| 门禁 | 含义 |
| --- | --- |
| WORKER-CONTRACT-001 | Worker 结构化结果合同 |
| WORKSPACE-ISOLATION-001 | 独立 Git Worktree 隔离 |
| RUNNER-SCOPE-001 | 外部 Runner 工具清单与稳定作用域 |
| RELEASE-REAL-HIL | 真实板卡、固件、日志和测试证据 |

API 提供 `POST /api/v1/gates` 和按项目过滤的 `GET /api/v1/gates?project_id=...`。每次写入同时追加 `gate.recorded` 事件。
