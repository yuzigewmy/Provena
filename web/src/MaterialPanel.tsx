import { useEffect, useId, useRef, useState } from 'react'
import type { ChangeEvent } from 'react'
import { extractDoisFromText } from './citationKey'
import { SearchIcon } from './Icons'
import { t, useLocale } from './i18n'
import { LocalDirectory } from './LocalDirectory'
import { MaterialImageGeneration } from './MaterialImageGeneration'
import { MaterialImagePreview } from './MaterialImagePreview'
import { MaterialImageReview } from './MaterialImageReview'
import {
  archiveFormatLabel, deleteMaterial, getMaterialPreview, getMaterialStructuredPreview, getMaterialTablePreview,
  isStructuredPreviewMaterialName, isTableMaterialName,
  listMaterials, materialDownloadPath, materialImagePreviewPath, renderDocxPages, uploadMaterial,
} from './materials'
import type { DocxPagesReceipt, Material, MaterialPreview, MaterialStructuredPreview, MaterialTablePreview } from './materials'
import { PdfPreview } from './PdfPreview'
import { WordPreview } from './WordPreviewQuote'
import { WorkspaceBundleAdd } from './WorkspaceBundle'
import type { BundleSelection } from './WorkspaceBundle'
import { errorMessage } from './projects'
import { turnReferenceLimit } from './turns'
import type { TurnReference } from './turns'
import './materials.css'

const materialDate = new Intl.DateTimeFormat('zh-CN', { dateStyle: 'medium', timeStyle: 'short' })
const sizeFormat = new Intl.NumberFormat('zh-CN', { maximumFractionDigits: 1 })
const readTimeout = 10_000

type ReadStatus = { kind: 'loading' } | { kind: 'error'; message: string }
type ListStatus = ReadStatus | { kind: 'ready' }
type PreviewStatus = ReadStatus | { kind: 'ready'; preview: MaterialPreview }
type TablePreviewStatus = ReadStatus | { kind: 'ready'; preview: MaterialTablePreview }
type StructuredPreviewStatus = ReadStatus | { kind: 'ready'; preview: MaterialStructuredPreview }
type DocxPagesStatus = ReadStatus | { kind: 'ready'; receipt: DocxPagesReceipt }
type UploadFailure = { name: string; message: string; file?: File }
type ReaderMode = 'primary' | 'docxPages' | 'imageReview'

function formatSize(size: number) {
  if (size >= 1_048_576) return `${sizeFormat.format(size / 1_048_576)} MiB`
  if (size >= 1_024) return `${sizeFormat.format(size / 1_024)} KiB`
  return `${size} B`
}

function mergeMaterials(current: Material[], incoming: Material[]) {
  const byId = new Map(current.map((material) => [material.materialId, material]))
  for (const material of incoming) byId.set(material.materialId, material)
  return [...byId.values()].sort((a, b) => Date.parse(b.createdAt) - Date.parse(a.createdAt))
}

async function extractFirstPagesPdfDois(source: Uint8Array | string): Promise<string[]> {
  try {
    const [{ getDocument, GlobalWorkerOptions }, workerModule] = await Promise.all([
      import('pdfjs-dist'),
      import('pdfjs-dist/build/pdf.worker.min.mjs?url'),
    ])
    GlobalWorkerOptions.workerSrc = workerModule.default
    const loadingTask = getDocument(
      typeof source === 'string'
        ? { url: source, cMapUrl: './pdf-resources/cmaps/', cMapPacked: true, standardFontDataUrl: './pdf-resources/standard_fonts/', useSystemFonts: false }
        : { data: source, cMapUrl: './pdf-resources/cmaps/', cMapPacked: true, standardFontDataUrl: './pdf-resources/standard_fonts/', useSystemFonts: false },
    )
    const pdf = await loadingTask.promise
    try {
      const maxPages = Math.min(2, pdf.numPages)
      const chunks: string[] = []
      for (let p = 1; p <= maxPages; p++) {
        const page = await pdf.getPage(p)
        try {
          const content = await page.getTextContent()
          chunks.push(content.items.map((it) => ('str' in it ? it.str : '')).join(' '))
        } finally {
          page.cleanup()
        }
      }
      return extractDoisFromText(chunks.join('\n')).slice(0, 3)
    } finally {
      await loadingTask.destroy()
    }
  } catch {
    return []
  }
}

