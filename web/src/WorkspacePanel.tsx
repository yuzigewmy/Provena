import { useCallback, useEffect, useId, useMemo, useRef, useState } from 'react'
import type { ChangeEvent, ComponentProps, FormEvent, KeyboardEvent as ReactKeyboardEvent } from 'react'
import { citationKeyForDoi } from './citationKey'
import { EditHistoryPanel } from './EditHistoryPanel'
import type { ResearchContext } from './executorApi'
import { CloseIcon, FolderIcon, PlusIcon, SearchIcon, SidebarToggleIcon, SparkleIcon } from './Icons'
import { t, useLocale } from './i18n'
import type { I18nKey } from './i18n'
import type { ComparisonReviewTarget } from './EvidenceReview'
import { LatexExportPanel } from './LatexExportPanel'
import { listCitations } from './literature'
import type { Citation } from './literature'
import { ManuscriptCheckPanel } from './ManuscriptCheckPanel'
import { ManuscriptEvidence } from './ManuscriptEvidence'
import { ManuscriptPDFEvidence } from './ManuscriptPDFEvidence'
import type { PDFEvidenceReference } from './ManuscriptPDFEvidence'
import { ManuscriptReview } from './ManuscriptReview'
import { MarkdownPreview } from './MarkdownPreview'
import { SelectionEdit } from './SelectionEdit'
import type { SelectionEditRange } from './SelectionEdit'
import { WordExport } from './WordExport'
import { WorkspaceBatchRestore } from './WorkspaceBatchRestore'
import { WorkspaceBundle, WorkspaceVersionBundleAdd } from './WorkspaceBundle'
import type { BundleSelection } from './WorkspaceBundle'
import { WorkspaceHTMLPreview } from './WorkspaceHTMLPreview'
import { WorkspaceVersionDiff } from './WorkspaceVersionDiff'
import { errorMessage, ProjectApiError } from './projects'
import { saveLastEditPosition } from './ProjectMemorySummary'
import { engineeringDocumentTemplates, researchBriefPath, researchDocumentTemplates } from './researchDocuments'
import type { ResearchDocumentTemplate } from './researchDocuments'
import { isManuscriptSelection, manuscriptSelectionLimit, sameManuscriptSelection } from './turns'
import type { ManuscriptSelection } from './turns'
import { deleteWorkspaceFile, extractWordText, listFiles, listVersions, readText, readVersion, restoreVersion, saveText } from './workspace'
import type { Document, FilePage, WorkspaceFileKind } from './workspace'
import { buildUtf8LineIndex, charRangeToUtf8Selection, utf8RangeToCharSelection } from './utf8Selection'
import './workspace.css'

const versionDate = new Intl.DateTimeFormat('zh-CN', { dateStyle: 'medium', timeStyle: 'medium' })
const encoder = new TextEncoder()
const markdownExtension = /\.(md|markdown)$/i
const wordExtension = /\.(docx|dotx)$/i
const pdfExtension = /\.pdf$/i
const importableExtension = /\.(md|markdown|docx|dotx|pdf)$/i
const htmlExtension = /\.html?$/i
const fileKindLabels = { markdown: 'Markdown', csv: 'CSV', html: 'HTML', diagram: '流程图' } satisfies Record<WorkspaceFileKind, string>

const fileKindPatterns: Record<WorkspaceFileKind, RegExp> = {
  markdown: markdownExtension,
  csv: /\.csv$/i,
  html: htmlExtension,
  diagram: /^diagrams\/[^/]+\.flow\.json$/,
}

const markdownImportSizeLimit = 5 * 1024 * 1024
const wordImportSizeLimit = 16 * 1024 * 1024
const pdfImportSizeLimit = 32 * 1024 * 1024
const workspaceTextByteLimit = 5 * 1024 * 1024

function fileBadgeLabel(path: string) {
  if (markdownExtension.test(path)) return 'MD'
  if (/\.csv$/i.test(path)) return 'CSV'
  if (htmlExtension.test(path)) return 'HTML'
  if (/\.flow\.json$/i.test(path)) return 'FLOW'
  if (/\.tex$/i.test(path)) return 'TEX'
  return 'TXT'
}

const editorFontSizeKey = 'research-agent.editor.font-size'
const editorLayoutKey = 'research-agent.editor.layout'
const editorAutoSaveKey = 'research-agent.editor.autosave'
const editorRailKey = 'research-agent.editor.rail'

type EditorFontSize = 'sm' | 'md' | 'lg' | 'xl'
type EditorLayoutMode = 'write' | 'split' | 'inspector' | 'preview'
type ManuscriptInspectorTab = 'evidence' | 'review' | 'delivery'

const editorFontSizes: ReadonlyArray<readonly [EditorFontSize, I18nKey]> = [
  ['sm', 'workspace.fontSm'],
  ['md', 'workspace.fontMd'],
  ['lg', 'workspace.fontLg'],
  ['xl', 'workspace.fontXl'],
]

const editorLayoutModes: ReadonlyArray<readonly [EditorLayoutMode, I18nKey]> = [
  ['write', 'workspace.viewWrite'],
  ['split', 'workspace.viewSplit'],
  ['inspector', 'workspace.viewInspector'],
  ['preview', 'workspace.viewPreview'],
]

function storedEditorLayout(): EditorLayoutMode {
  try {
    const val = localStorage.getItem(editorLayoutKey)
    if (val === 'write' || val === 'split' || val === 'inspector' || val === 'preview') return val
  } catch {
    // Fallback to split preview on desktop.
  }
  return typeof window !== 'undefined' && window.innerWidth >= 1100 ? 'split' : 'write'
}

function rememberEditorLayout(mode: EditorLayoutMode) {
  try {
    localStorage.setItem(editorLayoutKey, mode)
  } catch { /* ignore */ }
}

function storedAutoSave(): boolean {
  try {
    return localStorage.getItem(editorAutoSaveKey) !== 'off'
  } catch {
    return true
  }
}

function storedRailOpen(): boolean {
  try {
    const saved = localStorage.getItem(editorRailKey)
    if (saved === 'open') return true
    if (saved === 'closed') return false
  } catch { /* ignore */ }
  return typeof window === 'undefined' || window.innerWidth >= 1440
}

function inspectorTabForHash(hash: string): ManuscriptInspectorTab | undefined {
  const id = hash.replace(/^#/, '')
  if (id === 'advisor-bundle-preset' || id === 'workspace-bundle') return 'delivery'
  if (id === 'manuscript-evidence-anchor' || id === 'manuscript-check-anchor') return 'evidence'
  return undefined
}

function storedEditorFontSize(): EditorFontSize {
  try {
    const value = localStorage.getItem(editorFontSizeKey)
    if (value === 'sm' || value === 'md' || value === 'lg' || value === 'xl') return value
  } catch { /* ignore */ }
  return 'md'
}

function rememberEditorFontSize(size: EditorFontSize) {
  try {
    localStorage.setItem(editorFontSizeKey, size)
  } catch { /* ignore */ }
}

interface OutlineItem {
  level: number
  text: string
  line: number
}

function parseMarkdownOutline(content: string): OutlineItem[] {
  const lines = content.split('\n')
  const items: OutlineItem[] = []
  let inFence = false
  for (let i = 0; i < lines.length; i++) {
    const trimmed = lines[i].trim()
    if (/^(```|~~~)/.test(trimmed)) {
      inFence = !inFence
      continue
    }
    if (inFence) continue
    const match = /^(#{1,4})\s+(.+?)\s*#*$/.exec(trimmed)
    if (match) {
      items.push({
        level: match[1].length,
        text: match[2].replace(/[`*_~]/g, '').trim(),
        line: i + 1,
      })
    }
  }
  return items
}

function computeDraftMetrics(content: string) {
  const lines = content ? content.split('\n').length : 1
  const cjkChars = (content.match(/[\u4e00-\u9fff\u3400-\u4dbf]/g) ?? []).length
  const latinWords = (content.replace(/[\u4e00-\u9fff\u3400-\u4dbf]/g, ' ').match(/[A-Za-z0-9_]+(?:[-'][A-Za-z0-9_]+)*/g) ?? []).length
  const citations = (content.match(/\[@[^\]]+\]|\\cite[a-z]*\*?\{[^}]+\}/g) ?? []).length
  return { lines, words: cjkChars + latinWords, citations }
}

async function extractPdfText(file: File, signal: AbortSignal): Promise<string> {
  const [{ getDocument, GlobalWorkerOptions }, workerModule] = await Promise.all([
    import('pdfjs-dist'),
    import('pdfjs-dist/build/pdf.worker.min.mjs?url'),
  ])
  GlobalWorkerOptions.workerSrc = workerModule.default
  signal.throwIfAborted()

  const data = new Uint8Array(await file.arrayBuffer())
  signal.throwIfAborted()

  const loadingTask = getDocument({
    data,
    cMapUrl: './pdf-resources/cmaps/',
    cMapPacked: true,
    standardFontDataUrl: './pdf-resources/standard_fonts/',
    useSystemFonts: false,
  })
  const onAbort = () => { void loadingTask.destroy() }
  signal.addEventListener('abort', onAbort, { once: true })
  let pdf: Awaited<typeof loadingTask.promise>
  try {
    pdf = await loadingTask.promise
  } catch {
    if (signal.aborted) throw signal.reason
    throw new ProjectApiError('无法解析此 PDF 文件，请确认文件未损坏且未加密。', 400)
  } finally {
    signal.removeEventListener('abort', onAbort)
  }

  try {
    const pages: string[] = []
    let totalBytes = 0
    for (let pageNo = 1; pageNo <= pdf.numPages; pageNo++) {
      signal.throwIfAborted()
      const page = await pdf.getPage(pageNo)
      try {
        const textContent = await page.getTextContent()
        const lines: string[] = []
        let current = ''
        for (const item of textContent.items) {
          if (!('str' in item)) continue
          const piece = item.str
          if (piece) current += piece
          if (item.hasEOL) {
            lines.push(current.trimEnd())
            current = ''
          }
        }
        if (current.trim()) lines.push(current.trimEnd())
        const pageText = lines.join('\n').trim()
        if (pageText) {
          const nextBytes = encoder.encode(pageText).length + 2
          if (totalBytes + nextBytes > workspaceTextByteLimit) break
          pages.push(pageText)
          totalBytes += nextBytes
        }
      } finally {
        page.cleanup()
      }
    }
    const combined = pages.join('\n\n').replace(/\0/g, '').trim()
    if (!combined) {
      throw new ProjectApiError('此 PDF 未包含可提取文字（可能为纯扫描图片），请先 OCR 或转为 Word/Markdown 后再导入。', 422)
    }
    return `${combined}\n`
  } finally {
    await loadingTask.destroy()
  }
}

async function readManuscript(projectId: string, file: File, signal: AbortSignal, targetPath?: string) {
  if (wordExtension.test(file.name)) {
    const extracted = await extractWordText(projectId, file, signal, targetPath)
    return extracted.content
  }
  if (pdfExtension.test(file.name)) {
    return extractPdfText(file, signal)
  }
  let content: string
  try {
    content = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true }).decode(await file.arrayBuffer())
  } catch {
    throw new ProjectApiError('无法读取稿件，请选择 UTF-8 编码的 Markdown 文件。', 400)
  }
  if (!content.trim()) throw new ProjectApiError('稿件为空，请选择有内容的 Markdown 文件。', 400)
  if (content.includes('\0')) throw new ProjectApiError('稿件包含空字符，请检查文件内容。', 400)
  return content
}

