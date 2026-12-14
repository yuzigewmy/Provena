import { useEffect, useId, useRef, useState } from 'react'
import { t, useLocale } from './i18n'
import { errorMessage, ProjectApiError, request } from './projects'
import { listTasks, taskArtifactPath } from './tasks'
import type { ManuscriptSelection } from './turns'
import { applyEvidenceReview, listEvidenceReviews } from './workspace'
import type {
  ApplyEvidenceReviewInput,
  EvidenceMetric,
  EvidenceReviewItem,
  EvidenceReviewSummary,
} from './workspace'

const metricLabels: Record<string, string> = {
  baselineMean: '基线均值',
  variantMean: '方案均值',
  meanDifference: '平均差',
}

export type ComparisonReviewTarget = {
  manuscriptVersionId: string
  sourceLinkId: string
  inputVersionId: string
  metric: 'baselineMean' | 'variantMean' | 'meanDifference'
}

interface RerunTaskCandidate {
  taskId: string
  inputVersionId: string
  metrics: Partial<Record<EvidenceMetric, string>>
}

interface ComparisonReportPayload {
  metrics?: {
    baselineMean?: number | string
    variantMean?: number | string
    meanDifference?: number | string
  }
}

function isComparisonReportPayload(value: unknown): value is ComparisonReportPayload {
  return !!value && typeof value === 'object'
}

