import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { t, useLocale } from './i18n'
import { errorMessage } from './projects'
import {
  AdvisorBundleConflictError, listFiles, previewAdvisorBundle, readAdvisorBundle, readWorkspaceBundle,
  workspaceBundleItemKey, workspaceBundleLimit, workspaceBundleSizeLimit, workspaceBundleSizeLimitMiB,
} from './workspace'
import type {
  AdvisorBundlePreview, AdvisorDeliveryMode, AdvisorSuggestedItem, FileRecord, WorkspaceBundleItem,
} from './workspace'

export type BundleEntry = WorkspaceBundleItem & { name: string; size: number }

export type BundleSelection = {
  items: readonly BundleEntry[]
  onAdd: (item: BundleEntry) => void
  onRemove: (item: WorkspaceBundleItem) => void
}

const bundleCountId = 'workspace-bundle-count'
const sizeFormat = new Intl.NumberFormat('zh-CN', { maximumFractionDigits: 2 })

function bundleSize(items: readonly BundleEntry[]) {
  return items.reduce((total, item) => total + item.size, 0)
}

export function bundleAddState(items: readonly BundleEntry[], item: BundleEntry) {
  if (items.some(({ kind, id }) => kind === item.kind && id === item.id)) return 'selected'
  if (items.length >= workspaceBundleLimit) return 'count-limit'
  if (bundleSize(items) + item.size > workspaceBundleSizeLimit) return 'size-limit'
  return 'available'
}

const addLabels = {
  current: '将已保存版本加入 ZIP 清单',
  history: '将此版本加入 ZIP 清单',
  material: '将原件加入 ZIP 清单',
  artifact: '将原始成果加入 ZIP 清单',
}

export function WorkspaceBundleAdd({ item, selection, source }: {
  item: BundleEntry
  selection: BundleSelection
  source: keyof typeof addLabels
}) {
  const state = bundleAddState(selection.items, item)
  const limit = state === 'count-limit' || state === 'size-limit'
  let label = addLabels[source]
  if (state === 'selected') label = '已加入 ZIP 清单'
  else if (state === 'count-limit') label = 'ZIP 清单已满'
  else if (state === 'size-limit') label = '超出 ZIP 容量'

  return <button className="button outline" type="button" data-workspace-bundle-add={source}
    aria-label={source === 'material' || source === 'artifact' ? `${label}：${item.name}` : undefined}
    aria-disabled={state !== 'available' || undefined} aria-describedby={limit ? bundleCountId : undefined}
    onClick={() => { if (state === 'available') selection.onAdd(item) }}>
    {label}
  </button>
}

export function WorkspaceVersionBundleAdd({ version, selection, historical = false }: {
  version: Pick<FileRecord, 'path' | 'versionId' | 'size'>
  selection: BundleSelection
  historical?: boolean
}) {
  const { versionId, path, size } = version
  return <WorkspaceBundleAdd item={{ kind: 'version', id: versionId, name: path, size }}
    source={historical ? 'history' : 'current'} selection={selection} />
}

export function WorkspaceArtifactBundleAdd({ artifactId, name, size, selection }: {
  artifactId?: string
  name?: string
  size?: number
  selection: BundleSelection
}) {
  if (artifactId === undefined || name === undefined || size === undefined) return null
  return <WorkspaceBundleAdd item={{ kind: 'artifact', id: artifactId, name, size }} source="artifact" selection={selection} />
}

