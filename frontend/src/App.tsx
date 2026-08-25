import { useEffect, useState } from "react";
import { createSupervisorClient, LynxAIClient } from "./api";
import Workbench, { type WorkbenchPage } from "./Workbench";
import type { AutomationResult, BuildRun, GateRecord, LynxEvent, Operation, Project, ProviderCapabilities, RunnerChannel, SupervisorPlan, Task, WorkflowRow } from "./types";
import "./styles.css";
import "./runner.css";
import "./supervisor.css";

const labels: Record<string, string> = { created: "已创建", baseline_pending: "等待基线", ready: "就绪", active: "进行中", validating: "验证中", delivery_ready: "可交付", awaiting_user_acceptance: "等待验收", accepted: "已验收", released: "已发布", paused: "已暂停", blocked: "已阻塞", draft: "待调度", result_received: "等待验证", partial: "部分启动", pass: "通过", fail: "失败" };
function Status({ value }: { value: string }) { return <span className={`status status-${value}`}>{labels[value] ?? value}</span>; }

function ProjectCard({ project, tasks, selected, onSelect }: { project: Project; tasks: Task[]; selected: boolean; onSelect: () => void }) {
  const running = tasks.filter((task) => ["assigned", "running", "validating"].includes(task.status)).length;
  const blocked = tasks.filter((task) => task.status === "blocked").length;
  const completed = tasks.filter((task) => task.status === "completed").length;
  const progress = tasks.length === 0 ? 0 : Math.round(completed / tasks.length * 100);
  return <button className={`project-card ${selected ? "selected" : ""}`} onClick={onSelect}>
    <div className="card-head"><div className="board-icon">▦</div><div><h3>{project.name}</h3><code>{project.project_id}</code></div><Status value={project.status} /></div>
    <div className="progress"><span style={{ width: `${progress}%` }} /></div>
    <div className="metrics"><div><strong>{running}</strong><small>运行中</small></div><div><strong>{completed}/{tasks.length}</strong><small>任务</small></div><div><strong className={blocked ? "danger" : ""}>{blocked}</strong><small>阻塞</small></div></div>
    <div className="card-foot"><span>SDK：{project.sdk_host_id || "未配置"}</span><span>板卡：{project.board_profile_id}</span></div>
  </button>;
}

