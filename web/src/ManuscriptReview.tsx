import { useEffect, useEffectEvent, useId, useRef, useState } from 'react'
import type { FormEvent } from 'react'
import { AutomaticReview } from './AutomaticReview'
import { errorMessage, ProjectApiError, request } from './projects'
import { isReviewFinding, ReviewFindings } from './ReviewFindingEdit'
import type { RevisionActions, ReviewFinding } from './ReviewFindingEdit'

const statusLabels = {
  QUEUED: '排队中', RUNNING: '评审中', CANCELLING: '正在取消', CANCELLED: '已取消',
  SUCCEEDED: '已完成', FAILED: '评审失败', INTERRUPTED: '已中断',
} as const
const reviewDate = new Intl.DateTimeFormat('zh-CN', { dateStyle: 'medium', timeStyle: 'short' })
const pollInterval = 2_000
const targetLimit = 200

type ReviewPerspective = {
  id: string
  label: string
  prefix: string
  hint: string
}

const reviewPerspectives: readonly ReviewPerspective[] = [
  { id: 'general', label: '综合盲审', prefix: '', hint: '按一般学术规范综合评估研究问题、方法、证据与结论。' },
  { id: 'method', label: '方法与统计', prefix: '[视角:方法与统计] ', hint: '专查实验/对照设计、样本偏差、数据泄露与数值口径一致性。' },
  { id: 'literature', label: '文献与贡献', prefix: '[视角:文献与贡献] ', hint: '专查文献脉络遗漏、基线时效性与创新边界是否越界。' },
  { id: 'logic', label: '逻辑与叙事', prefix: '[视角:逻辑与叙事] ', hint: '专查问题—方法—证据—结论断层，反对为平滑而稀释主张。' },
  { id: 'redteam', label: '红队证伪', prefix: '[视角:红队证伪] ', hint: '寻找最可能导致拒稿的 3 个替代解释与反例，提出最小补救检验。' },
]

const triPerspectivePrefixes = [
  '[视角:方法与统计] ',
  '[视角:文献与贡献] ',
  '[视角:逻辑与叙事] ',
] as const

type Review = {
  reviewId: string
  target: string
  status: keyof typeof statusLabels
  revision: number
  sourceSha256: string
  createdAt: string
  model?: string
  reasoningEffort?: string
  message?: string
  report?: string
  findings?: ReviewFinding[]
}

type ReviewPage = { items: Review[]; nextCursor?: string; modelConfigured: boolean }
type Selection = { id: string; active: boolean }
type ReviewAction = 'create' | 'retry' | 'batch'
type RetryAttempt = { reviewId: string; requestId: string; expectedRevision: number }

type Props = {
  projectId: string
  versionId: string
  sourceSha256: string
  dirty?: boolean
  revisionActions?: RevisionActions
  initialFinding?: { reviewId: string; number: number }
}

function isPathId(value: unknown): value is string {
  return typeof value === 'string' && value.length > 0 && value !== '.' && value !== '..'
}

function isReview(value: unknown, sourceSha256: string, reviewId?: string): value is Review {
  const review = value as Partial<Review> | null
  return !!review && isPathId(review.reviewId) && (!reviewId || review.reviewId === reviewId)
    && typeof review.target === 'string' && typeof review.status === 'string' && Object.hasOwn(statusLabels, review.status)
    && typeof review.revision === 'number' && Number.isSafeInteger(review.revision) && review.revision >= 1
    && review.sourceSha256 === sourceSha256
    && typeof review.createdAt === 'string' && Number.isFinite(Date.parse(review.createdAt))
    && (review.model === undefined || typeof review.model === 'string')
    && (review.reasoningEffort === undefined || typeof review.reasoningEffort === 'string')
    && (review.message === undefined || typeof review.message === 'string')
    && (review.report === undefined || typeof review.report === 'string')
    && (review.findings === undefined || (Array.isArray(review.findings) && review.findings.every(isReviewFinding)))
}

function isReviewPage(value: unknown, sourceSha256: string): value is ReviewPage {
  const page = value as Partial<ReviewPage> | null
  return !!page && Array.isArray(page.items) && page.items.every((review) => isReview(review, sourceSha256))
    && (page.nextCursor === undefined || typeof page.nextCursor === 'string') && typeof page.modelConfigured === 'boolean'
}

function requestSignal(controller: AbortController) {
  return AbortSignal.any([controller.signal, AbortSignal.timeout(10_000)])
}