function MaterialPreviewContent({ projectId, material, onWordQuote, quoteBlocked }: {
  projectId: string
  material: Material
  onWordQuote?: (text: string) => void
  quoteBlocked: boolean
}) {
  const [status, setStatus] = useState<PreviewStatus>({ kind: 'loading' })
  const [attempt, setAttempt] = useState(0)

  useEffect(() => {
    const controller = new AbortController()
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(readTimeout)])
    void getMaterialPreview(projectId, material.materialId, signal).then((preview) => {
      if (!controller.signal.aborted) setStatus({ kind: 'ready', preview })
    }).catch((error: unknown) => {
      if (!controller.signal.aborted) setStatus({ kind: 'error', message: errorMessage(error) })
    })
    return () => controller.abort()
  }, [projectId, material.materialId, attempt])

  if (status.kind === 'loading') return <p className="material-note" role="status">正在加载预览…</p>
  if (status.kind === 'error') return (
    <div className="request-error">
      <p role="alert">{status.message}</p>
      <button className="button outline" type="button" onClick={() => {
        setStatus({ kind: 'loading' })
        setAttempt((value) => value + 1)
      }}>重试</button>
    </div>
  )
  const { text, truncated, sections } = status.preview
  const isWord = material.format === 'word'
  return (
    <>
      {isWord && (sections || text) ? <WordPreview text={text} sections={sections} name={material.name}
        onQuote={onWordQuote} quoteBlocked={quoteBlocked} />
        : text ? <pre className="material-text" tabIndex={0} aria-label={`文本预览：${material.name}`} dir="auto">{text}</pre>
          : <p className="material-note" role="status">{isWord ? '未读取到正文或表格文字。' : '文件无文本内容'}</p>}
      {truncated && <p className="material-note" role="status">
        {isWord ? '文字节选已截断，可切换「真分页 PDF」或下载原件。' : '预览已截断，可下载原件查看全文。'}
      </p>}
    </>
  )
}

