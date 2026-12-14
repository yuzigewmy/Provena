import { ProjectApiError, request } from './projects'

export interface FileRecord {
  path: string
  versionId: string
  sha256: string
  size: number
  createdAt: string
}

export interface Document extends FileRecord {
  content: string
}

export interface FilePage {
  items: FileRecord[]
  nextCursor?: string
}

export interface EngineeringPreviewAsset extends FileRecord {
  relativePath: string
}

export interface EngineeringPreviewRecord {
  previewId: string
  file: FileRecord
  assets?: EngineeringPreviewAsset[]
}

interface EngineeringPreviewSnapshot {
  preview: EngineeringPreviewRecord | null
}

function isPathId(value: unknown): value is string {
  return typeof value === 'string' && value.length > 0 && value !== '.' && value !== '..'
}

export function isFileRecord(value: unknown): value is FileRecord {
  const record = value as Partial<FileRecord> | null
  return !!record && typeof record.path === 'string' && record.path.length > 0
    && isPathId(record.versionId)
    && typeof record.sha256 === 'string' && /^[a-f\d]{64}$/i.test(record.sha256)
    && typeof record.size === 'number' && Number.isSafeInteger(record.size) && record.size >= 0
    && typeof record.createdAt === 'string' && Number.isFinite(Date.parse(record.createdAt))
}

function isDocument(value: unknown): value is Document {
  return isFileRecord(value) && 'content' in value && typeof value.content === 'string'
}

function isFilePage(value: unknown): value is FilePage {
  const page = value as Partial<FilePage> | null
  return !!page && Array.isArray(page.items) && page.items.every(isFileRecord)
    && (page.nextCursor === undefined || typeof page.nextCursor === 'string')
}

function projectPath(projectId: string) {
  if (!isPathId(projectId)) throw new ProjectApiError('项目链接无效。', 400)
  return `/api/v1/projects/${encodeURIComponent(projectId)}`
}

function filesPath(projectId: string) {
  return `${projectPath(projectId)}/files`
}

function versionPath(projectId: string, versionId: string) {
  if (!isPathId(versionId)) throw new ProjectApiError('版本链接无效。', 400)
  return `${filesPath(projectId)}/versions/${encodeURIComponent(versionId)}`
}

export type WorkspaceFileKind = 'diagram' | 'markdown' | 'html' | 'csv'

export async function listFiles(projectId: string, signal: AbortSignal, cursor?: string, kind?: WorkspaceFileKind, search?: string) {
  const params = new URLSearchParams()
  if (kind) params.set('kind', kind)
  if (cursor) params.set('cursor', cursor)
  if (search) params.set('q', search)
  const query = params.size ? `?${params}` : ''
  return request(filesPath(projectId) + query, isFilePage, { signal })
}

function engineeringPreviewPath(projectId: string) {
  return `${projectPath(projectId)}/preview`
}

function engineeringPreviewInstancePath(projectId: string, previewId: string) {
  if (!isPathId(previewId)) throw new ProjectApiError('预览链接无效。', 400)
  return `${engineeringPreviewPath(projectId)}/${encodeURIComponent(previewId)}`
}

function isEngineeringPreviewAsset(value: unknown): value is EngineeringPreviewAsset {
  if (!isFileRecord(value)) return false
  const asset = value as Partial<EngineeringPreviewAsset>
  return typeof asset.relativePath === 'string' && asset.relativePath.length > 0
}

function isEngineeringPreviewSnapshot(value: unknown): value is EngineeringPreviewSnapshot {
  const preview = (value as Partial<EngineeringPreviewSnapshot> | null)?.preview
  return preview === null || (!!preview && isPathId(preview.previewId)
    && isFileRecord(preview.file) && /\.html?$/i.test(preview.file.path)
    && (preview.assets === undefined || (Array.isArray(preview.assets) && preview.assets.every(isEngineeringPreviewAsset))))
}

export async function getEngineeringPreview(projectId: string, signal: AbortSignal) {
  return request(engineeringPreviewPath(projectId), isEngineeringPreviewSnapshot, { signal, cache: 'no-store' })
}

export async function startEngineeringPreview(projectId: string, versionId: string, signal: AbortSignal) {
  if (!isPathId(versionId)) throw new ProjectApiError('请选择已保存的 HTML 文件版本。', 400)
  return request(engineeringPreviewPath(projectId), (value): value is { preview: EngineeringPreviewRecord } =>
    isEngineeringPreviewSnapshot(value) && value.preview?.file.versionId === versionId, {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ versionId }), signal,
  })
}

