import { ProjectApiError } from './projects'

export type EngineKind = 'claude-cli' | 'codex-cli'

export type ExecutorRole =
  | 'workflow_execute'
  | 'deep_execute'
  | 'blind_review'
  | 'revision'
  | 'conversation'
  | 'selection_edit'
  | 'multimodal'

export type HITLMode = 'co-pilot' | 'gate-auto' | 'step-by-step'

export interface RuntimeComponentStatus {
  id: string
  name: string
  source: 'bundled' | 'builtin' | 'env' | 'path' | 'missing' | string
  version?: string
  expectedSha256?: string
  actualSha256?: string
  checksumOk: boolean
  ready: boolean
  message: string
}

export interface RuntimeReport {
  bundled: boolean
  manifestValid: boolean
  manifestError?: string
  platform: string
  arch: string
  components: RuntimeComponentStatus[]
}

export interface CCSwitchHostStatus {
  isolated?: boolean
  provenaDir?: string
  hostPath?: string
  hostExists: boolean
  hostProfiles: number
  sharedMode: boolean
  activeDbPath: string
  lastSyncMtime?: string
}

export interface CCSwitchProfile {
  id: string
  appType: 'claude' | 'codex' | string
  name: string
  baseUrl?: string
  model?: string
  authMode?: 'api_key' | 'oauth' | string
  wireApi?: 'responses' | 'chat' | string
  apiKeyHint?: string
  configured: boolean
  isCurrent?: boolean
  notes?: string
  category?: string
  icon?: string
  source?: string
}

export interface UpsertCCSwitchProfileInput {
  id?: string
  appType: 'claude' | 'codex'
  name: string
  baseUrl: string
  apiKey?: string
  keepApiKey?: boolean
  model: string
  authMode?: 'api_key' | 'oauth'
  wireApi?: 'responses' | 'chat'
  notes?: string
}

export interface RoleRoute {
  scope?: string
  role: ExecutorRole
  engine: EngineKind
  profileId: string
  maxTurns: number
  allowWebSearch: boolean
  enablePeerMcp: boolean
  adversarialPolicy?: string
  updatedAt?: string
}

export type ReadinessPrerequisite = 'missing_profile' | 'missing_key' | 'missing_login' | 'missing_cli' | string
export type ReadinessVerification = 'unchecked' | 'local_only' | 'passed' | 'failed' | string

export interface RoleReadiness {
  appType?: string
  profileId?: string
  prerequisites: ReadinessPrerequisite[]
  dispatchable: boolean
  verification: ReadinessVerification
  resolvedProfileId?: string
  engine?: EngineKind
  model?: string
}

export interface ExecutorStatusResponse {
  runtime: RuntimeReport
  ccswitch: CCSwitchHostStatus
  configuredProfiles: number
  dispatchableProfiles?: number
  totalProfiles: number
  routes: RoleRoute[]
  roleReadiness?: Partial<Record<ExecutorRole, RoleReadiness>>
  profileReadiness?: Record<string, RoleReadiness>
}

export interface ProbeResult {
  ok: boolean
  verification?: ReadinessVerification
  latencyMs: number
  statusCode?: number
  message: string
}

export function formatPrerequisites(prereqs: readonly string[] | undefined, en = false): string {
  if (!prereqs || prereqs.length === 0) return en ? 'Ready to dispatch' : '本机前提齐全'
  const mapZh: Record<string, string> = {
    missing_profile: '未配置档案',
    missing_key: '待填写 API Key',
    missing_login: '未检测到本地隔离登录态',
    missing_cli: '缺少对应内置 CLI 组件',
  }
  const mapEn: Record<string, string> = {
    missing_profile: 'Missing profile',
    missing_key: 'Missing API key',
    missing_login: 'Missing isolated login',
    missing_cli: 'Missing built-in CLI binary',
  }
  const table = en ? mapEn : mapZh
  return prereqs.map((p) => table[p] ?? p).join(en ? ', ' : '、')
}

export interface ExecEvent {
  seq: number
  timestamp: string
  kind: 'session_init' | 'thinking' | 'tool_call' | 'tool_result' | 'text_delta' | 'peer_critic' | 'gate_repair' | 'usage_done' | 'error' | string
  engine?: string
  sessionId?: string
  model?: string
  toolName?: string
  toolInput?: string
  text?: string
  isError?: boolean
  usage?: {
    inputTokens: number
    cachedTokens: number
    outputTokens: number
    numTurns: number
    durationMs: number
  }
}