function isActive(review: Review) {
  return review.status === 'QUEUED' || review.status === 'RUNNING' || review.status === 'CANCELLING'
}

function canRetry(review: Review) {
  return review.status === 'FAILED' || review.status === 'INTERRUPTED' || review.status === 'CANCELLED'
}

function reviewPath(route: string, reviewId: string) {
  return `${route}/${encodeURIComponent(reviewId)}`
}

function readReview(route: string, reviewId: string, sourceSha256: string, signal: AbortSignal) {
  return request(reviewPath(route, reviewId), (value): value is Review => isReview(value, sourceSha256, reviewId), { signal })
}

function mergeReviews(current: Review[], incoming: Review[]) {
  const byId = new Map(current.map((review) => [review.reviewId, review]))
  for (const review of incoming) {
    const previous = byId.get(review.reviewId)
    // A list may be older than a mutation response or omit the report from a detail response.
    if (!previous || review.revision > previous.revision) {
      byId.set(review.reviewId, review)
    } else if (review.revision === previous.revision) {
      byId.set(review.reviewId, { ...previous, ...review })
    }
  }
  return [...byId.values()].sort((a, b) => Date.parse(b.createdAt) - Date.parse(a.createdAt))
}

export function ManuscriptReview({ projectId, versionId, sourceSha256, dirty = false, revisionActions, initialFinding }: Props) {
  if (!isPathId(projectId) || !isPathId(versionId)) return <p className="form-error" role="alert">稿件版本链接无效。</p>
  const route = `/api/v1/projects/${encodeURIComponent(projectId)}/files/versions/${encodeURIComponent(versionId)}/reviews`
  const key = JSON.stringify([route, sourceSha256, initialFinding?.reviewId, initialFinding?.number])
  return <>
    <VersionReviews key={key} route={route} projectId={projectId} sourceSha256={sourceSha256}
      dirty={dirty} revisionActions={revisionActions} initialFinding={initialFinding} />
    <AutomaticReview key={JSON.stringify([projectId, versionId, sourceSha256])} projectId={projectId}
      versionId={versionId} sourceSha256={sourceSha256} dirty={dirty} />
  </>
}

