# 外部 LYNX Runner 合同

Project Supervisor 与 LYNX 是两个独立软件。Supervisor 不修改 LYNX 源码，不嵌入其进程，不负责启动、停止或升级 LYNX，也不直接操作 USB、串口、ADB、CH347、探针或烧录工具。

## 注册

1. 用户在 LYNX 中选择已保存的项目和设备，并启动该设备专属 MCP 通道。
2. 用户向 Supervisor 注册回环 `http://127.0.0.1:<port>/mcp` 地址及 Supervisor 的 `project_id`、`board_id`。
3. Supervisor 初始化 MCP，会列出工具并调用只读状态工具。
4. Linux 通道必须提供 `lynx_workbench_status`、`lynx_flash_capabilities`、`lynx_start_flash` 和 `lynx_workbench_task_status`；MCU 通道只能公开 `lynx_mcu_*` 工具。
5. Supervisor 保存稳定作用域字段和工具清单的 SHA-256。作用域变化后通道进入 `scope_changed`，必须由用户明确重新注册。

Supervisor 仅接受带显式端口的回环 HTTP `/mcp` 地址，避免将本机硬件控制面暴露为远程服务。

## 硬件调用顺序

1. Supervisor 先持久化 Operation、参数 Hash、correlation ID 和 Policy 结论。
2. 高风险动作经用户审批后，验证 Project、Task、BoardProfile、BoardInstance、Artifact、Lease 与当前 fencing token。
3. 每次调用前重新核对 LYNX 工具清单与作用域指纹。
4. 按 LYNX 公布的工作流调用能力探测、目标扫描、启动和任务状态轮询。
5. `lynx_start_flash`、电源写操作及后续硬件写工具必须接收 `leaseId` 和 `fencingToken`；Runner 必须拒绝小于其已观察最大值的 token。LYNX 内部的 `hardware_safety` 和固定 board scope 是最终硬件门禁；Supervisor 不尝试绕过它们。
6. 只有确定性终态和持久化证据可以完成 Operation，失败不自动重试。Runner 响应必须显式返回 `authoritative`；模拟、缺省或无法确认的响应均按 `false` 处理。
7. Runner 返回的 `raw_log_path` 会复制到 Forge 内容寻址对象库并形成 Evidence；真实动作完成但日志无法持久化时，Operation 进入 `recovery_required`。

## HardwareTestPlan

HardwareTestPlan 固定 Project、Task、Firmware Artifact、Board、Lease 与 fencing token，并按顺序组织 flash、power cycle、serial capture 和确定性 Validator。每次 API 调用最多推进一个步骤，使审批、取消和恢复都落在持久化安全点。任一步骤失败或状态未知时，剩余步骤全部 blocked；Supervisor 重启会撤销租约并阻断未完成计划，不能从旧 token 继续。

## 域隔离与恢复

- Linux/SDK 通道只允许 `lynx_*`，MCU 通道只允许 `lynx_mcu_*`，两者不合并。
- 不调用 LYNX 的 Python 测试 HTTP 路由，不提供直接硬件回退路径。
- MCP 连接中断或 Supervisor 重启时，已经启动但终态未知的硬件 Operation 进入 `recovery_required`，并保存远端 taskId。
- Supervisor 重启会撤销仍为 active 的本地硬件租约并提升资源 fencing token；旧进程即使稍后恢复也不能继续操作。
- 恢复阶段只能查询远端任务事实；未经操作员重新判断和新审批，不得再次烧录、断电或复位。