export interface ExecutorRunRecord {
  runId: string
  projectId: string
  taskId: string
  role: ExecutorRole | string
  complexityTier?: 'standard' | 'deep_execute' | string
  engine: EngineKind | string
  profileId?: string
  resolvedModel?: string
  adversarialStatus?: 'heterogeneous' | 'same_model_waived' | 'na' | string
  peerMcpCalls: number
  sessionId?: string
  numTurns: number
  repairAttempts: number
  verifiedNewDois: number
  inputTokens: number
  cachedTokens: number
  outputTokens: number
  durationMs: number
  gateStatus: 'passed' | 'repaired_pass' | 'failed' | string
  createdAt: string
  events?: ExecEvent[]
}

export interface NotationEntry {
  symbol: string
  meaning: string
  firstSection?: string
  forbiddenAliases?: string[]
}

export interface LockedTermEntry {
  canonical: string
  english?: string
  forbiddenVariants?: string[]
}

export interface CanonicalMetricEntry {
  label: string
  value: string
  unit?: string
  claimId?: string
  source?: string
}

export interface ManuscriptBlackboard {
  notation_table: NotationEntry[]
  locked_terms: LockedTermEntry[]
  canonical_metrics: CanonicalMetricEntry[]
}

export interface RevisionTicket {
  ticketId: string
  reviewId?: string
  reviewRunId?: string
  reviewKind?: 'manuscript' | 'automatic' | string
  roundNumber?: number
  sourceVersionId?: string
  sourcePath?: string
  startByte?: number
  endByte?: number
  targetStatus?: 'resolved' | 'historical' | 'ambiguous' | 'unresolved' | string
  findingNumber: number
  category: 'prose_only' | 'rerun_experiment' | 'update_contract_ledger' | string
  lineStart: number
  lineEnd: number
  quote?: string
  finding: string
  suggestion: string
  evidenceRequired: boolean
  recheckStatus: 'open' | 'blocked' | 'verified' | string
}

export type ResearchContext = {
  kind: 'file' | 'pdf' | 'result' | 'ticket'
  versionId?: string
  path?: string
  line?: number
  startByte?: number
  endByte?: number
  findingNumber?: number
  taskId?: string
  ticketId?: string
  reviewRunId?: string
  reviewKind?: 'manuscript' | 'automatic' | string
  category?: 'prose_only' | 'rerun_experiment' | 'update_contract_ledger' | 'open_review' | string
  promptDraft?: string
}

export interface LessonEntry {
  timestamp: string
  step: string
  trigger: string
  fix: string
}

export interface ProjectLessonsResponse {
  path: string
  content: string
  entries: LessonEntry[]
  allowedSkills: string[]
}

async function fetchJson<T>(url: string, init?: RequestInit): Promise<T> {
  const res = await fetch(url, init)
  const body = await res.json().catch(() => null)
  if (!res.ok) {
    const err = body && typeof body === 'object' && 'error' in body && body.error && typeof body.error === 'object'
      ? body.error as Record<string, unknown>
      : undefined
    const msg = typeof err?.message === 'string' && err.message.trim()
      ? err.message
      : `请求失败（HTTP ${res.status}）`
    const code = typeof err?.code === 'string' ? err.code : undefined
    throw new ProjectApiError(msg, res.status, code, err)
  }
  return body as T
}

export function getExecutorStatus(projectId?: string, signal?: AbortSignal) {
  const qs = projectId ? `?projectId=${encodeURIComponent(projectId)}` : ''
  return fetchJson<ExecutorStatusResponse>(`/api/v1/executor/status${qs}`, { cache: 'no-store', signal })
}

export function listCCSwitchProfiles(signal?: AbortSignal) {
  return fetchJson<{ hostStatus: CCSwitchHostStatus; profiles: CCSwitchProfile[] }>(
    '/api/v1/ccswitch/profiles',
    { cache: 'no-store', signal },
  )
}

export function upsertCCSwitchProfile(profile: UpsertCCSwitchProfileInput, signal?: AbortSignal) {
  return fetchJson<{ profile: CCSwitchProfile; profiles: CCSwitchProfile[] }>(
    '/api/v1/ccswitch/profiles',
    {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ action: 'upsert', profile }),
      signal,
    },
  )
}