function SupervisorPage({ client, projects, providers, initialProject, onExecuted }: { client: LynxAIClient | null; projects: Project[]; providers: Record<string, ProviderCapabilities>; initialProject: string; onExecuted: () => void }) {
  const [projectID, setProjectID] = useState(initialProject || projects[0]?.project_id || "");
  const [requirement, setRequirement] = useState("");
  const [provider, setProvider] = useState("");
  const [plan, setPlan] = useState<SupervisorPlan | null>(null);
  const [result, setResult] = useState<AutomationResult | null>(null);
  const [confirmed, setConfirmed] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const availableProviders = Object.entries(providers).filter(([, caps]) => caps.available && caps.structured_output);

  useEffect(() => { if (!projectID && projects[0]) setProjectID(projects[0].project_id); }, [projectID, projects]);
  const generate = async () => {
    if (!client) return;
    setBusy(true); setError(""); setResult(null); setConfirmed(false);
    try { setPlan(await client.planRequirement(projectID, requirement, provider)); }
    catch (value) { setError(value instanceof Error ? value.message : String(value)); }
    finally { setBusy(false); }
  };
  const execute = async () => {
    if (!client || !plan || !confirmed) return;
    setBusy(true); setError("");
    try { const next = await client.executeRequirement(projectID, requirement, provider); setResult(next); onExecuted(); }
    catch (value) { setError(value instanceof Error ? value.message : String(value)); }
    finally { setBusy(false); }
  };
  const simulation = plan && Object.values(plan.provider_modes).some((mode) => mode === "simulation");
  return <div className="supervisor-workbench">
    <section className="panel requirement-editor">
      <div className="panel-head"><div><h2>输入一个需求</h2><p>先生成可审查计划；只有确认后才写入基线、创建 Worktree 和启动 Worker。</p></div><span className="step-badge">1</span></div>
      <div className="form-grid">
        <label>目标项目<select value={projectID} onChange={(event) => { setProjectID(event.target.value); setPlan(null); setResult(null); }}>{projects.map((project) => <option key={project.project_id} value={project.project_id}>{project.name} · {project.project_id}</option>)}</select></label>
        <label>实现 Provider<select value={provider} onChange={(event) => { setProvider(event.target.value); setPlan(null); }}><option value="">Supervisor 自动选择</option>{availableProviders.map(([name, caps]) => <option key={name} value={name}>{name} · {caps.mode}</option>)}</select></label>
      </div>
      <label className="requirement-label">需求正文<textarea value={requirement} onChange={(event) => { setRequirement(event.target.value); setPlan(null); setResult(null); }} placeholder={"例如：\n实现设备状态页面，显示串口、ADB 和板卡电源状态。\n必须每 2 秒更新，并保留最近一次错误。\n不得绕过板卡租约或高风险审批。"} /></label>
      <div className="editor-actions"><small>需求将形成不可静默覆盖的版本化 Requirement Baseline。</small><button className="primary" disabled={busy || !projectID || requirement.trim().length < 8} onClick={() => void generate()}>{busy && !plan ? "正在分析…" : "生成任务方案"}</button></div>
      {error && <div className="inline-error">{error}</div>}
    </section>

    {plan && <section className="panel plan-preview">
      <div className="panel-head"><div><h2>Supervisor 任务方案</h2><p>{plan.features.length} 项需求事实 · {plan.tasks.length} 个任务 · 工作区按任务隔离</p></div><span className="step-badge">2</span></div>
      {simulation && <div className="simulation-warning"><strong>当前是模拟 Provider</strong><span>可以验证调度合同与隔离，但不会真的修改代码，也不能成为权威验收证据。</span></div>}
      <div className="facts-row"><div><strong>需求特性</strong>{plan.features.map((item) => <span key={item}>• {item}</span>)}</div><div><strong>验收条件</strong>{plan.acceptance_criteria.map((item) => <span key={item}>✓ {item}</span>)}</div></div>
      <div className="dag-list">{plan.tasks.map((task, index) => <div className="dag-task" key={task.key}><b>{index + 1}</b><div><strong>{task.title}</strong><small>{task.type} · {task.role_profile || "确定性执行"}{task.dependencies?.length ? ` · 依赖 ${task.dependencies.join("、")}` : " · 可立即执行"}</small></div><span>{task.provider || "Validator"}</span>{task.auto_start ? <Status value="ready" /> : <Status value="draft" />}</div>)}</div>
      <label className="confirmation"><input type="checkbox" checked={confirmed} onChange={(event) => setConfirmed(event.target.checked)} /><span>我确认将该需求写入新基线，并允许自动创建隔离工作区和启动低/中风险 Worker。硬件烧录与正式发布仍需单独审批。</span></label>
      <div className="editor-actions"><small>计划执行后，确定性 Validator 未通过时不会生成“已完成”交付。</small><button className="primary" disabled={busy || !confirmed} onClick={() => void execute()}>{busy ? "正在启动…" : "确认基线并自动启动"}</button></div>
    </section>}

    {result && <section className="panel execution-result">
      <div className="panel-head"><div><h2>自动执行已启动</h2><p>{result.automation_id} · Baseline {result.baseline_id}</p></div><Status value={result.status} /></div>
      {result.simulation && <div className="simulation-warning"><strong>非权威模拟运行</strong><span>请配置真实 Codex/Claude Provider 后再用于代码开发。</span></div>}
      <div className="execution-list">{result.tasks.map((task) => <div key={task.task_id}><div><strong>{task.title}</strong><small>{task.task_id}{task.workspace_id ? ` · ${task.workspace_id}` : ""}</small>{task.error && <em>{task.error}</em>}</div><Status value={task.status} /></div>)}</div>
      <p className="next-gate">下一门禁：确定性构建与需求验收。没有构建、测试和硬件证据时不会自动通过。</p>
    </section>}
  </div>;
}