function importTargetPath(fileName: string) {
  if (markdownExtension.test(fileName)) return `paper/${fileName}`
  const stem = fileName.replace(/\.(docx|dotx|pdf)$/i, '')
  return `paper/${stem}.md`
}

function savedOffset(source: string, offset: number) {
  if (!source.includes('\r')) return offset
  for (const breakPair of source.matchAll(/\r\n/g)) {
    if (breakPair.index >= offset) break
    offset++
  }
  return offset
}

function textareaOffset(source: string, sourceOffset: number) {
  if (!source.includes('\r')) return sourceOffset
  let crCount = 0
  for (const breakPair of source.matchAll(/\r\n/g)) {
    if (breakPair.index >= sourceOffset) break
    crCount++
  }
  return Math.max(0, sourceOffset - crCount)
}

function requestSignal(controller: AbortController, timeoutMs = 15_000) {
  return AbortSignal.any([controller.signal, AbortSignal.timeout(timeoutMs)])
}

type FileFilters = { search: string; kind?: WorkspaceFileKind }
type FileQuery = FileFilters & { cursor?: string }

function useFilePage(load: (signal: AbortSignal, query: FileQuery) => Promise<FilePage>, key: 'path' | 'versionId') {
  const [state, setState] = useState<{
    page: FilePage
    query: FileQuery
    loading: boolean
    error: string
  }>({ page: { items: [] }, query: { search: '' }, loading: true, error: '' })
  const { page, query, loading, error } = state

  useEffect(() => {
    const controller = new AbortController()
    void load(requestSignal(controller), query).then((next) => {
      if (controller.signal.aborted) return
      setState((current) => {
        if (current.query !== query) return current
        if (!query.cursor) return { ...current, page: next, loading: false }
        const combined = new Map(current.page.items.map((item) => [item[key], item]))
        for (const item of next.items) combined.set(item[key], item)
        return { ...current, page: { items: [...combined.values()], nextCursor: next.nextCursor }, loading: false }
      })
    }).catch((cause: unknown) => {
      if (!controller.signal.aborted) setState((current) => current.query === query
        ? { ...current, error: errorMessage(cause), loading: false } : current)
    })
    return () => controller.abort()
  }, [key, load, query])

  function loadPage(next: FileQuery) {
    setState(current => ({
      page: next.search === current.query.search && next.kind === current.query.kind ? current.page : { items: [] },
      query: next, loading: true, error: '',
    }))
  }

  return {
    ...page, loading, error, search: query.search, kind: query.kind,
    retry: () => loadPage({ ...query }), more: () => loadPage({ ...query, cursor: page.nextCursor }),
    filter: (filters: FileFilters) => loadPage(filters),
  }
}

function PageControls({ page, label }: { page: ReturnType<typeof useFilePage>; label: string }) {
  if (page.loading) return <p className="workspace-note" role="status">正在加载{label}…</p>
  if (page.error) return <>
    <p className="form-error" role="alert">{page.error}</p>
    <button className="button outline" type="button" onClick={page.retry}>重试加载{label}</button>
  </>
  if (page.nextCursor) return <button className="button outline" type="button" onClick={page.more}>加载更多{label}</button>
  return null
}

type RevisionActions = NonNullable<ComponentProps<typeof ManuscriptReview>['revisionActions']>
type InitialFinding = ComponentProps<typeof ManuscriptReview>['initialFinding']

type VersionPreviewProps = {
  projectId: string
  versionId: string
  restoreBlocked: string | undefined
  current: Document
  onRestore: (versionId: string) => void
  revisionActions: RevisionActions
  initialFinding: InitialFinding
  bundleSelection: BundleSelection
}

function VersionPreview({ projectId, versionId, restoreBlocked, current, onRestore, revisionActions, initialFinding, bundleSelection }: VersionPreviewProps) {
  const isCurrent = versionId === current.versionId
  const [document, setDocument] = useState<Document>()
  const [error, setError] = useState('')
  const [attempt, setAttempt] = useState(0)

  useEffect(() => {
    const controller = new AbortController()
    void readVersion(projectId, versionId, requestSignal(controller)).then((document) => {
      if (!controller.signal.aborted) setDocument(document)
    }).catch((error: unknown) => {
      if (!controller.signal.aborted) setError(errorMessage(error))
    })
    return () => controller.abort()
  }, [projectId, versionId, attempt])

  if (error) return <>
    <p className="form-error" role="alert">{error}</p>
    <button className="button outline" type="button" onClick={() => {
      setError('')
      setAttempt((value) => value + 1)
    }}>重试查看版本</button>
  </>
  if (!document) return <p className="workspace-note" role="status">正在加载版本内容…</p>

  return <div className="workspace-preview">
    <div className="workspace-heading">
      <p className="workspace-note">只读预览 · <time dateTime={document.createdAt}>{versionDate.format(new Date(document.createdAt))}</time></p>
      <WorkspaceVersionBundleAdd version={document} selection={bundleSelection} historical />
    </div>
    {!isCurrent && (
      <div className="workspace-actions" style={{ marginBlockEnd: '0.5rem' }}>
        <button className="button primary" type="button" disabled={!!restoreBlocked}
          onClick={() => onRestore(versionId)}>恢复为此版本</button>
        {restoreBlocked && <span className="workspace-note">{restoreBlocked}</span>}
      </div>
    )}
    {!isCurrent && <WorkspaceVersionDiff projectId={projectId} historical={document} current={current} />}
    {document.content
      ? <pre className="workspace-text" tabIndex={0} aria-label="版本内容" dir="auto">{document.content}</pre>
      : <p className="workspace-note">此版本为空文件。</p>}
    {htmlExtension.test(document.path) && <WorkspaceHTMLPreview projectId={projectId} file={document} />}
    {markdownExtension.test(document.path) && <>
      <ManuscriptEvidence projectId={projectId} versionId={document.versionId} readOnly />
      <ManuscriptPDFEvidence projectId={projectId} versionId={document.versionId} readOnly />
    </>}
    {!isCurrent && document.content.trim() && markdownExtension.test(document.path) && <>
      <ManuscriptCheckPanel key={document.versionId} projectId={projectId} file={document} dirty={false} readOnly onJumpToLine={() => {}} />
      <WordExport key={document.versionId} projectId={projectId} versionId={document.versionId} sourceSha256={document.sha256} />
      <ManuscriptReview projectId={projectId} versionId={document.versionId} sourceSha256={document.sha256}
        revisionActions={revisionActions} initialFinding={initialFinding} />
    </>}
  </div>
}

function VersionHistory({ projectId, document, restoreBlocked, onRestore, selected, onSelect, applying, revisionActions, initialFinding, bundleSelection }: {
  projectId: string
  document: Document
  restoreBlocked: string | undefined
  onRestore: (versionId: string) => void
  selected?: string
  onSelect: (versionId: string) => void
  applying: boolean
  revisionActions: RevisionActions
  initialFinding: InitialFinding
  bundleSelection: BundleSelection
}) {
  const { path, versionId: currentId } = document
  const load = useCallback((signal: AbortSignal, { cursor }: FileQuery) => listVersions(projectId, path, signal, cursor), [projectId, path])
  const page = useFilePage(load, 'versionId')

  return <div className="workspace-history">
    {page.items.length > 0 && <ul className="workspace-list" role="list" aria-label="版本历史">
      {page.items.map(({ versionId, createdAt }) => (
        <li key={versionId}>
          <button className="workspace-row" type="button" aria-pressed={selected === versionId}
            disabled={applying} onClick={() => onSelect(versionId)}>
            <time dateTime={createdAt}>{versionDate.format(new Date(createdAt))}</time>
            <span className="workspace-note">{versionId === currentId ? '当前版本' : versionId.slice(-8)}</span>
          </button>
        </li>
      ))}
    </ul>}
    <PageControls page={page} label="版本" />
    {!page.loading && !page.error && !page.items.length && <p className="workspace-note">暂无版本。</p>}
    {selected && <VersionPreview key={selected} projectId={projectId} versionId={selected}
      restoreBlocked={restoreBlocked} current={document} onRestore={onRestore}
      revisionActions={revisionActions} initialFinding={initialFinding} bundleSelection={bundleSelection} />}
  </div>
}

export interface WorkspaceReviewTarget {
  versionId: string
  path?: string
  sourceLinkId?: string
  line?: number
  startByte?: number
  endByte?: number
  finding?: { reviewId: string; number: number }
  editInstruction?: string
  openReviewOnly?: boolean
  fallbackToFirstMarkdown?: boolean
  seq: number
}

type Destination =
  | { kind: 'open'; path: string }
  | { kind: 'create'; path: string; content: string }
  | { kind: 'import'; path: string; file: File }
  | { kind: 'review'; path: string; target: WorkspaceReviewTarget }
type Operation = Destination['kind'] | 'save' | 'reload' | 'restore' | 'delete'