export function deleteCCSwitchProfile(appType: string, profileId: string, signal?: AbortSignal) {
  return fetchJson<{ deleted: boolean }>(
    `/api/v1/ccswitch/profiles/${encodeURIComponent(appType)}/${encodeURIComponent(profileId)}`,
    { method: 'DELETE', signal },
  )
}

export function importHostCCSwitchProfiles(signal?: AbortSignal) {
  return fetchJson<{ imported: number; hostStatus: CCSwitchHostStatus; profiles: CCSwitchProfile[] }>(
    '/api/v1/ccswitch/profiles',
    {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ action: 'import_host' }),
      signal,
    },
  )
}

export function setSharedHostCCSwitchMode(sharedMode: boolean, signal?: AbortSignal) {
  return fetchJson<{ hostStatus: CCSwitchHostStatus; profiles: CCSwitchProfile[] }>(
    '/api/v1/ccswitch/profiles',
    {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ action: 'set_shared_host', sharedMode }),
      signal,
    },
  )
}

export function probeCCSwitchProfile(appType: string, profileId: string, signal?: AbortSignal) {
  return fetchJson<ProbeResult>('/api/v1/ccswitch/profiles', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ action: 'probe', appType, profileId }),
    signal,
  })
}

export function activateIsolatedCCSwitchDefault(appType: string, profileId: string, signal?: AbortSignal) {
  return fetchJson<{ ok: boolean; message: string }>('/api/v1/ccswitch/activate-isolated', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ appType, profileId }),
    signal,
  })
}

export function getExecutorRouting(projectId?: string, signal?: AbortSignal) {
  const qs = projectId ? `?projectId=${encodeURIComponent(projectId)}` : ''
  return fetchJson<{ routes: RoleRoute[] }>(`/api/v1/executor/routing${qs}`, { cache: 'no-store', signal })
}

export function saveExecutorRouting(scope: string, routes: RoleRoute[], signal?: AbortSignal) {
  return fetchJson<{ routes: RoleRoute[] }>('/api/v1/executor/routing', {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ scope, routes }),
    signal,
  })
}

export function listExecutorRuns(projectId: string, limit = 25, signal?: AbortSignal) {
  return fetchJson<{ items: ExecutorRunRecord[] }>(
    `/api/v1/projects/${encodeURIComponent(projectId)}/executor-runs?limit=${limit}`,
    { cache: 'no-store', signal },
  )
}

export function getTaskTraceSnapshot(projectId: string, taskId: string, signal?: AbortSignal) {
  return fetchJson<ExecutorRunRecord | { taskId: string; events: ExecEvent[] }>(
    `/api/v1/projects/${encodeURIComponent(projectId)}/tasks/${encodeURIComponent(taskId)}/trace`,
    { cache: 'no-store', signal },
  )
}

export function subscribeTaskTraceSSE(
  projectId: string,
  taskId: string,
  onEvent: (ev: ExecEvent) => void,
  onError?: () => void,
): () => void {
  const url = `/api/v1/projects/${encodeURIComponent(projectId)}/tasks/${encodeURIComponent(taskId)}/trace?stream=1`
  const es = new EventSource(url)
  const kinds = [
    'session_init', 'thinking', 'tool_call', 'tool_result',
    'text_delta', 'peer_critic', 'gate_repair', 'usage_done', 'error',
  ]
  const handler = (event: MessageEvent) => {
    try {
      const parsed = JSON.parse(event.data) as ExecEvent
      onEvent(parsed)
    } catch {
      // Ignore malformed SSE frame.
    }
  }
  for (const k of kinds) {
    es.addEventListener(k, handler as EventListener)
  }
  es.onmessage = handler
  es.onerror = () => {
    onError?.()
  }
  return () => es.close()
}

export function getProjectBlackboard(projectId: string, signal?: AbortSignal) {
  return fetchJson<{ sha256: string; blackboard: ManuscriptBlackboard }>(
    `/api/v1/projects/${encodeURIComponent(projectId)}/blackboard`,
    { cache: 'no-store', signal },
  )
}