function MaterialTablePreviewContent({ projectId, material }: { projectId: string; material: Material }) {
  const [status, setStatus] = useState<TablePreviewStatus>({ kind: 'loading' })
  const [attempt, setAttempt] = useState(0)

  useEffect(() => {
    const controller = new AbortController()
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(readTimeout)])
    void getMaterialTablePreview(projectId, material.materialId, signal).then((preview) => {
      if (!controller.signal.aborted) setStatus({ kind: 'ready', preview })
    }).catch((error: unknown) => {
      if (!controller.signal.aborted) setStatus({ kind: 'error', message: errorMessage(error) })
    })
    return () => controller.abort()
  }, [projectId, material.materialId, attempt])

  if (status.kind === 'loading') return <p className="material-note" role="status">正在加载脱敏表格预览…</p>
  if (status.kind === 'error') return (
    <div className="request-error">
      <p role="alert">{status.message}</p>
      <button className="button outline" type="button" onClick={() => {
        setStatus({ kind: 'loading' })
        setAttempt((value) => value + 1)
      }}>重试</button>
    </div>
  )

  const { headers, rows, totalPreviewRows, truncated, maskedColumns, maskedCellCount } = status.preview
  return (
    <div className="material-table-preview" aria-label={`脱敏表格预览：${material.name}`}>
      <p className="material-note" role="status">
        已预览 {totalPreviewRows} 行{truncated ? '（前 50 行）' : ''} ·{' '}
        {maskedCellCount > 0 || maskedColumns.length > 0
          ? `自动脱敏 ${maskedCellCount} 个敏感单元格${maskedColumns.length > 0 ? `（列：${maskedColumns.join('、')}）` : ''}`
          : '未发现敏感个人信息字段'}
      </p>
      {headers.length === 0 ? (
        <p className="material-note">表格为空。</p>
      ) : (
        <div className="material-table-scroll" tabIndex={0}>
          <table className="material-table">
            <thead>
              <tr>
                {headers.map((header, idx) => (
                  <th key={idx} scope="col">{header || `第 ${idx + 1} 列`}</th>
                ))}
              </tr>
            </thead>
            <tbody>
              {rows.map((row, rIdx) => (
                <tr key={rIdx}>
                  {headers.map((_, cIdx) => (
                    <td key={cIdx}>{row[cIdx] ?? ''}</td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </div>
  )
}

function MaterialStructuredPreviewContent({ projectId, material }: { projectId: string; material: Material }) {
  const [status, setStatus] = useState<StructuredPreviewStatus>({ kind: 'loading' })
  const [attempt, setAttempt] = useState(0)

  useEffect(() => {
    const controller = new AbortController()
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(readTimeout)])
    void getMaterialStructuredPreview(projectId, material.materialId, signal).then((preview) => {
      if (!controller.signal.aborted) setStatus({ kind: 'ready', preview })
    }).catch((error: unknown) => {
      if (!controller.signal.aborted) setStatus({ kind: 'error', message: errorMessage(error) })
    })
    return () => controller.abort()
  }, [projectId, material.materialId, attempt])

  if (status.kind === 'loading') return <p className="material-note" role="status">正在加载结构化预览…</p>
  if (status.kind === 'error') return (
    <div className="request-error">
      <p role="alert">{status.message}</p>
      <button className="button outline" type="button" onClick={() => {
        setStatus({ kind: 'loading' })
        setAttempt((value) => value + 1)
      }}>重试</button>
    </div>
  )

  const { preview } = status
  if (preview.kind === 'archive') {
    const entries = preview.entries ?? []
    const unsafeCount = preview.unsafeCount ?? 0
    return (
      <div className="material-table-preview" aria-label={`压缩包结构化预览：${material.name}`}>
        <p className="material-note" role="status">
          压缩包：{preview.format?.toUpperCase() ?? 'ARCHIVE'} · 共 {preview.totalEntries ?? entries.length} 项
          {preview.truncated ? '（前 100 项）' : ''} ·{' '}
          {unsafeCount > 0 ? `已拦截 ${unsafeCount} 个异常路径条目` : '安全检查通过'}
        </p>
        {entries.length === 0 ? (
          <p className="material-note">压缩包内没有条目。</p>
        ) : (
          <div className="material-table-scroll" tabIndex={0}>
            <table className="material-table">
              <thead>
                <tr>
                  <th scope="col">成员相对路径</th>
                  <th scope="col">大小</th>
                  <th scope="col">安全状态</th>
                </tr>
              </thead>
              <tbody>
                {entries.map((entry, idx) => (
                  <tr key={idx}>
                    <td><code dir="auto">{entry.path}</code></td>
                    <td>{entry.isDir ? '目录' : formatSize(entry.size)}</td>
                    <td className={entry.blocked ? 'form-error' : undefined}>
                      {entry.blocked ? (entry.warning ?? '已拦截') : '正常'}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>
    )
  }

  const lines = preview.lines ?? []
  return (
    <div className="material-table-preview" aria-label={`代码结构化预览：${material.name}`}>
      <p className="material-note" role="status">
        语言：{preview.language} · 共 {preview.totalLines ?? lines.length} 行
        {preview.truncated ? '（前 200 行）' : ''}
      </p>
      {lines.length === 0 ? (
        <p className="material-note">文件为空。</p>
      ) : (
        <div className="material-code-preview" tabIndex={0}>
          {lines.map((line) => (
            <div key={line.number} className="material-code-line">
              <span className="material-code-lineno">{line.number}</span>
              <code className="material-code-text" dir="auto">{line.text || ' '}</code>
            </div>
          ))}
        </div>
      )}
    </div>
  )
}

function DocxPagesPreviewContent({ projectId, material, quoteBlocked, onPdfQuote }: {
  projectId: string
  material: Material
  quoteBlocked: boolean
  onPdfQuote?: (page: number, text: string, renderedPdfSha256: string) => void
}) {
  const [status, setStatus] = useState<DocxPagesStatus>({ kind: 'loading' })
  const [attempt, setAttempt] = useState(0)

  useEffect(() => {
    const controller = new AbortController()
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(65_000)])
    void renderDocxPages(projectId, material.materialId, signal).then((receipt) => {
      if (controller.signal.aborted) return
      if (receipt.materialId !== material.materialId || receipt.sourceSha256 !== material.sha256) {
        setStatus({ kind: 'error', message: '真分页回执与当前资料版本不一致，请重试。' })
        return
      }
      setStatus({ kind: 'ready', receipt })
    }).catch((error: unknown) => {
      if (!controller.signal.aborted) setStatus({ kind: 'error', message: errorMessage(error) })
    })
    return () => controller.abort()
  }, [projectId, material.materialId, material.sha256, attempt])

  if (status.kind === 'loading') return <p className="material-note" role="status">正在渲染 DOCX 真分页 PDF（最多等待 60 秒）…</p>
  if (status.kind === 'error') return (
    <div className="request-error">
      <p role="alert">{status.message}</p>
      <button className="button outline" type="button" onClick={() => {
        setStatus({ kind: 'loading' })
        setAttempt((value) => value + 1)
      }}>重试真分页渲染</button>
    </div>
  )

  const { receipt } = status
  return (
    <div className="material-docx-pages" aria-label={`DOCX 真分页预览：${material.name}`}>
      <p className="material-note" role="status">
        共 {receipt.pageCount} 页 · 渲染器 <code>{receipt.renderer}</code> · PDF {formatSize(receipt.pdfSize)}
      </p>
      <PdfPreview url={receipt.pdfUrl} quoteBlocked={quoteBlocked}
        onQuote={onPdfQuote && ((page, text) => onPdfQuote(page, text, receipt.pdfSha256))} />
    </div>
  )
}

interface MaterialPanelProps {
  projectId: string
  onReference?: (material: Material) => void
  onPdfQuote?: (material: Material, page: number, text: string, renderedPdfSha256?: string) => void
  onPdfMethodScope?: (material: Material, page: number, text: string) => void
  onWordQuote?: (material: Material, text: string) => void
  onExtractDoisToLiterature?: (dois: string[]) => void
  references?: readonly TurnReference[]
  allowSoftwareFolder?: boolean
  bundleSelection: BundleSelection
}

function matchesMaterialQuery(name: string, q: string) {
  return q === '' || name.toLowerCase().includes(q.toLowerCase())
}

function materialBadge(material: Material): string {
  if (material.format === 'pdf') return 'PDF'
  if (material.format === 'word') return 'DOCX'
  if (material.format === 'archive') return archiveFormatLabel(material.name)
  if (isTableMaterialName(material.name)) return 'CSV'
  if (/\.(png|jpe?g)$/i.test(material.name)) return 'IMG'
  if (isStructuredPreviewMaterialName(material.name)) return 'CODE'
  return 'TXT'
}

export function MaterialPanel({
  projectId,
  onReference,
  onPdfQuote,
  onPdfMethodScope,
  onWordQuote,
  onExtractDoisToLiterature,
  references = [],
  allowSoftwareFolder,
  bundleSelection,
}: MaterialPanelProps) {
  const locale = useLocale()
  const en = locale === 'en'
  const headingId = useId()
  const [items, setItems] = useState<Material[]>([])
  const [selectedId, setSelectedId] = useState<string>()
  const [readerMode, setReaderMode] = useState<ReaderMode>('primary')
  const [nextCursor, setNextCursor] = useState<string>()
  const [status, setStatus] = useState<ListStatus>({ kind: 'loading' })
  const [query, setQuery] = useState('')
  const [pageRequest, setPageRequest] = useState<{ q: string; cursor?: string }>({ q: '' })
  const [confirmRemoveId, setConfirmRemoveId] = useState<string>()
  const [removingId, setRemovingId] = useState<string>()
  const [removeError, setRemoveError] = useState<string>()
  const [generationOpen, setGenerationOpen] = useState(false)
  const [uploading, setUploading] = useState<'files' | 'folder'>()
  const [uploadedCount, setUploadedCount] = useState(0)
  const [failures, setFailures] = useState<UploadFailure[]>([])
  const [detectedPdfDois, setDetectedPdfDois] = useState<string[]>([])
  const [scanningPdfDoi, setScanningPdfDoi] = useState(false)
  const [scanDoiMsg, setScanDoiMsg] = useState('')

  const fileInput = useRef<HTMLInputElement>(null)
  const folderInput = useRef<HTMLInputElement>(null)
  const uploadRequest = useRef<AbortController | null>(null)
  const removeRequest = useRef<AbortController | null>(null)
  const appliedQuery = useRef(pageRequest.q)
  appliedQuery.current = pageRequest.q
  const referenceLimitReached = references.length >= turnReferenceLimit

  useEffect(() => {
    const controller = new AbortController()
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(readTimeout)])
    void listMaterials(projectId, signal, pageRequest.cursor, pageRequest.q).then((page) => {
      if (controller.signal.aborted) return
      setItems((current) => {
        const merged = mergeMaterials(current, page.items)
        return merged
      })
      setNextCursor(page.nextCursor)
      setStatus({ kind: 'ready' })
    }).catch((error: unknown) => {
      if (!controller.signal.aborted) setStatus({ kind: 'error', message: errorMessage(error) })
    })
    return () => controller.abort()
  }, [projectId, pageRequest])

  // Auto-select the top material into the Reader Pane so it's never blank when items exist
  useEffect(() => {
    if (items.length > 0 && (!selectedId || !items.some((m) => m.materialId === selectedId))) {
      setSelectedId(items[0].materialId)
      setReaderMode('primary')
    }
  }, [items, selectedId])

  useEffect(() => () => {
    uploadRequest.current?.abort()
    removeRequest.current?.abort()
  }, [projectId])

  function loadPage(cursor?: string) {
    if (status.kind === 'loading') return
    setStatus({ kind: 'loading' })
    setPageRequest({ q: pageRequest.q, cursor })
  }

  function applySearch(raw: string) {
    const q = raw.trim()
    setQuery(q)
    if (q === pageRequest.q && !pageRequest.cursor && status.kind !== 'error') return
    setItems([])
    setNextCursor(undefined)
    setStatus({ kind: 'loading' })
    setPageRequest({ q })
  }

  async function uploadFiles(event: ChangeEvent<HTMLInputElement>, kind: 'files' | 'folder') {
    const files = Array.from(event.currentTarget.files ?? [])
    event.currentTarget.value = ''
    if (!files.length || uploadRequest.current) return

    const controller = new AbortController()
    uploadRequest.current = controller
    setUploading(kind)
    setUploadedCount(0)
    setFailures([])
    setDetectedPdfDois([])
    const newlyFoundDois = new Set<string>()
    try {
      const uploads = kind === 'folder'
        ? [await (await import('./softwareFolder')).packSoftwareFolder(files, controller.signal)]
        : files
      for (const file of uploads) {
        if (controller.signal.aborted) return
        try {
          const material = await uploadMaterial(projectId, file, controller.signal)
          if (controller.signal.aborted) return
          if (matchesMaterialQuery(material.name, appliedQuery.current)) {
            setItems((current) => mergeMaterials(current, [material]))
            setSelectedId(material.materialId)
            setReaderMode('primary')
          }
          setUploadedCount((count) => count + 1)
          if (kind === 'files' && /\.pdf$/i.test(file.name) && file.size <= 32 * 1024 * 1024) {
            const bytes = new Uint8Array(await file.arrayBuffer())
            const dois = await extractFirstPagesPdfDois(bytes)
            for (const d of dois) newlyFoundDois.add(d)
          }
        } catch (error) {
          if (controller.signal.aborted) return
          setFailures((current) => [...current, { name: file.name, message: errorMessage(error), file }])
        }
      }
      if (!controller.signal.aborted && newlyFoundDois.size > 0) {
        setDetectedPdfDois([...newlyFoundDois])
      }
    } catch (error) {
      if (!controller.signal.aborted) {
        setFailures([{ name: files[0].webkitRelativePath.split('/')[0], message: errorMessage(error) }])
      }
    } finally {
      uploadRequest.current = null
      if (!controller.signal.aborted) setUploading(undefined)
    }
  }

  async function retryFailedUploads() {
    const retryable = failures.filter((item): item is UploadFailure & { file: File } => !!item.file)
    if (!retryable.length || uploadRequest.current) return
    const controller = new AbortController()
    uploadRequest.current = controller
    setUploading('files')
    setUploadedCount(0)
    const remaining: UploadFailure[] = failures.filter((item) => !item.file)
    setFailures(remaining)
    try {
      for (const item of retryable) {
        if (controller.signal.aborted) return
        try {
          const material = await uploadMaterial(projectId, item.file, controller.signal)
          if (controller.signal.aborted) return
          if (matchesMaterialQuery(material.name, appliedQuery.current)) {
            setItems((current) => mergeMaterials(current, [material]))
          }
          setUploadedCount((count) => count + 1)
        } catch (error) {
          if (controller.signal.aborted) return
          setFailures((current) => [...current, { name: item.name, message: errorMessage(error), file: item.file }])
        }
      }
    } finally {
      uploadRequest.current = null
      if (!controller.signal.aborted) setUploading(undefined)
    }
  }

  async function confirmRemoveMaterial(material: Material) {
    if (removingId || removeRequest.current) return
    const controller = new AbortController()
    removeRequest.current = controller
    setRemovingId(material.materialId)
    setRemoveError(undefined)
    try {
      const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(readTimeout)])
      await deleteMaterial(projectId, material.materialId, signal)
      if (controller.signal.aborted) return
      setItems((current) => current.filter((item) => item.materialId !== material.materialId))
      setConfirmRemoveId(undefined)
    } catch (error) {
      if (!controller.signal.aborted) setRemoveError(errorMessage(error))
    } finally {
      if (removeRequest.current === controller) removeRequest.current = null
      if (!controller.signal.aborted) setRemovingId(undefined)
    }
  }

  async function handleScanActivePdfDoi(material: Material) {
    if (scanningPdfDoi || !onExtractDoisToLiterature) return
    setScanningPdfDoi(true)
    setScanDoiMsg('')
    try {
      const url = materialDownloadPath(projectId, material.materialId)
      const dois = await extractFirstPagesPdfDois(url)
      if (dois.length === 0) {
        setScanDoiMsg(en ? 'No standard DOI detected on the first 2 pages.' : '前 2 页未识别到标准 DOI，可前往书目文献库按标题检索。')
      } else {
        onExtractDoisToLiterature(dois)
      }
    } finally {
      setScanningPdfDoi(false)
    }
  }

  const activeMaterial = items.find((m) => m.materialId === selectedId)

  return (
    <section className="mat-studio" aria-labelledby={headingId}>
      <input ref={fileInput} type="file" multiple hidden onChange={(event) => void uploadFiles(event, 'files')} />
      {allowSoftwareFolder && (
        <input ref={folderInput} type="file" {...{ webkitdirectory: '' }} hidden onChange={(event) => void uploadFiles(event, 'folder')} />
      )}

      {/* Bridge Banner when DOIs were auto-detected from freshly uploaded PDFs */}
      {detectedPdfDois.length > 0 && onExtractDoisToLiterature && (
        <div className="mat-doi-bridge-banner" role="status">
          <span>
            {en
              ? `Detected ${detectedPdfDois.length} DOI(s) from uploaded PDF(s): ${detectedPdfDois.join(', ')}`
              : `已从刚上传的 PDF 中自动识别出 ${detectedPdfDois.length} 个文献 DOI（${detectedPdfDois.join('、')}）`}
          </span>
          <div className="workspace-actions">
            <button
              type="button"
              className="button primary project-info-btn"
              onClick={() => {
                const toSend = [...detectedPdfDois]
                setDetectedPdfDois([])
                onExtractDoisToLiterature(toSend)
              }}
            >
              {en ? 'Verify & Add to Literature Library →' : '一键核验存入书目文献库 →'}
            </button>
            <button type="button" className="button outline project-info-btn" onClick={() => setDetectedPdfDois([])}>
              {en ? 'Dismiss' : '忽略'}
            </button>
          </div>
        </div>
      )}

      <div className="mat-master-detail">
        {/* Left Master Column: Upload, Filter, Local Dir / Image Gen & Compact Source List */}
        <aside className="mat-master-col">
          <div className="mat-master-head">
            <div className="workspace-actions">
              <h4 id={headingId}>{t(locale, 'panel.materials')}</h4>
              <span className="badge">{items.length}</span>
            </div>
            <div className="workspace-actions">
              <button
                className="button primary project-info-btn"
                type="button"
                aria-disabled={!!uploading}
                onClick={() => { if (!uploadRequest.current) fileInput.current?.click() }}
              >
                + {uploading === 'files' ? t(locale, 'panel.uploading') : t(locale, 'panel.uploadFiles')}
              </button>
              {allowSoftwareFolder && (
                <button
                  className="button outline project-info-btn"
                  type="button"
                  aria-disabled={!!uploading}
                  onClick={() => { if (!uploadRequest.current) folderInput.current?.click() }}
                >
                  {uploading === 'folder' ? '导入中…' : '上传目录'}
                </button>
              )}
            </div>
          </div>

          <form
            className="mat-filter-form"
            role="search"
            aria-label="资料检索"
            onSubmit={(e) => {
              e.preventDefault()
              applySearch(query)
            }}
          >
            <SearchIcon size={13} />
            <input
              type="search"
              value={query}
              autoComplete="off"
              placeholder={en ? 'Filter materials…' : '筛选资料文件名…'}
              onChange={(e) => {
                setQuery(e.currentTarget.value)
                if (!e.currentTarget.value.trim() && pageRequest.q) applySearch('')
              }}
            />
          </form>

          {uploadedCount > 0 && !uploading && (
            <p className="material-note" role="status">✓ {en ? `Uploaded ${uploadedCount} file(s)` : `已上传 ${uploadedCount} 个文件`}</p>
          )}
          {failures.length > 0 && (
            <div role="alert" className="material-failures-box">
              <ul className="material-failures form-error">
                {failures.map(({ name, message }, index) => <li key={index}><bdi>{name}</bdi>：{message}</li>)}
              </ul>
              {failures.some((item) => !!item.file) && (
                <button className="button outline project-info-btn" type="button" disabled={!!uploading} onClick={() => void retryFailedUploads()}>
                  重试失败项
                </button>
              )}
            </div>
          )}

          {items.length > 0 ? (
            <ul className="mat-source-list" role="list">
              {items.map((mat) => {
                const active = mat.materialId === activeMaterial?.materialId
                const cited = references.some((r) => r.materialId === mat.materialId)
                return (
                  <li key={mat.materialId}>
                    <button
                      type="button"
                      className={`mat-source-item${active ? ' active' : ''}`}
                      aria-current={active ? 'true' : undefined}
                      onClick={() => {
                        setSelectedId(mat.materialId)
                        setReaderMode('primary')
                        setConfirmRemoveId(undefined)
                        setScanDoiMsg('')
                      }}
                    >
                      <span className="workspace-file-ext">{materialBadge(mat)}</span>
                      <div className="mat-source-copy">
                        <strong dir="auto">{mat.name}</strong>
                        <span>{formatSize(mat.size)} · {materialDate.format(new Date(mat.createdAt))}</span>
                      </div>
                      {cited && <span className="badge badge-primary">{en ? 'Cited' : '已引用'}</span>}
                    </button>
                  </li>
                )
              })}
            </ul>
          ) : (
            status.kind === 'ready' && (
              <div className="lit-empty-box">
                <p>{pageRequest.q ? (en ? 'No matching files' : '没有匹配的资料') : (en ? 'No materials uploaded yet' : '尚未上传项目资料')}</p>
                <p className="material-note">
                  {en ? 'Upload PDFs, Word docs, CSV/XLSX datasets, or figures.' : '支持上传论文 PDF、Word、CSV/XLSX/SAV 数据表与图表。'}
                </p>
              </div>
            )
          )}

          {status.kind === 'loading' && !nextCursor && <p className="material-note" role="status">正在加载资料…</p>}
          {status.kind === 'error' && (
            <div className="request-error">
              <p role="alert">{status.message}</p>
              <button className="button outline project-info-btn" type="button" onClick={() => loadPage(pageRequest.cursor)}>重试</button>
            </div>
          )}
          {nextCursor && status.kind !== 'error' && (
            <button className="button outline project-info-btn" type="button" aria-disabled={status.kind === 'loading'} onClick={() => loadPage(nextCursor)}>
              {status.kind === 'loading' ? '加载中…' : '加载更多'}
            </button>
          )}

          <div className="mat-extra-drawers">
            <LocalDirectory
              projectId={projectId}
              onImported={(material) => {
                if (matchesMaterialQuery(material.name, appliedQuery.current)) {
                  setItems((current) => mergeMaterials(current, [material]))
                  setSelectedId(material.materialId)
                }
              }}
            />
            <details className="material-generation" onToggle={(event) => setGenerationOpen(event.currentTarget.open)}>
              <summary>{en ? 'AI Scientific Figure Generation' : 'AI 科研配图生成'}</summary>
              {generationOpen && (
                <MaterialImageGeneration
                  projectId={projectId}
                  onMaterial={(material) => {
                    if (matchesMaterialQuery(material.name, appliedQuery.current)) {
                      setItems((current) => mergeMaterials(current, [material]))
                      setSelectedId(material.materialId)
                    }
                  }}
                />
              )}
            </details>
          </div>
        </aside>

        {/* Right Detail Column: Dedicated Fixed Reader & Action Toolbar */}
        <div className="mat-detail-col">
          {!activeMaterial ? (
            <div className="mat-reader-empty">
              <p>{en ? 'Select or upload a file on the left to inspect, quote excerpts, or extract DOIs.' : '在左侧上传或点选任意 PDF、Word、数据表或图片，在此开启专注阅读与选文引用。'}</p>
            </div>
          ) : (() => {
            const isPdf = activeMaterial.format === 'pdf'
            const isWord = activeMaterial.format === 'word'
            const isArchive = activeMaterial.format === 'archive'
            const isTable = isTableMaterialName(activeMaterial.name)
            const isStructured = isStructuredPreviewMaterialName(activeMaterial.name)
            const hasText = !isPdf && !isArchive && (activeMaterial.kind === 'text' || isWord)
            const imageType = activeMaterial.kind === 'file' && /\.(png|jpe?g)$/i.test(activeMaterial.name)
              ? (/\.png$/i.test(activeMaterial.name) ? 'PNG' : 'JPEG') : undefined
            const canViewImage = !!imageType && activeMaterial.size > 0 && activeMaterial.size <= 8 * 1024 * 1024
            const downloadPath = materialDownloadPath(projectId, activeMaterial.materialId)
            const reference = references.find(({ materialId }) => materialId === activeMaterial.materialId)
            const fullReference = !!reference && reference.wordQuote === undefined
            const atLimit = referenceLimitReached && !reference
            const isConfirmingRemove = confirmRemoveId === activeMaterial.materialId

            return (
              <div className="mat-reader-card" key={activeMaterial.materialId}>
                <header className="mat-reader-header">
                  <div className="mat-reader-title-wrap">
                    <span className="workspace-file-ext">{materialBadge(activeMaterial)}</span>
                    <strong dir="auto">{activeMaterial.name}</strong>
                    <span className="material-note">({formatSize(activeMaterial.size)})</span>
                  </div>

                  <div className="mat-reader-actions">
                    {isWord && (
                      <div className="lit-mode-switch" role="group" aria-label="Word 预览模式">
                        <button
                          type="button"
                          className="lit-mode-btn"
                          aria-selected={readerMode === 'primary'}
                          onClick={() => setReaderMode('primary')}
                        >
                          文字节选引用
                        </button>
                        <button
                          type="button"
                          className="lit-mode-btn"
                          aria-selected={readerMode === 'docxPages'}
                          onClick={() => setReaderMode('docxPages')}
                        >
                          真分页 PDF
                        </button>
                      </div>
                    )}
                    {canViewImage && (
                      <div className="lit-mode-switch" role="group" aria-label="图片检视模式">
                        <button
                          type="button"
                          className="lit-mode-btn"
                          aria-selected={readerMode === 'primary'}
                          onClick={() => setReaderMode('primary')}
                        >
                          图片预览
                        </button>
                        <button
                          type="button"
                          className="lit-mode-btn"
                          aria-selected={readerMode === 'imageReview'}
                          onClick={() => setReaderMode('imageReview')}
                        >
                          视觉复查
                        </button>
                      </div>
                    )}
                    {isPdf && onExtractDoisToLiterature && (
                      <button
                        type="button"
                        className="button outline project-info-btn"
                        disabled={scanningPdfDoi}
                        onClick={() => void handleScanActivePdfDoi(activeMaterial)}
                      >
                        {scanningPdfDoi ? '识别中…' : (en ? 'Extract DOI → Bib' : '提取 DOI 入文献库')}
                      </button>
                    )}
                    {hasText && onReference && (
                      <button
                        className="button outline project-info-btn"
                        type="button"
                        aria-pressed={fullReference}
                        disabled={atLimit}
                        onClick={() => { if (!atLimit) onReference(activeMaterial) }}
                      >
                        {fullReference ? '✓ 已引用到协同' : '引用全文到协同'}
                      </button>
                    )}
                    <WorkspaceBundleAdd
                      item={{ kind: 'material', id: activeMaterial.materialId, name: activeMaterial.name, size: activeMaterial.size }}
                      source="material"
                      selection={bundleSelection}
                    />
                    <a className="button outline project-info-btn" href={downloadPath} download>
                      ↓ {en ? 'Download' : '下载'}
                    </a>
                    <button
                      className="button outline project-info-btn"
                      type="button"
                      disabled={removingId === activeMaterial.materialId}
                      onClick={() => {
                        setRemoveError(undefined)
                        setConfirmRemoveId(isConfirmingRemove ? undefined : activeMaterial.materialId)
                      }}
                    >
                      {en ? 'Remove' : '移除'}
                    </button>
                  </div>
                </header>

                {scanDoiMsg && <p className="material-note mat-reader-notice" role="status">{scanDoiMsg}</p>}
                {removeError && <p className="form-error mat-reader-notice" role="alert">{removeError}</p>}

                {isConfirmingRemove && (
                  <div className="material-remove-confirm" role="group" aria-label={`确认移除：${activeMaterial.name}`}>
                    <p className="material-note">确认移除「{activeMaterial.name}」此版本？同名其他历史版本不受影响。</p>
                    <div className="workspace-actions">
                      <button
                        className="button outline project-info-btn"
                        type="button"
                        disabled={removingId === activeMaterial.materialId}
                        onClick={() => void confirmRemoveMaterial(activeMaterial)}
                      >
                        {removingId === activeMaterial.materialId ? '正在移除…' : '确认移除'}
                      </button>
                      <button className="button outline project-info-btn" type="button" onClick={() => setConfirmRemoveId(undefined)}>
                        取消
                      </button>
                    </div>
                  </div>
                )}

                <div className="mat-reader-body">
                  {isWord && readerMode === 'docxPages' ? (
                    <DocxPagesPreviewContent
                      projectId={projectId}
                      material={activeMaterial}
                      quoteBlocked={atLimit}
                      onPdfQuote={onPdfQuote && ((page, text, renderedPdfSha256) => onPdfQuote(activeMaterial, page, text, renderedPdfSha256))}
                    />
                  ) : canViewImage && readerMode === 'imageReview' ? (
                    <MaterialImageReview projectId={projectId} material={activeMaterial} />
                  ) : isPdf ? (
                    <PdfPreview
                      url={downloadPath}
                      quoteBlocked={atLimit}
                      onQuote={onPdfQuote && ((page, text) => onPdfQuote(activeMaterial, page, text))}
                      onExtractMethodScope={onPdfMethodScope && ((page, text) => onPdfMethodScope(activeMaterial, page, text))}
                    />
                  ) : isTable ? (
                    <MaterialTablePreviewContent projectId={projectId} material={activeMaterial} />
                  ) : isStructured ? (
                    <MaterialStructuredPreviewContent projectId={projectId} material={activeMaterial} />
                  ) : canViewImage ? (
                    <MaterialImagePreview
                      key={activeMaterial.materialId}
                      name={activeMaterial.name}
                      url={materialImagePreviewPath(projectId, activeMaterial.materialId)}
                    />
                  ) : hasText ? (
                    <MaterialPreviewContent
                      material={activeMaterial}
                      projectId={projectId}
                      quoteBlocked={atLimit}
                      onWordQuote={onWordQuote && ((text) => onWordQuote(activeMaterial, text))}
                    />
                  ) : (
                    <p className="material-note">此二进制文件不支持在线预览，请点击右上角「下载」查看原件。</p>
                  )}
                </div>
              </div>
            )
          })()}
        </div>
      </div>
    </section>
  )
}