const destinationLabel = { open: '打开', create: '创建', import: '导入', review: '定位' }
const progress: Record<Operation, string> = {
  open: '正在打开…', create: '正在创建…', import: '正在导入…', review: '正在定位版本…',
  save: '正在保存…', reload: '正在重新加载…', restore: '正在恢复版本…', delete: '正在删除…',
}

type WorkspaceProps = {
  projectId: string
  publishedPaths: string[]
  onFileDeleted?: (path: string) => void
  manuscriptIntake?: boolean
  isEngineering?: boolean
  onOpenEngineeringPreview?: () => void
  manuscriptSelections: readonly ManuscriptSelection[]
  onManuscriptSelection: (selection: ManuscriptSelection) => void
  pdfReferences: readonly PDFEvidenceReference[]
  bundleSelection: BundleSelection
  externalEvidenceRevision?: number
  focusSourceLinkId?: string
  reviewTarget?: WorkspaceReviewTarget
  onRequestComparisonRerun?: (target: ComparisonReviewTarget) => void
  onOpenResearchContext?: (ctx: ResearchContext) => void
}

export function WorkspacePanel(props: WorkspaceProps) {
  return <ProjectWorkspace key={props.projectId} {...props} />
}

function ProjectWorkspace({
  projectId,
  publishedPaths,
  onFileDeleted,
  manuscriptIntake,
  isEngineering,
  onOpenEngineeringPreview,
  manuscriptSelections,
  onManuscriptSelection,
  pdfReferences,
  bundleSelection,
  externalEvidenceRevision = 0,
  focusSourceLinkId,
  reviewTarget,
  onRequestComparisonRerun,
  onOpenResearchContext,
}: WorkspaceProps) {
  const availableTemplates: ReadonlyArray<ResearchDocumentTemplate> = isEngineering
    ? [...engineeringDocumentTemplates, ...researchDocumentTemplates]
    : researchDocumentTemplates
  const locale = useLocale()
  const id = useId()
  const load = useCallback((signal: AbortSignal, { cursor, kind, search }: FileQuery) => listFiles(projectId, signal, cursor, kind, search), [projectId])
  const page = useFilePage(load, 'path')
  const [searchInput, setSearchInput] = useState('')
  const [createdPaths, setCreatedPaths] = useState<string[]>([])
  const [creating, setCreating] = useState(false)
  const [name, setName] = useState('')
  const [template, setTemplate] = useState<ResearchDocumentTemplate>()
  const [document, setDocument] = useState<Document>()
  const [draft, setDraft] = useState('')
  const [selection, setSelection] = useState<SelectionEditRange>()
  const [rawCharSel, setRawCharSel] = useState<{ start: number; end: number; text: string }>()
  const [activeCursorLine, setActiveCursorLine] = useState(1)
  const [applying, setApplying] = useState(false)
  const [history, setHistory] = useState(false)
  const [historyVersion, setHistoryVersion] = useState<string>()
  const [historyFinding, setHistoryFinding] = useState<InitialFinding>()
  const [evidenceRevision, setEvidenceRevision] = useState(0)
  const [destination, setDestination] = useState<Destination>()
  const [busy, setBusy] = useState<Operation>()
  const [confirmDeletePath, setConfirmDeletePath] = useState<string>()
  const [error, setError] = useState('')
  const [conflict, setConflict] = useState(false)
  const [editorFontSize, setEditorFontSize] = useState<EditorFontSize>(storedEditorFontSize)
  const [editorLayout, setEditorLayout] = useState<EditorLayoutMode>(() => {
    if (typeof window !== 'undefined' && inspectorTabForHash(window.location.hash)) return 'inspector'
    if (manuscriptIntake) return 'inspector'
    return storedEditorLayout()
  })
  const [leftRailOpen, setLeftRailOpen] = useState<boolean>(storedRailOpen)
  const [autoSave, setAutoSave] = useState<boolean>(storedAutoSave)
  const [inspectorTab, setInspectorTab] = useState<ManuscriptInspectorTab>(() => {
    if (typeof window !== 'undefined') {
      const fromHash = inspectorTabForHash(window.location.hash)
      if (fromHash) return fromHash
    }
    return manuscriptIntake ? 'review' : 'evidence'
  })
  const [jumpedLine, setJumpedLine] = useState<number>()
  const [editPrefill, setEditPrefill] = useState<{ text: string; seq: number }>()
  const [reviewNotice, setReviewNotice] = useState('')

  // Citation autocomplete popover state (`[@` trigger or toolbar button)
  const [citeOpen, setCiteOpen] = useState(false)
  const [citeFilter, setCiteFilter] = useState('')
  const [citeItems, setCiteItems] = useState<Citation[]>([])
  const [citeLoading, setCiteLoading] = useState(false)
  const [citeTriggerRange, setCiteTriggerRange] = useState<{ start: number; end: number }>()

  const operation = useRef<AbortController | null>(null)
  const selectionRafRef = useRef<number | null>(null)
  const autoOpenedRef = useRef(false)
  const editor = useRef<HTMLTextAreaElement>(null)
  const gutterRef = useRef<HTMLDivElement>(null)
  const discardPrompt = useRef<HTMLDivElement>(null)
  const manuscriptInput = useRef<HTMLInputElement>(null)

  const currentPath = document?.path
  const dirty = document !== undefined && draft !== document.content
  const savedUtf8Index = useMemo(
    () => (document && !dirty ? buildUtf8LineIndex(document.content) : undefined),
    [document, dirty],
  )
  const locked = !!busy || applying
  const isMarkdown = document !== undefined && markdownExtension.test(document.path)
  const outline = useMemo(() => (isMarkdown ? parseMarkdownOutline(draft) : []), [isMarkdown, draft])
  const metrics = useMemo(() => computeDraftMetrics(draft), [draft])
  const lineNumbers = useMemo(() => Array.from({ length: Math.max(1, metrics.lines) }, (_, i) => i + 1), [metrics.lines])

  const quoteCandidate = document && isMarkdown && !dirty && selection
    ? { ...selection, path: document.path, versionId: document.versionId, sha256: document.sha256 }
    : undefined
  const selectedQuote = isManuscriptSelection(quoteCandidate) ? quoteCandidate : undefined
  const currentQuote = manuscriptSelections.find(({ path }) => path === currentPath)
  const alreadyQuoted = !!selectedQuote && sameManuscriptSelection(selectedQuote, currentQuote)
  const quoteLimitReached = manuscriptSelections.length >= manuscriptSelectionLimit && !currentQuote

  const brief = document?.path === researchBriefPath ? document : undefined
  const briefCandidate = brief && !dirty && !conflict ? {
    path: brief.path,
    versionId: brief.versionId,
    sha256: brief.sha256,
    text: brief.content,
    startByte: 0,
    endByte: brief.size,
  } : undefined
  const briefQuote = isManuscriptSelection(briefCandidate) ? briefQuoteFromCandidate(briefCandidate) : undefined

  const recentPaths = [...publishedPaths, ...createdPaths]
  const asciiLower = (text: string) => text.replace(/[A-Z]/g, letter => letter.toLowerCase())
  const needle = asciiLower(searchInput.trim())
  const allKnownPaths = [...new Set([
    ...recentPaths,
    ...page.items.map(({ path }) => path),
  ])]
  const paths = allKnownPaths.filter(path =>
    (!needle || asciiLower(path).includes(needle))
    && (!page.kind || fileKindPatterns[page.kind].test(path)),
  )

  const restoreBlocked = conflict ? '请先重新加载当前文件。'
    : dirty ? '请先保存草稿或放弃修改。'
      : applying ? '正在应用修改建议。' : busy ? progress[busy] : undefined

  useEffect(() => () => {
    operation.current?.abort()
    if (selectionRafRef.current !== null) {
      window.cancelAnimationFrame(selectionRafRef.current)
      selectionRafRef.current = null
    }
  }, [])

  useEffect(() => { if (destination) discardPrompt.current?.focus() }, [destination])

  useEffect(() => {
    function syncInspectorFromHash() {
      const targetTab = inspectorTabForHash(window.location.hash)
      if (targetTab) {
        setInspectorTab(targetTab)
        setEditorLayout('inspector')
      }
    }
    syncInspectorFromHash()
    window.addEventListener('hashchange', syncInspectorFromHash)
    return () => window.removeEventListener('hashchange', syncInspectorFromHash)
  }, [])

  // Auto-open the primary manuscript file on initial visit so the IDE canvas is never needlessly blank
  useEffect(() => {
    if (autoOpenedRef.current || page.loading || document || creating || reviewTarget) return
    if (allKnownPaths.length === 0) return
    autoOpenedRef.current = true
    const preferred =
      allKnownPaths.find((p) => p === 'paper/main.md' || p === 'paper/manuscript.md')
      ?? allKnownPaths.find((p) => markdownExtension.test(p))
      ?? allKnownPaths[0]
    if (preferred) {
      goTo({ kind: 'open', path: preferred })
    }
  }, [page.loading, allKnownPaths, document, creating, reviewTarget])

  // Load verified project citations when Citation Picker opens
  useEffect(() => {
    if (!citeOpen) return
    const controller = new AbortController()
    setCiteLoading(true)
    void listCitations(projectId, requestSignal(controller)).then((res) => {
      if (!controller.signal.aborted) setCiteItems(res.items)
    }).catch(() => {
      // Keep existing list if offline or empty.
    }).finally(() => {
      if (!controller.signal.aborted) setCiteLoading(false)
    })
    return () => controller.abort()
  }, [citeOpen, projectId])

  // Debounced Auto-Save (1.5s after typing stops)
  useEffect(() => {
    if (!autoSave || !document || !dirty || locked || conflict || destination) return
    const timer = window.setTimeout(() => {
      if (!operation.current && !applying) {
        void saveCurrentDraft(document, draft, true)
      }
    }, 1_500)
    return () => window.clearTimeout(timer)
  }, [autoSave, document, draft, dirty, locked, conflict, destination, applying])

  function loadDocument(next: Document, preserveFocusSelection = false) {
    setDocument(next)
    setDraft(next.content)
    if (!preserveFocusSelection) {
      setSelection(undefined)
      setRawCharSel(undefined)
    }
    setConflict(false)
    saveLastEditPosition(projectId, { path: next.path, versionId: next.versionId })
    setReviewNotice('')
  }

  async function saveCurrentDraft(doc: Document, textToSave: string, silentFocus = false): Promise<Document | undefined> {
    if (operation.current || applying) return undefined
    const controller = new AbortController()
    operation.current = controller
    setBusy('save')
    setError('')
    try {
      const saved = await saveText(projectId, doc.path, textToSave, doc.sha256, requestSignal(controller))
      if (controller.signal.aborted) return undefined
      const selStart = editor.current?.selectionStart
      const selEnd = editor.current?.selectionEnd
      loadDocument(saved, silentFocus)
      if (silentFocus && editor.current && selStart !== undefined && selEnd !== undefined) {
        const nextIdx = buildUtf8LineIndex(saved.content)
        if (selEnd > selStart) {
          const sOff = savedOffset(saved.content, selStart)
          const eOff = savedOffset(saved.content, selEnd)
          const utf8Sel = charRangeToUtf8Selection(nextIdx, sOff, eOff)
          setSelection(utf8Sel)
        }
      }
      return saved
    } catch (cause) {
      if (!controller.signal.aborted) {
        if (cause instanceof ProjectApiError && cause.status === 409 && cause.code === 'REVISION_CONFLICT') {
          setConflict(true)
        } else {
          setError(errorMessage(cause))
        }
      }
      return undefined
    } finally {
      operation.current = null
      if (!controller.signal.aborted) setBusy(undefined)
    }
  }

  // Ensures document is saved first, then resolves exact UTF-8 selection range for 1-click AI actions
  async function ensureSavedSelection(): Promise<{ doc: Document; utf8Sel: SelectionEditRange } | undefined> {
    if (!document) return undefined
    const charRange = rawCharSel
    if (!charRange || charRange.end <= charRange.start) return undefined
    let activeDoc = document
    if (dirty) {
      const saved = await saveCurrentDraft(document, draft, true)
      if (!saved) return undefined
      activeDoc = saved
    }
    const idx = buildUtf8LineIndex(activeDoc.content)
    const start = savedOffset(activeDoc.content, charRange.start)
    const end = savedOffset(activeDoc.content, charRange.end)
    const utf8Sel = charRangeToUtf8Selection(idx, start, end)
    if (!utf8Sel) return undefined
    setSelection(utf8Sel)
    return { doc: activeDoc, utf8Sel }
  }

  async function handleQuickPolishSelection() {
    const resolved = await ensureSavedSelection()
    if (!resolved) return
    setInspectorTab('review')
    setEditorLayout('inspector')
  }

  async function handleQuickQuoteToCopilot(verifyClaim = false) {
    const resolved = await ensureSavedSelection()
    if (!resolved) return
    const { doc, utf8Sel } = resolved
    const candidate = { ...utf8Sel, path: doc.path, versionId: doc.versionId, sha256: doc.sha256 }
    if (!isManuscriptSelection(candidate)) {
      setError('选区超出单次引用上限（最多 8 KiB），请缩小选区范围。')
      return
    }
    if (!quoteLimitReached) {
      onManuscriptSelection(candidate)
    }
    if (verifyClaim && onOpenResearchContext) {
      onOpenResearchContext({
        kind: 'file',
        versionId: doc.versionId,
        path: doc.path,
        startByte: candidate.startByte,
        endByte: candidate.endByte,
        promptDraft: '请仅针对我选中的这段稿件原句，核对核心论点、定量证据支撑与适用边界，指出是否存在过度断言或需补充的前提。',
      })
    } else if (onOpenResearchContext) {
      onOpenResearchContext({
        kind: 'file',
        versionId: doc.versionId,
        path: doc.path,
        startByte: candidate.startByte,
        endByte: candidate.endByte,
      })
    }
  }

  function toggleLeftRail() {
    setLeftRailOpen((prev) => {
      const next = !prev
      try { localStorage.setItem(editorRailKey, next ? 'open' : 'closed') } catch { /* ignore */ }
      return next
    })
  }

  function toggleAutoSave() {
    setAutoSave((prev) => {
      const next = !prev
      try { localStorage.setItem(editorAutoSaveKey, next ? 'on' : 'off') } catch { /* ignore */ }
      return next
    })
  }

  function insertAtCursor(snippet: string, wrapPair?: readonly [string, string]) {
    const el = editor.current
    if (!el || locked) return
    const start = el.selectionStart
    const end = el.selectionEnd
    const current = draft
    let nextText: string
    let nextCursorStart: number
    let nextCursorEnd: number
    if (wrapPair) {
      const [prefix, suffix] = wrapPair
      const selected = current.slice(start, end) || snippet
      nextText = current.slice(0, start) + prefix + selected + suffix + current.slice(end)
      nextCursorStart = start + prefix.length
      nextCursorEnd = nextCursorStart + selected.length
    } else if (citeTriggerRange) {
      nextText = current.slice(0, citeTriggerRange.start) + snippet + current.slice(citeTriggerRange.end)
      nextCursorStart = citeTriggerRange.start + snippet.length
      nextCursorEnd = nextCursorStart
    } else {
      nextText = current.slice(0, start) + snippet + current.slice(end)
      nextCursorStart = start + snippet.length
      nextCursorEnd = nextCursorStart
    }
    setDraft(nextText)
    setCiteOpen(false)
    setCiteTriggerRange(undefined)
    window.requestAnimationFrame(() => {
      el.focus()
      el.setSelectionRange(nextCursorStart, nextCursorEnd)
    })
  }

  function handleEditorKeyDown(event: ReactKeyboardEvent<HTMLTextAreaElement>) {
    if ((event.metaKey || event.ctrlKey) && !event.altKey && event.key.toLowerCase() === 's') {
      event.preventDefault()
      if (document && dirty && !locked && !conflict) {
        void saveCurrentDraft(document, draft, true)
      }
      return
    }
    if (isMarkdown && (event.metaKey || event.ctrlKey) && !event.altKey && event.key.toLowerCase() === 'b') {
      event.preventDefault()
      insertAtCursor('重点内容', ['**', '**'])
      return
    }
    if (isMarkdown && (event.metaKey || event.ctrlKey) && !event.altKey && event.key.toLowerCase() === 'i') {
      event.preventDefault()
      insertAtCursor('术语', ['*', '*'])
      return
    }
    if (event.key === 'Escape' && citeOpen) {
      event.preventDefault()
      setCiteOpen(false)
      setCiteTriggerRange(undefined)
    }
  }

  function syncCursorAndSelection(control: HTMLTextAreaElement) {
    const pos = control.selectionStart
    const before = control.value.slice(0, pos)
    const lineNo = before.split('\n').length
    setActiveCursorLine(lineNo)

    if (control.selectionEnd > control.selectionStart) {
      const selText = control.value.slice(control.selectionStart, control.selectionEnd)
      if (selText.trim()) {
        setRawCharSel({ start: control.selectionStart, end: control.selectionEnd, text: selText })
      } else {
        setRawCharSel(undefined)
      }
    } else {
      setRawCharSel(undefined)
    }

    // Detect `[@` citation trigger right before cursor
    if (isMarkdown && control.selectionStart === control.selectionEnd) {
      const tailMatch = /\[@([A-Za-z0-9_-]{0,32})$/.exec(before)
      if (tailMatch) {
        setCiteOpen(true)
        setCiteFilter(tailMatch[1])
        setCiteTriggerRange({ start: pos - tailMatch[0].length, end: pos })
      } else if (citeTriggerRange) {
        setCiteOpen(false)
        setCiteTriggerRange(undefined)
      }
    }

    if (!document || dirty || !savedUtf8Index || control.selectionStart === control.selectionEnd) {
      setSelection((prev) => (prev === undefined ? prev : undefined))
      return
    }
    const source = document.content
    const start = savedOffset(source, control.selectionStart)
    const end = savedOffset(source, control.selectionEnd)
    const next = charRangeToUtf8Selection(savedUtf8Index, start, end)
    setSelection((prev) =>
      prev && next && prev.startByte === next.startByte && prev.endByte === next.endByte ? prev : next,
    )
  }

  function scheduleSelectText() {
    if (selectionRafRef.current !== null) return
    selectionRafRef.current = window.requestAnimationFrame(() => {
      selectionRafRef.current = null
      if (editor.current) syncCursorAndSelection(editor.current)
    })
  }

  function selectByteRange(content: string, startByte: number, endByte: number, pathHint?: string, verHint?: string) {
    const control = editor.current
    if (!control || startByte < 0 || endByte <= startByte) return false
    const idx = savedUtf8Index?.content === content ? savedUtf8Index : buildUtf8LineIndex(content)
    const span = utf8RangeToCharSelection(idx, startByte, endByte)
    if (!span) return false
    const uiStart = textareaOffset(content, span.charStart)
    const uiEnd = textareaOffset(content, span.charEnd)
    control.focus()
    control.setSelectionRange(uiStart, uiEnd)
    const ratio = span.totalLines > 1 ? (span.lineNumber - 1) / (span.totalLines - 1) : 0
    control.scrollTop = Math.max(0, Math.round(ratio * Math.max(0, control.scrollHeight - control.clientHeight)))
    if (gutterRef.current) gutterRef.current.scrollTop = control.scrollTop
    setJumpedLine(span.lineNumber)
    setActiveCursorLine(span.lineNumber)
    setSelection({ startByte, endByte, text: span.text })
    setRawCharSel({ start: uiStart, end: uiEnd, text: span.text })
    saveLastEditPosition(projectId, {
      path: pathHint ?? document?.path ?? '',
      versionId: verHint ?? document?.versionId ?? '',
      line: span.lineNumber,
    })
    return true
  }

  function changeEditorFontSize(next: EditorFontSize) {
    setEditorFontSize(next)
    rememberEditorFontSize(next)
  }

  function changeEditorLayout(next: EditorLayoutMode) {
    setEditorLayout(next)
    rememberEditorLayout(next)
  }

  function jumpToLine(lineNumber: number) {
    const control = editor.current
    if (!control) return
    if (editorLayout === 'preview') changeEditorLayout('split')
    const text = control.value
    const lines = text.split('\n')
    const targetLine = Math.max(1, Math.min(lines.length, Math.trunc(lineNumber)))
    let start = 0
    for (let i = 0; i < targetLine - 1; i++) {
      start += lines[i].length + 1
    }
    const end = start + (lines[targetLine - 1]?.length ?? 0)
    control.focus()
    control.setSelectionRange(start, end)
    const ratio = lines.length > 1 ? (targetLine - 1) / (lines.length - 1) : 0
    control.scrollTop = Math.max(0, Math.round(ratio * Math.max(0, control.scrollHeight - control.clientHeight)))
    if (gutterRef.current) gutterRef.current.scrollTop = control.scrollTop
    setJumpedLine(targetLine)
    setActiveCursorLine(targetLine)
    if (document) {
      saveLastEditPosition(projectId, { path: document.path, versionId: document.versionId, line: targetLine })
    }
    syncCursorAndSelection(control)
  }

  function reviewActionsFor(reviewVersionId: string, baseVersionId: string): RevisionActions {
    return {
      versionId: baseVersionId,
      disabled: locked || dirty || conflict,
      onApplying: setApplying,
      onApplied: (next, reviewId, number) => {
        loadDocument(next)
        setHistoryVersion(reviewVersionId)
        setHistoryFinding({ reviewId, number })
        setHistory(true)
      },
    }
  }

  async function run(kind: Operation, send: (signal: AbortSignal) => Promise<Document>) {
    if (operation.current || applying) return
    const controller = new AbortController()
    operation.current = controller
    setBusy(kind)
    setError('')
    setDestination(undefined)
    try {
      const next = await send(requestSignal(controller, kind === 'import' ? 45_000 : 15_000))
      if (controller.signal.aborted) return
      loadDocument(next)
      setJumpedLine(undefined)
      if (kind === 'open' || kind === 'create' || kind === 'import') {
        setHistory(false)
        setHistoryVersion(undefined)
        setHistoryFinding(undefined)
      }
      if (kind === 'create' || kind === 'import') {
        setCreatedPaths((paths) => paths.includes(next.path) ? paths : [next.path, ...paths])
        setCreating(false)
        setName('')
        setTemplate(undefined)
      }
    } catch (error) {
      if (controller.signal.aborted) return
      if (error instanceof ProjectApiError && error.status === 409 && error.code === 'REVISION_CONFLICT') {
        if (kind === 'import') setError('同名稿件已存在，请更换文件名后重新导入。')
        else if (kind === 'create') setError('此路径已有文件，请选择其他路径。')
        else setConflict(true)
      } else setError(errorMessage(error))
    } finally {
      operation.current = null
      if (!controller.signal.aborted) setBusy(undefined)
    }
  }

  function goTo(next: Destination) {
    if (next.kind === 'review') {
      void applyReviewTarget(next.target)
      return
    }
    const { kind, path } = next
    void run(kind, async (signal) => {
      if (kind === 'open') return readText(projectId, path, signal)
      const content = kind === 'import' ? await readManuscript(projectId, next.file, signal, path) : next.content
      signal.throwIfAborted()
      return saveText(projectId, path, content, '', signal)
    })
  }

  const appliedReviewSeqRef = useRef(0)

  async function applyReviewTarget(target: WorkspaceReviewTarget) {
    if (operation.current || applying) return
    const controller = new AbortController()
    operation.current = controller
    setBusy('review')
    setError('')
    setDestination(undefined)
    try {
      const signal = requestSignal(controller, 15_000)
      if (!target.versionId) {
        let targetPath = target.path
        if (!targetPath && target.fallbackToFirstMarkdown) {
          const filePage = await listFiles(projectId, signal, undefined, 'markdown')
          targetPath = filePage.items[0]?.path
        }
        if (targetPath) {
          try {
            const latestDoc = await readText(projectId, targetPath, signal)
            if (controller.signal.aborted) return
            loadDocument(latestDoc)
          } catch {
            if (!controller.signal.aborted) {
              setReviewNotice(`尚未创建 ${targetPath}，您可点击左侧「+ 新建」选择对应模板初始化。`)
            }
          }
        } else if (target.openReviewOnly) {
          setInspectorTab('review')
          setEditorLayout('inspector')
          setReviewNotice('该工单缺少唯一版本定位，请在右侧「审稿与局部修订」或「版本历史」中核对原评审记录。')
        }
        return
      }
      const targetDoc = await readVersion(projectId, target.versionId, signal)
      signal.throwIfAborted()
      const latestDoc = await readText(projectId, targetDoc.path, signal)
      if (controller.signal.aborted) return
      loadDocument(latestDoc)
      if (target.sourceLinkId) {
        setInspectorTab('evidence')
        setEditorLayout('inspector')
      } else if (target.editInstruction || target.openReviewOnly || target.finding) {
        setInspectorTab('review')
        setEditorLayout('inspector')
      }
      if (targetDoc.versionId !== latestDoc.versionId) {
        setHistory(true)
        setHistoryVersion(targetDoc.versionId)
        setHistoryFinding(target.finding)
        setReviewNotice('此引用/工单对应历史旧版稿件，已在右侧只读展开历史版本对照。')
      } else {
        setHistory(false)
        setHistoryVersion(undefined)
        setHistoryFinding(undefined)
        if (target.editInstruction) {
          setEditPrefill((prev) => ({ text: target.editInstruction!, seq: (prev?.seq ?? 0) + 1 }))
        }
        window.requestAnimationFrame(() => {
          if (target.startByte !== undefined && target.endByte !== undefined && target.endByte > target.startByte) {
            if (selectByteRange(latestDoc.content, target.startByte, target.endByte, latestDoc.path, latestDoc.versionId)) return
          }
          if (target.line && target.line >= 1) {
            jumpToLine(target.line)
          }
        })
      }
    } catch (cause) {
      if (!controller.signal.aborted) setError(errorMessage(cause))
    } finally {
      operation.current = null
      if (!controller.signal.aborted) setBusy(undefined)
    }
  }

  useEffect(() => {
    if (!reviewTarget || reviewTarget.seq === appliedReviewSeqRef.current) return
    appliedReviewSeqRef.current = reviewTarget.seq
    if (dirty && autoSave && document) {
      void saveCurrentDraft(document, draft, true).then((saved) => {
        if (saved) void applyReviewTarget(reviewTarget)
      })
      return
    }
    if (dirty) {
      setDestination({
        kind: 'review',
        path: reviewTarget.path ?? currentPath ?? reviewTarget.versionId.slice(0, 8),
        target: reviewTarget,
      })
      return
    }
    void applyReviewTarget(reviewTarget)
  }, [reviewTarget, dirty, currentPath])

  function requestDestination(next: Destination) {
    if (operation.current || applying) return
    if (next.kind === 'open' && next.path === currentPath) {
      setDestination(undefined)
      editor.current?.focus()
    } else if (dirty && autoSave && document && !conflict) {
      void saveCurrentDraft(document, draft, true).then((saved) => {
        if (saved) goTo(next)
      })
    } else if (dirty) {
      setDestination(next)
    } else {
      goTo(next)
    }
  }

  function selectTemplate(templateId: string) {
    const next = availableTemplates.find(({ id: tid }) => tid === templateId)
    if (next) setName(next.path)
    else if (name === template?.path) setName('')
    setTemplate(next)
    if (destination?.kind === 'create') setDestination(undefined)
  }

  function create(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!name.trim()) return
    if (template && (name === currentPath || paths.includes(name))) {
      setDestination(undefined)
      setError('此路径已有文件，请选择其他路径。')
      return
    }
    requestDestination({ kind: 'create', path: name.trim(), content: template?.content ?? '' })
  }

  function importManuscript(event: ChangeEvent<HTMLInputElement>) {
    const file = event.currentTarget.files?.[0]
    event.currentTarget.value = ''
    if (!file || operation.current || applying) return

    setDestination(undefined)
    if (!importableExtension.test(file.name)) {
      setError('请选择 Word（.docx/.dotx）、PDF（.pdf）或 Markdown（.md/.markdown）文件。')
      return
    }
    if (/[\\/:\p{Cc}]/u.test(file.name)) {
      setError('稿件文件名包含无效字符，请更换文件名。')
      return
    }
    if (markdownExtension.test(file.name) && file.size > markdownImportSizeLimit) {
      setError('单个 Markdown 文件不能超过 5 MiB。')
      return
    }
    if (wordExtension.test(file.name) && file.size > wordImportSizeLimit) {
      setError('单个 Word 文件不能超过 16 MiB。')
      return
    }
    if (pdfExtension.test(file.name) && file.size > pdfImportSizeLimit) {
      setError('单个 PDF 文件不能超过 32 MiB。')
      return
    }
    setError('')
    requestDestination({ kind: 'import', path: importTargetPath(file.name), file })
  }

  function restore(versionId: string) {
    if (!document || dirty || conflict || versionId === document.versionId) return
    void run('restore', (signal) => restoreVersion(projectId, versionId, document.sha256, signal))
  }

  async function removeFile(path: string) {
    if (operation.current || applying) return
    const controller = new AbortController()
    operation.current = controller
    setBusy('delete')
    setError('')
    setDestination(undefined)
    try {
      await deleteWorkspaceFile(projectId, path, requestSignal(controller))
      if (controller.signal.aborted) return
      setConfirmDeletePath(undefined)
      setCreatedPaths((current) => current.filter((item) => item !== path))
      onFileDeleted?.(path)
      if (currentPath === path) {
        setDocument(undefined)
        setDraft('')
        setConflict(false)
        setSelection(undefined)
        setRawCharSel(undefined)
        setJumpedLine(undefined)
        setHistory(false)
        setHistoryVersion(undefined)
        setHistoryFinding(undefined)
      }
      page.retry()
    } catch (cause) {
      if (!controller.signal.aborted) setError(errorMessage(cause))
    } finally {
      operation.current = null
      if (!controller.signal.aborted) setBusy(undefined)
    }
  }

  const filteredCitations = useMemo(() => {
    const q = citeFilter.trim().toLowerCase()
    return citeItems.filter((c) => {
      const key = citationKeyForDoi(c.doi)
      if (!q) return true
      return key.includes(q)
        || c.doi.toLowerCase().includes(q)
        || (c.title?.toLowerCase().includes(q) ?? false)
        || (c.authors?.some((a) => a.toLowerCase().includes(q)) ?? false)
        || String(c.year ?? '').includes(q)
    })
  }, [citeItems, citeFilter])

  const showRightSplit = history
    || (document !== undefined && isMarkdown && (editorLayout === 'split' || editorLayout === 'inspector'))
    || (document !== undefined && htmlExtension.test(document.path))

  return (
    <section
      className="ide-workbench"
      id="project-workspace"
      aria-labelledby={id}
      data-rail-open={leftRailOpen}
      data-right-open={showRightSplit}
    >
      <input ref={manuscriptInput} type="file" accept=".md,.markdown,.docx,.dotx,.pdf" hidden onChange={importManuscript} />

      {/* ZONE 1: Collapsible Left File & Outline Explorer Rail */}
      <aside className="ide-left-rail" hidden={!leftRailOpen} aria-label={t(locale, 'workspace.filesSidebar')}>
        <div className="ide-rail-header">
          <span className="ide-rail-title" id={id}>
            <FolderIcon size={14} />
            <span>{t(locale, 'workspace.filesSidebar')}</span>
          </span>
          <div className="ide-rail-actions">
            <button
              type="button"
              className="icon-btn ide-mini-icon"
              disabled={locked}
              title={isEngineering ? t(locale, 'workspace.newEngFile') : t(locale, 'workspace.newFile')}
              aria-label={t(locale, 'workspace.newFile')}
              aria-expanded={creating}
              onClick={() => setCreating((v) => !v)}
            >
              <PlusIcon size={14} />
            </button>
            <button
              type="button"
              className="ghost-btn ide-rail-import-btn"
              disabled={locked}
              title="导入 Markdown / Word (.docx) / PDF"
              onClick={() => manuscriptInput.current?.click()}
            >
              ↑ {locale === 'en' ? 'Import' : '导入'}
            </button>
            <button
              type="button"
              className="icon-btn ide-mini-icon"
              title={t(locale, 'workspace.hideFiles')}
              aria-label={t(locale, 'workspace.hideFiles')}
              onClick={toggleLeftRail}
            >
              <CloseIcon size={13} />
            </button>
          </div>
        </div>

        {creating && (
          <form className="ide-create-box" onSubmit={create}>
            <select
              aria-label="文件模板"
              value={template?.id ?? ''}
              disabled={locked}
              onChange={(event) => selectTemplate(event.currentTarget.value)}
            >
              <option value="">空白文件</option>
              {availableTemplates.map(({ id: tid, label }) => (
                <option key={tid} value={tid}>{label}</option>
              ))}
            </select>
            <input
              value={name}
              required
              autoFocus
              autoComplete="off"
              spellCheck={false}
              placeholder={isEngineering ? 'index.html' : 'paper/main.md'}
              readOnly={locked}
              onChange={(event) => {
                setName(event.target.value)
                if (destination?.kind === 'create') setDestination(undefined)
              }}
            />
            <div className="ide-create-actions">
              <button className="button primary project-info-btn" type="submit" disabled={locked || !name.trim()}>
                {locale === 'en' ? 'Create' : '创建'}
              </button>
              <button className="button outline project-info-btn" type="button" onClick={() => setCreating(false)}>
                {t(locale, 'workspace.cancelCreate')}
              </button>
            </div>
          </form>
        )}

        <div className="ide-rail-filter">
          <div className="ide-search-wrap">
            <SearchIcon size={13} />
            <input
              type="search"
              aria-label="搜索文件路径"
              value={searchInput}
              placeholder={locale === 'en' ? 'Filter files…' : '筛选文件…'}
              onChange={(e) => {
                setSearchInput(e.currentTarget.value)
                if (!e.currentTarget.value.trim() && page.search) {
                  page.filter({ search: '', kind: page.kind })
                }
              }}
              onKeyDown={(e) => {
                if (e.key === 'Enter') {
                  e.preventDefault()
                  page.filter({ search: searchInput.trim(), kind: page.kind })
                }
              }}
            />
          </div>
          <select
            aria-label="文件类型"
            className="ide-kind-select"
            value={page.kind ?? ''}
            onChange={(event) => {
              const kind = event.currentTarget.value as WorkspaceFileKind | ''
              page.filter({ search: page.search, kind: kind || undefined })
            }}
          >
            <option value="">{locale === 'en' ? 'All' : '全部'}</option>
            {Object.entries(fileKindLabels).map(([kind, label]) => (
              <option key={kind} value={kind}>{label}</option>
            ))}
          </select>
        </div>

        <div className="ide-rail-scroll">
          {paths.length > 0 ? (
            <ul className="ide-file-tree" role="list" aria-label="工作区文件">
              {paths.map((path) => (
                <li key={path} className={`ide-file-node${currentPath === path ? ' active' : ''}`}>
                  <button
                    className="ide-file-btn"
                    type="button"
                    aria-current={currentPath === path ? 'true' : undefined}
                    disabled={locked}
                    onClick={() => {
                      requestDestination({ kind: 'open', path })
                      if (typeof window !== 'undefined' && window.innerWidth < 1440) {
                        setLeftRailOpen(false)
                      }
                    }}
                    title={path}
                  >
                    <span className="workspace-file-ext">{fileBadgeLabel(path)}</span>
                    <bdi className="ide-file-name">{path}</bdi>
                  </button>
                  {confirmDeletePath === path ? (
                    <div className="ide-delete-confirm">
                      <button
                        className="ide-del-yes"
                        type="button"
                        disabled={locked}
                        onClick={() => void removeFile(path)}
                      >
                        删
                      </button>
                      <button
                        className="ide-del-no"
                        type="button"
                        disabled={locked}
                        onClick={() => setConfirmDeletePath(undefined)}
                      >
                        ✕
                      </button>
                    </div>
                  ) : (
                    <button
                      className="ide-file-del-trigger"
                      type="button"
                      disabled={locked}
                      aria-label={`删除文件 ${path}`}
                      title={`删除 ${path}`}
                      onClick={() => setConfirmDeletePath(path)}
                    >
                      ✕
                    </button>
                  )}
                </li>
              ))}
            </ul>
          ) : (
            !page.loading && (
              <div className="ide-rail-empty">
                <p>{locale === 'en' ? 'No files yet.' : '暂无文稿文件'}</p>
                <button type="button" className="button outline project-info-btn" onClick={() => setCreating(true)}>
                  + {t(locale, 'workspace.newFile')}
                </button>
              </div>
            )
          )}
          <PageControls page={page} label="文件" />

          {/* Live Section Outline for Markdown */}
          {document && isMarkdown && (
            <div className="ide-outline-section">
              <div className="ide-outline-head">{t(locale, 'workspace.outlineHeading')}</div>
              {outline.length > 0 ? (
                <ul className="ide-outline-list">
                  {outline.map((item, idx) => (
                    <li key={`${item.line}-${idx}`} data-level={item.level}>
                      <button
                        type="button"
                        className={`ide-outline-btn${activeCursorLine === item.line ? ' active' : ''}`}
                        onClick={() => jumpToLine(item.line)}
                        title={`Line ${item.line}: ${item.text}`}
                      >
                        <span className="ide-outline-text">{item.text}</span>
                        <span className="ide-outline-ln">{item.line}</span>
                      </button>
                    </li>
                  ))}
                </ul>
              ) : (
                <p className="ide-outline-empty">{t(locale, 'workspace.outlineEmpty')}</p>
              )}
            </div>
          )}
        </div>

        <details className="ide-rail-footer-tools">
          <summary>{locale === 'en' ? 'Recovery & Edit History' : '批量恢复与编辑历史'}</summary>
          <div className="ide-rail-footer-body">
            <WorkspaceBatchRestore
              projectId={projectId}
              onRestored={(restoredPaths) => {
                page.retry()
                if (currentPath && restoredPaths.includes(currentPath) && !dirty) {
                  void run('reload', (signal) => readText(projectId, currentPath, signal))
                }
              }}
            />
            <EditHistoryPanel
              projectId={projectId}
              onUndone={(undonePath) => {
                page.retry()
                if (currentPath && undonePath === currentPath && !dirty) {
                  void run('reload', (signal) => readText(projectId, currentPath, signal))
                }
              }}
            />
          </div>
        </details>
      </aside>

      {/* ZONE 2: Main Academic Editor Stage */}
      <div className="ide-center-stage">
        {/* Notifications / Discard / Conflict Banners */}
        {destination && (
          <div className="workspace-discard ide-banner" ref={discardPrompt} tabIndex={-1} role="group" aria-label="处理未保存的修改">
            <p>当前有未保存的修改。{destinationLabel[destination.kind]} <bdi>{destination.path}</bdi> 前：</p>
            <div className="workspace-actions">
              {document && !conflict && (
                <button className="button primary project-info-btn" type="button" onClick={() => {
                  void saveCurrentDraft(document, draft, true).then((saved) => {
                    if (saved) goTo(destination)
                  })
                }}>
                  保存并{destinationLabel[destination.kind]}
                </button>
              )}
              <button className="button outline project-info-btn" type="button" onClick={() => goTo(destination)}>
                放弃草稿并{destinationLabel[destination.kind]}
              </button>
              <button className="button outline project-info-btn" type="button" onClick={() => {
                setDestination(undefined)
                editor.current?.focus()
              }}>
                取消
              </button>
            </div>
          </div>
        )}
        {error && <p className="form-error ide-banner" role="alert">{error}</p>}
        {conflict && (
          <div className="form-error ide-banner" role="alert">
            <span>{dirty ? '文件在后台已有新版本，本地草稿仍安全保留。请先复制草稿备份，再重新加载。' : '文件已有更新，请重新加载。'}</span>
            {document && (
              <button className="button outline project-info-btn" type="button" onClick={() => void run('reload', (s) => readText(projectId, document.path, s))}>
                重新加载最新版
              </button>
            )}
          </div>
        )}
        {reviewNotice && <p className="workspace-note ide-banner" role="status">{reviewNotice}</p>}

        {!document ? (
          <div className="ide-welcome-empty">
            <div className="ide-welcome-card">
              <h3>{manuscriptIntake ? '导入审稿稿件开始多轮审修' : (isEngineering ? '工程代码与静态隔离工作区' : '欢迎进入 Provena 论文写作画布')}</h3>
              <p className="workspace-note">
                支持直接导入 Word（<code>.docx</code> 保留标题、表格与公式）、PDF 或 Markdown，或从学术模板快速初始化新稿件。
              </p>
              <div className="workspace-actions" style={{ justifyContent: 'center' }}>
                <button className="button primary" type="button" disabled={locked} onClick={() => manuscriptInput.current?.click()}>
                  ↑ {manuscriptIntake ? t(locale, 'workspace.importReviewDraft') : t(locale, 'workspace.importDraft')} (.md / .docx / .pdf)
                </button>
                <button className="button outline" type="button" disabled={locked} onClick={() => {
                  setLeftRailOpen(true)
                  setCreating(true)
                }}>
                  + {isEngineering ? t(locale, 'workspace.newEngFile') : t(locale, 'workspace.newFile')}
                </button>
                {isEngineering && onOpenEngineeringPreview && (
                  <button className="button outline" type="button" onClick={onOpenEngineeringPreview}>
                    前往工程隔离预览 →
                  </button>
                )}
              </div>
            </div>
          </div>
        ) : (
          <>
            {/* Compact Single-Row IDE Toolbar */}
            <div className="ide-toolbar">
              <div className="ide-toolbar-left">
                <button
                  type="button"
                  className="icon-btn ide-mini-icon"
                  aria-pressed={leftRailOpen}
                  title={leftRailOpen ? t(locale, 'workspace.hideFiles') : t(locale, 'workspace.switchFiles')}
                  onClick={toggleLeftRail}
                >
                  <SidebarToggleIcon size={14} />
                </button>
                <span className="workspace-file-ext">{fileBadgeLabel(document.path)}</span>
                <label htmlFor={`${id}-text`} className="ide-doc-path"><bdi>{document.path}</bdi></label>
                <span className={`workspace-save-pill${busy === 'save' ? ' saving' : dirty ? ' dirty' : ' saved'}`} role="status">
                  {busy === 'save'
                    ? t(locale, 'workspace.savingNow')
                    : dirty
                      ? `${t(locale, 'workspace.statusDirty')} (⌘S)`
                      : `✓ ${t(locale, 'workspace.statusSaved')}`}
                </span>
                <label className="ide-autosave-toggle" title="停笔 1.5 秒自动保存新版本">
                  <input type="checkbox" checked={autoSave} onChange={toggleAutoSave} />
                  <span>{t(locale, 'workspace.autoSaveOn')}</span>
                </label>
              </div>

              {isMarkdown && editorLayout !== 'preview' && (
                <div className="ide-format-strip" role="toolbar" aria-label="学术排版快捷插入">
                  <button type="button" className="ide-fmt-btn" title="加粗 (⌘B)" onClick={() => insertAtCursor('粗体', ['**', '**'])}>
                    <strong>B</strong>
                  </button>
                  <button type="button" className="ide-fmt-btn" title="斜体 (⌘I)" onClick={() => insertAtCursor('斜体', ['*', '*'])}>
                    <em>I</em>
                  </button>
                  <button type="button" className="ide-fmt-btn" title="插入行间 LaTeX 公式" onClick={() => insertAtCursor('\n$$\n\\mathcal{L} = \\sum_{i=1}^{N} x_i\n$$\n')}>
                    ∑ 公式
                  </button>
                  <button type="button" className="ide-fmt-btn" title="插入三线学术表格" onClick={() => insertAtCursor('\n| 方法 | 指标 A | 指标 B |\n| :--- | :---: | :---: |\n| 基线模型 | — | — |\n| 本文方法 | **—** | **—** |\n')}>
                    ⊞ 表格
                  </button>
                  <div className="ide-cite-anchor">
                    <button
                      type="button"
                      className="ide-fmt-btn ide-cite-btn"
                      aria-expanded={citeOpen}
                      title="检索并插入已核验文献引用键 (也可在正文直接输入 [@ 触发)"
                      onClick={() => {
                        setCiteTriggerRange(undefined)
                        setCiteFilter('')
                        setCiteOpen((v) => !v)
                      }}
                    >
                      {t(locale, 'workspace.insertCite')}
                    </button>
                    {citeOpen && (
                      <div className="ide-cite-popover" role="dialog" aria-label="插入已核验文献引用">
                        <div className="ide-cite-popover-head">
                          <input
                            type="search"
                            autoFocus={!citeTriggerRange}
                            value={citeFilter}
                            placeholder="搜索文献标题、作者、年份或 DOI…"
                            onChange={(e) => setCiteFilter(e.currentTarget.value)}
                            onKeyDown={(e) => {
                              if (e.key === 'Escape') {
                                e.preventDefault()
                                setCiteOpen(false)
                                editor.current?.focus()
                              } else if (e.key === 'Enter' && filteredCitations.length > 0) {
                                e.preventDefault()
                                const first = filteredCitations[0]
                                insertAtCursor(`[@${citationKeyForDoi(first.doi)}]`)
                              }
                            }}
                          />
                          <button type="button" className="ide-del-no" onClick={() => setCiteOpen(false)}>✕</button>
                        </div>
                        <div className="ide-cite-popover-list">
                          {citeLoading && citeItems.length === 0 && (
                            <p className="workspace-note">正在读取项目文献库…</p>
                          )}
                          {!citeLoading && citeItems.length === 0 && (
                            <p className="workspace-note">项目文献库暂空。请先在顶部「文献与资料 → 书目文献库」检索或导入 BibTeX/DOI。</p>
                          )}
                          {filteredCitations.map((c) => {
                            const cKey = citationKeyForDoi(c.doi)
                            return (
                              <button
                                key={c.doi}
                                type="button"
                                className="ide-cite-option"
                                onClick={() => insertAtCursor(`[@${cKey}]`)}
                              >
                                <div className="ide-cite-option-top">
                                  <code>[@{cKey}]</code>
                                  {c.year ? <span className="ide-cite-year">{c.year}</span> : null}
                                </div>
                                <strong dir="auto">{c.title || c.doi}</strong>
                                {c.authors?.length ? (
                                  <span className="ide-cite-authors">{c.authors.slice(0, 3).join(', ')}{c.authors.length > 3 ? ' et al.' : ''}</span>
                                ) : null}
                              </button>
                            )
                          })}
                        </div>
                      </div>
                    )}
                  </div>
                </div>
              )}

              <div className="ide-toolbar-right">
                {isEngineering && onOpenEngineeringPreview && (
                  <button className="button primary project-info-btn" type="button" onClick={onOpenEngineeringPreview}>
                    {locale === 'en' ? 'Preview →' : '隔离预览 →'}
                  </button>
                )}
                {isMarkdown && (
                  <div className="workspace-view-modes" role="group" aria-label={t(locale, 'workspace.viewGroupAria')}>
                    {editorLayoutModes.map(([modeKey, labelKey]) => (
                      <button
                        key={modeKey}
                        type="button"
                        className="workspace-view-mode-btn"
                        aria-pressed={!history && editorLayout === modeKey}
                        onClick={() => {
                          setHistory(false)
                          changeEditorLayout(modeKey)
                        }}
                      >
                        {t(locale, labelKey)}
                      </button>
                    ))}
                  </div>
                )}
                <div className="workspace-zoom-group" role="group" aria-label={t(locale, 'workspace.fontGroupAria')}>
                  {editorFontSizes.map(([sizeKey, labelKey]) => (
                    <button
                      key={sizeKey}
                      className="ide-zoom-pill"
                      type="button"
                      aria-pressed={editorFontSize === sizeKey}
                      onClick={() => changeEditorFontSize(sizeKey)}
                    >
                      {t(locale, labelKey)}
                    </button>
                  ))}
                </div>
                <button
                  className="ghost-btn ide-history-btn"
                  type="button"
                  aria-pressed={history}
                  disabled={applying}
                  onClick={() => setHistory((v) => !v)}
                >
                  {t(locale, 'workspace.versionHistory')}
                </button>
              </div>
            </div>

            {/* Contextual 1-Click Selection Action Bar (auto-flushes dirty draft seamlessly!) */}
            {isMarkdown && rawCharSel && editorLayout !== 'preview' && (
              <div className="ide-selection-bar" role="region" aria-label="选区快捷 AI 操作">
                <span className="ide-sel-summary">
                  <SparkleIcon size={13} />
                  <span>已选中 {rawCharSel.text.length} 字{dirty ? '（点击操作将自动保存当前草稿）' : ''}</span>
                </span>
                <div className="ide-sel-actions">
                  <button
                    type="button"
                    className="button primary project-info-btn"
                    disabled={locked || conflict}
                    onClick={() => void handleQuickPolishSelection()}
                  >
                    ✦ AI 局部改写 (Diff)
                  </button>
                  {onOpenResearchContext && (
                    <button
                      type="button"
                      className="button outline project-info-btn"
                      disabled={locked || conflict}
                      onClick={() => void handleQuickQuoteToCopilot(true)}
                    >
                      核对论点与边界
                    </button>
                  )}
                  <button
                    type="button"
                    className="button outline project-info-btn"
                    disabled={locked || conflict || (alreadyQuoted && !dirty) || quoteLimitReached}
                    onClick={() => void handleQuickQuoteToCopilot(false)}
                  >
                    {alreadyQuoted && !dirty ? '✓ 已在协同栏' : '引用到右侧协同'}
                  </button>
                </div>
              </div>
            )}

            {/* Editor + Side-by-Side Split Surface */}
            <div className="ide-split-body" data-right-open={showRightSplit} data-preview-only={isMarkdown && editorLayout === 'preview' && !history}>
              {/* Left/Center Line-Numbered Editor */}
              {!(isMarkdown && editorLayout === 'preview' && !history) && (
                <div className="ide-editor-pane">
                  <div className="ide-code-viewport" data-font-size={editorFontSize}>
                    <div className="ide-line-gutter" ref={gutterRef} aria-hidden="true">
                      {lineNumbers.map((ln) => (
                        <button
                          key={ln}
                          type="button"
                          tabIndex={-1}
                          className={`ide-ln${activeCursorLine === ln ? ' active' : ''}${jumpedLine === ln ? ' jumped' : ''}`}
                          onClick={() => jumpToLine(ln)}
                        >
                          {ln}
                        </button>
                      ))}
                    </div>
                    <textarea
                      className="workspace-text ide-editor-textarea"
                      data-font-size={editorFontSize}
                      id={`${id}-text`}
                      ref={editor}
                      dir="auto"
                      spellCheck={false}
                      value={draft}
                      readOnly={locked}
                      onScroll={(e) => {
                        if (gutterRef.current) gutterRef.current.scrollTop = e.currentTarget.scrollTop
                      }}
                      onKeyDown={handleEditorKeyDown}
                      onSelect={() => scheduleSelectText()}
                      onKeyUp={() => scheduleSelectText()}
                      onMouseUp={() => scheduleSelectText()}
                      onChange={(event) => {
                        const val = event.currentTarget.value
                        setDraft(val)
                        setJumpedLine(undefined)
                        scheduleSelectText()
                      }}
                    />
                  </div>
                </div>
              )}

              {/* Full Preview Mode when editor is hidden */}
              {isMarkdown && editorLayout === 'preview' && !history && (
                <div className="ide-full-preview-pane">
                  <MarkdownPreview
                    inline
                    key={`${document.versionId}:${dirty ? 'draft' : 'saved'}`}
                    projectId={projectId}
                    file={dirty ? { ...document, content: draft } : document}
                  />
                </div>
              )}

              {/* ZONE 3: Side-by-Side Right Split Pane (Live Preview OR Inspector OR Version History) */}
              {showRightSplit && (
                <aside className="ide-right-pane">
                  {history ? (
                    <div className="ide-side-card">
                      <div className="ide-side-head">
                        <strong>{t(locale, 'workspace.versionHistory')}</strong>
                        <button type="button" className="button outline project-info-btn" onClick={() => setHistory(false)}>
                          ✕ 关闭历史
                        </button>
                      </div>
                      <div className="ide-side-scroll">
                        <VersionHistory
                          key={document.versionId}
                          projectId={projectId}
                          document={document}
                          restoreBlocked={restoreBlocked}
                          onRestore={restore}
                          selected={historyVersion}
                          applying={applying}
                          initialFinding={historyFinding}
                          bundleSelection={bundleSelection}
                          onSelect={(versionId) => {
                            setHistoryVersion(versionId)
                            setHistoryFinding(undefined)
                          }}
                          revisionActions={reviewActionsFor(historyVersion ?? document.versionId, document.versionId)}
                        />
                      </div>
                    </div>
                  ) : htmlExtension.test(document.path) ? (
                    <div className="ide-side-card">
                      <div className="ide-side-scroll">
                        <WorkspaceHTMLPreview key={document.versionId} projectId={projectId} file={document} />
                      </div>
                    </div>
                  ) : isMarkdown && editorLayout === 'split' ? (
                    <div className="ide-side-card">
                      <div className="ide-side-head">
                        <span>实时排版预览（Markdown + KaTeX）</span>
                        <button
                          type="button"
                          className="ghost-btn project-info-btn"
                          onClick={() => {
                            setInspectorTab('evidence')
                            changeEditorLayout('inspector')
                          }}
                        >
                          切换到核查与导出 →
                        </button>
                      </div>
                      <div className="ide-side-scroll ide-live-preview-scroll">
                        <MarkdownPreview
                          inline
                          key={`${document.versionId}:${dirty ? 'draft' : 'saved'}`}
                          projectId={projectId}
                          file={dirty ? { ...document, content: draft } : document}
                        />
                      </div>
                    </div>
                  ) : isMarkdown && editorLayout === 'inspector' ? (
                    <div className="ide-side-card">
                      <div className="ide-inspector-tabs" role="tablist" aria-label={t(locale, 'workspace.inspectorAria')}>
                        <button
                          type="button"
                          role="tab"
                          className="ide-inspector-tab"
                          aria-selected={inspectorTab === 'evidence'}
                          onClick={() => setInspectorTab('evidence')}
                        >
                          {t(locale, 'workspace.tabEvidence')}
                        </button>
                        <button
                          type="button"
                          role="tab"
                          className="ide-inspector-tab"
                          aria-selected={inspectorTab === 'review'}
                          onClick={() => setInspectorTab('review')}
                        >
                          {t(locale, 'workspace.tabReview')}
                        </button>
                        <button
                          type="button"
                          role="tab"
                          className="ide-inspector-tab"
                          aria-selected={inspectorTab === 'delivery'}
                          onClick={() => setInspectorTab('delivery')}
                        >
                          {t(locale, 'workspace.tabDelivery')}
                        </button>
                      </div>

                      <div className="ide-side-scroll">
                        <div className="ide-inspector-section" role="tabpanel" id="manuscript-evidence-anchor" hidden={inspectorTab !== 'evidence'}>
                          <ManuscriptEvidence
                            projectId={projectId}
                            versionId={document.versionId}
                            externalRevision={evidenceRevision + externalEvidenceRevision}
                            selection={selectedQuote}
                            blockReason={restoreBlocked}
                            onLinked={() => setEvidenceRevision((rev) => rev + 1)}
                          />
                          <ManuscriptPDFEvidence
                            projectId={projectId}
                            versionId={document.versionId}
                            references={pdfReferences}
                            selection={selectedQuote}
                            blockReason={restoreBlocked}
                          />
                          {document.content.trim() && (
                            <div id="manuscript-check-anchor">
                              <ManuscriptCheckPanel
                                key={`check:${document.path}`}
                                projectId={projectId}
                                file={document}
                                dirty={dirty}
                                selection={selectedQuote}
                                focusSourceLinkId={focusSourceLinkId}
                                evidenceRevision={evidenceRevision + externalEvidenceRevision}
                                onEvidenceReviewed={() => setEvidenceRevision((rev) => rev + 1)}
                                onRequestRerun={onRequestComparisonRerun}
                                onJumpToLine={jumpToLine}
                                onInspectVersion={(sourceVerId) => {
                                  setHistory(true)
                                  setHistoryVersion(sourceVerId)
                                  setHistoryFinding(undefined)
                                }}
                              />
                            </div>
                          )}
                        </div>

                        <div className="ide-inspector-section" role="tabpanel" hidden={inspectorTab !== 'review'}>
                          {document.content.trim() ? (
                            <>
                              <SelectionEdit
                                projectId={projectId}
                                versionId={document.versionId}
                                selection={selection}
                                prefillInstruction={editPrefill}
                                disabled={locked || dirty || conflict}
                                onApplying={setApplying}
                                onApplied={loadDocument}
                              />
                              <ManuscriptReview
                                projectId={projectId}
                                versionId={document.versionId}
                                sourceSha256={document.sha256}
                                dirty={dirty}
                                revisionActions={reviewActionsFor(document.versionId, document.versionId)}
                              />
                            </>
                          ) : (
                            <p className="workspace-note">请先输入正文后再发起局部改稿或模拟审稿。</p>
                          )}
                        </div>

                        <div className="ide-inspector-section" role="tabpanel" hidden={inspectorTab !== 'delivery'}>
                          {document.content.trim() && (
                            <>
                              <WordExport
                                key={document.versionId}
                                projectId={projectId}
                                versionId={document.versionId}
                                sourceSha256={document.sha256}
                                dirty={dirty}
                              />
                              <LatexExportPanel
                                key={`latex:${document.path}`}
                                projectId={projectId}
                                file={document}
                                dirty={dirty}
                                onSavedTex={(savedPath) => setCreatedPaths((prev) => prev.includes(savedPath) ? prev : [savedPath, ...prev])}
                                onJumpToLine={jumpToLine}
                              />
                            </>
                          )}
                          <WorkspaceBundle
                            projectId={projectId}
                            selection={bundleSelection}
                            currentManuscript={!dirty && !conflict ? document : undefined}
                          />
                        </div>
                      </div>
                    </div>
                  ) : null}
                </aside>
              )}
            </div>

            {/* Crisp 30px IDE Status Footer */}
            <footer className="ide-statusbar">
              <div className="ide-status-left">
                <span>Ln {activeCursorLine}</span>
                <span aria-hidden="true">·</span>
                <span>{metrics.lines} {t(locale, 'workspace.linesCount')}</span>
                <span aria-hidden="true">·</span>
                <span>{metrics.words} {t(locale, 'workspace.wordsCount')}</span>
                {isMarkdown && (
                  <>
                    <span aria-hidden="true">·</span>
                    <span>{metrics.citations} {t(locale, 'workspace.citesCount')}</span>
                  </>
                )}
              </div>
              <div className="ide-status-right">
                {dirty && (
                  <button
                    className="ide-status-btn primary-link"
                    type="button"
                    disabled={locked || conflict}
                    onClick={() => void saveCurrentDraft(document, draft, true)}
                  >
                    {t(locale, 'workspace.saveChanges')} (⌘S)
                  </button>
                )}
                <button
                  className="ide-status-btn"
                  type="button"
                  disabled={locked}
                  onClick={() => void run('reload', (signal) => readText(projectId, document.path, signal))}
                >
                  {dirty ? t(locale, 'workspace.discardAndReload') : t(locale, 'workspace.reload')}
                </button>
                {brief && briefQuote && (
                  <button
                    className="ide-status-btn"
                    type="button"
                    disabled={locked || quoteLimitReached}
                    onClick={() => onManuscriptSelection(briefQuote)}
                  >
                    引用全文简报
                  </button>
                )}
                <WorkspaceVersionBundleAdd version={document} selection={bundleSelection} />
                <span className="ide-version-tag" title={`SHA-256: ${document.sha256}`}>
                  v:{document.versionId.slice(-6)}
                </span>
              </div>
            </footer>
          </>
        )}
      </div>
    </section>
  )
}

function briefQuoteFromCandidate(candidate: ManuscriptSelection): ManuscriptSelection | undefined {
  return isManuscriptSelection(candidate) ? candidate : undefined
}