export function EvidenceReview({
  projectId,
  versionId,
  summary,
  selection,
  dirty,
  readOnly,
  focusSourceLinkId,
  onJumpToLine,
  onInspectVersion,
  onReviewed,
  onRequestRerun,
}: {
  projectId: string
  versionId: string
  summary: EvidenceReviewSummary
  selection?: ManuscriptSelection
  dirty?: boolean
  readOnly?: boolean
  focusSourceLinkId?: string
  onJumpToLine: (line: number) => void
  onInspectVersion?: (versionId: string) => void
  onReviewed: () => void
  onRequestRerun?: (target: ComparisonReviewTarget) => void
}) {
  const id = useId()
  const locale = useLocale()
  const en = locale === 'en'
  const [items, setItems] = useState<EvidenceReviewItem[]>(summary.items)
  const [nextBefore, setNextBefore] = useState<string | undefined>(summary.nextBefore)
  const [loadingMore, setLoadingMore] = useState(false)
  const [busyLinkId, setBusyLinkId] = useState<string>()
  const [dismissOpenId, setDismissOpenId] = useState<string>()
  const [keepOpenId, setKeepOpenId] = useState<string>()
  const [dismissReasons, setDismissReasons] = useState<Record<string, string>>({})
  const [keepReasons, setKeepReasons] = useState<Record<string, string>>({})
  const [rerunsByInputVer, setRerunsByInputVer] = useState<Record<string, RerunTaskCandidate>>({})
  const [actionError, setActionError] = useState('')
  const [feedback, setFeedback] = useState('')
  const requestIds = useRef<Map<string, string>>(new Map())
  const activeReq = useRef<AbortController | null>(null)

  useEffect(() => {
    setItems(summary.items)
    setNextBefore(summary.nextBefore)
  }, [versionId, summary])

  useEffect(() => () => activeReq.current?.abort(), [])

  const hasSourceChanged = items.some((it) => it.sourceChanged && !!it.latestInputVersionId)

  useEffect(() => {
    if (!hasSourceChanged) return
    const controller = new AbortController()
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(15_000)])
    void (async () => {
      try {
        const page = await listTasks(projectId, signal)
        if (controller.signal.aborted) return
        const wantedInputVers = new Set(
          items.filter((it) => it.sourceChanged && it.latestInputVersionId).map((it) => it.latestInputVersionId!),
        )
        const matchedTasks = page.items.filter(
          (tk) => tk.kind === 'experiment-comparison'
            && tk.status === 'SUCCEEDED'
            && tk.inputs?.[0]?.versionId
            && wantedInputVers.has(tk.inputs[0].versionId),
        )
        const nextMap: Record<string, RerunTaskCandidate> = {}
        for (const tk of matchedTasks) {
          const inVer = tk.inputs![0].versionId
          if (nextMap[inVer]) continue
          try {
            const rep = await request(taskArtifactPath(projectId, tk.taskId), isComparisonReportPayload, { signal })
            const m = rep.metrics ?? {}
            nextMap[inVer] = {
              taskId: tk.taskId,
              inputVersionId: inVer,
              metrics: {
                baselineMean: m.baselineMean !== undefined ? String(m.baselineMean) : undefined,
                variantMean: m.variantMean !== undefined ? String(m.variantMean) : undefined,
                meanDifference: m.meanDifference !== undefined ? String(m.meanDifference) : undefined,
              },
            }
          } catch {
            // Keep UI interactive even if one historical artifact fails to load.
          }
        }
        if (!controller.signal.aborted) {
          setRerunsByInputVer(nextMap)
        }
      } catch {
        // Non-blocking enrichment for side-by-side rerun comparison.
      }
    })()
    return () => controller.abort()
  }, [hasSourceChanged, items, projectId])

  function getOrCreateRequestId(fingerprint: string) {
    const existing = requestIds.current.get(fingerprint)
    if (existing) return existing
    const created = crypto.randomUUID()
    requestIds.current.set(fingerprint, created)
    return created
  }

  async function loadMore() {
    if (!nextBefore || loadingMore) return
    const controller = new AbortController()
    activeReq.current = controller
    setLoadingMore(true)
    setActionError('')
    try {
      const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(15_000)])
      const page = await listEvidenceReviews(projectId, versionId, signal, nextBefore)
      if (controller.signal.aborted) return
      setItems((prev) => {
        const seen = new Set(prev.map((it) => it.sourceLinkId))
        const merged = [...prev]
        for (const it of page.items) {
          if (!seen.has(it.sourceLinkId)) {
            seen.add(it.sourceLinkId)
            merged.push(it)
          }
        }
        return merged
      })
      setNextBefore(page.nextBefore)
    } catch (cause) {
      if (!controller.signal.aborted) setActionError(errorMessage(cause))
    } finally {
      if (activeReq.current === controller) activeReq.current = null
      if (!controller.signal.aborted) setLoadingMore(false)
    }
  }

  async function submitDecision(item: EvidenceReviewItem, payload: Omit<ApplyEvidenceReviewInput, 'requestId'>) {
    if (busyLinkId || readOnly || dirty) return
    const fp = JSON.stringify([versionId, payload.sourceLinkId, payload.observedInputVersionId, payload.action, payload.taskId ?? '', payload.metric ?? '', payload.startByte ?? -1, payload.endByte ?? -1, payload.reason ?? ''])
    const requestId = getOrCreateRequestId(fp)
    const controller = new AbortController()
    activeReq.current = controller
    setBusyLinkId(item.sourceLinkId)
    setActionError('')
    setFeedback('')
    try {
      const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(15_000)])
      await applyEvidenceReview(projectId, versionId, { requestId, ...payload }, signal)
      if (controller.signal.aborted) return
      setDismissOpenId((cur) => (cur === item.sourceLinkId ? undefined : cur))
      setKeepOpenId((cur) => (cur === item.sourceLinkId ? undefined : cur))
      setFeedback(
        payload.action === 'dismiss'
          ? (en ? 'Recorded dismissal for historical link.' : '已排除该证据关联，原始记录仍保留备查。')
          : payload.action === 'keep_original'
            ? (en ? 'Recorded choice to keep pinned historical source.' : '已记录采用历史来源口径，继续按原计算结果核对。')
            : (en ? 'Confirmed link on current version; rerunning manuscript check…' : '已确认关联到当前版本，正在重新运行稿件检查…'),
      )
      onReviewed()
    } catch (cause) {
      if (controller.signal.aborted) return
      setActionError(errorMessage(cause))
      if (cause instanceof ProjectApiError && cause.status === 409) {
        onReviewed()
      }
    } finally {
      if (activeReq.current === controller) activeReq.current = null
      if (!controller.signal.aborted) setBusyLinkId(undefined)
    }
  }

  const validSelection = selection && selection.versionId === versionId ? selection : undefined
  const blockedByDraft = !!dirty && !readOnly

  return (
    <div className="workspace-evidence-scope" role="region" aria-labelledby={`${id}-heading`}>
      <p className="workspace-note" id={`${id}-heading`} role="status">
        <strong>
          {summary.pendingCount > 0
            ? `本版已比对 ${summary.compared} 项，最近关联版有 ${summary.pendingCount} 项待复核`
            : `本版已比对 ${summary.compared} 项，暂无待复核项`}
        </strong>
        {' · '}本版有效关联 {summary.linked} 项
        {' · '}数值不符 {summary.mismatched} 项
        {' · '}待复核 {summary.pendingCount} 项
        {summary.sourceChangedCount > 0 && ` · 来源已换版 ${summary.sourceChangedCount} 项`}
      </p>
      {readOnly && summary.pendingCount > 0 && (
        <p className="workspace-note">当前查看的是历史只读版本；如需确认或排除待复核证据，请回到最新已保存稿件版本操作。</p>
      )}
      {blockedByDraft && summary.pendingCount > 0 && (
        <p className="workspace-note">编辑器存在未保存修改（本地草稿已完整保留）；请先保存稿件后再确认绑定或记录口径选择。</p>
      )}
      {actionError && <p className="form-error" role="alert">{actionError}</p>}
      {feedback && <p className="workspace-note" role="status">{feedback}</p>}
      {items.length > 0 && (
        <ul className="manuscript-evidence-list workspace-evidence-pending-list" role="list" aria-label="历史待复核配对证据">
          {items.map((item) => {
            const observedVer = item.latestInputVersionId || item.inputVersionId
            const isBusy = busyLinkId === item.sourceLinkId
            const canAct = !readOnly && !blockedByDraft && !busyLinkId
            const dismissOpen = dismissOpenId === item.sourceLinkId
            const keepOpen = keepOpenId === item.sourceLinkId
            const reasonValue = dismissReasons[item.sourceLinkId] ?? ''
            const keepReasonValue = keepReasons[item.sourceLinkId] ?? ''
            const metricKey: EvidenceMetric = (item.metric === 'baselineMean' || item.metric === 'variantMean' || item.metric === 'meanDifference')
              ? item.metric
              : 'variantMean'
            const rerun = item.latestInputVersionId ? rerunsByInputVer[item.latestInputVersionId] : undefined
            const rerunValue = rerun?.metrics[metricKey]
            const rebindStart = validSelection ? validSelection.startByte : item.startByte
            const rebindEnd = validSelection ? validSelection.endByte : item.endByte

            return (
              <li
                key={item.sourceLinkId}
                data-source-link-id={item.sourceLinkId}
                data-highlighted={focusSourceLinkId === item.sourceLinkId ? 'true' : undefined}
              >
                <p>
                  <strong>{metricLabels[item.metric] ?? item.metric}</strong>{' '}
                  <code className="manuscript-evidence-value">{item.value}</code>
                  {' · '}
                  <span>
                    {item.sameManuscriptVersion
                      ? (en ? 'Pinned CSV updated on this version' : '本版已关联语句的数据源已换版')
                      : item.match === 'unique'
                        ? `${t(locale, 'evidence.matchUnique')}（第 ${item.line} 行）`
                        : item.match === 'multiple'
                          ? t(locale, 'evidence.matchMultiple')
                          : t(locale, 'evidence.matchMissing')}
                  </span>
                  {item.sourceChanged && <> · <span className="workspace-stale-badge" data-stale="true">{t(locale, 'evidence.csvChangedBadge')}</span></>}
                </p>
                <pre className="workspace-text" tabIndex={0} aria-label="原关联语句" dir="auto">{item.text}</pre>
                {rerun && rerunValue !== undefined && (
                  <p className="workspace-note" role="status">
                    <strong>新旧数据计算对照：</strong>
                    原数据版 <code>{item.value}</code> → 新版数据重算 <code>{rerunValue}</code>（任务 <code>{rerun.taskId.slice(-8)}</code>）
                  </p>
                )}
                {item.match === 'unique' && item.contextExcerpt && !item.sameManuscriptVersion && (
                  <details>
                    <summary>查看本版候选位置上下文（第 {item.line} 行）</summary>
                    <pre className="workspace-text" tabIndex={0} dir="auto">{item.contextExcerpt}</pre>
                  </details>
                )}
                <p className="workspace-note">
                  {item.sameManuscriptVersion ? '当前稿件版本' : '原稿件版本'} <code>{item.sourceVersionId.slice(0, 12)}</code>
                  {item.inputPath && <> · CSV <bdi>{item.inputPath}</bdi></>}
                  {' · '}原数据版 <code>{item.inputVersionId.slice(0, 12)}</code>
                  {item.sourceChanged && item.latestInputVersionId && (
                    <> → 最新数据版 <code>{item.latestInputVersionId.slice(0, 12)}</code></>
                  )}
                </p>
                {!readOnly && (item.match === 'missing' || item.match === 'multiple') && !item.sameManuscriptVersion && (
                  <p className="workspace-note">
                    {item.match === 'multiple'
                      ? '本版中检出多处完全相同原句，系统不会自动合并；请在上方编辑器涂选目标位置后点击「绑定当前编辑器选区」，或填写理由排除。'
                      : '原句在本版已改写或删除，系统不会按模糊相似度自动改绑；请在上方编辑器涂选新语句后点击「绑定当前编辑器选区」，或填写理由排除。'}
                  </p>
                )}
                {validSelection && !readOnly && (
                  <p className="workspace-note">
                    当前编辑器已选：<code>{validSelection.text.slice(0, 80)}{validSelection.text.length > 80 ? '…' : ''}</code>
                  </p>
                )}
                <div className="workspace-actions">
                  {rerun && rebindStart !== undefined && rebindEnd !== undefined && !readOnly && (
                    <button
                      className="button primary"
                      type="button"
                      disabled={!canAct}
                      onClick={() => void submitDecision(item, {
                        sourceLinkId: item.sourceLinkId,
                        observedInputVersionId: observedVer,
                        action: 'rebind',
                        taskId: rerun.taskId,
                        metric: metricKey,
                        startByte: rebindStart,
                        endByte: rebindEnd,
                      })}
                    >
                      {isBusy ? '正在改绑…' : `确认引用新版结果${rerunValue !== undefined ? `（${rerunValue}）` : ''}`}
                    </button>
                  )}
                  {!item.sameManuscriptVersion && item.match === 'unique' && item.startByte !== undefined && item.endByte !== undefined && !readOnly && (
                    <button
                      className={rerun ? 'button outline' : 'button primary'}
                      type="button"
                      disabled={!canAct}
                      onClick={() => void submitDecision(item, {
                        sourceLinkId: item.sourceLinkId,
                        observedInputVersionId: observedVer,
                        action: 'rebind',
                        taskId: item.taskId,
                        metric: item.metric,
                        startByte: item.startByte,
                        endByte: item.endByte,
                      })}
                    >
                      {isBusy ? '正在确认…' : '确认绑定本版候选位置'}
                    </button>
                  )}
                  {!item.sameManuscriptVersion && !readOnly && (
                    <button
                      className="button outline"
                      type="button"
                      disabled={!canAct || !validSelection}
                      onClick={() => {
                        if (!validSelection) return
                        void submitDecision(item, {
                          sourceLinkId: item.sourceLinkId,
                          observedInputVersionId: observedVer,
                          action: 'rebind',
                          taskId: item.taskId,
                          metric: item.metric,
                          startByte: validSelection.startByte,
                          endByte: validSelection.endByte,
                        })
                      }}
                    >
                      绑定当前编辑器选区
                    </button>
                  )}
                  {item.sourceChanged && item.latestInputVersionId && onRequestRerun && !readOnly && (
                    <button
                      className={rerun ? 'button outline' : 'button primary'}
                      type="button"
                      disabled={!canAct}
                      onClick={() => onRequestRerun({
                        manuscriptVersionId: versionId,
                        sourceLinkId: item.sourceLinkId,
                        inputVersionId: item.latestInputVersionId!,
                        metric: metricKey,
                      })}
                    >
                      用新版重算
                    </button>
                  )}
                  {item.sameManuscriptVersion && item.sourceChanged && !readOnly && (
                    <button
                      className="button outline"
                      type="button"
                      disabled={!canAct}
                      aria-expanded={keepOpen}
                      onClick={() => {
                        setDismissOpenId(undefined)
                        setKeepOpenId((cur) => (cur === item.sourceLinkId ? undefined : item.sourceLinkId))
                      }}
                    >
                      {keepOpen ? '收起保留表单' : '保留原版口径'}
                    </button>
                  )}
                  {!readOnly && (
                    <button
                      className="button outline"
                      type="button"
                      disabled={!canAct}
                      aria-expanded={dismissOpen}
                      onClick={() => {
                        setKeepOpenId(undefined)
                        setDismissOpenId((cur) => (cur === item.sourceLinkId ? undefined : item.sourceLinkId))
                      }}
                    >
                      {dismissOpen ? '收起排除表单' : '排除此关联'}
                    </button>
                  )}
                  {item.line && (
                    <button className="button outline" type="button" onClick={() => onJumpToLine(item.line!)}>
                      {t(locale, 'evidence.jumpCandidateLine')} {item.line} {en ? '' : '行'}
                    </button>
                  )}
                  {onInspectVersion && !item.sameManuscriptVersion && (
                    <button className="button outline" type="button" onClick={() => onInspectVersion(item.sourceVersionId)}>
                      {t(locale, 'evidence.openSourceVersion')}
                    </button>
                  )}
                  <a className="button outline" href={`?${new URLSearchParams({ project: projectId, task: item.taskId })}`} target="_blank" rel="noopener">
                    {t(locale, 'evidence.openTask')}
                  </a>
                </div>
                {keepOpen && !readOnly && (
                  <div className="field" style={{ marginTop: '0.5rem' }}>
                    <label htmlFor={`${id}-keep-${item.sourceLinkId}`}>保留历史数据口径理由（必填）</label>
                    <input
                      id={`${id}-keep-${item.sourceLinkId}`}
                      type="text"
                      value={keepReasonValue}
                      disabled={!canAct}
                      placeholder="例如：该段引用首轮冻结基线数据，新版 CSV 为补充敏感性样本"
                      onChange={(event) => {
                        const val = event.currentTarget.value
                        setKeepReasons((prev) => ({ ...prev, [item.sourceLinkId]: val }))
                      }}
                    />
                    <div className="workspace-actions" style={{ marginTop: '0.35rem' }}>
                      <button
                        className="button primary"
                        type="button"
                        disabled={!canAct || !keepReasonValue.trim()}
                        onClick={() => void submitDecision(item, {
                          sourceLinkId: item.sourceLinkId,
                          observedInputVersionId: observedVer,
                          action: 'keep_original',
                          reason: keepReasonValue.trim(),
                        })}
                      >
                        {isBusy ? '正在保存决定…' : '确认采用历史来源'}
                      </button>
                    </div>
                  </div>
                )}
                {dismissOpen && !readOnly && (
                  <div className="field" style={{ marginTop: '0.5rem' }}>
                    <label htmlFor={`${id}-reason-${item.sourceLinkId}`}>排除理由（必填）</label>
                    <input
                      id={`${id}-reason-${item.sourceLinkId}`}
                      type="text"
                      value={reasonValue}
                      disabled={!canAct}
                      placeholder="例如：该段统计对比已在修订稿中删除或合并到附录"
                      onChange={(event) => {
                        const val = event.currentTarget.value
                        setDismissReasons((prev) => ({ ...prev, [item.sourceLinkId]: val }))
                      }}
                    />
                    <div className="workspace-actions" style={{ marginTop: '0.35rem' }}>
                      <button
                        className="button primary"
                        type="button"
                        disabled={!canAct || !reasonValue.trim()}
                        onClick={() => void submitDecision(item, {
                          sourceLinkId: item.sourceLinkId,
                          observedInputVersionId: observedVer,
                          action: 'dismiss',
                          reason: reasonValue.trim(),
                        })}
                      >
                        {isBusy ? '正在保存决定…' : '确认排除'}
                      </button>
                    </div>
                  </div>
                )}
              </li>
            )
          })}
        </ul>
      )}
      {nextBefore && (
        <div className="workspace-actions">
          <button className="button outline" type="button" disabled={loadingMore} onClick={() => void loadMore()}>
            {loadingMore ? '正在加载更多待复核项…' : `加载更多待复核项（已显示 ${items.length} / ${summary.pendingCount}）`}
          </button>
        </div>
      )}
    </div>
  )
}
