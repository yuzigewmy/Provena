import { useCallback, useEffect, useId, useMemo, useRef, useState } from 'react'
import type { ChangeEvent, ComponentProps, FormEvent } from 'react'
import { EditHistoryPanel } from './EditHistoryPanel'
import type { ResearchContext } from './executorApi'
import { t, useLocale } from './i18n'
import type { ComparisonReviewTarget } from './EvidenceReview'
import { LatexExportPanel } from './LatexExportPanel'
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
import { isManuscriptSelection, manuscriptSelectionByteLimit, manuscriptSelectionLimit, sameManuscriptSelection } from './turns'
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
import type { I18nKey } from './i18n'

const editorFontSizeKey = 'research-agent.editor.font-size'
const editorLayoutKey = 'research-agent.editor.layout'
type EditorFontSize = 'sm' | 'md' | 'lg' | 'xl'
type EditorLayoutMode = 'write' | 'split' | 'preview'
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
  ['preview', 'workspace.viewPreview'],
]

function storedEditorLayout(): EditorLayoutMode {
  try {
    const val = localStorage.getItem(editorLayoutKey)
    if (val === 'write' || val === 'split' || val === 'preview') return val
  } catch {
    // 忽略本地存储读取异常。
  }
  return 'write'
}

function rememberEditorLayout(mode: EditorLayoutMode) {
  try {
    localStorage.setItem(editorLayoutKey, mode)
  } catch {
    // 保留当前布局选择。
  }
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
  } catch {
    // 忽略本地存储读取异常，使用标准字号。
  }
  return 'md'
}

