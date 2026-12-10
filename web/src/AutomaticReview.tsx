import { useEffect, useEffectEvent, useId, useRef, useState } from 'react'
import type { FormEvent } from 'react'
import { errorMessage, ProjectApiError, request } from './projects'
import { downloadDocxTrackChangesDiff } from './executorApi'
import { isReviewFinding } from './ReviewFindingEdit'
import type { ReviewFinding } from './ReviewFindingEdit'

const statusLabels = {
  QUEUED: '排队中', RUNNING: '审稿中', CANCELLING: '正在取消', CANCELLED: '已取消',
  SUCCEEDED: '已完成', FAILED: '审稿失败', INTERRUPTED: '已中断',
} as const
const stopLabels = {
  TARGET_MET: '达到目标分数', MAX_ROUNDS: '达到轮次上限', NO_PROGRESS: '没有可继续的修改',
} as const
const reviewDate = new Intl.DateTimeFormat('zh-CN', { dateStyle: 'medium', timeStyle: 'short' })
const encoder = new TextEncoder()
const pollInterval = 2_000

const criteriaPerspectivePresets: ReadonlyArray<{ id: string; label: string; prompt: string }> = [
  {
    id: 'method',
    label: '方法与统计视角',
    prompt: '请以方法与统计审稿人视角严格核查：1) 对照与基线设置是否公平；2) 样本量、统计检验前提与不确定性是否披露；3) 是否存在数据泄露或正文数值与图表不一致；4) 不要为追求文字平滑而削弱可检验主张。',
  },
  {
    id: 'literature',
    label: '文献与贡献视角',
    prompt: '请以文献与贡献审稿人视角严格核查：1) 是否遗漏关键研究流派或最新基线；2) 核心创新边界是否超出当前证据范围；3) 引文是否准确支撑所在句子；4) 保留有锋芒的学术定位，避免改写为平庸套话。',
  },
  {
    id: 'redteam',
    label: '红队证伪视角',
    prompt: '请以红队证伪审稿人视角审查：主动寻找最可能导致拒稿的 3 个替代解释、反例或边界外推漏洞，并对每个主要问题给出最小可复验补救建议。',
  },
]

interface ReviewOptions {
  target: string
  maxRounds: number
  targetScore: number
  criteria?: string
  waiveAdversarial?: boolean
}

interface ReviewRound {
  number: number
  score: number
  summary: string
  versionId: string
  sha256: string
  path: string
  findings: ReviewFinding[]
}

interface AutoReview extends ReviewOptions {
  reviewId: string
  status: keyof typeof statusLabels
  revision: number
  sourceSha256: string
  createdAt: string
  model?: string
  reasoningEffort?: string
  message?: string
  stopReason?: keyof typeof stopLabels
  report?: string
  rounds?: ReviewRound[]
}

interface ReviewDefaults {
  maxRounds: number
  targetScore: number
  reviewPrompt: string
}

type ReviewPage = { items: AutoReview[]; nextCursor?: string; modelConfigured: boolean; defaults?: ReviewDefaults }
type Selection = { id: string }
type Action = 'create' | 'retry'
type Attempt = { key: string; requestId: string }

function isPathId(value: unknown): value is string {
  return typeof value === 'string' && value.length > 0 && value !== '.' && value !== '..'
}

function integerInRange(value: unknown, minimum: number, maximum: number): value is number {
  return typeof value === 'number' && Number.isInteger(value) && value >= minimum && value <= maximum
}

function isRound(value: unknown, index: number): value is ReviewRound {
  const round = value as Partial<ReviewRound> | null
  return !!round && round.number === index + 1 && typeof round.score === 'number' && round.score >= 1 && round.score <= 10
    && typeof round.summary === 'string' && isPathId(round.versionId) && typeof round.path === 'string'
    && typeof round.sha256 === 'string' && /^[a-f\d]{64}$/i.test(round.sha256)
    && Array.isArray(round.findings) && round.findings.every(isReviewFinding)
}