export function WorkspaceBundle({ projectId, selection: { items, onRemove }, currentManuscript }: {
  projectId: string
  selection: BundleSelection
  currentManuscript?: Pick<FileRecord, 'path' | 'versionId' | 'size'>
}) {
  const active = useRef<AbortController | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  useLayoutEffect(() => () => active.current?.abort(), [])

  async function download() {
    if (active.current || !items.length) return
    const controller = new AbortController()
    active.current = controller
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(60_000)])
    setBusy(true)
    setError('')
    try {
      const bundle = await readWorkspaceBundle(projectId, items, signal)
      signal.throwIfAborted()
      const url = URL.createObjectURL(bundle)
      const link = document.createElement('a')
      link.href = url
      link.download = 'workspace-artifacts.zip'
      link.hidden = true
      document.body.append(link)
      try {
        link.click()
      } finally {
        link.remove()
        window.setTimeout(() => URL.revokeObjectURL(url), 30_000)
      }
    } catch (cause) {
      if (!controller.signal.aborted) {
        setError(signal.aborted ? '下载工作区 ZIP 超时，请重试。' : errorMessage(cause))
      }
    } finally {
      active.current = null
      if (!controller.signal.aborted) setBusy(false)
    }
  }

  const totalMiB = bundleSize(items) / (1024 * 1024)
  const sizeLabel = totalMiB > 0 && totalMiB < 0.01 ? '少于 0.01' : sizeFormat.format(totalMiB)

  return <section id="workspace-bundle" className="workspace-bundle" aria-labelledby="workspace-bundle-title">
    <div className="workspace-heading">
      <h5 id="workspace-bundle-title">工作区 ZIP 清单</h5>
      <p id={bundleCountId} className="workspace-note" role="status">
        已选 {items.length} / {workspaceBundleLimit} 项，原件共 {sizeLabel} MiB（上限 {workspaceBundleSizeLimitMiB} MiB）。
        {items.length >= workspaceBundleLimit && '请先移除一项再添加。'}
      </p>
    </div>
    {items.length > 0 ? <>
      <ol className="workspace-list" role="list" aria-labelledby="workspace-bundle-title">
        {items.map((item) => {
          const { kind, id, name } = item
          const isVersion = kind === 'version'
          const isArtifact = kind === 'artifact'
          const originalLabel = isArtifact ? '工作流原始成果' : '项目资料原件'
          return <li key={workspaceBundleItemKey(item)} data-workspace-bundle-version={isVersion ? id : undefined}
            data-workspace-bundle-material={kind === 'material' ? id : undefined}
            data-workspace-bundle-artifact={isArtifact ? id : undefined}>
            <div>
              <bdi>{name}</bdi>
              <p className="workspace-note">{isVersion ? <>文件版本 <bdi>{id}</bdi></> : originalLabel}</p>
            </div>
            <button className="button outline" type="button" data-workspace-bundle-remove
              aria-label={isVersion ? `移除 ${name} 的版本 ${id}` : `移除${isArtifact ? '原始成果' : '原件'} ${name}`}
              onClick={() => onRemove(item)}>移除</button>
          </li>
        })}
      </ol>
      <p className="workspace-note">ZIP 中的 manifest.json 记录每项的来源、原路径或名称以及 SHA-256。</p>
    </> : <p className="workspace-note">从文件编辑区、版本历史、项目资料或工作流加入文件。</p>}
    <p className="workspace-note">工作流成果仅打包原始文件。</p>
    <div className="workspace-actions">
      <button className="button outline" type="button" data-workspace-bundle-download
        disabled={busy || !items.length} aria-busy={busy} aria-describedby={error ? 'workspace-bundle-error' : undefined}
        onClick={() => void download()}>{busy ? '正在打包…' : error ? '重试下载工作区 ZIP' : '下载工作区 ZIP'}</button>
    </div>
    {error && <p className="form-error" id="workspace-bundle-error" role="alert">{error}</p>}
    <AdvisorBundlePreset projectId={projectId} currentManuscript={currentManuscript} manualItems={items} />
  </section>
}

const issueCategoryLabels: Record<string, string> = {
  numerical_mismatch: '数值与对比结果不一致',
  pending_historical_link: '换版后历史证据待复核',
  source_changed: '上游数据源已更新待确认',
}

