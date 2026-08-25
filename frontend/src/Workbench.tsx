import { useState } from "react";
import type { BuildRun, GateRecord, LynxEvent, Operation, Project, RunnerChannel, Task, WorkflowRow } from "./types";

export type WorkbenchPage = "tasks" | "workers" | "builds" | "hardware" | "docs" | "delivery" | "audit";

type Props = {
  page: WorkbenchPage;
  project?: Project;
  tasks: Task[];
  builds: BuildRun[];
  operations: Operation[];
  hardwarePlans: WorkflowRow[];
  workers: WorkflowRow[];
  docs: WorkflowRow[];
  deliveries: WorkflowRow[];
  runners: RunnerChannel[];
  gates: GateRecord[];
  events: LynxEvent[];
  onApprove: (id: string, reason: string) => Promise<void>;
  onProjectAction: (status: string) => Promise<void>;
};

const names: Record<WorkbenchPage, [string, string]> = {
  tasks: ["任务中心", "目标、写范围、重试预算和确定性门禁"],
  workers: ["Worker 运行", "Provider 会话、隔离工作区与结构化结果"],
  builds: ["构建与产物", "固定 Commit、Profile 版本、日志和 Artifact 血缘"],
  hardware: ["硬件实验室", "外部 LYNX Runner、租约、fencing 与高风险审批"],
  docs: ["DocsAgent", "事实快照、校验、预览、发布与 stale 状态"],
  delivery: ["交付验收", "固定 Manifest、证据链与仅用户可执行的签收"],
  audit: ["审批与审计", "动作摘要、权威性标记与追加式事件时间线"]
};

function Badge({ value }: { value: string }) { return <span className={`status status-${value}`}>{value}</span>; }
function Empty({ children }: { children: string }) { return <div className="table-empty">{children}</div>; }

