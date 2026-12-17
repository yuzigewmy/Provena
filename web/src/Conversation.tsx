import { lazy, Suspense, useEffect, useEffectEvent, useRef, useState } from 'react'
import type { FormEvent } from 'react'
import { t, useLocale } from './i18n'
import { formatPrerequisites, getExecutorStatus } from './executorApi'
import type { ExecutorRole, RoleReadiness } from './executorApi'
import './markdown-preview.css'

const MarkdownAnswer = lazy(() => import('./MarkdownPreviewContent'))

const STARTER_PROMPTS = [
  '请帮我把当前课题拆解为 3 个可验证的核心研究问题与创新边界',
  '帮我设计一份带零模型对照与消融实验的最小可行实验方案',
  '帮我基于现有想法起草一份结构清晰的论文大纲与章表规划',
] as const
import { ConversationTasks } from './ConversationTasks'
import { ConversationWorkflowProposal } from './ConversationWorkflowProposal'
import { materialDownloadPath } from './materials'
import { errorMessage, isTurnMode, ProjectApiError, turnModeHelp, turnModeLabels } from './projects'
import type { TurnMode } from './projects'
import type { TaskPanelSync } from './TaskPanel'
import { conversationTurnAnchor, taskArtifactPath } from './tasks'
import {
  isConversationModelId, isManuscriptSelectionInput, isManuscriptSelectionInputs, isPdfQuotes, isProposedTaskId,
  isWordQuotes, isWorkflowProposal, listTurns, manuscriptSelectionInput, manuscriptSelectionsOf, matchesTurnModel,
  matchesTurnPdfQuotes, matchesTurnWordQuotes, sameManuscriptSelections, sendTurn, stopTurn, turnReferenceLimit, turnsPath,
} from './turns'
import type {
  ConversationModelId, ConversationModelOption, ManuscriptSelection, ManuscriptSelectionInput, PdfQuote, Turn, TurnContextScope, TurnEvent,
  TurnInput, TurnReference, WordQuote, WorkflowProposal,
} from './turns'

type StopState = { turnId: string; kind: 'pending' } | { turnId: string; kind: 'error'; message: string }
const modelRunBudgetExceededMessage = '项目模型运行次数已达技术上限，请在「项目管理」调高上限后继续原步骤/对话。'

function latestTurn(current: Turn | undefined, snapshot: Turn) {
  // On a tie, the full snapshot can supply text missing from the local event stream.
  const latest = current && current.afterSeq > snapshot.afterSeq ? current : snapshot
  // A proposal decision is saved separately from the turn's event sequence.
  const decided = [current?.workflowProposal, snapshot.workflowProposal]
    .find((proposal) => proposal && proposal.status !== 'PROPOSED')
  return decided && latest.workflowProposal?.status === 'PROPOSED' ? { ...latest, workflowProposal: decided } : latest
}

function mergeTurns(current: Turn[], snapshots: Turn[]) {
  const byId = new Map(current.map((turn) => [turn.turnId, turn]))
  for (const snapshot of snapshots) byId.set(snapshot.turnId, latestTurn(byId.get(snapshot.turnId), snapshot))
  return [...byId.values()]
}