function isReviewDefaults(value: unknown): value is ReviewDefaults {
  const defaults = value as Partial<ReviewDefaults> | null
  return !!defaults && integerInRange(defaults.maxRounds, 1, 10) && integerInRange(defaults.targetScore, 5, 10)
    && typeof defaults.reviewPrompt === 'string'
}

function isReview(value: unknown, sha256: string, reviewId?: string): value is AutoReview {
  const review = value as Partial<AutoReview> | null
  return !!review && isPathId(review.reviewId) && (!reviewId || review.reviewId === reviewId) && review.sourceSha256 === sha256
    && typeof review.target === 'string' && integerInRange(review.maxRounds, 1, 10) && integerInRange(review.targetScore, 5, 10)
    && typeof review.status === 'string' && Object.hasOwn(statusLabels, review.status)
    && integerInRange(review.revision, 1, Number.MAX_SAFE_INTEGER)
    && typeof review.createdAt === 'string' && Number.isFinite(Date.parse(review.createdAt))
    && [review.criteria, review.message, review.report, review.model, review.reasoningEffort]
      .every((text) => text === undefined || typeof text === 'string')
    && (review.stopReason === undefined || (typeof review.stopReason === 'string' && Object.hasOwn(stopLabels, review.stopReason)))
    && (review.rounds === undefined || (Array.isArray(review.rounds) && review.rounds.length <= review.maxRounds
      && review.rounds.every(isRound)))
}

function requestSignal(controller: AbortController) {
  return AbortSignal.any([controller.signal, AbortSignal.timeout(10_000)])
}

function isActive(review: AutoReview) {
  return review.status === 'QUEUED' || review.status === 'RUNNING' || review.status === 'CANCELLING'
}

function canRetry(review: AutoReview) {
  return review.status === 'FAILED' || review.status === 'INTERRUPTED' || review.status === 'CANCELLED'
}

function reviewPath(route: string, reviewId: string) {
  return `${route}/${encodeURIComponent(reviewId)}`
}

async function readReview(route: string, reviewId: string, sourceSha256: string, signal: AbortSignal) {
  const review = await request(reviewPath(route, reviewId), (value): value is AutoReview =>
    isReview(value, sourceSha256, reviewId), { cache: 'no-store', signal })
  return { ...review, rounds: review.rounds ?? [] }
}

function mergeReviews(current: AutoReview[], incoming: AutoReview[]) {
  const byId = new Map(current.map((review) => [review.reviewId, review]))
  for (const review of incoming) {
    const previous = byId.get(review.reviewId)
    if (!previous || previous.revision <= review.revision) {
      // List entries omit round detail and the report, including at the same revision.
      byId.set(review.reviewId, { ...review, rounds: review.rounds ?? previous?.rounds, report: review.report ?? previous?.report })
    }
  }
  return [...byId.values()].sort((a, b) => Date.parse(b.createdAt) - Date.parse(a.createdAt))
}