function Overview({ projects, tasks, providers, runners, gates, events, selected, setSelected }: { projects: Project[]; tasks: Task[]; providers: Record<string, ProviderCapabilities>; runners: RunnerChannel[]; gates: GateRecord[]; events: LynxEvent[]; selected: string; setSelected: (id: string) => void }) {
  const selectedProject = projects.find((project) => project.project_id === selected);
  const selectedTasks = tasks.filter((task) => task.project_id === selected);
  return <>
    <section className="overview"><div className="section-title"><div><h2>Project Lanes</h2><p>每个项目拥有独立工作区、任务队列和硬件租约</p></div><span>{projects.length}/4 已配置</span></div><div className="project-grid">{projects.map((project) => <ProjectCard key={project.project_id} project={project} tasks={tasks.filter((task) => task.project_id === project.project_id)} selected={project.project_id === selected} onSelect={() => setSelected(project.project_id)} />)}{projects.length === 0 && <div className="empty"><strong>尚未创建项目</strong><span>创建项目后再由 Supervisor 接收需求。</span></div>}</div></section>
    <section className="detail-grid"><div className="panel task-panel"><div className="panel-head"><div><h2>{selectedProject?.name ?? "任务队列"}</h2><p>{selectedProject ? `${selectedProject.repository_url} · ${selectedProject.default_branch}` : "选择项目查看任务"}</p></div>{selectedProject && <Status value={selectedProject.status} />}</div><div className="task-table"><div className="table-row table-head"><span>优先级</span><span>任务</span><span>类型</span><span>Provider</span><span>状态</span></div>{selectedTasks.map((task) => <div className="table-row" key={task.task_id}><b className={`priority ${task.priority.toLowerCase()}`}>{task.priority}</b><div><strong>{task.title}</strong><code>{task.task_id}</code></div><span>{task.type}</span><span>{task.allowed_providers?.join(" / ") || "待调度"}</span><Status value={task.status} /></div>)}{selectedProject && selectedTasks.length === 0 && <div className="table-empty">该项目尚无任务。打开 Supervisor 输入需求即可生成任务 DAG。</div>}</div></div>
      <div className="right-stack"><div className="panel"><div className="panel-head"><div><h2>门禁记录</h2><p>模拟通过不会成为权威实板通过</p></div></div><div className="provider-list">{gates.filter((gate) => !selected || gate.project_id === selected).slice(0, 6).map((gate) => <div key={gate.gate_record_id}><span className="provider-mark">G</span><div><strong>{gate.gate_key}</strong><small>{gate.environment} · {gate.authoritative ? "权威证据" : "非权威"} · {gate.source_id}</small></div><Status value={gate.status} /></div>)}</div></div>
        <div className="panel"><div className="panel-head"><div><h2>外部 LYNX Runner</h2><p>独立进程，仅连接注册的板卡作用域 MCP</p></div></div><div className="provider-list">{runners.filter((runner) => !selected || runner.project_id === selected).map((runner) => <div key={runner.channel_id}><span className="provider-mark">HW</span><div><strong>{runner.name}</strong><small>{runner.board_id} · {runner.domain}</small></div><Status value={runner.status} /></div>)}{runners.length === 0 && <div className="table-empty">未注册外部 Runner。</div>}</div></div>
        <div className="panel"><div className="panel-head"><div><h2>AI Provider</h2><p>能力探测结果</p></div></div><div className="provider-list">{Object.entries(providers).map(([name, caps]) => <div key={name}><span className="provider-mark">AI</span><div><strong>{name}</strong><small>{caps.mode === "simulation" ? "模拟合同，不构成验收证据" : caps.structured_output ? "结构化输出" : "不支持结构化输出"}</small></div><Status value={caps.mode === "simulation" ? "paused" : "ready"} /></div>)}</div></div>
        <div className="panel events"><div className="panel-head"><div><h2>证据时间线</h2><p>数据库已提交事件</p></div></div>{events.slice(-6).reverse().map((event) => <div className="event" key={event.event_id}><i /><div><strong>{event.event_type}</strong><small>{event.project_id || "system"} · {new Date(event.created_at).toLocaleTimeString()}</small></div></div>)}</div></div></section>
  </>;
}