function readAttempt(key: string): TurnInput | null {
  try {
    const saved: unknown = JSON.parse(sessionStorage.getItem(key) ?? 'null')
    if (!saved || typeof saved !== 'object') return null
    const input = saved as Partial<TurnInput>
    if (typeof input.requestId !== 'string' || typeof input.text !== 'string'
      || (input.mode !== undefined && !isTurnMode(input.mode))
      || (input.modelId !== undefined && !isConversationModelId(input.modelId))
      || (input.referenceIds !== undefined && (!Array.isArray(input.referenceIds)
        || input.referenceIds.length > turnReferenceLimit || new Set(input.referenceIds).size !== input.referenceIds.length
        || !input.referenceIds.every(isProposedTaskId)))
      || (input.pdfQuotes !== undefined && !isPdfQuotes(input.pdfQuotes, input.referenceIds))
      || (input.wordQuotes !== undefined && !isWordQuotes(input.wordQuotes, input.referenceIds, input.pdfQuotes))
      || (input.contextScope !== undefined && input.contextScope !== 'project' && input.contextScope !== 'selected')
      || (input.allowWebSearch !== undefined && typeof input.allowWebSearch !== 'boolean')
      || (input.manuscriptSelection !== undefined && !isManuscriptSelectionInput(input.manuscriptSelection))
      || (input.manuscriptSelections !== undefined && (input.manuscriptSelection !== undefined
        || !isManuscriptSelectionInputs(input.manuscriptSelections)))) return null
    return {
      requestId: input.requestId, text: input.text, referenceIds: input.referenceIds,
      pdfQuotes: input.pdfQuotes, wordQuotes: input.wordQuotes, mode: input.mode ?? 'CHAT', modelId: input.modelId,
      contextScope: input.contextScope,
      allowWebSearch: input.allowWebSearch,
      manuscriptSelection: input.manuscriptSelection ? manuscriptSelectionInput(input.manuscriptSelection) : undefined,
      manuscriptSelections: input.manuscriptSelections?.map(manuscriptSelectionInput),
    }
  } catch {
    return null
  }
}

function readSessionItem(key: string): string | null {
  try {
    return sessionStorage.getItem(key)
  } catch {
    return null
  }
}

function writeSessionItem(key: string, value: string) {
  try {
    sessionStorage.setItem(key, value)
  } catch {
    // Live draft and retry state still work when session storage is unavailable or full.
  }
}

function removeSessionItem(key: string) {
  try {
    sessionStorage.removeItem(key)
  } catch {
    // Ignore storage removal errors when session storage is restricted.
  }
}

function readModelPreference(key: string): ConversationModelId | undefined {
  const value = readSessionItem(key)
  return isConversationModelId(value) ? value : undefined
}

function matchesSentReference(input: TurnInput, reference: TurnReference) {
  if (!input.referenceIds?.includes(reference.materialId)) return false
  const pdf = input.pdfQuotes?.[reference.materialId]
  if (pdf) return pdf.page === reference.page && pdf.sha256 === reference.sha256 && pdf.text === reference.quote
    && pdf.renderedPdfSha256 === reference.renderedPdfSha256
  const word = input.wordQuotes?.[reference.materialId]
  if (word) return word.sha256 === reference.sha256 && word.text === reference.wordQuote
  return reference.page === undefined && reference.wordQuote === undefined
}

interface ConversationProps {
  projectId: string
  defaultTurnMode?: TurnMode
  autoFocus?: boolean
  references: TurnReference[]
  onClearReferences: (matches: (reference: TurnReference) => boolean) => void
  manuscriptSelections: readonly ManuscriptSelection[]
  onClearManuscriptSelections: (sent: readonly ManuscriptSelectionInput[]) => void
  onWorkflowConfirmed?: () => void
  taskSync?: TaskPanelSync
  readinessRevision?: number
  onConfigureModel?: (role: ExecutorRole) => void
  prefillDraft?: { text: string; contextScope?: TurnContextScope; seq: number }
}