export async function stopEngineeringPreview(projectId: string, previewId: string, signal: AbortSignal) {
  return request(engineeringPreviewInstancePath(projectId, previewId), (value): value is { preview: null } =>
    isEngineeringPreviewSnapshot(value) && value.preview === null, { method: 'DELETE', signal })
}

export function engineeringPreviewDocumentPath(projectId: string, previewId: string) {
  return `${engineeringPreviewInstancePath(projectId, previewId)}/document`
}

export function diagramSvgPath(projectId: string, versionId: string) {
  return `${versionPath(projectId, versionId)}/diagram.svg`
}

export function diagramPdfPath(projectId: string, versionId: string) {
  return `${versionPath(projectId, versionId)}/diagram.pdf`
}

export function workspaceHTMLPath(projectId: string, versionId: string, action: 'preview' | 'download') {
  return `${versionPath(projectId, versionId)}/html/${action}`
}

export const workspaceBundleLimit = 24
export const workspaceBundleSizeLimitMiB = 32
export const workspaceBundleSizeLimit = workspaceBundleSizeLimitMiB * 1024 * 1024

export type WorkspaceBundleItem = { kind: 'version' | 'material' | 'artifact'; id: string }

export type AdvisorDeliveryMode = 'review' | 'discussion'

export interface WorkspaceBundleResolvedEntry {
  name: string
  kind: WorkspaceBundleItem['kind']
  path: string
  versionId?: string
  materialId?: string
  artifactId?: string
  sha256: string
  size: number
  createdAt: string
}

export interface AdvisorSuggestedItem {
  kind: WorkspaceBundleItem['kind']
  id: string
  name: string
  size: number
  reason: 'referenced_figure' | 'linked_comparison_report' | string
}

export interface AdvisorBundleWarning {
  code: string
  message: string
  ref?: string
}

export interface AdvisorReviewIssue {
  line?: number
  category: string
  metric?: string
  selectedValue?: string
  sourceVersionShort?: string
  inputVersionShort?: string
}

export interface AdvisorReviewSummary {
  linkedCount: number
  comparedCount: number
  mismatchedCount: number
  pendingReviewCount: number
  sourceChangedCount: number
  issues: AdvisorReviewIssue[]
}

export interface AdvisorBundlePreview {
  files: WorkspaceBundleResolvedEntry[]
  suggestedItems?: AdvisorSuggestedItem[]
  warnings: AdvisorBundleWarning[]
  totalBytes: number
  requiresDiscussionMode: boolean
  disclosure: string
  reviewSummary?: AdvisorReviewSummary
  previewHash: string
}

export class AdvisorBundleConflictError extends ProjectApiError {
  readonly preview?: AdvisorBundlePreview
  constructor(message: string, status: number, code?: string, preview?: AdvisorBundlePreview) {
    super(message, status, code)
    this.preview = preview
  }
}

function isAdvisorBundlePreview(value: unknown): value is AdvisorBundlePreview {
  const pv = value as Partial<AdvisorBundlePreview> | null
  return !!pv && Array.isArray(pv.files) && Array.isArray(pv.warnings)
    && typeof pv.totalBytes === 'number' && Number.isSafeInteger(pv.totalBytes) && pv.totalBytes >= 0
    && typeof pv.requiresDiscussionMode === 'boolean'
    && typeof pv.disclosure === 'string'
    && typeof pv.previewHash === 'string' && pv.previewHash.length > 0
}

export async function previewAdvisorBundle(
  projectId: string,
  input: {
    mainVersionId: string
    items: readonly WorkspaceBundleItem[]
    includeReviewSummary: boolean
  },
  signal: AbortSignal,
): Promise<AdvisorBundlePreview> {
  if (!isPathId(input.mainVersionId)) {
    throw new ProjectApiError('请选择已保存的主稿版本。', 400)
  }
  return request(`${filesPath(projectId)}/bundle/preview`, isAdvisorBundlePreview, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
      preset: 'advisor',
      mainVersionId: input.mainVersionId,
      items: input.items.map(({ kind, id }) => ({ kind, id })),
      includeReviewSummary: input.includeReviewSummary,
    }),
    signal,
    cache: 'no-store',
  })
}