function App() {
  const [page, setPage] = useState<"overview" | "supervisor" | WorkbenchPage>("supervisor");
  const [projects, setProjects] = useState<Project[]>([]); const [tasks, setTasks] = useState<Task[]>([]); const [providers, setProviders] = useState<Record<string, ProviderCapabilities>>({}); const [runners, setRunners] = useState<RunnerChannel[]>([]); const [gates, setGates] = useState<GateRecord[]>([]); const [events, setEvents] = useState<LynxEvent[]>([]); const [selected, setSelected] = useState(""); const [online, setOnline] = useState(false); const [error, setError] = useState("");
  const [builds, setBuilds] = useState<BuildRun[]>([]); const [operations, setOperations] = useState<Operation[]>([]); const [hardwarePlans, setHardwarePlans] = useState<WorkflowRow[]>([]); const [workers, setWorkers] = useState<WorkflowRow[]>([]); const [docs, setDocs] = useState<WorkflowRow[]>([]); const [deliveries, setDeliveries] = useState<WorkflowRow[]>([]);
  const [client, setClient] = useState<LynxAIClient | null>(null);
  const load = async (activeClient = client) => { if (!activeClient) return; try { const [nextProjects, nextTasks, nextProviders, nextRunners, nextGates, nextEvents, nextBuilds, nextOperations, nextHardwarePlans, nextWorkers, nextDocs, nextDeliveries] = await Promise.all([activeClient.projects(), activeClient.tasks(), activeClient.providers(), activeClient.runners(), activeClient.gates(), activeClient.events(), activeClient.builds(), activeClient.operations(), activeClient.workflow("hardware-test-plans"), activeClient.workflow("workers"), activeClient.workflow("docs/jobs"), activeClient.workflow("deliveries")]); setProjects(nextProjects); setTasks(nextTasks); setProviders(nextProviders); setRunners(nextRunners); setGates(nextGates); setEvents(nextEvents); setBuilds(nextBuilds); setOperations(nextOperations); setHardwarePlans(nextHardwarePlans); setWorkers(nextWorkers); setDocs(nextDocs); setDeliveries(nextDeliveries); setSelected((current) => current || nextProjects[0]?.project_id || ""); setError(""); } catch (value) { setError(value instanceof Error ? value.message : String(value)); } };
  useEffect(() => { void createSupervisorClient().then((nextClient) => { setClient(nextClient); void load(nextClient); }).catch((value) => setError(value instanceof Error ? value.message : String(value))); }, []);
  useEffect(() => { if (!client) return; const last = events.at(-1)?.sequence ?? 0; return client.subscribe(last, (event) => { setEvents((current) => current.some((item) => item.sequence === event.sequence) ? current : [...current.slice(-199), event]); if (["project.", "task.", "runner.", "gate.", "worker.", "workspace.", "requirement."].some((prefix) => event.event_type.startsWith(prefix))) void load(client); }, setOnline); }, [client, events.length === 0]);
  const selectedProject = projects.find((project) => project.project_id === selected);
  const pageTitle = page === "overview" ? "AI 项目总览" : page === "supervisor" ? "Supervisor 自动开发" : { tasks: "任务中心", workers: "Worker 运行", builds: "构建与产物", hardware: "硬件实验室", docs: "DocsAgent", delivery: "交付验收", audit: "审批与审计" }[page];
  const nav: Array<[typeof page, string]> = [["overview", "▦ 项目总览"], ["supervisor", "⌁ Supervisor 自动开发"], ["tasks", "☷ 任务中心"], ["workers", "◉ Worker 运行"], ["builds", "⬡ 构建与产物"], ["hardware", "⌘ 外部 Runner"], ["docs", "▤ DocsAgent"], ["delivery", "◇ 交付验收"], ["audit", "✓ 审批与审计"]];
  return <div className="app-shell"><aside><div className="brand"><div className="logo">F</div><div><strong>Forge Supervisor</strong><small>独立多 AI 总控系统</small></div></div><nav>{nav.map(([key, title]) => <button key={key} className={page === key ? "active" : ""} onClick={() => setPage(key)}>{title}</button>)}</nav><div className="operator"><span className="avatar">工</span><div><strong>工程师</strong><small><i /> 本机模式</small></div></div></aside>
    <main><header><div><h1>{pageTitle}</h1><p>{selectedProject ? `${selectedProject.name} · ${selectedProject.project_id}` : "四项目隔离开发、硬件验证与自动交付"}</p></div><div className="header-actions"><select value={selected} onChange={(event) => setSelected(event.target.value)}><option value="">全部项目</option>{projects.map((project) => <option key={project.project_id} value={project.project_id}>{project.name}</option>)}</select><div className={`connection ${online ? "online" : "offline"}`}><i />{online ? "Orchestrator 已连接" : "Orchestrator 离线"}</div></div></header>
      {error && <div className="alert"><strong>无法读取系统事实</strong><span>{error}</span><button onClick={() => void load()}>重新加载</button></div>}
      {page === "overview" ? <Overview projects={projects} tasks={tasks} providers={providers} runners={runners} gates={gates} events={events} selected={selected} setSelected={setSelected} /> : page === "supervisor" ? <SupervisorPage client={client} projects={projects} providers={providers} initialProject={selected} onExecuted={() => void load()} /> : <Workbench page={page} project={selectedProject} tasks={tasks} builds={builds} operations={operations} hardwarePlans={hardwarePlans} workers={workers} docs={docs} deliveries={deliveries} runners={runners} gates={gates} events={events} onApprove={async (id, reason) => { if (!client) return; await client.approveOperation(id, reason); await load(); }} onProjectAction={async (status) => { if (!client || !selectedProject) return; await client.transitionProject(selectedProject.project_id, status); await load(); }} />}
    </main></div>;
}

export default App;