export function saveProjectBlackboard(projectId: string, blackboard: ManuscriptBlackboard, signal?: AbortSignal) {
  return fetchJson<{ sha256: string; versionId: string; blackboard: ManuscriptBlackboard }>(
    `/api/v1/projects/${encodeURIComponent(projectId)}/blackboard`,
    {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(blackboard),
      signal,
    },
  )
}

export function listProjectRevisionTickets(projectId: string, reviewRunId?: string, signal?: AbortSignal) {
  const qs = reviewRunId ? `?reviewRunId=${encodeURIComponent(reviewRunId)}` : ''
  return fetchJson<{ items: RevisionTicket[] }>(
    `/api/v1/projects/${encodeURIComponent(projectId)}/revision-tickets${qs}`,
    { cache: 'no-store', signal },
  )
}

export function getProjectHITLMode(projectId: string, signal?: AbortSignal) {
  return fetchJson<{ hitlMode: HITLMode }>(
    `/api/v1/projects/${encodeURIComponent(projectId)}/hitl-mode`,
    { cache: 'no-store', signal },
  )
}

export function setProjectHITLMode(projectId: string, hitlMode: HITLMode, signal?: AbortSignal) {
  return fetchJson<{ hitlMode: HITLMode }>(
    `/api/v1/projects/${encodeURIComponent(projectId)}/hitl-mode`,
    {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ hitlMode }),
      signal,
    },
  )
}

export async function downloadWordTrackChangesDiff(
  projectId: string,
  payload: { oldVersionId: string; newVersionId: string; reviewRunId?: string; title?: string; author?: string },
  signal?: AbortSignal,
): Promise<string> {
  const res = await fetch(`/api/v1/projects/${encodeURIComponent(projectId)}/export/docx-diff`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload),
    signal,
  })
  if (!res.ok) {
    const body = await res.json().catch(() => null)
    const msg = body?.error?.message || `导出 Word 修订稿失败（HTTP ${res.status}）`
    throw new ProjectApiError(msg, res.status, body?.error?.code)
  }
  const blob = await res.blob()
  const disposition = res.headers.get('Content-Disposition') || ''
  const match = /filename\*?=(?:UTF-8''|")?([^";]+)/i.exec(disposition)
  const filename = match ? decodeURIComponent(match[1].replace(/"/g, '')) : 'manuscript-track-changes.docx'
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = filename
  document.body.appendChild(a)
  a.click()
  a.remove()
  window.setTimeout(() => URL.revokeObjectURL(url), 5_000)
  return filename
}

export function getProjectLessons(projectId: string, signal?: AbortSignal) {
  return fetchJson<ProjectLessonsResponse>(
    `/api/v1/projects/${encodeURIComponent(projectId)}/lessons`,
    { cache: 'no-store', signal },
  )
}

export function promoteProjectLesson(
  projectId: string,
  input: { targetSkill: string; title: string; ruleBody: string },
  signal?: AbortSignal,
) {
  return fetchJson<{ ok: boolean; targetSkill: string; message: string }>(
    `/api/v1/projects/${encodeURIComponent(projectId)}/lessons/promote`,
    {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(input),
      signal,
    },
  )
}

export const ROLE_META: Readonly<Record<ExecutorRole, { label: string; desc: string; badge?: string }>> = {
  workflow_execute: { label: '主体撰写与实验', desc: '选题、工作流规划、分节成稿、代码执行、联网文献检索与绘图' },
  deep_execute: { label: '深度重载（Beast Mode）', desc: '复杂推演/大改稿自动升档，留空则沿用主体撰写槽位', badge: '重载槽' },
  blind_review: { label: '独立异构盲审', desc: '隔离无记忆盲审与步内 peer-critic 顾问（强烈建议与生成模型异构）', badge: '异构对抗' },
  revision: { label: '靶向审修回写', desc: '按 FAROS 工单靶向修订稿件，prose_only 禁止捏造数据' },
  conversation: { label: '右侧副驾驶（只读）', desc: '默认只读沙箱 + 联网搜索，自由检索全项目而不改正式文件', badge: '只读沙箱' },
  selection_edit: { label: '选区局部精修', desc: '针对稿件选中段落的精准改写与润色（由内置双 CLI 执行）', badge: '局部精修' },
  multimodal: { label: '多模态视觉与评审', desc: 'PaperBanana 图表 VLM Critic 视觉审稿与多模态分析（由内置 CLI 执行）', badge: 'VLM 评审' },
}