function ReviewForm({ id, dirty, configured, defaults, pending, error, onCreate }: {
  id: string
  dirty: boolean
  configured?: boolean
  defaults?: ReviewDefaults
  pending?: Action
  error?: string
  onCreate: (options: ReviewOptions) => Promise<boolean>
}) {
  const [target, setTarget] = useState('')
  const [maxRounds, setMaxRounds] = useState(() => String(defaults?.maxRounds ?? 4))
  const [targetScore, setTargetScore] = useState(() => String(defaults?.targetScore ?? 6))
  const [criteria, setCriteria] = useState(() => defaults?.reviewPrompt ?? '')
  const touched = useRef({ rounds: false, score: false, criteria: false })

  useEffect(() => {
    if (!defaults) return
    if (!touched.current.rounds) setMaxRounds(String(defaults.maxRounds))
    if (!touched.current.score) setTargetScore(String(defaults.targetScore))
    if (!touched.current.criteria) setCriteria(defaults.reviewPrompt)
  }, [defaults])

  const invalidTarget = Array.from(target.trim()).length > 200 || /[\p{Cc}\p{Zl}\p{Zp}]/u.test(target.trim())
  const invalidOptions = !integerInRange(Number(maxRounds), 1, 10) || !integerInRange(Number(targetScore), 5, 10)
  const invalidCriteria = encoder.encode(criteria.trim()).length > 16384 || criteria.includes('\0')
  const blocked = dirty || configured !== true || !!pending || !target.trim() || invalidTarget || invalidOptions || invalidCriteria

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (blocked) return
    if (await onCreate({ target: target.trim(), maxRounds: Number(maxRounds), targetScore: Number(targetScore),
      criteria: criteria.trim() || undefined })) setTarget('')
  }

  return <form className="workspace-preview" onSubmit={(event) => void submit(event)} aria-busy={pending === 'create'}>
    <div className="field">
      <label htmlFor={`${id}-target`}>投稿目标</label>
      <input id={`${id}-target`} type="text" value={target} required maxLength={400} readOnly={!!pending}
        aria-invalid={invalidTarget || undefined} onChange={(event) => setTarget(event.currentTarget.value)} />
      {invalidTarget && <p className="form-error" role="alert">请输入一行投稿目标，最多 200 个字符。</p>}
    </div>
    <div className="workspace-actions">
      <div className="field">
        <label htmlFor={`${id}-rounds`}>最多审稿轮次</label>
        <input id={`${id}-rounds`} type="number" min={1} max={10} value={maxRounds} required readOnly={!!pending}
          aria-invalid={!integerInRange(Number(maxRounds), 1, 10) || undefined}
          onChange={(event) => {
            touched.current.rounds = true
            setMaxRounds(event.currentTarget.value)
          }} />
      </div>
      <div className="field">
        <label htmlFor={`${id}-score`}>目标分数（最高 10 分）</label>
        <input id={`${id}-score`} type="number" min={5} max={10} value={targetScore} required readOnly={!!pending}
          aria-invalid={!integerInRange(Number(targetScore), 5, 10) || undefined}
          onChange={(event) => {
            touched.current.score = true
            setTargetScore(event.currentTarget.value)
          }} />
      </div>
    </div>
    {invalidOptions && <p className="form-error" role="alert">轮次须为 1 至 10 的整数，目标分数须为 5 至 10 的整数。</p>}
    <div className="field">
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: '0.5rem', flexWrap: 'wrap' }}>
        <label htmlFor={`${id}-criteria`}>审稿提示词 / 评审标准</label>
        {defaults?.reviewPrompt && criteria !== defaults.reviewPrompt && (
          <button type="button" className="button outline" style={{ padding: '0.2rem 0.6rem', fontSize: '0.75rem' }}
            disabled={!!pending} onClick={() => {
              touched.current.criteria = false
              setCriteria(defaults.reviewPrompt)
            }}>恢复默认提示词</button>
        )}
      </div>
      <div className="workspace-perspective-bar" role="group" aria-label="快速套用视角评审标准">
        {criteriaPerspectivePresets.map((preset) => (
          <button
            key={preset.id}
            type="button"
            className="workspace-perspective-pill"
            disabled={!!pending}
            onClick={() => {
              touched.current.criteria = true
              setCriteria(preset.prompt)
            }}
          >
            套用：{preset.label}
          </button>
        ))}
      </div>
      <textarea id={`${id}-criteria`} className="workspace-text" rows={5} dir="auto" value={criteria} readOnly={!!pending}
        aria-invalid={invalidCriteria || undefined} aria-describedby={`${id}-criteria-hint`}
        onChange={(event) => {
          touched.current.criteria = true
          setCriteria(event.currentTarget.value)
        }} />
      <p id={`${id}-criteria-hint`} className={invalidCriteria ? 'form-error' : 'workspace-note'}>
        {invalidCriteria ? '审稿提示词须在 16 KiB 以内且不含空字符。' : '已自动载入项目默认审稿提示词，可自由修改（最多 16 KiB）；建议关注 major 证据硬伤而非单纯刷高分数。'}
      </p>
    </div>
    <p className="workspace-note" id={`${id}-authorization`}>
      开始后，模型会读取此版已保存的稿件和评审标准。授权仅限自动修改审稿副本，原稿会保留。
      达到目标分数、轮次上限或没有可继续的修改时结束。
    </p>
    {dirty && <p className="workspace-note">请先保存稿件修改，再提交多轮审稿。</p>}
    {configured === false && <p className="workspace-note">配置模型后可提交多轮审稿。</p>}
    {error && <p className="form-error" role="alert">{error}</p>}
    <div className="workspace-actions">
      <button className="button outline" type="submit" disabled={blocked} aria-describedby={`${id}-authorization`}>
        {pending === 'create' ? '正在提交…' : '授权并开始多轮审稿'}
      </button>
    </div>
  </form>
}