export default function Workbench(props: Props) {
  const [reason, setReason] = useState("已核对目标、摘要和恢复说明");
  const [busy, setBusy] = useState("");
  const [message, setMessage] = useState("");
  const scoped = <T extends { project_id: string }>(items: T[]) => items.filter((item) => !props.project || item.project_id === props.project.project_id);
  const approve = async (id: string) => { setBusy(id); setMessage(""); try { await props.onApprove(id, reason); setMessage("批准已绑定到当前 Action Digest；参数变化后不可复用。"); } catch (error) { setMessage(error instanceof Error ? error.message : String(error)); } finally { setBusy(""); } };
  const [title, subtitle] = names[props.page];
  return <section className="operations-workbench">
    <div className="section-title"><div><h2>{title}</h2><p>{subtitle}</p></div>{props.project && <div className="scope-chip">作用域 · {props.project.project_id}</div>}</div>
    {props.page === "tasks" && <div className="panel"><div className="panel-head"><div><h2>任务 DAG 物化视图</h2><p>AI 声明不会改变任务验收状态</p></div></div><div className="task-table"><div className="table-row table-head"><span>优先级</span><span>任务 / Objective</span><span>写范围</span><span>尝试</span><span>状态</span></div>{scoped(props.tasks).map((task) => <div className="table-row" key={task.task_id}><b className={`priority ${task.priority.toLowerCase()}`}>{task.priority}</b><div><strong>{task.title}</strong><code>{task.objective}</code></div><span title={task.write_scope.join(", ")}>{task.write_scope.length ? task.write_scope.join(" · ") : "只读/未声明"}</span><span>{task.attempt_count}/{task.max_attempts} · NP {task.no_progress_count}</span><Badge value={task.status} /></div>)}{scoped(props.tasks).length === 0 && <Empty>当前项目没有任务。</Empty>}</div></div>}
    {props.page === "workers" && <div className="card-list">{scoped(props.workers).map((item) => <article className="panel" key={item.id}><div className="panel-head"><div><h2>{item.kind}</h2><p>{item.id}</p></div><Badge value={item.status} /></div><dl><dt>Task</dt><dd>{item.task_id || "-"}</dd><dt>Role</dt><dd>{item.detail || "-"}</dd><dt>结果属性</dt><dd>worker_claim（须由 Validator 独立验证）</dd></dl></article>)}{scoped(props.workers).length === 0 && <Empty>没有 WorkerRun。</Empty>}</div>}
    {props.page === "builds" && <div className="card-list">{scoped(props.builds).map((run) => <article className="panel" key={run.build_run_id}><div className="panel-head"><div><h2>{run.build_profile_id} · v{run.build_profile_version}</h2><p>{run.build_run_id}</p></div><Badge value={run.status} /></div><dl><dt>Source Commit</dt><dd><code>{run.source_commit}</code></dd><dt>执行位置</dt><dd>{run.execution}</dd><dt>退出码</dt><dd>{run.exit_code ?? "-"}</dd><dt>日志对象</dt><dd>{run.log_artifact_id || "尚未登记"}</dd></dl>{run.error_code && <div className="inline-error">{run.error_code} · {run.error_message}</div>}</article>)}{scoped(props.builds).length === 0 && <Empty>没有 BuildRun。</Empty>}</div>}
    {props.page === "hardware" && <><div className="card-list">{scoped(props.runners).map((runner) => <article className="panel" key={runner.channel_id}><div className="panel-head"><div><h2>{runner.name}</h2><p>{runner.board_id} · {runner.domain}</p></div><Badge value={runner.status} /></div><dl><dt>Runner</dt><dd>{runner.runner_id}</dd><dt>Endpoint</dt><dd><code>{runner.endpoint}</code></dd><dt>最近探测</dt><dd>{runner.last_checked_at}</dd></dl></article>)}{scoped(props.runners).length === 0 && <Empty>未注册外部 LYNX Runner；不会直接访问 LYNX 源码或本机串口。</Empty>}</div><div className="card-list">{scoped(props.hardwarePlans).map((plan) => <article className="panel" key={plan.id}><div className="panel-head"><div><h2>HIL · {plan.kind}</h2><p>{plan.id}</p></div><Badge value={plan.status} /></div><dl><dt>Artifact</dt><dd><code>{plan.detail}</code></dd><dt>Task</dt><dd>{plan.task_id}</dd><dt>执行原则</dt><dd>每次只推进一个安全步骤</dd></dl></article>)}{scoped(props.hardwarePlans).length === 0 && <Empty>没有 HardwareTestPlan。</Empty>}</div><ApprovalPanel operations={scoped(props.operations).filter((item) => ["flash", "power_cycle"].includes(item.kind))} reason={reason} setReason={setReason} busy={busy} approve={approve} /></>}
    {props.page === "docs" && <div className="card-list">{scoped(props.docs).map((item) => <article className="panel" key={item.id}><div className="panel-head"><div><h2>{item.kind}</h2><p>{item.id}</p></div><Badge value={item.status} /></div><dl><dt>Task</dt><dd>{item.task_id || "项目级"}</dd><dt>事实/版本</dt><dd>{item.detail || "等待 FactSnapshot"}</dd><dt>发布原则</dt><dd>预览可自动；正式发布必须审批</dd></dl></article>)}{scoped(props.docs).length === 0 && <Empty>没有 DocJob。</Empty>}</div>}
    {props.page === "delivery" && <><div className="card-list">{scoped(props.deliveries).map((item) => <article className="panel" key={item.id}><div className="panel-head"><div><h2>Delivery {item.id.slice(0, 8)}</h2><p>文档版本 {item.kind}</p></div><Badge value={item.status} /></div><dl><dt>Manifest</dt><dd>固定 Commit、Artifact、Evidence 与文档版本</dd><dt>用户决定</dt><dd>{item.detail || "等待用户签收"}</dd></dl></article>)}{scoped(props.deliveries).length === 0 && <Empty>尚无满足门禁的 Delivery 候选。</Empty>}</div>{props.project && <div className="panel project-controls"><strong>项目控制</strong><span>暂停只阻止新动作；不可中断烧录会等待安全点。</span><button onClick={() => void props.onProjectAction(props.project?.status === "paused" ? "active" : "paused")}>{props.project.status === "paused" ? "恢复项目" : "暂停项目"}</button></div>}</>}
    {props.page === "audit" && <><ApprovalPanel operations={scoped(props.operations)} reason={reason} setReason={setReason} busy={busy} approve={approve} /><div className="panel"><div className="panel-head"><div><h2>追加式事件</h2><p>状态更新与领域事件在同一事务提交</p></div></div><div className="audit-list">{props.events.filter((event) => !props.project || event.project_id === props.project.project_id).slice(-80).reverse().map((event) => <div key={event.event_id}><code>#{event.sequence}</code><strong>{event.event_type}</strong><span>{event.actor_type}:{event.actor_id}</span><small>{new Date(event.created_at).toLocaleString()}</small></div>)}</div></div><div className="panel"><div className="panel-head"><div><h2>验收证据门禁</h2><p>模拟结果始终 authoritative=false</p></div></div>{scoped(props.gates).map((gate) => <div className="gate-line" key={gate.gate_record_id}><strong>{gate.gate_key}</strong><span>{gate.environment}</span><span>{gate.authoritative ? "权威" : "非权威"}</span><Badge value={gate.status} /></div>)}</div></>}
    {message && <div className="alert"><strong>操作结果</strong><span>{message}</span></div>}
  </section>;
}

function ApprovalPanel({ operations, reason, setReason, busy, approve }: { operations: Operation[]; reason: string; setReason: (value: string) => void; busy: string; approve: (id: string) => Promise<void> }) {
  return <div className="panel approval-panel"><div className="panel-head"><div><h2>高风险动作</h2><p>批准绑定参数摘要，不能作为长期通行证</p></div></div><label>批准理由<input value={reason} onChange={(event) => setReason(event.target.value)} /></label><div className="approval-list">{operations.map((operation) => <div key={operation.operation_id}><div><strong>{operation.kind} · {operation.risk_level}</strong><code>{operation.parameters_hash}</code></div><Badge value={operation.status} />{operation.status === "pending_approval" && <button disabled={busy === operation.operation_id || reason.trim().length < 4} onClick={() => void approve(operation.operation_id)}>{busy === operation.operation_id ? "处理中…" : "批准一次"}</button>}</div>)}{operations.length === 0 && <Empty>没有相关操作。</Empty>}</div></div>;
}