export function Conversation({ projectId, defaultTurnMode = 'CHAT', autoFocus = false, references, onClearReferences, manuscriptSelections,
  onClearManuscriptSelections, onWorkflowConfirmed, taskSync, readinessRevision = 0, onConfigureModel, prefillDraft }: ConversationProps) {
  const locale = useLocale()
  const attemptKey = `research.turn.${projectId}`
  const draftKey = `research.draft.${projectId}`
  const modelPreferenceKey = `research.conversation-model.${projectId}`
  const submission = useRef<AbortController | null>(null)
  const earlierRequest = useRef<AbortController | null>(null)
  const stopRequests = useRef(new Map<string, AbortController>())
  const headingRef = useRef<HTMLHeadingElement>(null)
  const inputRef = useRef<HTMLTextAreaElement>(null)
  const autoFocused = useRef(false)
  const [turns, setTurns] = useState<Turn[]>([])
  const [cursor, setCursor] = useState<string>()
  const [configured, setConfigured] = useState(false)
  const [modelOptions, setModelOptions] = useState<ConversationModelOption[]>([])
  const [preferredModelId, setPreferredModelId] = useState(() => readModelPreference(modelPreferenceKey))
  const [attempt, setAttempt] = useState(() => readAttempt(attemptKey))
  const [draft, setDraft] = useState(() => readSessionItem(draftKey) ?? attempt?.text ?? '')
  const [modeOverride, setModeOverride] = useState<TurnMode>()
  const [loading, setLoading] = useState(true)
  const [loadingEarlier, setLoadingEarlier] = useState(false)
  const [sending, setSending] = useState(false)
  const [error, setError] = useState('')
  const [connectionLost, setConnectionLost] = useState(false)
  const [stopState, setStopState] = useState<StopState>()
  const [reload, setReload] = useState(0)
  const [convReadiness, setConvReadiness] = useState<RoleReadiness>()
  const [contextScope, setContextScope] = useState<TurnContextScope>('project')
  const [allowWebSearch, setAllowWebSearch] = useState(true)
  const runningTurn = turns.find((turn) => turn.status === 'RUNNING')
  const automaticTurnId = turns.filter((turn) => turn.workflowProposal?.automatic).at(-1)?.turnId
  const streamId = loading ? undefined : runningTurn?.turnId
  const matchingAttempt = attempt && attempt.text === draft && (attempt.referenceIds?.length ?? 0) === references.length
    && references.every((ref, index) => attempt.referenceIds?.[index] === ref.materialId && matchesSentReference(attempt, ref))
    && sameManuscriptSelections(manuscriptSelectionsOf(attempt), manuscriptSelections) ? attempt : null
  const retryMode = matchingAttempt ? matchingAttempt.mode ?? 'CHAT' : undefined
  const inheritedMode = retryMode ?? defaultTurnMode
  const mode = modeOverride ?? inheritedMode
  const retry = matchingAttempt && retryMode === mode ? matchingAttempt : null
  const preferredModel = modelOptions.find(({ id }) => id === preferredModelId) ?? modelOptions[0]
  const selectedModelId = retry ? retry.modelId ?? 'default' : preferredModel?.id

  function discardAttempt() {
    setAttempt(null)
    removeSessionItem(attemptKey)
  }

  function discardAttemptKeepingDraft() {
    updateDraft(draft)
    setModeOverride(mode === defaultTurnMode ? undefined : mode)
    discardAttempt()
  }

  function changeModel(modelId: string) {
    if (!isConversationModelId(modelId) || modelId === selectedModelId || submission.current) return
    setPreferredModelId(modelId)
    if (attempt) discardAttemptKeepingDraft()
    setError('')
    writeSessionItem(modelPreferenceKey, modelId)
  }

  function finishAttempt(input: TurnInput) {
    discardAttempt()
    if (readSessionItem(draftKey) === input.text) removeSessionItem(draftKey)
    setDraft((current) => current === input.text ? '' : current)
    setModeOverride(undefined)
    if (input.referenceIds?.length) onClearReferences((reference) => matchesSentReference(input, reference))
    const sent = manuscriptSelectionsOf(input)
    if (sent.length) onClearManuscriptSelections(sent)
  }

  const reconcileAttempt = useEffectEvent((items: Turn[]) => {
    if (!attempt) return
    const sent = manuscriptSelectionsOf(attempt)
    if (items.some((turn) => turn.requestId === attempt.requestId && matchesTurnModel(turn, attempt)
      && matchesTurnPdfQuotes(turn, attempt) && matchesTurnWordQuotes(turn, attempt)
      && sameManuscriptSelections(manuscriptSelectionsOf(turn), sent))) finishAttempt(attempt)
  })

  useEffect(() => {
    const controller = new AbortController()
    listTurns(projectId, controller.signal).then((page) => {
      if (controller.signal.aborted) return
      reconcileAttempt(page.items)
      setTurns((items) => [...page.items].reverse().map((snapshot) =>
        latestTurn(items.find((turn) => turn.turnId === snapshot.turnId), snapshot)))
      setCursor(page.nextCursor)
      setConfigured(page.modelConfigured)
      setModelOptions(page.modelOptions ?? [])
      setConnectionLost(false)
    }).catch((err: unknown) => {
      if (!controller.signal.aborted) setError(errorMessage(err))
    }).finally(() => {
      if (!controller.signal.aborted) setLoading(false)
    })
    return () => controller.abort()
  }, [projectId, reload, readinessRevision])

  useEffect(() => {
    const controller = new AbortController()
    void getExecutorStatus(projectId, controller.signal).then((st) => {
      if (!controller.signal.aborted) {
        setConvReadiness(st.roleReadiness?.conversation)
      }
    }).catch(() => {
      // Optional status lookup; page.modelConfigured remains authoritative.
    })
    return () => controller.abort()
  }, [projectId, reload, readinessRevision])

  useEffect(() => {
    const requests = stopRequests.current
    return () => {
      submission.current?.abort()
      earlierRequest.current?.abort()
      for (const controller of requests.values()) controller.abort()
    }
  }, [])

  const streamCursor = useEffectEvent((id: string) => turns.find((turn) => turn.turnId === id)?.afterSeq ?? 0)

  useEffect(() => {
    if (automaticTurnId) onWorkflowConfirmed?.()
  }, [automaticTurnId, onWorkflowConfirmed])

  useEffect(() => {
    if (!streamId) return
    const source = new EventSource(`${turnsPath(projectId)}/${encodeURIComponent(streamId)}/stream?after=${streamCursor(streamId)}`)
    source.onopen = () => setConnectionLost(false)
    source.onerror = () => {
      setConnectionLost(true)
      if (source.readyState === EventSource.CLOSED) {
        setLoading(true)
        setReload((revision) => revision + 1)
      }
    }
    source.onmessage = (message) => {
      let event: TurnEvent
      try {
        event = JSON.parse(message.data) as TurnEvent
      } catch {
        return
      }
      setTurns((items) => items.map((turn) => {
        if (turn.turnId !== streamId || turn.status !== 'RUNNING' || event.seq <= turn.afterSeq) return turn
        if (event.kind === 'delta') return { ...turn, answer: turn.answer + event.text, afterSeq: event.seq }
        const workflowProposal = event.status === 'COMPLETED' && isWorkflowProposal(event.workflowProposal)
          ? event.workflowProposal : undefined
        const proposedTaskId = event.status === 'COMPLETED' && !workflowProposal && isProposedTaskId(event.proposedTaskId)
          ? event.proposedTaskId : undefined
        return { ...turn, status: event.status, message: event.message, afterSeq: event.seq, proposedTaskId, workflowProposal }
      }))
      if (event.kind === 'done') {
        source.onerror = null
        source.close()
        setConnectionLost(false)
      }
    }
    return () => {
      source.onopen = null
      source.onerror = null
      source.onmessage = null
      source.close()
    }
  }, [projectId, streamId])

  async function send(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (loading || submission.current || runningTurn || !configured || !draft.trim()) return
    if (new TextEncoder().encode(draft).length > 16_384) {
      setError('这条消息超过 16 KiB，请拆成几条发送。')
      return
    }
    const pdfQuotes: Record<string, PdfQuote> = Object.create(null)
    const wordQuotes: Record<string, WordQuote> = Object.create(null)
    for (const { materialId, page, quote, sha256, wordQuote, renderedPdfSha256 } of references) {
      if (page !== undefined && quote !== undefined) {
        pdfQuotes[materialId] = { page, text: quote, sha256, ...(renderedPdfSha256 ? { renderedPdfSha256 } : {}) }
      }
      if (wordQuote !== undefined) wordQuotes[materialId] = { text: wordQuote, sha256 }
    }
    const selections = manuscriptSelections.map(manuscriptSelectionInput)
    const input: TurnInput = retry ?? {
      requestId: crypto.randomUUID(), text: draft, mode, modelId: preferredModel?.id,
      contextScope: contextScope === 'selected' ? 'selected' : undefined,
      allowWebSearch: allowWebSearch ? undefined : false,
      referenceIds: references.length ? references.map(({ materialId }) => materialId) : undefined,
      pdfQuotes: Object.keys(pdfQuotes).length ? pdfQuotes : undefined,
      wordQuotes: Object.keys(wordQuotes).length ? wordQuotes : undefined,
      manuscriptSelection: selections.length === 1 ? selections[0] : undefined,
      manuscriptSelections: selections.length > 1 ? selections : undefined,
    }
    setAttempt(input)
    writeSessionItem(attemptKey, JSON.stringify(input))
    const controller = new AbortController()
    submission.current = controller
    setSending(true)
    setError('')
    try {
      const turn = await sendTurn(projectId, input, controller.signal)
      if (controller.signal.aborted) return
      finishAttempt(input)
      setTurns((items) => mergeTurns(items, [turn]))
      setConnectionLost(false)
    } catch (err) {
      if (controller.signal.aborted) return
      const budgetExceeded = err instanceof ProjectApiError && err.code === 'MODEL_RUN_BUDGET_EXCEEDED'
      if (budgetExceeded || (err instanceof ProjectApiError && err.status === 422 && err.code === 'CONVERSATION_MODEL_UNAVAILABLE')) {
        discardAttemptKeepingDraft()
      }
      setError(budgetExceeded ? modelRunBudgetExceededMessage : errorMessage(err))
    } finally {
      submission.current = null
      if (!controller.signal.aborted) setSending(false)
    }
  }

  async function stop(turnId: string) {
    if (loading || runningTurn?.turnId !== turnId || stopRequests.current.has(turnId)) return
    const controller = new AbortController()
    stopRequests.current.set(turnId, controller)
    setStopState({ turnId, kind: 'pending' })
    try {
      const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(10_000)])
      const turn = await stopTurn(projectId, turnId, signal)
      if (controller.signal.aborted) return
      setTurns((items) => mergeTurns(items, [turn]))
    } catch (err) {
      if (!controller.signal.aborted) {
        setStopState((current) => current?.turnId === turnId
          ? { turnId, kind: 'error', message: errorMessage(err) } : current)
      }
    } finally {
      stopRequests.current.delete(turnId)
      if (!controller.signal.aborted) {
        setStopState((current) => current?.turnId === turnId && current.kind === 'pending' ? undefined : current)
      }
    }
  }

  async function earlier() {
    if (!cursor || earlierRequest.current) return
    const controller = new AbortController()
    earlierRequest.current = controller
    setError('')
    setLoadingEarlier(true)
    try {
      const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(10_000)])
      const page = await listTurns(projectId, signal, cursor)
      if (controller.signal.aborted) return
      setTurns((items) => mergeTurns([...page.items].reverse(), items))
      setCursor(page.nextCursor)
    } catch (err) {
      if (!controller.signal.aborted) setError(errorMessage(err))
    } finally {
      earlierRequest.current = null
      if (!controller.signal.aborted) setLoadingEarlier(false)
    }
  }

  function updateDraft(text: string) {
    writeSessionItem(draftKey, text)
    setDraft(text)
  }

  const appliedPrefillSeq = useRef(0)
  useEffect(() => {
    if (!prefillDraft || prefillDraft.seq === appliedPrefillSeq.current) return
    appliedPrefillSeq.current = prefillDraft.seq
    if (prefillDraft.contextScope) setContextScope(prefillDraft.contextScope)
    updateDraft(prefillDraft.text)
    window.requestAnimationFrame(() => {
      const target = configured ? inputRef.current : headingRef.current
      target?.scrollIntoView({ behavior: 'smooth', block: 'nearest' })
      target?.focus()
    })
  }, [prefillDraft, configured])

  function updateWorkflowProposal(turnId: string, proposal: WorkflowProposal) {
    setTurns((items) => items.map((turn) => turn.turnId === turnId ? { ...turn, workflowProposal: proposal } : turn))
    if (proposal.status === 'CONFIRMED') onWorkflowConfirmed?.()
  }

  function refresh() {
    setError('')
    setLoading(true)
    setReload((revision) => revision + 1)
  }

  useEffect(() => {
    if (!autoFocus || loading || autoFocused.current) return
    autoFocused.current = true
    const target = configured ? inputRef.current : headingRef.current
    target?.scrollIntoView({ behavior: 'smooth', block: 'center' })
    target?.focus()
  }, [autoFocus, loading, configured])

  const formRef = useRef<HTMLFormElement>(null)
  const streamEndRef = useRef<HTMLDivElement>(null)
  const prevTurnCount = useRef(turns.length)

  useEffect(() => {
    if (turns.length > prevTurnCount.current) {
      streamEndRef.current?.scrollIntoView({ behavior: 'smooth', block: 'end' })
    }
    prevTurnCount.current = turns.length
  }, [turns.length])

  return (
    <section className="conversation copilot-chat-shell" aria-labelledby="conversation-title">
      <h4 id="conversation-title" ref={headingRef} tabIndex={-1} className="sr-only-select">
        {t(locale, 'panel.conversation')}
      </h4>

      {/* Scrollable Chat History Stream (occupies 85%+ of pane height) */}
      <div className="copilot-stream">
        {loading && <p className="workspace-note" role="status">正在读取会话…</p>}
        {cursor && (
          <button className="button outline project-info-btn" type="button" disabled={loadingEarlier} onClick={() => void earlier()}>
            {loadingEarlier ? '读取中…' : '↑ 加载更早对话'}
          </button>
        )}

        {!loading && turns.length === 0 && (
          <div className="copilot-empty-hero">
            <strong>{locale === 'en' ? 'Research Copilot' : 'AI 科研协同副驾驶'}</strong>
            <p className="workspace-note">
              {locale === 'en'
                ? 'Ask research questions, select manuscript sentences on the left for claim checks, or quote PDF pages.'
                : '可直接提问拆解课题，或在左侧论文画布/PDF 阅读器中选中任意片段发送至此协同分析。'}
            </p>
            {configured && !draft && (
              <div className="starter-prompts" role="group" aria-label="快速开场提示">
                {STARTER_PROMPTS.map((item) => (
                  <button
                    key={item}
                    type="button"
                    className="starter-prompt-chip"
                    disabled={loading || sending}
                    onClick={() => {
                      updateDraft(item)
                      inputRef.current?.focus()
                    }}
                  >
                    {item}
                  </button>
                ))}
              </div>
            )}
          </div>
        )}

        <ol className="turns" aria-label="对话记录" aria-live="polite" aria-busy={!!runningTurn}>
          {turns.map((turn) => (
            <li key={turn.turnId} className="turn" id={conversationTurnAnchor(turn.turnId)} tabIndex={-1}>
              <div className="turn-user-bubble">
                <p className="turn-content" dir="auto">{turn.text}</p>
                {(!!turn.references?.length || manuscriptSelectionsOf(turn).length > 0) && (
                  <div className="turn-attached-chips">
                    {turn.references?.map(({ materialId, name, page }) => (
                      <a
                        key={materialId}
                        className="turn-context-chip"
                        href={materialDownloadPath(projectId, materialId)}
                        download
                        title={name}
                      >
                        📄 <bdi>{name}</bdi>{page !== undefined ? ` P.${page}` : ''}
                      </a>
                    ))}
                    {manuscriptSelectionsOf(turn).map((sel) => (
                      <span key={sel.path} className="turn-context-chip" title={sel.text}>
                        📝 <bdi>{sel.path}</bdi> ({sel.text.length}字)
                      </span>
                    ))}
                  </div>
                )}
              </div>

              {!!turn.taskResults?.length && (
                <div className="turn-references">
                  <ul aria-label="本轮参考的任务成果">
                    {turn.taskResults.map(({ taskId, instruction }) => (
                      <li key={taskId}>
                        <span className="turn-status">✓ 已同步任务成果：<bdi>{instruction}</bdi></span>
                        <a href={taskArtifactPath(projectId, taskId)} download>下载</a>
                      </li>
                    ))}
                  </ul>
                </div>
              )}

              <div className="turn-ai-block">
                <div className="turn-ai-header">
                  <span className="turn-role">{locale === 'en' ? 'Copilot' : '科研助手'}</span>
                  {turn.model && <span className="turn-status"><bdi>{turn.model}</bdi></span>}
                </div>
                {turn.answer && (
                  <div className="turn-content" dir="auto">
                    <Suspense fallback={<p className="turn-content" dir="auto">{turn.answer}</p>}>
                      <MarkdownAnswer content={turn.answer} projectId={projectId} />
                    </Suspense>
                  </div>
                )}
                {turn.status === 'RUNNING' && (
                  <div className="turn-running-row">
                    <span className="turn-status" role="status">{connectionLost ? '连接中断，正在续接…' : '正在推理撰写…'}</span>
                    <button
                      className="button outline project-info-btn"
                      type="button"
                      disabled={loading || (stopState?.turnId === turn.turnId && stopState.kind === 'pending')}
                      onClick={() => void stop(turn.turnId)}
                    >
                      {stopState?.turnId === turn.turnId && stopState.kind === 'pending' ? '停止中…' : '■ 停止'}
                    </button>
                  </div>
                )}
                {stopState?.turnId === turn.turnId && stopState.kind === 'error' && (
                  <p className="form-error" role="alert">{stopState.message}</p>
                )}
                {turn.status === 'STOPPED'
                  ? <p className="turn-status" role="status">{turn.message || '已停止回复，已生成内容已保留。'}</p>
                  : turn.message && <p className="turn-status">{turn.message}</p>}
                {turn.status === 'COMPLETED' && turn.workflowProposal && (
                  <ConversationWorkflowProposal
                    projectId={projectId}
                    turnId={turn.turnId}
                    proposal={turn.workflowProposal}
                    onChanged={(proposal) => updateWorkflowProposal(turn.turnId, proposal)}
                  />
                )}
                {turn.status === 'COMPLETED' && (
                  <ConversationTasks
                    key={turn.proposedTaskId ?? turn.turnId}
                    projectId={projectId}
                    turnId={turn.turnId}
                    text={turn.text}
                    proposedTaskId={turn.proposedTaskId}
                    sync={taskSync}
                  />
                )}
              </div>
            </li>
          ))}
        </ol>
        <div ref={streamEndRef} />
      </div>

      {/* Bottom Docked Unified Composer Card */}
      <div className="copilot-composer-dock">
        {error && (
          <div className="copilot-error-strip" role="alert">
            <span>{error}</span>
            <button className="button outline project-info-btn" type="button" disabled={loading || sending} onClick={refresh}>
              刷新
            </button>
          </div>
        )}

        {!loading && !configured && !error && (
          <div className="copilot-unconfigured-card" role="status">
            <div>
              <strong>
                {locale === 'en'
                  ? 'Connect a model to start chatting'
                  : `尚未连接对话模型（${formatPrerequisites(convReadiness?.prerequisites, false)}）`}
              </strong>
              <p className="workspace-note">
                {locale === 'en'
                  ? 'Selected quotes and drafts remain safely preserved.'
                  : '已选中的稿件与文献片段会完整保留，连接后即可直接提问。'}
              </p>
            </div>
            {onConfigureModel && (
              <button type="button" className="button primary project-info-btn" onClick={() => onConfigureModel('conversation')}>
                {locale === 'en' ? 'Connect Model →' : '配置模型连接 →'}
              </button>
            )}
          </div>
        )}

        {/* Attached Context Chips (PDF / Word / Manuscript selections) */}
        {(references.length > 0 || manuscriptSelections.length > 0) && (
          <div className="composer-chips-tray" aria-label="已附加引用片段">
            {manuscriptSelections.map((sel) => (
              <span key={sel.path} className="composer-chip" title={sel.text}>
                <span className="composer-chip-label">📝 <bdi>{sel.path}</bdi> ({sel.text.length}字)</span>
                <button
                  type="button"
                  className="composer-chip-del"
                  aria-label={`移除稿件选区：${sel.path}`}
                  onClick={() => onClearManuscriptSelections([sel])}
                >
                  ×
                </button>
              </span>
            ))}
            {references.map(({ materialId, name, page }) => (
              <span key={materialId} className="composer-chip">
                <span className="composer-chip-label">
                  📄 <bdi>{name}</bdi>{page !== undefined ? ` P.${page}` : ''}
                </span>
                {page !== undefined && (
                  <button
                    type="button"
                    className="composer-chip-act"
                    onClick={() => {
                      setContextScope('selected')
                      updateDraft(`请基于已选 PDF 节选（${name} 第 ${page} 页），提取其研究方法、核心假设与适用范围边界，并指出不可外推的条件。`)
                      inputRef.current?.focus()
                    }}
                  >
                    提取方法
                  </button>
                )}
                <button
                  type="button"
                  className="composer-chip-del"
                  aria-label={`移除资料：${name}`}
                  onClick={() => onClearReferences((r) => r.materialId === materialId)}
                >
                  ×
                </button>
              </span>
            ))}
          </div>
        )}

        {configured && (
          <form ref={formRef} className="copilot-composer-box" onSubmit={send} aria-busy={sending}>
            <textarea
              id="turn-message"
              aria-label={locale === 'en' ? 'Message' : '消息内容'}
              ref={inputRef}
              rows={3}
              maxLength={16_384}
              value={draft}
              readOnly={sending}
              placeholder={
                locale === 'en'
                  ? 'Ask a research question or refine selected claims… (Enter to send, Shift+Enter for newline)'
                  : '探讨课题、核查选中论点或生成实验方案…（Enter 发送，Shift+Enter 换行）'
              }
              onChange={(event) => updateDraft(event.currentTarget.value)}
              onKeyDown={(event) => {
                if (event.key === 'Enter' && !event.shiftKey && !event.nativeEvent.isComposing) {
                  event.preventDefault()
                  if (!loading && !sending && !runningTurn && draft.trim()) {
                    formRef.current?.requestSubmit()
                  }
                }
              }}
            />
            <div className="copilot-composer-bar">
              <div className="copilot-micro-pills">
                {modelOptions.length > 1 && (
                  <select
                    aria-label="对话模型"
                    className="composer-micro-select"
                    value={selectedModelId ?? ''}
                    disabled={loading || sending}
                    onChange={(event) => changeModel(event.currentTarget.value)}
                  >
                    {modelOptions.map(({ id: mid, model }) => (
                      <option key={mid} value={mid}>{model}</option>
                    ))}
                  </select>
                )}
                <select
                  aria-label="协作模式"
                  className="composer-micro-select"
                  title={turnModeHelp[mode]}
                  value={mode}
                  disabled={loading || sending}
                  onChange={(event) => {
                    const nextMode = event.currentTarget.value
                    if (isTurnMode(nextMode)) setModeOverride(nextMode === inheritedMode ? undefined : nextMode)
                  }}
                >
                  {Object.entries(turnModeLabels).map(([value, label]) => (
                    <option key={value} value={value}>{label}</option>
                  ))}
                </select>
                <select
                  aria-label="资料访问范围"
                  className="composer-micro-select"
                  value={contextScope}
                  disabled={loading || sending}
                  title={contextScope === 'selected' ? '仅发送已勾选片段，不挂载其余文件' : '允许内置助手按需只读查阅本项目资料'}
                  onChange={(event) => {
                    const next = event.currentTarget.value === 'selected' ? 'selected' : 'project'
                    setContextScope(next)
                    if (attempt) discardAttemptKeepingDraft()
                  }}
                >
                  <option value="project">{locale === 'en' ? 'Scope: Project' : '全项目只读'}</option>
                  <option value="selected">{locale === 'en' ? 'Scope: Selected' : '仅限已选片段'}</option>
                </select>
                <button
                  type="button"
                  className="composer-micro-toggle"
                  aria-pressed={allowWebSearch}
                  disabled={loading || sending}
                  title={locale === 'en' ? 'Toggle web search' : '允许本轮联网检索学术资料'}
                  onClick={() => {
                    setAllowWebSearch((v) => !v)
                    if (attempt) discardAttemptKeepingDraft()
                  }}
                >
                  🌐 {locale === 'en' ? 'Web' : '联网'}
                </button>
              </div>

              <button
                className="button primary composer-send-btn"
                type="submit"
                disabled={loading || sending || !!runningTurn || !draft.trim()}
              >
                {sending ? '…' : (locale === 'en' ? 'Send ↑' : '发送 ↑')}
              </button>
            </div>
          </form>
        )}
      </div>
    </section>
  )
}