export async function readAdvisorBundle(
  projectId: string,
  input: {
    mainVersionId: string
    items: readonly WorkspaceBundleItem[]
    includeReviewSummary: boolean
    previewHash: string
    deliveryMode: AdvisorDeliveryMode
  },
  signal: AbortSignal,
): Promise<Blob> {
  const path = `${filesPath(projectId)}/bundle`
  const zipType = 'application/zip'
  let response: Response
  try {
    response = await fetch(path, {
      method: 'POST',
      mode: 'same-origin',
      redirect: 'error',
      cache: 'no-store',
      signal,
      headers: { Accept: zipType, 'Content-Type': 'application/json' },
      body: JSON.stringify({
        preset: 'advisor',
        mainVersionId: input.mainVersionId,
        items: input.items.map(({ kind, id }) => ({ kind, id })),
        includeReviewSummary: input.includeReviewSummary,
        previewHash: input.previewHash,
        deliveryMode: input.deliveryMode,
      }),
    })
  } catch (cause) {
    if (signal.aborted) throw cause
    throw new ProjectApiError('无法连接到项目服务，请检查连接后重试。', 0)
  }
  if (!response.ok) {
    const body = await response.json().catch(() => null) as {
      error?: { message?: unknown; code?: unknown }
      preview?: unknown
    } | null
    const message = typeof body?.error?.message === 'string' && body.error.message.trim()
      ? body.error.message
      : `无法导出导师审阅包（HTTP ${response.status}）。`
    const code = typeof body?.error?.code === 'string' ? body.error.code : undefined
    const refreshed = isAdvisorBundlePreview(body?.preview) ? body.preview : undefined
    throw new AdvisorBundleConflictError(message, response.status, code, refreshed)
  }
  const contentType = response.headers.get('Content-Type')?.split(';', 1)[0].trim().toLowerCase()
  if (contentType !== zipType) throw new ProjectApiError('项目服务返回的文件无法识别为 ZIP。', 422)
  return response.blob()
}

export function workspaceBundleItemKey({ kind, id }: WorkspaceBundleItem) {
  return `${kind}:${id}`
}

export async function readWorkspaceBundle(projectId: string, items: readonly WorkspaceBundleItem[], signal: AbortSignal) {
  const path = `${filesPath(projectId)}/bundle`
  if (!items.length || items.length > workspaceBundleLimit
    || !items.every(({ kind, id }) => (kind === 'version' || kind === 'material' || kind === 'artifact') && isPathId(id))
    || new Set(items.map(workspaceBundleItemKey)).size !== items.length) {
    throw new ProjectApiError(`请选择 1 至 ${workspaceBundleLimit} 个不同的文件版本、资料原件或工作流原始成果。`, 400)
  }

  const zipType = 'application/zip'
  let response: Response
  try {
    response = await fetch(path, {
      method: 'POST', mode: 'same-origin', redirect: 'error', cache: 'no-store', signal,
      headers: { Accept: zipType, 'Content-Type': 'application/json' }, body: JSON.stringify({ items: items.map(({ kind, id }) => ({ kind, id })) }),
    })
  } catch (cause) {
    if (signal.aborted) throw cause
    throw new ProjectApiError('无法连接到项目服务，请检查连接后重试。', 0)
  }
  if (!response.ok) {
    const body = await response.json().catch(() => null) as { error?: { message?: unknown; code?: unknown } } | null
    const message = body?.error?.message
    const code = body?.error?.code
    throw new ProjectApiError(typeof message === 'string' && message.trim() ? message : `无法读取工作区 ZIP（HTTP ${response.status}）。`,
      response.status, typeof code === 'string' ? code : undefined)
  }
  const contentType = response.headers.get('Content-Type')?.split(';', 1)[0].trim().toLowerCase()
  if (contentType !== zipType) throw new ProjectApiError('项目服务返回的文件无法识别为 ZIP。', 422)
  return response.blob()
}

export async function readText(projectId: string, path: string, signal: AbortSignal) {
  return request(`${filesPath(projectId)}/text?${new URLSearchParams({ path })}`, isDocument, { signal })
}

export async function deleteWorkspaceFile(projectId: string, path: string, signal: AbortSignal) {
  return request(`${filesPath(projectId)}/text?${new URLSearchParams({ path })}`, (value): value is { deleted: true; path: string } => {
    const receipt = value as { deleted?: unknown; path?: unknown } | null
    return !!receipt && receipt.deleted === true && typeof receipt.path === 'string'
  }, { method: 'DELETE', signal })
}

export async function extractWordText(projectId: string, file: File, signal: AbortSignal, targetPath?: string) {
  const query = targetPath ? `?${new URLSearchParams({ path: targetPath })}` : ''
  return request(`${filesPath(projectId)}/extract-word${query}`, (value): value is { content: string; truncated?: boolean } => {
    const result = value as { content?: unknown; truncated?: unknown } | null
    return !!result && typeof result.content === 'string'
      && (result.truncated === undefined || typeof result.truncated === 'boolean')
  }, {
    method: 'POST',
    headers: { 'Content-Type': 'application/octet-stream' },
    body: await file.arrayBuffer(),
    signal,
  })
}

