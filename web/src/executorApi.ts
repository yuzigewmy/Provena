import { ProjectApiError, request } from './projects'

export type ExecutorRole =
  | 'workflow_execute'
  | 'deep_execute'
  | 'blind_review'
  | 'revision'
  | 'conversation'
  | 'selection_edit'
  | 'multimodal'

export type EngineKind = 'claude-cli' | 'codex-cli' | 'direct-http' | 'mock'
export type CCSwitchAppType = 'claude' | 'codex'
export type HITLMode = 'co-pilot' | 'gate-auto' | 'step-by-step'

export interface PublicEngineStatus {
  componentId: string
  status: string
  source: string
  version?: string
  bytes?: number
  sha256?: string
  message: string
}

export interface PublicCCSwitchStatus {
  activeMode: string
  hostDbDetected: boolean
  totalProfiles: number
  configuredProfiles: number
  claudeProfileCount: number
  codexProfileCount: number
  lastModified?: string
}

export interface ExecutorRoleBinding {
  role: ExecutorRole
  engine: EngineKind
  appType: CCSwitchAppType
  ccswitchProfileId: string
  profileName?: string
  resolvedModel?: string
  modelOverride?: string
  maxTurns: number
  allowWebSearch: boolean
  configured: boolean
  inheritedFrom?: string
  updatedAt?: string
}

export interface ExecutorStatusReport {
  runtimeReady: boolean
  runtime: PublicEngineStatus[]
  ccswitch: PublicCCSwitchStatus
  routing: ExecutorRoleBinding[]
}

export interface CCSwitchProfile {
  id: string
  appType: CCSwitchAppType
  name: string
  category?: string
  authMode: string
  baseUrl?: string
  model?: string
  wireApi?: string
  modelProvider?: string
  hasApiKey: boolean
  configured: boolean
  isCurrent: boolean
  websiteUrl?: string
  notes?: string
}

export interface CCSwitchProfilesResponse {
  status: PublicCCSwitchStatus
  profiles: CCSwitchProfile[]
}

export interface UpsertCCSwitchProfileInput {
  id: string
  appType: CCSwitchAppType
  name: string
  authMode?: string
  baseUrl?: string
  apiKey?: string
  keepApiKey?: boolean
  model?: string
  wireApi?: string
  notes?: string
  isCurrent?: boolean
}

export interface ProbeProfileReport {
  profileId: string
  appType: string
  ok: boolean
  latencyMs: number
  resolvedModel?: string
  message: string
}

export interface UpsertRoutingSlotInput {
  role: ExecutorRole
  engine: EngineKind
  appType?: CCSwitchAppType
  ccswitchProfileId: string
  modelOverride?: string
  maxTurns: number
  allowWebSearch?: boolean
}

export interface ProjectHITLState {
  projectId: string
  mode: HITLMode
  smartPaused: boolean
  smartPauseReason?: string
  smartPauseMessage?: string
  updatedAt?: string
}

export interface ExecEventPayload {
  kind: string
  timestamp?: string
  sessionId?: string
  model?: string
  text?: string
  toolName?: string
  toolInput?: string
  toolResult?: string
  repairRound?: number
  inputTokens?: number
  cachedTokens?: number
  outputTokens?: number
  durationMs?: number
  isError?: boolean
}

export interface TraceEntry {
  seq: number
  taskId: string
  engine?: string
  role?: string
  event: ExecEventPayload
}

export interface TaskTraceSnapshot {
  projectId: string
  taskId: string
  active: boolean
  events: TraceEntry[]
}

export interface PromoteLessonInput {
  lessonId?: string
  targetSkill: string
  ruleSummary: string
}

export interface PromoteLessonReceipt {
  projectId: string
  lessonId?: string
  targetSkill: string
  skillFile: string
  promotedAt: string
}

export interface ExportDocxDiffInput {
  beforeVersionId?: string
  afterVersionId?: string
  path?: string
  reviewId?: string
  author?: string
}

function isObject(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null
}

function isExecutorStatusReport(value: unknown): value is ExecutorStatusReport {
  return isObject(value) && typeof value.runtimeReady === 'boolean'
    && Array.isArray(value.runtime) && isObject(value.ccswitch) && Array.isArray(value.routing)
}

function isCCSwitchProfilesResponse(value: unknown): value is CCSwitchProfilesResponse {
  return isObject(value) && isObject(value.status) && Array.isArray(value.profiles)
}

function isCCSwitchProfile(value: unknown): value is CCSwitchProfile {
  return isObject(value) && typeof value.id === 'string' && typeof value.appType === 'string' && typeof value.name === 'string'
}

function isProjectHITLState(value: unknown): value is ProjectHITLState {
  return isObject(value) && typeof value.projectId === 'string' && typeof value.mode === 'string' && typeof value.smartPaused === 'boolean'
}

function isTaskTraceSnapshot(value: unknown): value is TaskTraceSnapshot {
  return isObject(value) && typeof value.taskId === 'string' && typeof value.active === 'boolean' && Array.isArray(value.events)
}

function isPromoteLessonReceipt(value: unknown): value is PromoteLessonReceipt {
  return isObject(value) && typeof value.targetSkill === 'string' && typeof value.skillFile === 'string'
}