function AdvisorBundlePreset({
  projectId,
  currentManuscript,
  manualItems,
}: {
  projectId: string
  currentManuscript?: Pick<FileRecord, 'path' | 'versionId' | 'size'>
  manualItems: readonly BundleEntry[]
}) {
  const locale = useLocale()
  const en = locale === 'en'
  const [markdownFiles, setMarkdownFiles] = useState<FileRecord[]>([])
  const [mainVersionId, setMainVersionId] = useState<string>(currentManuscript?.versionId ?? '')
  const [extraKeys, setExtraKeys] = useState<string[]>([])
  const [knownExtras, setKnownExtras] = useState<AdvisorSuggestedItem[]>([])
  const [includeReviewSummary, setIncludeReviewSummary] = useState(true)
  const [deliveryMode, setDeliveryMode] = useState<AdvisorDeliveryMode>('review')
  const [preview, setPreview] = useState<AdvisorBundlePreview>()
  const [loadingPreview, setLoadingPreview] = useState(false)
  const [exporting, setExporting] = useState(false)
  const [notice, setNotice] = useState('')
  const [error, setError] = useState('')
  const exportAbort = useRef<AbortController | null>(null)

  useLayoutEffect(() => () => exportAbort.current?.abort(), [])

  useEffect(() => {
    const controller = new AbortController()
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(10_000)])
    void listFiles(projectId, signal, undefined, 'markdown').then((page) => {
      if (controller.signal.aborted) return
      setMarkdownFiles(page.items)
      setMainVersionId((prev) => prev || currentManuscript?.versionId || page.items[0]?.versionId || '')
    }).catch(() => {
      // Keep manual selection usable if file listing fails.
    })
    return () => controller.abort()
  }, [projectId, currentManuscript?.versionId])

  function selectMainManuscript(nextVersionId: string) {
    setMainVersionId(nextVersionId)
    // Strictly pre-select ONLY the chosen main manuscript version!
    setExtraKeys([])
    setKnownExtras([])
    setPreview(undefined)
    setNotice('')
    setError('')
  }

  const candidateMap = new Map<string, AdvisorSuggestedItem>()
  for (const s of knownExtras) {
    if (!(s.kind === 'version' && s.id === mainVersionId)) {
      candidateMap.set(workspaceBundleItemKey(s), s)
    }
  }
  for (const s of preview?.suggestedItems ?? []) {
    if (!(s.kind === 'version' && s.id === mainVersionId)) {
      candidateMap.set(workspaceBundleItemKey(s), s)
    }
  }
  for (const m of manualItems) {
    if (!(m.kind === 'version' && m.id === mainVersionId)) {
      const k = workspaceBundleItemKey(m)
      if (!candidateMap.has(k)) {
        candidateMap.set(k, { kind: m.kind, id: m.id, name: m.name, size: m.size, reason: 'manual_candidate' })
      }
    }
  }
  const optionalCandidates = [...candidateMap.values()]

  const pinnedItems: WorkspaceBundleItem[] = mainVersionId
    ? [
        { kind: 'version', id: mainVersionId },
        ...extraKeys
          .map((key) => {
            const sep = key.indexOf(':')
            if (sep <= 0) return null
            const kind = key.slice(0, sep) as WorkspaceBundleItem['kind']
            const id = key.slice(sep + 1)
            return (kind === 'version' && id === mainVersionId) ? null : { kind, id }
          })
          .filter((item): item is WorkspaceBundleItem => item !== null),
      ]
    : []

  const itemsSignature = pinnedItems.map(workspaceBundleItemKey).join('|')

  useEffect(() => {
    if (!mainVersionId) {
      setPreview(undefined)
      return
    }
    const controller = new AbortController()
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(15_000)])
    setLoadingPreview(true)
    setError('')
    void previewAdvisorBundle(projectId, {
      mainVersionId,
      items: pinnedItems,
      includeReviewSummary,
    }, signal).then((res) => {
      if (controller.signal.aborted) return
      setPreview(res)
      if (res.suggestedItems?.length) {
        setKnownExtras((prev) => {
          const merged = new Map(prev.map((it) => [workspaceBundleItemKey(it), it]))
          for (const s of res.suggestedItems ?? []) merged.set(workspaceBundleItemKey(s), s)
          return [...merged.values()]
        })
      }
      if (res.requiresDiscussionMode) {
        setDeliveryMode('discussion')
      }
    }).catch((cause: unknown) => {
      if (!controller.signal.aborted) setError(errorMessage(cause))
    }).finally(() => {
      if (!controller.signal.aborted) setLoadingPreview(false)
    })
    return () => controller.abort()
  }, [projectId, mainVersionId, itemsSignature, includeReviewSummary])

  function toggleExtra(item: AdvisorSuggestedItem) {
    const key = workspaceBundleItemKey(item)
    setNotice('')
    setExtraKeys((prev) => prev.includes(key) ? prev.filter((k) => k !== key) : [...prev, key])
  }

  async function exportAdvisorZip() {
    if (!preview || !mainVersionId || exportAbort.current) return
    const controller = new AbortController()
    exportAbort.current = controller
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(60_000)])
    setExporting(true)
    setError('')
    setNotice('')
    try {
      const blob = await readAdvisorBundle(projectId, {
        mainVersionId,
        items: pinnedItems,
        includeReviewSummary,
        previewHash: preview.previewHash,
        deliveryMode,
      }, signal)
      signal.throwIfAborted()
      const url = URL.createObjectURL(blob)
      const link = document.createElement('a')
      link.href = url
      link.download = 'advisor-review-bundle.zip'
      link.hidden = true
      document.body.append(link)
      try {
        link.click()
      } finally {
        link.remove()
        window.setTimeout(() => URL.revokeObjectURL(url), 30_000)
      }
      setNotice('已导出固定主稿版本的导师审阅包（advisor-review-bundle.zip）。')
    } catch (cause) {
      if (controller.signal.aborted) return
      if (cause instanceof AdvisorBundleConflictError && cause.preview) {
        setPreview(cause.preview)
        if (cause.preview.requiresDiscussionMode) setDeliveryMode('discussion')
        setError(`${cause.message}（预览已按原选主稿版本刷新，不会自动替换为您未确认的新稿）`)
      } else {
        setError(errorMessage(cause))
      }
    } finally {
      exportAbort.current = null
      if (!controller.signal.aborted) setExporting(false)
    }
  }

  const mainOptions = [...markdownFiles]
  if (currentManuscript && !mainOptions.some((f) => f.versionId === currentManuscript.versionId)) {
    mainOptions.unshift({
      path: currentManuscript.path,
      versionId: currentManuscript.versionId,
      size: currentManuscript.size,
      sha256: '',
      createdAt: '',
    })
  }
  if (mainVersionId && !mainOptions.some((f) => f.versionId === mainVersionId)) {
    const pinnedEntry = preview?.files.find((f) => f.versionId === mainVersionId)
    mainOptions.unshift({
      path: `${pinnedEntry?.path ?? '已选历史主稿'}（历史固定版本）`,
      versionId: mainVersionId,
      size: pinnedEntry?.size ?? 0,
      sha256: pinnedEntry?.sha256 ?? '',
      createdAt: pinnedEntry?.createdAt ?? '',
    })
  }

  return (
    <div id="advisor-bundle-preset" className="advisor-preset-block">
      <h5 className="workspace-section-title">{t(locale, 'advisor.heading')}</h5>
      <p className="workspace-note">{t(locale, 'advisor.note')}</p>

      {mainOptions.length === 0 ? (
        <p className="workspace-note" role="status">{t(locale, 'advisor.emptyMarkdown')}</p>
      ) : (
        <>
          <div className="field">
            <label htmlFor="advisor-main-version-select">{t(locale, 'advisor.selectMainLabel')}</label>
            <select
              id="advisor-main-version-select"
              value={mainVersionId}
              disabled={exporting}
              onChange={(e) => selectMainManuscript(e.currentTarget.value)}
            >
              {mainOptions.map((f) => (
                <option key={f.versionId} value={f.versionId}>
                  {en ? `${f.path} (ver ${f.versionId.slice(0, 8)})` : `${f.path}（版本 ${f.versionId.slice(0, 8)}）`}
                </option>
              ))}
            </select>
          </div>

          {optionalCandidates.length > 0 && (
            <div className="advisor-candidates-box">
              <strong>{t(locale, 'advisor.optionalHeading')}</strong>
              <ul className="workspace-list" role="list">
                {optionalCandidates.map((cand) => {
                  const key = workspaceBundleItemKey(cand)
                  const checked = extraKeys.includes(key)
                  const reasonLabel = cand.reason === 'referenced_figure'
                    ? '正文引用图表'
                    : cand.reason === 'linked_comparison_report'
                      ? '关联配对对比报告'
                      : 'ZIP 清单候选项'
                  return (
                    <li key={key}>
                      <label className="workflow-checkpoint advisor-checkbox-row">
                        <input
                          type="checkbox"
                          checked={checked}
                          disabled={exporting || (!checked && pinnedItems.length >= workspaceBundleLimit)}
                          onChange={() => toggleExtra(cand)}
                        />
                        <span>
                          <bdi>{cand.name}</bdi>{' '}
                          <span className="workspace-note">（{reasonLabel} · {cand.id.slice(0, 8)}）</span>
                        </span>
                      </label>
                    </li>
                  )
                })}
              </ul>
            </div>
          )}

          <label className="workflow-checkpoint advisor-checkbox-row">
            <input
              type="checkbox"
              checked={includeReviewSummary}
              disabled={exporting}
              onChange={(e) => setIncludeReviewSummary(e.currentTarget.checked)}
            />
            <span>{t(locale, 'advisor.includeSummary')}</span>
          </label>

          {loadingPreview && <p className="workspace-note" role="status">{t(locale, 'advisor.loadingPreview')}</p>}

          {preview && (
            <div className="execution-preview-card" role="region" aria-label={t(locale, 'advisor.previewAria')}>
              <div className="workspace-note">
                <strong>将打包文件（{preview.files.length} / {workspaceBundleLimit} 项 · 共 {sizeFormat.format(preview.totalBytes / (1024 * 1024))} MiB）：</strong>
              </div>
              <ol className="workspace-list">
                {preview.files.map((f) => (
                  <li key={`${f.kind}:${f.versionId ?? f.materialId ?? f.artifactId}`}>
                    <span>
                      <code>{f.name}</code> ← <bdi>{f.path}</bdi>
                      {f.versionId === mainVersionId ? '（主稿固定版本）' : ''}
                    </span>
                    <span className="workspace-note">SHA-256 <code>{f.sha256.slice(0, 12)}</code></span>
                  </li>
                ))}
              </ol>

              {preview.warnings.length > 0 && (
                <div className="workflow-bridge-banner warn" role="alert">
                  <div className="workflow-bridge-copy">
                    <strong>检出未决项或缺项（仅允许作为「中期讨论稿」导出）：</strong>
                    <ul className="advisor-issue-list">
                      {preview.warnings.map((w, idx) => (
                        <li key={`${w.code}-${idx}`}>{w.message}</li>
                      ))}
                    </ul>
                  </div>
                </div>
              )}

              {includeReviewSummary && preview.reviewSummary && (
                <div className="advisor-summary-box">
                  <div>
                    <strong>manifest.json 未决项摘要预览：</strong>{' '}
                    <span>
                      已关联 {preview.reviewSummary.linkedCount} 项 · 已比对 {preview.reviewSummary.comparedCount} 项 ·
                      不一致 {preview.reviewSummary.mismatchedCount} 项 · 待复核 {preview.reviewSummary.pendingReviewCount} 项 ·
                      数据源更新 {preview.reviewSummary.sourceChangedCount} 项
                    </span>
                  </div>
                  {preview.reviewSummary.issues.length > 0 && (
                    <ul className="advisor-issue-list">
                      {preview.reviewSummary.issues.map((iss, i) => (
                        <li key={i}>
                          {iss.line ? `第 ${iss.line} 行 · ` : ''}
                          {issueCategoryLabels[iss.category] ?? iss.category}
                          {iss.metric ? ` · 指标 ${iss.metric}=${iss.selectedValue ?? ''}` : ''}
                          {iss.sourceVersionShort ? ` · 来源版本 ${iss.sourceVersionShort}` : ''}
                        </li>
                      ))}
                    </ul>
                  )}
                </div>
              )}

              <p className="workspace-note">{preview.disclosure}</p>

              <div className="field">
                <label htmlFor="advisor-delivery-mode">{t(locale, 'advisor.deliveryModeLabel')}</label>
                <select
                  id="advisor-delivery-mode"
                  value={preview.requiresDiscussionMode ? 'discussion' : deliveryMode}
                  disabled={exporting}
                  onChange={(e) => setDeliveryMode(e.currentTarget.value === 'discussion' ? 'discussion' : 'review')}
                >
                  <option value="review" disabled={preview.requiresDiscussionMode}>
                    {en
                      ? `Formal Review Draft (review)${preview.requiresDiscussionMode ? ' — clear gaps & pending evidence first' : ''}`
                      : `正式审阅稿（review）${preview.requiresDiscussionMode ? ' — 需先清零缺项与待复核证据' : ''}`}
                  </option>
                  <option value="discussion">
                    {en
                      ? 'Interim Discussion Draft (discussion) — explicitly includes open items for advisor discussion'
                      : '中期讨论稿（discussion）— 显式带未决项供导师讨论'}
                  </option>
                </select>
              </div>

              <div className="workspace-actions">
                <button
                  type="button"
                  className="button primary"
                  data-advisor-bundle-export
                  disabled={exporting || loadingPreview}
                  onClick={() => void exportAdvisorZip()}
                >
                  {exporting ? t(locale, 'advisor.exporting') : t(locale, 'advisor.exportZip')}
                </button>
              </div>
            </div>
          )}

          {notice && <p className="model-config-saved" role="status">{notice}</p>}
          {error && <p className="form-error" role="alert">{error}</p>}
        </>
      )}
    </div>
  )
}