function VersionReviews({ route, projectId, sourceSha256, dirty, revisionActions, initialFinding }: Omit<Props, 'versionId' | 'dirty'> & {
  route: string
  dirty: boolean
}) {
  const id = useId()
  const [reviews, setReviews] = useState<Review[]>([])
  const [cursor, setCursor] = useState<string>()
  const [configured, setConfigured] = useState<boolean>()
  const [pageQuery, setPageQuery] = useState<{ cursor?: string }>({})
  const [loadingPage, setLoadingPage] = useState(true)
  const [pageError, setPageError] = useState('')
  const initialReviewId = isPathId(initialFinding?.reviewId) ? initialFinding.reviewId : undefined
  const [selection, setSelection] = useState<Selection | undefined>(() => initialReviewId ? { id: initialReviewId, active: false } : undefined)
  const [loadingDetail, setLoadingDetail] = useState(!!initialReviewId)
  const [detailError, setDetailError] = useState('')
  const [pollError, setPollError] = useState('')
  const [target, setTarget] = useState('')
  const [perspectiveId, setPerspectiveId] = useState('general')
  const [pending, setPending] = useState<ReviewAction>()
  const [actionError, setActionError] = useState<{ action: ReviewAction; message: string }>()
  const [sameModelWarn, setSameModelWarn] = useState<{
    kind: 'single' | 'batch'
    target: string
    message: string
    generatorModel: string
    reviewerModel: string
  }>()
  const [retryConflict, setRetryConflict] = useState<string>()
  const [applyingFinding, setApplyingFinding] = useState(false)
  const activePerspective = reviewPerspectives.find((item) => item.id === perspectiveId) ?? reviewPerspectives[0]
  const findingActions = revisionActions && {
    ...revisionActions,
    disabled: revisionActions.disabled || dirty || loadingDetail || !!pending || applyingFinding,
    onApplying(applying: boolean) {
      setApplyingFinding(applying)
      revisionActions.onApplying(applying)
    },
  }
  const mutation = useRef<AbortController | null>(null)
  const retryAttempt = useRef<RetryAttempt | undefined>(undefined)
  const selected = reviews.find((review) => review.reviewId === selection?.id)
  const hasOtherActive = reviews.some((review) => review.reviewId !== selection?.id && isActive(review))

  useEffect(() => {
    const controller = new AbortController()
    const query = pageQuery.cursor ? `?${new URLSearchParams({ cursor: pageQuery.cursor })}` : ''
    void request(route + query, (value): value is ReviewPage => isReviewPage(value, sourceSha256), {
      signal: requestSignal(controller),
    }).then((page) => {
      if (controller.signal.aborted) return
      setReviews((current) => mergeReviews(current, page.items))
      setConfigured(page.modelConfigured)
      setCursor(page.nextCursor)
    }).catch((error: unknown) => {
      if (!controller.signal.aborted) setPageError(errorMessage(error))
    }).finally(() => {
      if (!controller.signal.aborted) setLoadingPage(false)
    })
    return () => controller.abort()
  }, [route, sourceSha256, pageQuery])

  useEffect(() => {
    if (!selection) return
    const controller = new AbortController()
    const reviewId = selection.id
    let active = selection.active
    let timer: number | undefined

    async function refresh() {
      try {
        const review = await readReview(route, reviewId, sourceSha256, requestSignal(controller))
        if (controller.signal.aborted) return
        setReviews((current) => mergeReviews(current, [review]))
        setDetailError('')
        setRetryConflict((current) => current === reviewId ? undefined : current)
        active = isActive(review)
      } catch (error) {
        if (!controller.signal.aborted) setDetailError(errorMessage(error))
      } finally {
        if (!controller.signal.aborted) {
          setLoadingDetail(false)
          if (active) timer = window.setTimeout(() => void refresh(), pollInterval)
        }
      }
    }

    void refresh()
    return () => {
      window.clearTimeout(timer)
      controller.abort()
    }
  }, [route, sourceSha256, selection])

  const refreshOtherReview = useEffectEvent(async (index: number, signal: AbortSignal) => {
    const active = reviews.filter((review) => review.reviewId !== selection?.id && isActive(review))
    if (!active.length) return
    const current = active[index % active.length]
    const updated = await readReview(route, current.reviewId, sourceSha256, signal)
    if (!signal.aborted) setReviews((previous) => mergeReviews(previous, [updated]))
  })

  useEffect(() => {
    if (!hasOtherActive) return
    const controller = new AbortController()
    let index = 0
    let timer = window.setTimeout(() => void poll(), pollInterval)
    async function poll() {
      try {
        await refreshOtherReview(index++, requestSignal(controller))
        if (!controller.signal.aborted) setPollError('')
      } catch {
        if (!controller.signal.aborted) setPollError('暂时无法更新评审状态，稍后自动重试。')
      } finally {
        if (!controller.signal.aborted) timer = window.setTimeout(() => void poll(), pollInterval)
      }
    }
    return () => {
      window.clearTimeout(timer)
      controller.abort()
    }
  }, [hasOtherActive])

  useEffect(() => () => mutation.current?.abort(), [])

  function loadPage(nextCursor?: string) {
    setPageError('')
    setLoadingPage(true)
    setPageQuery({ cursor: nextCursor })
  }

  function showReview(reviewId: string, active = false) {
    if (applyingFinding) return
    setActionError((current) => current?.action === 'retry' ? undefined : current)
    setDetailError('')
    setLoadingDetail(true)
    setSelection({ id: reviewId, active })
  }

  async function submitReview(input: { target: string; waiveAdversarial?: boolean } | { review: Review }) {
    if (mutation.current || !configured || applyingFinding || ('target' in input && dirty)) return
    const retry = 'review' in input ? input.review : undefined
    if (retry && (!canRetry(retry) || loadingDetail || detailError || retryConflict === retry.reviewId)) return
    const action = retry ? 'retry' : 'create'
    const controller = new AbortController()
    mutation.current = controller
    setPending(action)
    setActionError(undefined)
    setSameModelWarn(undefined)
    try {
      let path = route
      let body: { target: string; waiveAdversarial?: boolean } | { requestId: string; expectedRevision: number }
      if ('review' in input) {
        const { reviewId, revision } = input.review
        const previous = retryAttempt.current
        const attempt = previous?.reviewId === reviewId && previous.expectedRevision === revision ? previous : {
          reviewId, expectedRevision: revision,
          requestId: Array.from(crypto.getRandomValues(new Uint8Array(16)), (byte) => byte.toString(16).padStart(2, '0')).join(''),
        }
        retryAttempt.current = attempt
        path = `${reviewPath(route, reviewId)}/retry`
        body = { requestId: attempt.requestId, expectedRevision: attempt.expectedRevision }
      } else body = input
      const review = await request(path, (value): value is Review => isReview(value, sourceSha256, retry?.reviewId), {
        method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body), signal: requestSignal(controller),
      })
      if (controller.signal.aborted) return
      if (retry) retryAttempt.current = undefined
      else setTarget('')
      setReviews((current) => mergeReviews(current, [review]))
      showReview(review.reviewId, isActive(review))
    } catch (error) {
      if (controller.signal.aborted) return
      if (!retry && 'target' in input && error instanceof ProjectApiError && error.status === 409 && error.code === 'SAME_MODEL_ADVERSARIAL_WARNING') {
        setSameModelWarn({
          kind: 'single',
          target: input.target,
          message: error.message,
          generatorModel: String(error.details?.generatorModel ?? ''),
          reviewerModel: String(error.details?.reviewerModel ?? ''),
        })
        return
      }
      let message = errorMessage(error)
      if (retry && error instanceof ProjectApiError && error.status === 409) {
        retryAttempt.current = undefined
        if (error.code !== 'REVIEW_MODEL_CONNECTION_CHANGED') {
          setRetryConflict(retry.reviewId)
          message = '评审状态已更新，请重新查询后再试。'
        }
      }
      setActionError({ action, message })
      if (error instanceof ProjectApiError && error.code === 'MODEL_UNAVAILABLE') setConfigured(false)
    } finally {
      mutation.current = null
      if (!controller.signal.aborted) setPending(undefined)
    }
  }

  function composeTarget(rawTarget: string, prefix: string) {
    const cleaned = rawTarget.trim()
    if (!prefix || cleaned.startsWith('[视角:') || cleaned.startsWith('[Perspective:')) return cleaned
    return `${prefix}${cleaned}`
  }

  function create(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const fullTarget = composeTarget(target, activePerspective.prefix)
    if (!fullTarget || Array.from(fullTarget).length > targetLimit || /\p{Cc}/u.test(fullTarget)) {
      setActionError({ action: 'create', message: '请输入一行投稿目标，含视角前缀最多 200 个字符。' })
      return
    }
    void submitReview({ target: fullTarget })
  }

  async function submitTriPerspectiveBlindReview(waiveAdversarial = false) {
    if (mutation.current || !configured || applyingFinding || dirty) return
    const cleaned = target.trim().replace(/^\[(?:视角|Perspective):[^\]]+\]\s*/u, '')
    if (!cleaned || /\p{Cc}/u.test(cleaned)) {
      setActionError({ action: 'create', message: '请先输入投稿目标，再一键发起三视角独立盲审。' })
      return
    }
    const targets = triPerspectivePrefixes.map((prefix) => `${prefix}${cleaned}`)
    if (targets.some((item) => Array.from(item).length > targetLimit)) {
      setActionError({ action: 'create', message: '投稿目标过长，请缩短至 185 个字符以内再发起三视角盲审。' })
      return
    }
    const controller = new AbortController()
    mutation.current = controller
    setPending('batch')
    setActionError(undefined)
    setSameModelWarn(undefined)
    try {
      const created: Review[] = []
      for (const itemTarget of targets) {
        const review = await request(route, (value): value is Review => isReview(value, sourceSha256), {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ target: itemTarget, ...(waiveAdversarial ? { waiveAdversarial: true } : {}) }),
          signal: requestSignal(controller),
        })
        if (controller.signal.aborted) return
        created.push(review)
      }
      setTarget('')
      setReviews((current) => mergeReviews(current, created))
      if (created.length > 0) showReview(created[0].reviewId, isActive(created[0]))
    } catch (error) {
      if (controller.signal.aborted) return
      if (!waiveAdversarial && error instanceof ProjectApiError && error.status === 409 && error.code === 'SAME_MODEL_ADVERSARIAL_WARNING') {
        setSameModelWarn({
          kind: 'batch',
          target: cleaned,
          message: error.message,
          generatorModel: String(error.details?.generatorModel ?? ''),
          reviewerModel: String(error.details?.reviewerModel ?? ''),
        })
        return
      }
      setActionError({ action: 'create', message: errorMessage(error) })
      if (error instanceof ProjectApiError && error.code === 'MODEL_UNAVAILABLE') setConfigured(false)
    } finally {
      mutation.current = null
      if (!controller.signal.aborted) setPending(undefined)
    }
  }

  const completedWithMajor = reviews
    .filter((review) => review.status === 'SUCCEEDED' && (review.findings?.some((f) => f.severity === 'major') ?? false))
    .map((review) => ({
      review,
      majors: (review.findings ?? []).filter((f) => f.severity === 'major'),
    }))

  return <section className="workspace-history" aria-labelledby={`${id}-heading`}>
    <strong id={`${id}-heading`}>投稿模拟评审（支持多视角隔离盲审）</strong>
    <form className="field" onSubmit={create}>
      <div className="workspace-perspective-bar" role="group" aria-label="选择审稿视角">
        {reviewPerspectives.map((item) => (
          <button
            key={item.id}
            type="button"
            className="workspace-perspective-pill"
            aria-pressed={perspectiveId === item.id}
            disabled={!!pending}
            onClick={() => setPerspectiveId(item.id)}
          >
            {item.label}
          </button>
        ))}
      </div>
      <p className="workspace-note">{activePerspective.hint}</p>
      <label htmlFor={`${id}-target`}>投稿目标</label>
      <div className="workspace-create-row">
        <input id={`${id}-target`} type="text" value={target} required maxLength={targetLimit * 2}
          placeholder="例如 IEEE TNNLS / 计算机学报 / 学位盲审"
          readOnly={!!pending} aria-describedby={`${id}-disclosure`} onChange={(event) => {
            setTarget(event.target.value)
            if (actionError?.action === 'create') setActionError(undefined)
          }} />
        <button className="button outline" type="submit" disabled={dirty || !configured || !!pending || applyingFinding || !target.trim()}>
          {pending === 'create' ? '正在提交…' : perspectiveId === 'general' ? '提交模拟评审' : `提交「${activePerspective.label}」`}
        </button>
        <button
          className="button outline"
          type="button"
          disabled={dirty || !configured || !!pending || applyingFinding || !target.trim()}
          title="在同一固定版本上分别以独立上下文发起方法与统计、文献与贡献、逻辑与叙事三份盲审"
          onClick={() => void submitTriPerspectiveBlindReview()}
        >
          {pending === 'batch' ? '正在批量入队…' : '一键三视角盲审'}
        </button>
      </div>
      <p className="workspace-note" id={`${id}-disclosure`}>提交或重试会将此版已保存的稿件和投稿目标发送给模型；不同视角彼此隔离上下文，避免相互污染。</p>
      {dirty && <p className="workspace-note">请先保存稿件修改，再提交评审。</p>}
      {configured === false && <p className="workspace-note">配置模型后可提交评审。</p>}
      {actionError?.action === 'create' && <p className="form-error" role="alert">{actionError.message}</p>}
      {sameModelWarn && (
        <div className="same-model-warning-box" role="alertdialog" aria-label="同模型盲审醒目告警">
          <div className="same-model-warning-header">⚠ 同模型盲审偏差警告（SAME_MODEL_ADVERSARIAL_WARNING）</div>
          <p style={{ margin: 0, fontSize: '0.82rem' }}>{sameModelWarn.message}</p>
          <div className="same-model-warning-models">
            <span>稿件生成模型：<code>{sameModelWarn.generatorModel || '未知'}</code></span>
            <span>当前盲审模型：<code>{sameModelWarn.reviewerModel || '未知'}</code></span>
          </div>
          <p className="workspace-note" style={{ margin: 0 }}>
            强烈建议前往右上角「模型连接 → CC-Switch 角色路由」为 <code>blind_review</code> 绑定异构模型。若您确认继续，本次审稿报告及审计日志将永久标注 <code>same_model_waived</code>。
          </p>
          <div className="same-model-warning-actions">
            <button
              type="button"
              className="button primary ccswitch-mini-btn"
              disabled={!!pending}
              onClick={() => {
                if (sameModelWarn.kind === 'batch') {
                  void submitTriPerspectiveBlindReview(true)
                } else {
                  void submitReview({ target: sameModelWarn.target, waiveAdversarial: true })
                }
              }}
            >
              知晓风险，临时放行（标记 same_model_waived）
            </button>
            <button
              type="button"
              className="button outline ccswitch-mini-btn"
              onClick={() => setSameModelWarn(undefined)}
            >
              取消，我去切换异构模型
            </button>
          </div>
        </div>
      )}
    </form>
    {completedWithMajor.length >= 2 && (
      <div className="workspace-cross-review" aria-label="多视角 Major 问题汇总">
        <p className="workspace-note">
          <strong>同版本多视角主要问题汇总</strong>（已加载 {completedWithMajor.length} 份含 major 意见的评审，建议优先由研究者人工拍板取舍）：
        </p>
        <ul className="workspace-diagnostic-list" role="list">
          {completedWithMajor.flatMap(({ review, majors }) =>
            majors.slice(0, 3).map((finding) => (
              <li key={`${review.reviewId}-${finding.number}`} data-severity="error">
                <button
                  type="button"
                  className="button outline workspace-line-jump"
                  onClick={() => showReview(review.reviewId, false)}
                >
                  第 {finding.line} 行
                </button>
                <span className="workspace-diag-rule">{review.target}</span>
                <span>{finding.finding}</span>
              </li>
            )),
          )}
        </ul>
      </div>
    )}
    {reviews.length > 0 && <ul className="workspace-list" role="list" aria-label="此版本的评审记录">
      {reviews.map((review) => <li key={review.reviewId}>
        <button className="workspace-row" type="button" aria-pressed={selection?.id === review.reviewId}
          aria-controls={`${id}-detail`} disabled={!!pending || applyingFinding}
          onClick={() => showReview(review.reviewId, isActive(review))}>
          <bdi>{review.target}</bdi>
          <span className="workspace-note">{statusLabels[review.status]} · <time dateTime={review.createdAt}>{reviewDate.format(new Date(review.createdAt))}</time></span>
        </button>
      </li>)}
    </ul>}
    {loadingPage && <p className="workspace-note" role="status">正在加载评审记录…</p>}
    {pageError && <p className="form-error" role="alert">{pageError}</p>}
    {hasOtherActive && pollError && <p className="workspace-note" role="status">{pollError}</p>}
    {!loadingPage && !pageError && !reviews.length && <p className="workspace-note">此版本暂无评审记录。</p>}
    {!loadingPage && (pageError || cursor) && <div className="workspace-actions">
      <button className="button outline" type="button" onClick={() => loadPage(pageError ? pageQuery.cursor : cursor)}>
        {pageError ? '重新加载评审记录' : '加载更多评审'}
      </button>
    </div>}
    <div id={`${id}-detail`} hidden={!selection}>
      {selection && <div className="workspace-preview">
        {selected && <p className="workspace-note" role="status"><bdi>{selected.target}</bdi> · {statusLabels[selected.status]}</p>}
        {selected?.model && <p className="workspace-note">
          审稿模型 <bdi>{selected.model}</bdi> · 推理档 <bdi>{selected.reasoningEffort || '默认'}</bdi>
        </p>}
        {selected?.message && <p className="workspace-note" dir="auto">{selected.message}</p>}
        {loadingDetail && <p className="workspace-note" role="status">正在查询评审…</p>}
        {detailError && <p className="form-error" role="alert">{detailError}</p>}
        {actionError?.action === 'retry' && <p className="form-error" role="alert">{actionError.message}</p>}
        {selected?.report && <pre className="workspace-text" dir="auto" tabIndex={0} aria-label="评审报告 Markdown 原文">{selected.report}</pre>}
        {(detailError || retryConflict === selection.id || (selected && (canRetry(selected) || selected.status === 'SUCCEEDED'))) && (
          <div className="workspace-actions">
            {(detailError || retryConflict === selection.id) && <button className="button outline" type="button"
              disabled={!!pending || applyingFinding || loadingDetail}
              onClick={() => showReview(selection.id, selected ? isActive(selected) : false)}>重新查询评审</button>}
            {selected && canRetry(selected) && <button className="button outline" type="button" onClick={() => void submitReview({ review: selected })}
              disabled={!configured || !!pending || applyingFinding || loadingDetail || !!detailError || retryConflict === selected.reviewId}>
              {pending === 'retry' ? '正在重试…' : '重试评审'}
            </button>}
            {selected?.status === 'SUCCEEDED' && <a className="button outline" download
              href={`${reviewPath(route, selected.reviewId)}/download`}>下载评审报告</a>}
          </div>
        )}
        {selected && !!selected.findings?.length && <ReviewFindings key={selected.reviewId}
          projectId={projectId} reviewId={selected.reviewId} route={reviewPath(route, selected.reviewId)}
          findings={selected.findings} revisionActions={findingActions} applying={applyingFinding} modelConfigured={configured}
          initialNumber={initialFinding?.reviewId === selected.reviewId ? initialFinding.number : undefined} />}
        {selected?.report && selected.findings === undefined && <p className="workspace-note">
          此报告未保存结构化意见。可在编辑器手工选中要修改的文字。
        </p>}
      </div>}
    </div>
  </section>
}