export function readExecutorStatus(projectId?: string, signal?: AbortSignal) {
  const query = projectId ? `?${new URLSearchParams({ projectId })}` : ''
  return request(`/api/v1/executor/status${query}`, isExecutorStatusReport, { cache: 'no-store', signal })
}

export function saveExecutorRouting(slots: UpsertRoutingSlotInput[], projectId?: string, signal?: AbortSignal) {
  return request(
    '/api/v1/executor/routing',
    (v): v is { projectId?: string; items: ExecutorRoleBinding[] } => isObject(v) && Array.isArray(v.items),
    {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ projectId: projectId || undefined, slots }),
      signal,
    },
  )
}

export function listCCSwitchProfiles(appType?: CCSwitchAppType, signal?: AbortSignal) {
  const query = appType ? `?${new URLSearchParams({ appType })}` : ''
  return request(`/api/v1/ccswitch/profiles${query}`, isCCSwitchProfilesResponse, { cache: 'no-store', signal })
}

export function upsertCCSwitchProfile(input: UpsertCCSwitchProfileInput, signal?: AbortSignal) {
  return request('/api/v1/ccswitch/profiles', isCCSwitchProfile, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(input),
    signal,
  })
}

export function deleteCCSwitchProfile(appType: CCSwitchAppType, id: string, signal?: AbortSignal) {
  return request(
    `/api/v1/ccswitch/profiles/${encodeURIComponent(appType)}/${encodeURIComponent(id)}`,
    (v): v is { deleted: boolean } => isObject(v) && v.deleted === true,
    { method: 'DELETE', signal },
  )
}

export function probeCCSwitchProfile(appType: CCSwitchAppType, id: string, signal?: AbortSignal) {
  return request(
    `/api/v1/ccswitch/profiles/${encodeURIComponent(appType)}/${encodeURIComponent(id)}/probe`,
    (v): v is ProbeProfileReport => isObject(v) && typeof v.ok === 'boolean' && typeof v.message === 'string',
    { method: 'POST', signal },
  )
}

export function importHostCCSwitchProfiles(signal?: AbortSignal) {
  return request(
    '/api/v1/ccswitch/profiles/import-host',
    (v): v is Record<string, unknown> => isObject(v),
    { method: 'POST', signal },
  )
}

export function setCCSwitchMode(shareHostDb: boolean, signal?: AbortSignal) {
  return request(
    '/api/v1/ccswitch/mode',
    (v): v is PublicCCSwitchStatus => isObject(v) && typeof v.activeMode === 'string',
    {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ shareHostDb }),
      signal,
    },
  )
}

export function activateHostCCSwitchProfile(appType: CCSwitchAppType, profileId: string, signal?: AbortSignal) {
  return request(
    '/api/v1/ccswitch/activate-host',
    (v): v is { writtenFiles?: string[] } => isObject(v),
    {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ appType, profileId }),
      signal,
    },
  )
}

export function readProjectHITL(projectId: string, signal?: AbortSignal) {
  return request(`/api/v1/projects/${encodeURIComponent(projectId)}/hitl`, isProjectHITLState, { cache: 'no-store', signal })
}

export function saveProjectHITL(projectId: string, mode: HITLMode, signal?: AbortSignal) {
  return request(`/api/v1/projects/${encodeURIComponent(projectId)}/hitl`, isProjectHITLState, {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ mode }),
    signal,
  })
}

export function readTaskTrace(projectId: string, taskId: string, signal?: AbortSignal) {
  return request(
    `/api/v1/projects/${encodeURIComponent(projectId)}/tasks/${encodeURIComponent(taskId)}/trace`,
    isTaskTraceSnapshot,
    { cache: 'no-store', signal },
  )
}

export function promoteProjectLesson(projectId: string, input: PromoteLessonInput, signal?: AbortSignal) {
  return request(
    `/api/v1/projects/${encodeURIComponent(projectId)}/lessons/promote`,
    isPromoteLessonReceipt,
    {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(input),
      signal,
    },
  )
}

export async function downloadDocxTrackChangesDiff(projectId: string, input: ExportDocxDiffInput, signal?: AbortSignal): Promise<string> {
  const response = await fetch(`/api/v1/projects/${encodeURIComponent(projectId)}/export/docx-diff`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(input),
    signal,
  })
  if (!response.ok) {
    let code = 'EXPORT_FAILED'
    let message = '修订留痕 Word 导出失败。'
    try {
      const payload = await response.json() as { error?: { code?: string; message?: string } }
      if (payload?.error?.code) code = payload.error.code
      if (payload?.error?.message) message = payload.error.message
    } catch { /* ignore non-json */ }
    throw new ProjectApiError(message, response.status, code)
  }
  const blob = await response.blob()
  let filename = 'manuscript-track-changes.docx'
  const disposition = response.headers.get('Content-Disposition') ?? ''
  const match = /filename="?([^";]+)"?/i.exec(disposition)
  if (match && match[1]) filename = match[1]

  const url = URL.createObjectURL(blob)
  const link = document.createElement('a')
  link.href = url
  link.download = filename
  document.body.appendChild(link)
  link.click()
  link.remove()
  window.setTimeout(() => URL.revokeObjectURL(url), 10_000)
  return filename
}