function rememberEditorFontSize(size: EditorFontSize) {
  try {
    localStorage.setItem(editorFontSizeKey, size)
  } catch {
    // 保留当前页面所选字号。
  }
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
          if (piece) {
            current += piece
          }
          if (item.hasEOL) {
            lines.push(current.trimEnd())
            current = ''
          }
        }
        if (current.trim()) lines.push(current.trimEnd())
        const pageText = lines.join('\n').trim()
        if (pageText) {
          const nextBytes = encoder.encode(pageText).length + 2
          if (totalBytes + nextBytes > workspaceTextByteLimit) {
            break
          }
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
    // Keep a UTF-8 BOM as part of the original text and reject invalid bytes.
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

// The textarea uses LF even when a saved line ending occupies two code units.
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
    {document.content
      ? <pre className="workspace-text" tabIndex={0} aria-label="版本内容" dir="auto">{document.content}</pre>
      : <p className="workspace-note">此版本为空文件。</p>}
    {htmlExtension.test(document.path) && <WorkspaceHTMLPreview projectId={projectId} file={document} />}
    {markdownExtension.test(document.path) && <>
      <MarkdownPreview projectId={projectId} file={document} />
      <ManuscriptEvidence projectId={projectId} versionId={document.versionId} readOnly />
      <ManuscriptPDFEvidence projectId={projectId} versionId={document.versionId} readOnly />
    </>}
    {!isCurrent && document.content.trim() && markdownExtension.test(document.path) && <>
      <ManuscriptCheckPanel key={document.versionId} projectId={projectId} file={document} dirty={false} readOnly onJumpToLine={() => {}} />
      <WordExport key={document.versionId} projectId={projectId} versionId={document.versionId} sourceSha256={document.sha256} />
      <ManuscriptReview projectId={projectId} versionId={document.versionId} sourceSha256={document.sha256}
        revisionActions={revisionActions} initialFinding={initialFinding} />
    </>}
    {!isCurrent && <>
      <WorkspaceVersionDiff projectId={projectId} historical={document} current={current} />
      {restoreBlocked && <p className="workspace-note">{restoreBlocked}</p>}
      <button className="button outline" type="button" disabled={!!restoreBlocked}
        onClick={() => onRestore(versionId)}>恢复此版本</button>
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
  open: '正在打开文件…', create: '正在创建文件…', import: '正在导入稿件…', review: '正在定位指定版本…',
  save: '正在保存…', reload: '正在重新加载…', restore: '正在恢复版本…', delete: '正在删除文件…',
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
  const [editorLayout, setEditorLayout] = useState<EditorLayoutMode>(storedEditorLayout)
  const [fileBrowserOpen, setFileBrowserOpen] = useState(true)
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
  const operation = useRef<AbortController | null>(null)
  const selectionRafRef = useRef<number | null>(null)
  const editor = useRef<HTMLTextAreaElement>(null)
  const searchField = useRef<HTMLInputElement>(null)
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
  const briefQuote = isManuscriptSelection(briefCandidate) ? briefCandidate : undefined
  const alreadyQuotedBrief = !!briefQuote && sameManuscriptSelection(briefQuote, currentQuote)
  let briefHint = currentQuote ? '引用全文会替换此文件在下一条消息中的已有引用。' : '将完整的已保存简报加入下一条消息。'
  if (conflict) briefHint = '请重新加载研究简报后引用。'
  else if (dirty) briefHint = '请保存研究简报后再引用。'
  else if (!briefQuote) briefHint = '研究简报须有正文，全文最多 8 KiB（UTF-8）。'
  const recentPaths = [...publishedPaths, ...createdPaths]
  // SQLite's lower() folds ASCII only. Apply the same search to files just added in this tab.
  const asciiLower = (text: string) => text.replace(/[A-Z]/g, letter => letter.toLowerCase())
  const needle = asciiLower(page.search)
  const paths = [...new Set([
    ...recentPaths.filter(path => asciiLower(path).includes(needle) && (!page.kind || fileKindPatterns[page.kind].test(path))),
    ...page.items.map(({ path }) => path),
  ])]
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
  useEffect(() => { if (currentPath !== undefined) editor.current?.focus() }, [currentPath])
  useEffect(() => { if (destination) discardPrompt.current?.focus() }, [destination])
  useEffect(() => {
    function syncInspectorFromHash() {
      const targetTab = inspectorTabForHash(window.location.hash)
      if (targetTab) setInspectorTab(targetTab)
    }
    syncInspectorFromHash()
    window.addEventListener('hashchange', syncInspectorFromHash)
    return () => window.removeEventListener('hashchange', syncInspectorFromHash)
  }, [])

  function loadDocument(next: Document) {
    setDocument(next)
    setDraft(next.content)
    setSelection(undefined)
    setConflict(false)
    setJumpedLine(undefined)
    setFileBrowserOpen(false)
    saveLastEditPosition(projectId, { path: next.path, versionId: next.versionId })
    setReviewNotice('')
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
    control.scrollIntoView({ block: 'nearest' })
    setJumpedLine(span.lineNumber)
    setSelection({ startByte, endByte, text: span.text })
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
    control.scrollIntoView({ block: 'nearest' })
    setJumpedLine(targetLine)
    if (document) {
      saveLastEditPosition(projectId, { path: document.path, versionId: document.versionId, line: targetLine })
    }
    selectText(control)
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

  function selectText(control: HTMLTextAreaElement) {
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

  function scheduleSelectText(control: HTMLTextAreaElement) {
    if (!document || dirty || control.selectionStart === control.selectionEnd) {
      if (selectionRafRef.current !== null) {
        window.cancelAnimationFrame(selectionRafRef.current)
        selectionRafRef.current = null
      }
      setSelection((prev) => (prev === undefined ? prev : undefined))
      return
    }
    if (selectionRafRef.current !== null) return
    selectionRafRef.current = window.requestAnimationFrame(() => {
      selectionRafRef.current = null
      if (editor.current) selectText(editor.current)
    })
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
              setReviewNotice(`尚未创建 ${targetPath}，您可点击「新建文件」选择对应模板初始化。`)
            }
          }
        } else if (target.openReviewOnly) {
          setInspectorTab('review')
          setReviewNotice('该工单缺少唯一版本定位，请在下方「审稿与局部修订」或「版本历史」中人工核对原评审记录。')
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
      } else if (target.editInstruction || target.openReviewOnly || target.finding) {
        setInspectorTab('review')
      }
      if (targetDoc.versionId !== latestDoc.versionId) {
        // Target is an older historical version: open VersionHistory strictly read-only without guessing shifted line numbers.
        setHistory(true)
        setHistoryVersion(targetDoc.versionId)
        setHistoryFinding(target.finding)
        setReviewNotice('此引用/工单对应旧版稿件，已只读展开对应历史版本；如需修改当前新版正文，请在编辑器中重新选中目标句子。')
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
    } else if (dirty) setDestination(next)
    else goTo(next)
  }

  function selectTemplate(templateId: string) {
    const next = availableTemplates.find(({ id }) => id === templateId)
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
    requestDestination({ kind: 'create', path: name, content: template?.content ?? '' })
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
        setJumpedLine(undefined)
        setHistory(false)
        setHistoryVersion(undefined)
        setHistoryFinding(undefined)
        setFileBrowserOpen(true)
      }
      page.retry()
    } catch (cause) {
      if (!controller.signal.aborted) setError(errorMessage(cause))
    } finally {
      operation.current = null
      if (!controller.signal.aborted) setBusy(undefined)
    }
  }

  return <section className="workspace-panel" id="project-workspace" aria-labelledby={id}>
    <div className="workspace-header-card">
      <div className="workspace-heading">
        <div className="workspace-title-group">
          <h4 id={id}>{t(locale, 'panel.textWorkspace')}</h4>
          <span className="workspace-count-badge">
            {locale === 'en' ? `${paths.length} ${paths.length === 1 ? 'file' : 'files'}` : `${paths.length} 份文件`}
          </span>
          {document && <span className="badge badge-primary"><bdi>{document.path}</bdi></span>}
        </div>
        <div className="workspace-actions">
          {document && (
            <button
              className="button outline"
              type="button"
              aria-expanded={fileBrowserOpen}
              onClick={() => setFileBrowserOpen((open) => !open)}
            >
              {fileBrowserOpen ? t(locale, 'workspace.hideFiles') : `${t(locale, 'workspace.switchFiles')} (${paths.length})`}
            </button>
          )}
          {isEngineering && onOpenEngineeringPreview && (
            <button className="button primary" type="button" onClick={onOpenEngineeringPreview}>
              {locale === 'en' ? 'Open Sandboxed Preview →' : '前往工程隔离预览 →'}
            </button>
          )}
          <input ref={manuscriptInput} type="file" accept=".md,.markdown,.docx,.dotx,.pdf" hidden onChange={importManuscript} />
          <button className={isEngineering || document ? 'button outline' : 'button primary'} type="button" disabled={locked} aria-describedby={`${id}-import-hint`}
            onClick={() => manuscriptInput.current?.click()}>{manuscriptIntake ? t(locale, 'workspace.importReviewDraft') : t(locale, 'workspace.importDraft')}</button>
          <button className="button outline" type="button" aria-expanded={creating} aria-controls={`${id}-create`}
            onClick={() => {
              if (creating && destination?.kind === 'create') setDestination(undefined)
              const nextCreating = !creating
              setCreating(nextCreating)
              if (nextCreating) setFileBrowserOpen(true)
            }} disabled={locked}>{creating ? t(locale, 'workspace.cancelCreate') : (isEngineering ? t(locale, 'workspace.newEngFile') : t(locale, 'workspace.newFile'))}</button>
        </div>
      </div>
      {manuscriptIntake && paths.length === 0 && (
        <div className="workflow-bridge-banner" role="region" aria-label="多轮审稿上手引导">
          <div className="workflow-bridge-copy">
            <strong>多轮审稿两步走</strong>
            <span className="workflow-note">
              ① 点击上方「导入审稿稿件」（支持 Word / PDF / Markdown）或「新建文件」保存你的稿件；② 打开稿件后，下方将自动展示「多轮审稿」启动面板（自动沿用你建项时配置的审稿轮次、目标分数与提示词）。
            </span>
          </div>
        </div>
      )}
      {isEngineering && paths.length === 0 && (
        <div className="workflow-bridge-banner" role="region" aria-label="工程项目上手引导">
          <div className="workflow-bridge-copy">
            <strong>工程项目两步走</strong>
            <span className="workflow-note">
              ① 点击上方「新建工程文件」选用 <code>index.html</code> 起始模板并保存；② 保存后可直接内联预览，或点击「前往工程隔离预览」按 SHA-256 版本启动多文件静态隔离预览。
            </span>
          </div>
        </div>
      )}
      <div hidden={document !== undefined && !fileBrowserOpen && !creating}>
        <p id={`${id}-import-hint`} className="workspace-note">
          支持导入 Word（.docx/.dotx，保留标题、表格、LaTeX 公式并提取插图）、PDF（.pdf）与 Markdown（.md/.markdown），单篇正文与审稿上限 5 MiB。
        </p>
        <div id={`${id}-create`} className="workspace-create-box" hidden={!creating}>
          {creating && <form className="field" onSubmit={create}>
            <label htmlFor={`${id}-template`}>文件模板</label>
            <select id={`${id}-template`} value={template?.id ?? ''} disabled={locked}
              onChange={(event) => selectTemplate(event.currentTarget.value)}>
              <option value="">空白文件</option>
              {availableTemplates.map(({ id: templateId, label }) => <option key={templateId} value={templateId}>{label}</option>)}
            </select>
            {template && <details>
              <summary>预览模板初稿</summary>
              <pre className="workspace-text" tabIndex={0} aria-label="模板初稿">{template.content}</pre>
            </details>}
            <label htmlFor={`${id}-name`}>文件路径</label>
            <div className="workspace-create-row">
              <input id={`${id}-name`} value={name} required autoFocus autoComplete="off" spellCheck={false}
                placeholder={isEngineering ? '例如 index.html 或 styles.css' : '例如 paper/main.md'}
                readOnly={locked} aria-describedby={`${id}-path-hint`} onChange={(event) => {
                  setName(event.target.value)
                  if (destination?.kind === 'create') setDestination(undefined)
                }} />
              <button className="button primary" type="submit" disabled={locked || !name.trim()}>创建文本文件</button>
            </div>
            <p id={`${id}-path-hint`} className="workspace-note">
              {isEngineering ? '输入项目内的相对路径，例如 index.html、styles.css 或 app.js。' : '输入项目内的相对路径，例如 paper/main.md。'}
            </p>
          </form>}
        </div>
        <form className="workspace-filter-bar" onSubmit={(event) => {
          event.preventDefault()
          page.filter({ search: searchInput.trim(), kind: page.kind })
        }}>
          <select id={`${id}-file-kind`} aria-label="文件类型" className="workspace-filter-select" value={page.kind ?? ''} onChange={event => {
            const kind = event.currentTarget.value as WorkspaceFileKind | ''
            page.filter({ search: page.search, kind: kind || undefined })
          }}>
            <option value="">全部类型</option>
            {Object.entries(fileKindLabels).map(([kind, label]) => <option key={kind} value={kind}>{label}</option>)}
          </select>
          <input id={`${id}-search`} aria-label="搜索文件路径" ref={searchField} type="search" value={searchInput} maxLength={512}
            placeholder="搜索文件路径…" onChange={event => setSearchInput(event.currentTarget.value)} />
          <button className="button outline" type="submit">搜索</button>
          {page.search && <button className="button outline" type="button" onClick={() => {
            setSearchInput('')
            page.filter({ search: '', kind: page.kind })
            searchField.current?.focus()
          }}>清除</button>}
        </form>
        {paths.length > 0 && <ul className="workspace-list" role="list" aria-label="工作区文件">
          {paths.map((path) => (
            <li key={path} className={`workspace-file-item${currentPath === path ? ' active' : ''}`}>
              <button className="workspace-row" type="button" aria-current={currentPath === path ? 'true' : undefined}
                disabled={locked} onClick={() => requestDestination({ kind: 'open', path })}>
                <span className="workspace-file-path">
                  <span className="workspace-file-ext">{fileBadgeLabel(path)}</span>
                  <bdi>{path}</bdi>
                </span>
              </button>
              {confirmDeletePath === path ? (
                <div className="workspace-file-delete-confirm">
                  <button className="button outline workspace-delete-btn danger" type="button" disabled={locked}
                    onClick={() => void removeFile(path)}>确认删除</button>
                  <button className="button outline workspace-delete-btn" type="button" disabled={locked}
                    onClick={() => setConfirmDeletePath(undefined)}>取消</button>
                </div>
              ) : (
                <button className="button outline workspace-delete-btn" type="button" disabled={locked}
                  aria-label={`删除文件 ${path}`} onClick={() => setConfirmDeletePath(path)}>删除</button>
              )}
            </li>
          ))}
        </ul>}
        <PageControls page={page} label="文件" />
        {!page.loading && !page.error && !paths.length && <p className="workspace-empty-state" role="status">
          {page.kind ? '当前筛选条件下没有文件。'
            : page.search ? '没有匹配的文件路径。'
              : manuscriptIntake ? '暂无稿件，点击右上角「导入审稿稿件」或「新建文件」开始。' : '暂无文本文件，可导入稿件或新建文件开始编辑。'}
        </p>}
      </div>
    </div>
    {destination && <div className="workspace-discard" ref={discardPrompt} tabIndex={-1}
      role="group" aria-label="处理未保存的修改">
      <p>当前有未保存的修改。{destinationLabel[destination.kind]} <bdi>{destination.path}</bdi> 前，请先保存或放弃草稿。</p>
      <div className="workspace-actions">
        <button className="button outline" type="button" onClick={() => {
          setDestination(undefined)
          editor.current?.focus()
        }}>继续编辑</button>
        <button className="button outline" type="button" onClick={() => goTo(destination)}>
          放弃草稿并{destinationLabel[destination.kind]}
        </button>
      </div>
    </div>}
    {error && <p className="form-error" role="alert">{error}</p>}
    {conflict && <p className="form-error" role="alert">
      {dirty ? '文件已有更新，本地草稿仍保留。可先复制草稿，再重新加载。' : '文件已有更新，请重新加载后继续。'}
    </p>}
    {busy && <p className="workspace-note" role="status">{progress[busy]}</p>}
    {reviewNotice && <p className="workspace-note" role="status">{reviewNotice}</p>}
    {document && <div className="workspace-editor">
      <div className="workspace-editor-card">
        <div className="workspace-editor-header">
          <div className="workspace-editor-title">
            <span className="workspace-file-ext">{fileBadgeLabel(document.path)}</span>
            <label htmlFor={`${id}-text`}><bdi>{document.path}</bdi></label>
            <span className={`workspace-save-pill${dirty ? ' dirty' : ' saved'}`} role="status">
              {dirty ? t(locale, 'workspace.statusDirty') : t(locale, 'workspace.statusSaved')}
              {jumpedLine !== undefined && (locale === 'en' ? ` · Line ${jumpedLine}` : ` · 第 ${jumpedLine} 行`)}
            </span>
          </div>
          <div className="workspace-editor-controls">
            {isMarkdown && (
              <div className="workspace-view-modes" role="group" aria-label={t(locale, 'workspace.viewGroupAria')}>
                {editorLayoutModes.map(([modeKey, labelKey]) => (
                  <button
                    key={modeKey}
                    type="button"
                    className="workspace-view-mode-btn"
                    aria-pressed={editorLayout === modeKey}
                    onClick={() => changeEditorLayout(modeKey)}
                  >
                    {t(locale, labelKey)}
                  </button>
                ))}
              </div>
            )}
            <div className="workspace-zoom-group" role="group" aria-label={t(locale, 'workspace.fontGroupAria')}>
              {editorFontSizes.map(([sizeKey, labelKey]) => (
                <button key={sizeKey} className="button outline workspace-zoom-btn" type="button"
                  aria-pressed={editorFontSize === sizeKey}
                  onClick={() => changeEditorFontSize(sizeKey)}>
                  {t(locale, labelKey)}
                </button>
              ))}
            </div>
          </div>
        </div>
        <div className="workspace-editor-surface" data-layout={isMarkdown ? editorLayout : 'write'}>
          <textarea
            className="workspace-text workspace-editor-textarea"
            hidden={isMarkdown && editorLayout === 'preview'}
            data-font-size={editorFontSize}
            id={`${id}-text`}
            ref={editor}
            rows={16}
            dir="auto"
            spellCheck={false}
            value={draft}
            readOnly={locked}
            onSelect={(event) => scheduleSelectText(event.currentTarget)}
            onKeyUp={(event) => scheduleSelectText(event.currentTarget)}
            onMouseUp={(event) => scheduleSelectText(event.currentTarget)}
            onChange={(event) => {
              if (selectionRafRef.current !== null) {
                window.cancelAnimationFrame(selectionRafRef.current)
                selectionRafRef.current = null
              }
              setDraft(event.currentTarget.value)
              setSelection((prev) => (prev === undefined ? prev : undefined))
            }}
          />
          {isMarkdown && (editorLayout === 'split' || editorLayout === 'preview') && (
            <div className="workspace-live-preview-col">
              <MarkdownPreview
                inline
                key={`${document.versionId}:${dirty ? 'draft' : 'saved'}`}
                projectId={projectId}
                file={dirty ? { ...document, content: draft } : document}
              />
            </div>
          )}
        </div>
        <div className="workspace-editor-toolbar">
          <div className="workspace-actions">
            <button className="button primary" type="button" disabled={locked || !dirty || conflict}
              onClick={() => void run('save', (signal) => saveText(projectId, document.path, draft, document.sha256, signal))}>{t(locale, 'workspace.saveChanges')}</button>
            <button className="button outline" type="button" disabled={locked}
              onClick={() => void run('reload', (signal) => readText(projectId, document.path, signal))}>
              {dirty ? t(locale, 'workspace.discardAndReload') : t(locale, 'workspace.reload')}
            </button>
            <button className="button outline" type="button" aria-expanded={history} aria-controls={`${id}-history`}
              disabled={applying} onClick={() => setHistory((value) => !value)}>{t(locale, 'workspace.versionHistory')}</button>
            <WorkspaceVersionBundleAdd version={document} selection={bundleSelection} />
            {isMarkdown && <button className="button outline" type="button" aria-describedby={`${id}-quote-hint`}
              aria-disabled={alreadyQuoted || undefined} disabled={locked || !selectedQuote || quoteLimitReached} onClick={() => {
                if (!locked && selectedQuote && !alreadyQuoted && !quoteLimitReached) onManuscriptSelection(selectedQuote)
              }}>{t(locale, 'workspace.quoteSelection')}</button>}
            {isMarkdown && onOpenResearchContext && (
              <button
                className="button outline"
                type="button"
                disabled={locked || !selectedQuote || quoteLimitReached}
                onClick={() => {
                  if (locked || !selectedQuote || quoteLimitReached) return
                  if (!alreadyQuoted) onManuscriptSelection(selectedQuote)
                  onOpenResearchContext({
                    kind: 'file',
                    versionId: document.versionId,
                    path: document.path,
                    startByte: selectedQuote.startByte,
                    endByte: selectedQuote.endByte,
                    promptDraft: '请仅针对我选中的这段稿件原句，核对核心论点、定量证据支撑与适用边界，指出是否存在过度断言或需补充的前提。',
                  })
                }}
              >
                {t(locale, 'workspace.verifyClaimScope')}
              </button>
            )}
            {isMarkdown && document.content.trim() && (
              <a className="button outline" href="#manuscript-check-anchor" onClick={() => setInspectorTab('evidence')}>
                {t(locale, 'workspace.preSubmitCheck')}
              </a>
            )}
            {brief && <button className="button outline" type="button" aria-describedby={`${id}-brief-hint`}
              aria-disabled={alreadyQuotedBrief || undefined} disabled={locked || !briefQuote || quoteLimitReached} onClick={() => {
                if (!locked && briefQuote && !alreadyQuotedBrief && !quoteLimitReached) onManuscriptSelection(briefQuote)
              }}>引用研究简报</button>}
          </div>
          {brief && <p className="workspace-note" id={`${id}-brief-hint`} role="status">
            {alreadyQuotedBrief ? <>已将完整简报加入<a href="#conversation-title">项目对话</a>。</>
              : briefQuote && quoteLimitReached ? <>已引用 {manuscriptSelectionLimit} 份稿件，请先在<a href="#conversation-title">项目对话</a>中移除一份。</>
                : briefHint}
          </p>}
          {isMarkdown && <p className="workspace-note" id={`${id}-quote-hint`} role="status">
            {alreadyQuoted ? <>已将选区加入<a href="#conversation-title">项目对话</a>。</>
              : dirty ? '请保存稿件后选取要引用的文字。'
                : quoteLimitReached ? <>已引用 {manuscriptSelectionLimit} 份稿件，请先在<a href="#conversation-title">项目对话</a>中移除一份。</>
                  : <>选取非空白文字，最多 {manuscriptSelectionByteLimit} 个 UTF-8 字节。{currentQuote && '再次引用会替换此稿件的选区。'}</>}
          </p>}
        </div>
      </div>
      <div id={`${id}-history`} hidden={!history}>
        {history && <VersionHistory key={document.versionId} projectId={projectId} document={document}
          restoreBlocked={restoreBlocked} onRestore={restore} selected={historyVersion} applying={applying}
          initialFinding={historyFinding} bundleSelection={bundleSelection} onSelect={(versionId) => {
            setHistoryVersion(versionId)
            setHistoryFinding(undefined)
          }}
          revisionActions={reviewActionsFor(historyVersion ?? document.versionId, document.versionId)} />}
      </div>
      {htmlExtension.test(document.path) && <WorkspaceHTMLPreview key={document.versionId} projectId={projectId} file={document} />}
      {isMarkdown && (
        <div className="workspace-inspector">
          <div className="workspace-inspector-bar" role="tablist" aria-label={t(locale, 'workspace.inspectorAria')}>
            <button
              type="button"
              role="tab"
              className="workspace-inspector-tab"
              aria-selected={inspectorTab === 'evidence'}
              onClick={() => setInspectorTab('evidence')}
            >
              {t(locale, 'workspace.tabEvidence')}
            </button>
            <button
              type="button"
              role="tab"
              className="workspace-inspector-tab"
              aria-selected={inspectorTab === 'review'}
              onClick={() => setInspectorTab('review')}
            >
              {t(locale, 'workspace.tabReview')}
            </button>
            <button
              type="button"
              role="tab"
              className="workspace-inspector-tab"
              aria-selected={inspectorTab === 'delivery'}
              onClick={() => setInspectorTab('delivery')}
            >
              {t(locale, 'workspace.tabDelivery')}
            </button>
          </div>

          <div className="workspace-section-card" role="tabpanel" id="manuscript-evidence-anchor" hidden={inspectorTab !== 'evidence'}>
            <h5 className="workspace-section-title">{t(locale, 'workspace.headingEvidence')}</h5>
            {editorLayout === 'write' && (
              <MarkdownPreview key={document.versionId} projectId={projectId} file={document} />
            )}
            <ManuscriptEvidence projectId={projectId} versionId={document.versionId}
              externalRevision={evidenceRevision + externalEvidenceRevision}
              selection={selectedQuote} blockReason={restoreBlocked}
              onLinked={() => setEvidenceRevision((rev) => rev + 1)} />
            <ManuscriptPDFEvidence projectId={projectId} versionId={document.versionId}
              references={pdfReferences} selection={selectedQuote} blockReason={restoreBlocked} />
            {document.content.trim() && (
              <div id="manuscript-check-anchor">
                <ManuscriptCheckPanel key={`check:${document.path}`} projectId={projectId} file={document} dirty={dirty}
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
                  }} />
              </div>
            )}
          </div>

          <div className="workspace-section-card" role="tabpanel" hidden={inspectorTab !== 'review'}>
            <h5 className="workspace-section-title">{t(locale, 'workspace.headingReview')}</h5>
            {document.content.trim() ? (
              <>
                <SelectionEdit projectId={projectId} versionId={document.versionId} selection={selection}
                  prefillInstruction={editPrefill}
                  disabled={locked || dirty || conflict} onApplying={setApplying} onApplied={loadDocument} />
                <ManuscriptReview projectId={projectId} versionId={document.versionId} sourceSha256={document.sha256} dirty={dirty}
                  revisionActions={reviewActionsFor(document.versionId, document.versionId)} />
              </>
            ) : (
              <p className="workspace-note">请先输入并保存正文后再发起局部改稿或模拟审稿。</p>
            )}
          </div>

          <div className="workspace-section-card" role="tabpanel" hidden={inspectorTab !== 'delivery'}>
            <h5 className="workspace-section-title">{t(locale, 'workspace.headingDelivery')}</h5>
            {document.content.trim() && (
              <>
                <WordExport key={document.versionId} projectId={projectId} versionId={document.versionId} sourceSha256={document.sha256} dirty={dirty} />
                <LatexExportPanel key={`latex:${document.path}`} projectId={projectId} file={document} dirty={dirty}
                  onSavedTex={(savedPath) => setCreatedPaths((prev) => prev.includes(savedPath) ? prev : [savedPath, ...prev])}
                  onJumpToLine={jumpToLine} />
              </>
            )}
            <WorkspaceBundle projectId={projectId} selection={bundleSelection}
              currentManuscript={!dirty && !conflict ? document : undefined} />
          </div>
        </div>
      )}
    </div>}
    <details className="workspace-subpanel workspace-tools-drawer">
      <summary>{t(locale, document && isMarkdown ? 'workspace.toolsSummaryMarkdown' : 'workspace.toolsSummaryAll')}</summary>
      <div className="workspace-subpanel-body">
        {!(document && isMarkdown) && (
          <WorkspaceBundle projectId={projectId} selection={bundleSelection} />
        )}
        <WorkspaceBatchRestore projectId={projectId} onRestored={(restoredPaths) => {
          page.retry()
          if (currentPath && restoredPaths.includes(currentPath) && !dirty) {
            void run('reload', (signal) => readText(projectId, currentPath, signal))
          }
        }} />
        <EditHistoryPanel projectId={projectId} onUndone={(undonePath) => {
          page.retry()
          if (currentPath && undonePath === currentPath && !dirty) {
            void run('reload', (signal) => readText(projectId, currentPath, signal))
          }
        }} />
      </div>
    </details>
  </section>
}