function ReviewRoundDetails({ round, route, projectId, sourceVersionId, reviewId }: {
  round: ReviewRound
  route: string
  projectId: string
  sourceVersionId: string
  reviewId: string
}) {
  const [diffBusy, setDiffBusy] = useState(false)
  const [diffError, setDiffError] = useState('')

  async function exportDiffDocx() {
    if (diffBusy) return
    setDiffBusy(true)
    setDiffError('')
    try {
      await downloadDocxTrackChangesDiff(projectId, {
        beforeVersionId: sourceVersionId,
        afterVersionId: round.versionId,
        reviewId,
      })
    } catch (cause) {
      setDiffError(errorMessage(cause))
    } finally {
      setDiffBusy(false)
    }
  }

  return <li className="workspace-preview">
    <strong>第 {round.number} 轮 · {round.score} / 10</strong>
    <p className="turn-content" dir="auto">{round.summary}</p>
    <p className="workspace-note turn-content">稿件 <bdi>{round.path}</bdi> · 版本 <code>{round.versionId}</code>
      {' · SHA-256 '}<code title={round.sha256}>{round.sha256.slice(0, 12)}</code>
    </p>
    <div className="workspace-actions">
      <a className="button outline" download href={`${route}/rounds/${round.number}/manuscript`}>下载第 {round.number} 轮审稿稿件</a>
      {round.versionId !== sourceVersionId && (
        <button type="button" className="button outline" disabled={diffBusy} onClick={() => void exportDiffDocx()}>
          {diffBusy ? '正在生成留痕 Word…' : '导出修订留痕 Word (.docx)'}
        </button>
      )}
    </div>
    {diffError && <p className="form-error" role="alert">{diffError}</p>}
    {round.findings.length ? <details>
      <summary>审稿发现（{round.findings.length} 条）</summary>
      <ul className="workspace-history">
        {round.findings.map((finding) => <li key={finding.number} className="workspace-preview">
          <strong>意见 {finding.number} · 第 {finding.line} 行 · {finding.severity === 'major' ? '主要问题' : '次要问题'}</strong>
          <blockquote className="turn-content workspace-note" dir="auto">{finding.quote}</blockquote>
          <p className="turn-content" dir="auto">{finding.finding}</p>
          <p className="turn-content">修改建议 <bdi>{finding.suggestion}</bdi></p>
        </li>)}
      </ul>
    </details> : <p className="workspace-note">本轮未列出具体修改事项。</p>}
  </li>
}