export async function saveText(projectId: string, path: string, content: string, baseSha256: string, signal: AbortSignal) {
  return request(`${filesPath(projectId)}/text`, isDocument, {
    method: 'PUT', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ path, content, baseSha256 }), signal,
  })
}

export async function listVersions(projectId: string, path: string, signal: AbortSignal, cursor?: string) {
  const query = new URLSearchParams({ path })
  if (cursor) query.set('cursor', cursor)
  return request(`${filesPath(projectId)}/versions?${query}`, isFilePage, { signal })
}

export async function readVersion(projectId: string, versionId: string, signal: AbortSignal) {
  return request(versionPath(projectId, versionId), isDocument, { signal })
}

export async function restoreVersion(projectId: string, versionId: string, baseSha256: string, signal: AbortSignal) {
  return request(`${versionPath(projectId, versionId)}/restore`, isDocument, {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ baseSha256 }), signal,
  })
}

export interface BatchRestorePreviewItem {
  path: string
  currentVersionId: string
  currentSha256: string
  targetVersionId: string
  targetSha256: string
  changed: boolean
  summary: string
}

export interface BatchRestoreResult {
  requestId?: string
  restoreId?: string
  targetTimestamp?: string
  rollbackOf?: string
  beforeSnapshots: FileRecord[]
  restoredFiles: FileRecord[]
  skippedFiles?: FileRecord[]
  createdAt?: string
  rolledBack?: boolean
}

function isBatchRestorePreviewItem(value: unknown): value is BatchRestorePreviewItem {
  const item = value as Partial<BatchRestorePreviewItem> | null
  return !!item && typeof item.path === 'string' && item.path.length > 0
    && isPathId(item.currentVersionId) && isPathId(item.targetVersionId)
    && typeof item.currentSha256 === 'string' && typeof item.targetSha256 === 'string'
    && typeof item.changed === 'boolean' && typeof item.summary === 'string'
}

function isBatchRestorePreviewResponse(value: unknown): value is { items: BatchRestorePreviewItem[] } {
  const res = value as { items?: unknown } | null
  return !!res && Array.isArray(res.items) && res.items.every(isBatchRestorePreviewItem)
}

function isBatchRestoreResult(value: unknown): value is BatchRestoreResult {
  const res = value as Partial<BatchRestoreResult> | null
  return !!res && Array.isArray(res.beforeSnapshots) && res.beforeSnapshots.every(isFileRecord)
    && Array.isArray(res.restoredFiles) && res.restoredFiles.every(isFileRecord)
}

function isBatchRestoreReceiptsResponse(value: unknown): value is { items: BatchRestoreResult[] } {
  const res = value as { items?: unknown } | null
  return !!res && Array.isArray(res.items) && res.items.every(isBatchRestoreResult)
}

export async function previewBatchRestore(
  projectId: string,
  items: ReadonlyArray<{ path: string; targetVersionId: string }>,
  signal: AbortSignal,
) {
  return request(`${projectPath(projectId)}/workspace/restore-preview`, isBatchRestorePreviewResponse, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ items }),
    signal,
  })
}

export interface BatchRestoreItem {
  path: string
  targetVersionId: string
  expectedCurrentSha256: string
  expectedCurrentVersionId?: string
}

function submitBatchRestore(
  projectId: string,
  payload: { items: readonly BatchRestoreItem[]; rollbackOf?: string } | { rollbackOf: string },
  signal: AbortSignal,
  requestId: string,
) {
  return request(`${projectPath(projectId)}/workspace/restore-batch`, isBatchRestoreResult, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'X-Request-Id': requestId },
    body: JSON.stringify({ requestId, ...payload }),
    signal,
  })
}

export async function executeBatchRestore(
  projectId: string,
  items: readonly BatchRestoreItem[],
  signal: AbortSignal,
  options?: { requestId?: string; rollbackOf?: string },
) {
  return submitBatchRestore(projectId, { items, rollbackOf: options?.rollbackOf || undefined }, signal,
    options?.requestId ?? crypto.randomUUID())
}

export async function rollbackBatchRestore(projectId: string, rollbackOf: string, signal: AbortSignal, requestId: string) {
  return submitBatchRestore(projectId, { rollbackOf }, signal, requestId)
}

export async function listBatchRestoreReceipts(projectId: string, signal: AbortSignal) {
  return request(`${projectPath(projectId)}/files/batch-restore/receipts`, isBatchRestoreReceiptsResponse, { signal })
}

