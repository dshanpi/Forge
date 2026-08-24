import type { AutomationResult, GateRecord, LynxEvent, Project, ProviderCapabilities, RunnerChannel, SupervisorPlan, Task } from "./types";

type Items<T> = { items: T[] };
type ApiError = { error?: { message?: string; correlation_id?: string } };

export class LynxAIClient {
  constructor(private readonly baseURL: string, private readonly token = "") {}

  private async request<T>(path: string, init?: RequestInit): Promise<T> {
    const response = await fetch(`${this.baseURL}/api/v1${path}`, {
      ...init,
      headers: {
        "Content-Type": "application/json",
        ...(this.token ? { Authorization: `Bearer ${this.token}` } : {}),
        ...init?.headers
      }
    });
    if (!response.ok) {
      const error = (await response.json().catch(() => ({}))) as ApiError;
      throw new Error(error.error?.message ?? `HTTP ${response.status}`);
    }
    if (response.status === 204) return undefined as T;
    return response.json() as Promise<T>;
  }

  async projects(): Promise<Project[]> { return (await this.request<Items<Project>>("/projects")).items ?? []; }
  async tasks(projectID?: string): Promise<Task[]> { const query = projectID ? `?project_id=${encodeURIComponent(projectID)}` : ""; return (await this.request<Items<Task>>(`/tasks${query}`)).items ?? []; }
  async providers(): Promise<Record<string, ProviderCapabilities>> { return this.request("/providers"); }
  async runners(): Promise<RunnerChannel[]> { return (await this.request<Items<RunnerChannel>>("/runners")).items ?? []; }
  async gates(projectID?: string): Promise<GateRecord[]> { const query = projectID ? `?project_id=${encodeURIComponent(projectID)}` : ""; return (await this.request<Items<GateRecord>>(`/gates${query}`)).items ?? []; }
  async events(after = 0): Promise<LynxEvent[]> { return (await this.request<Items<LynxEvent>>(`/events?after=${after}&limit=200`)).items ?? []; }
  async planRequirement(projectID: string, requirement: string, provider?: string): Promise<SupervisorPlan> {
    return this.request("/supervisor/plan", { method: "POST", body: JSON.stringify({ project_id: projectID, requirement, provider: provider || undefined }) });
  }
  async executeRequirement(projectID: string, requirement: string, provider?: string): Promise<AutomationResult> {
    return this.request("/supervisor/execute", { method: "POST", body: JSON.stringify({ project_id: projectID, requirement, provider: provider || undefined }) });
  }

  subscribe(after: number, onEvent: (event: LynxEvent) => void, onState: (connected: boolean) => void): () => void {
    const wsURL = this.baseURL.replace(/^http/, "ws") + `/api/v1/ws?after=${after}`;
    const socket = this.token ? new WebSocket(wsURL, [this.token]) : new WebSocket(wsURL);
    socket.onopen = () => onState(true);
    socket.onclose = () => onState(false);
    socket.onerror = () => onState(false);
    socket.onmessage = ({ data }) => { try { onEvent(JSON.parse(String(data)) as LynxEvent); } catch { /* invalid server events are ignored, never treated as facts */ } };
    return () => {
      // A replacement subscription may already be open when this socket's
      // asynchronous close event arrives. Detach state callbacks first so an
      // obsolete connection cannot overwrite the current online state.
      socket.onopen = null;
      socket.onclose = null;
      socket.onerror = null;
      socket.onmessage = null;
      socket.close();
    };
  }
}

export async function createSupervisorClient(): Promise<LynxAIClient> {
  let baseURL = import.meta.env.VITE_LYNX_AI_URL ?? window.location.origin;
  let token = import.meta.env.VITE_LYNX_AI_TOKEN ?? "";
  if ("__TAURI_INTERNALS__" in window) {
    const { invoke } = await import("@tauri-apps/api/core");
    const runtime = await invoke<{ api_url: string; token: string }>("supervisor_runtime");
    baseURL = runtime.api_url;
    token = runtime.token;
  }
  return new LynxAIClient(baseURL, token);
}