export function AutomaticReview({ projectId, versionId, sourceSha256, dirty }: {
  projectId: string
  versionId: string
  sourceSha256: string
  dirty: boolean
}) {
  const id = useId()
  const route = `/api/v1/projects/${encodeURIComponent(projectId)}/files/versions/${encodeURIComponent(versionId)}/automatic-reviews`
  const [reviews, setReviews] = useState<AutoReview[]>([])
  const [cursor, setCursor] = useState<string>()
  const [configured, setConfigured] = useState<boolean>()
  const [defaults, setDefaults] = useState<ReviewDefaults>()
  const [query, setQuery] = useState<{ cursor?: string }>({})
  const [loadingPage, setLoadingPage] = useState(true)
  const [pageError, setPageError] = useState('')
  const [selection, setSelection] = useState<Selection>()
  const [loadingDetail, setLoadingDetail] = useState(false)
  const [detailFailure, setDetailFailure] = useState<{ reviewId: string; message: string }>()
  const [pollError, setPollError] = useState(false)
  const [pending, setPending] = useState<Action>()
  const [actionError, setActionError] = useState<{ action: Action; message: string }>()
  const [waiverDraft, setWaiverDraft] = useState<{ options: ReviewOptions; message: string }>()
  const mutation = useRef<AbortController | null>(null)
  const attempts = useRef<Partial<Record<Action, Attempt>>>({})
  const selected = reviews.find((review) => review.reviewId === selection?.id)
  const detailError = detailFailure?.reviewId === selected?.reviewId ? detailFailure?.message : undefined
  const detailLoading = loadingDetail || (!!selected && selected.rounds === undefined && !detailError)
  const hasActive = reviews.some(isActive)

  useEffect(() => {
    const controller = new AbortController()
    const suffix = query.cursor ? `?${new URLSearchParams({ cursor: query.cursor })}` : ''
    void request(route + suffix, (value): value is ReviewPage => {
      const page = value as Partial<ReviewPage> | null
      return !!page && typeof page.modelConfigured === 'boolean'
        && (page.nextCursor === undefined || typeof page.nextCursor === 'string')
        && (page.defaults === undefined || isReviewDefaults(page.defaults))
        && Array.isArray(page.items) && page.items.every((review) => isReview(review, sourceSha256))
    }, { cache: 'no-store', signal: requestSignal(controller) }).then((page) => {
      if (controller.signal.aborted) return
      setReviews((current) => mergeReviews(current, page.items))
      setCursor(page.nextCursor)
      setConfigured(page.modelConfigured)
      if (page.defaults) setDefaults(page.defaults)
      if (!query.cursor) {
        const first = page.items.find(isActive) ?? page.items[0]
        // Refresh the selected detail after the list, which only contains summaries.
        setSelection((current) => current ? { id: current.id } : first && { id: first.reviewId })
      }
    }).catch((error: unknown) => {
      if (!controller.signal.aborted) setPageError(errorMessage(error))
    }).finally(() => {
      if (!controller.signal.aborted) setLoadingPage(false)
    })
    return () => controller.abort()
  }, [route, sourceSha256, query])

  useEffect(() => {
    if (!selection) return
    const controller = new AbortController()
    const reviewId = selection.id
    setLoadingDetail(true)
    void readReview(route, reviewId, sourceSha256, requestSignal(controller)).then((review) => {
      if (controller.signal.aborted) return
      setReviews((current) => mergeReviews(current, [review]))
      setDetailFailure(undefined)
    }).catch((error: unknown) => {
      if (!controller.signal.aborted) setDetailFailure({ reviewId, message: errorMessage(error) })
    }).finally(() => {
      if (!controller.signal.aborted) setLoadingDetail(false)
    })
    return () => controller.abort()
  }, [route, sourceSha256, selection])

  const pollReview = useEffectEvent(async (index: number, signal: AbortSignal) => {
    const active = reviews.filter((review) => isActive(review) && (!detailLoading || review.reviewId !== selection?.id))
    if (!active.length) return
    const { reviewId } = active[index % active.length]
    const review = await readReview(route, reviewId, sourceSha256, signal)
    if (signal.aborted) return
    setReviews((current) => mergeReviews(current, [review]))
    setDetailFailure((current) => current?.reviewId === reviewId ? undefined : current)
  })

  useEffect(() => {
    if (!hasActive) return
    const controller = new AbortController()
    let index = 0
    let timer = window.setTimeout(() => void poll(), pollInterval)
    async function poll() {
      try {
        await pollReview(index++, requestSignal(controller))
        if (!controller.signal.aborted) setPollError(false)
      } catch {
        if (!controller.signal.aborted) setPollError(true)
      } finally {
        if (!controller.signal.aborted) timer = window.setTimeout(() => void poll(), pollInterval)
      }
    }
    return () => {
      window.clearTimeout(timer)
      controller.abort()
    }
  }, [route, sourceSha256, hasActive])

  useEffect(() => () => mutation.current?.abort(), [])

  function loadPage(nextCursor?: string) {
    setPageError('')
    setLoadingPage(true)
    setQuery({ cursor: nextCursor })
  }

  function selectReview(review: AutoReview) {
    setDetailFailure(undefined)
    setLoadingDetail(true)
    setSelection({ id: review.reviewId })
  }

  async function submit(input: ReviewOptions | AutoReview) {
    if (dirty || configured !== true || mutation.current) return false
    const retry = 'reviewId' in input ? input : undefined
    if (retry && (!canRetry(retry) || detailLoading || detailError)) return false
    const action: Action = retry ? 'retry' : 'create'
    const path = retry ? `${reviewPath(route, retry.reviewId)}/retry` : route
    const payload = retry ? { expectedRevision: retry.revision } : input
    const key = JSON.stringify([path, payload])
    const previous = attempts.current[action]
    const requestId = previous?.key === key ? previous.requestId
      : Array.from(crypto.getRandomValues(new Uint8Array(16)), (byte) => byte.toString(16).padStart(2, '0')).join('')
    attempts.current[action] = { key, requestId }
    const controller = new AbortController()
    mutation.current = controller
    setPending(action)
    setActionError(undefined)
    setWaiverDraft(undefined)
    try {
      const review = await request(path, (value): value is AutoReview => isReview(value, sourceSha256, retry?.reviewId), {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ ...payload, requestId }), signal: requestSignal(controller),
      })
      if (controller.signal.aborted) return false
      delete attempts.current[action]
      setReviews((current) => mergeReviews(current, [review]))
      selectReview(review)
      return true
    } catch (error) {
      if (controller.signal.aborted) return false
      if (!retry && !('reviewId' in input) && error instanceof ProjectApiError && error.code === 'SAME_MODEL_REVIEW_WARNING') {
        delete attempts.current[action]
        setWaiverDraft({ options: input, message: error.message })
        return false
      }
      if (error instanceof ProjectApiError && error.status === 409) {
        delete attempts.current[action]
        if (retry && error.code !== 'REVIEW_MODEL_CONNECTION_CHANGED') selectReview(retry)
      }
      setActionError({ action, message: errorMessage(error) })
      if (error instanceof ProjectApiError && error.code === 'MODEL_UNAVAILABLE') setConfigured(false)
      return false
    } finally {
      mutation.current = null
      if (!controller.signal.aborted) setPending(undefined)
    }
  }

  return <section className="workspace-history" aria-labelledby={`${id}-heading`}>
    <strong id={`${id}-heading`}>多轮审稿</strong>
    <ReviewForm id={id} dirty={dirty} configured={configured} defaults={defaults} pending={pending}
      error={actionError?.action === 'create' ? actionError.message : undefined} onCreate={submit} />
    {waiverDraft && (
      <div className="workspace-cross-review" role="alert">
        <p className="workspace-note">
          <strong>同模型盲审预警：</strong>{waiverDraft.message}
        </p>
        <div className="workspace-actions">
          <button
            type="button"
            className="button outline"
            disabled={!!pending}
            onClick={() => void submit({ ...waiverDraft.options, waiveAdversarial: true })}
          >
            确认临时放行本次同模型多轮审稿（记录 same_model_waived）
          </button>
          <button type="button" className="button outline" onClick={() => setWaiverDraft(undefined)}>取消</button>
        </div>
      </div>
    )}
    {reviews.length > 0 && <ul className="workspace-list" role="list" aria-label="此版本的多轮审稿记录">
      {reviews.map((review) => <li key={review.reviewId}>
        <button className="workspace-row" type="button" aria-pressed={selection?.id === review.reviewId} aria-controls={`${id}-detail`}
          disabled={!!pending} onClick={() => {
            if (actionError?.action === 'retry') setActionError(undefined)
            selectReview(review)
          }}>
          <bdi>{review.target}</bdi>
          <span className="workspace-note">{statusLabels[review.status]} · <time dateTime={review.createdAt}>
            {reviewDate.format(new Date(review.createdAt))}
          </time></span>
        </button>
      </li>)}
    </ul>}
    {loadingPage && <p className="workspace-note" role="status">正在读取多轮审稿记录…</p>}
    {pageError && <p className="form-error" role="alert">{pageError}</p>}
    {hasActive && pollError && <p className="workspace-note" role="status">暂时无法更新审稿状态，稍后自动重试。</p>}
    {!loadingPage && !pageError && !reviews.length && <p className="workspace-note">此版本暂无多轮审稿记录。</p>}
    {!loadingPage && <div className="workspace-actions">
      <button className="button outline" type="button" onClick={() => loadPage()}>刷新审稿记录</button>
      {cursor && <button className="button outline" type="button" onClick={() => loadPage(cursor)}>加载更多审稿记录</button>}
    </div>}
    <div id={`${id}-detail`} className="workspace-preview" hidden={!selected}>
      {selected && <>
        <p className="workspace-note" role="status"><bdi>{selected.target}</bdi> · {statusLabels[selected.status]}
          {selected.rounds && <> · 已审 {selected.rounds.length} / {selected.maxRounds} 轮</>}
          {' · 目标 '}{selected.targetScore} / 10
        </p>
        {selected.model && <p className="workspace-note">
          审稿模型 <bdi>{selected.model}</bdi> · 推理档 <bdi>{selected.reasoningEffort || '默认'}</bdi>
        </p>}
        {selected.criteria && <p className="workspace-note turn-content">补充评审标准 <bdi>{selected.criteria}</bdi></p>}
        {selected.message && <p className="workspace-note" dir="auto">{selected.message}</p>}
        {selected.stopReason && <p className="workspace-note">结束原因 · {stopLabels[selected.stopReason]}</p>}
        {detailLoading && <p className="workspace-note" role="status">正在查询多轮审稿…</p>}
        {detailError && <p className="form-error" role="alert">{detailError}</p>}
        {actionError?.action === 'retry' && <p className="form-error" role="alert">{actionError.message}</p>}
        {canRetry(selected) && <p className="workspace-note">重试会从已保存的进度继续，已完成的轮次会保留。</p>}
        {(detailError || canRetry(selected) || selected.status === 'SUCCEEDED') && <div className="workspace-actions">
          {detailError && <button className="button outline" type="button" disabled={detailLoading || !!pending}
            onClick={() => selectReview(selected)}>重新查询多轮审稿</button>}
          {canRetry(selected) && <button className="button outline" type="button" onClick={() => void submit(selected)}
            disabled={dirty || configured !== true || !!pending || detailLoading || !!detailError}>
            {pending === 'retry' ? '正在重试…' : '重试多轮审稿'}
          </button>}
          {selected.status === 'SUCCEEDED' && <a className="button outline" download
            href={`${reviewPath(route, selected.reviewId)}/download`}>下载多轮审稿报告</a>}
        </div>}
        {!!selected.rounds?.length && <ol className="workspace-history" aria-label="已完成审稿轮次">
          {selected.rounds.map((round) => <ReviewRoundDetails key={round.number} round={round}
            route={reviewPath(route, selected.reviewId)} projectId={projectId} sourceVersionId={versionId} reviewId={selected.reviewId} />)}
        </ol>}
        {selected.report && <details>
          <summary>查看多轮审稿报告</summary>
          <pre className="workspace-text" dir="auto" tabIndex={0} aria-label="多轮审稿报告 Markdown 原文">{selected.report}</pre>
        </details>}
      </>}
    </div>
  </section>
}