export type EvidenceMetric = 'baselineMean' | 'variantMean' | 'meanDifference'
export type EvidenceReviewAction = 'rebind' | 'dismiss' | 'keep_original'

export interface EvidenceReviewItem {
  sourceLinkId: string
  sourceVersionId: string
  sourcePath: string
  inputPath?: string
  inputVersionId: string
  latestInputVersionId?: string
  taskId: string
  metric: EvidenceMetric | string
  value: string
  text: string
  contextExcerpt?: string
  match: 'unique' | 'multiple' | 'missing' | string
  sourceChanged: boolean
  sameManuscriptVersion?: boolean
  startByte?: number
  endByte?: number
  line?: number
}

export interface EvidenceReviewSummary {
  linked: number
  compared: number
  mismatched: number
  pendingCount: number
  sourceChangedCount: number
  recentLinkedVersionId?: string
  nextBefore?: string
  items: EvidenceReviewItem[]
}

export interface ApplyEvidenceReviewInput {
  requestId: string
  sourceLinkId: string
  observedInputVersionId: string
  action: EvidenceReviewAction
  reason?: string
  taskId?: string
  metric?: EvidenceMetric | string
  startByte?: number
  endByte?: number
}

export interface EvidenceReviewReceipt {
  requestId: string
  action: EvidenceReviewAction
  targetVersionId: string
  sourceLinkId: string
  resultLinkId?: string
  observedInputVersionId: string
}

function isEvidenceReviewItem(value: unknown): value is EvidenceReviewItem {
  const it = value as Partial<EvidenceReviewItem> | null
  return !!it
    && isPathId(it.sourceLinkId)
    && isPathId(it.sourceVersionId)
    && typeof it.sourcePath === 'string'
    && isPathId(it.inputVersionId)
    && isPathId(it.taskId)
    && typeof it.metric === 'string'
    && typeof it.value === 'string'
    && typeof it.text === 'string'
    && typeof it.match === 'string'
    && typeof it.sourceChanged === 'boolean'
    && (it.inputPath === undefined || typeof it.inputPath === 'string')
    && (it.latestInputVersionId === undefined || typeof it.latestInputVersionId === 'string')
    && (it.contextExcerpt === undefined || typeof it.contextExcerpt === 'string')
    && (it.sameManuscriptVersion === undefined || typeof it.sameManuscriptVersion === 'boolean')
    && (it.startByte === undefined || (typeof it.startByte === 'number' && Number.isSafeInteger(it.startByte) && it.startByte >= 0))
    && (it.endByte === undefined || (typeof it.endByte === 'number' && Number.isSafeInteger(it.endByte) && it.endByte > 0))
    && (it.line === undefined || (typeof it.line === 'number' && Number.isSafeInteger(it.line)))
}

export function isEvidenceReviewSummary(value: unknown): value is EvidenceReviewSummary {
  const s = value as Partial<EvidenceReviewSummary> | null
  return !!s
    && typeof s.linked === 'number'
    && typeof s.compared === 'number'
    && typeof s.mismatched === 'number'
    && typeof s.pendingCount === 'number'
    && typeof s.sourceChangedCount === 'number'
    && (s.recentLinkedVersionId === undefined || typeof s.recentLinkedVersionId === 'string')
    && (s.nextBefore === undefined || typeof s.nextBefore === 'string')
    && Array.isArray(s.items)
    && s.items.every(isEvidenceReviewItem)
}

function isEvidenceReviewReceipt(value: unknown): value is EvidenceReviewReceipt {
  const r = value as Partial<EvidenceReviewReceipt> | null
  return !!r
    && typeof r.requestId === 'string'
    && (r.action === 'rebind' || r.action === 'dismiss' || r.action === 'keep_original')
    && isPathId(r.targetVersionId)
    && isPathId(r.sourceLinkId)
    && isPathId(r.observedInputVersionId)
    && (r.resultLinkId === undefined || isPathId(r.resultLinkId))
}

export async function listEvidenceReviews(
  projectId: string,
  versionId: string,
  signal: AbortSignal,
  before?: string,
) {
  const query = before ? `?${new URLSearchParams({ before })}` : ''
  return request(`${versionPath(projectId, versionId)}/evidence-reviews${query}`, isEvidenceReviewSummary, { signal })
}

export async function applyEvidenceReview(
  projectId: string,
  versionId: string,
  input: ApplyEvidenceReviewInput,
  signal: AbortSignal,
) {
  return request(`${versionPath(projectId, versionId)}/evidence-reviews`, isEvidenceReviewReceipt, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(input),
    signal,
  })
}
