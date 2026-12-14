import { useCallback, useEffect, useState } from 'react'
import {
  getTaskTraceSnapshot,
  listExecutorRuns,
  ROLE_META,
  subscribeTaskTraceSSE,
} from './executorApi'
import type { ExecEvent, ExecutorRole, ExecutorRunRecord } from './executorApi'
import { errorMessage } from './projects'
import './executor-ui.css'

const EVENT_LABELS: Readonly<Record<string, { label: string; cls: string }>> = {
  session_init: { label: 'INIT', cls: 'accent' },
  thinking: { label: 'THINK', cls: '' },
  tool_call: { label: 'TOOL', cls: 'accent' },
  tool_result: { label: 'RESULT', cls: 'ok' },
  text_delta: { label: 'TEXT', cls: '' },
  peer_critic: { label: 'PEER-MCP', cls: 'warn' },
  gate_repair: { label: 'GATE-REPAIR', cls: 'warn' },
  usage_done: { label: 'USAGE', cls: 'ok' },
  error: { label: 'ERROR', cls: 'err' },
}

export function ExecutorTraceDrawer({
  projectId,
  activeTaskId,
  embedded = false,
  onCountChange,
}: {
  projectId: string
  activeTaskId?: string
  embedded?: boolean
  onCountChange?: (count: number) => void
}) {
  const [open, setOpen] = useState(embedded)
  const [runs, setRuns] = useState<ExecutorRunRecord[]>([])
  const [selectedTaskId, setSelectedTaskId] = useState<string>(activeTaskId ?? '')
  const [events, setEvents] = useState<ExecEvent[]>([])
  const [liveStreaming, setLiveStreaming] = useState(false)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')

  const loadRuns = useCallback(async (signal?: AbortSignal) => {
    setLoading(true)
    setError('')
    try {
      const res = await listExecutorRuns(projectId, 20, signal)
      if (!signal?.aborted) {
        const items = res.items ?? []
        setRuns(items)
        onCountChange?.(items.length)
        if (!selectedTaskId && items.length) {
          setSelectedTaskId(items[0].taskId)
        }
      }
    } catch (cause) {
      if (!signal?.aborted) setError(errorMessage(cause))
    } finally {
      if (!signal?.aborted) setLoading(false)
    }
  }, [projectId, selectedTaskId, onCountChange])

  useEffect(() => {
    if (!open && !embedded) return
    const controller = new AbortController()
    void loadRuns(controller.signal)
    return () => controller.abort()
  }, [open, embedded, loadRuns])

  useEffect(() => {
    if (activeTaskId) setSelectedTaskId(activeTaskId)
  }, [activeTaskId])

  useEffect(() => {
    if (!open || !selectedTaskId) return
    const controller = new AbortController()
    void getTaskTraceSnapshot(projectId, selectedTaskId, controller.signal)
      .then((snap) => {
        if (!controller.signal.aborted) {
          setEvents(snap.events ?? [])
        }
      })
      .catch(() => {
        // Ignore missing trace if task hasn't started yet.
      })

    if (!liveStreaming) return () => controller.abort()
    const stopSSE = subscribeTaskTraceSSE(
      projectId,
      selectedTaskId,
      (ev) => {
        setEvents((cur) => {
          if (cur.some((x) => x.seq === ev.seq && x.kind === ev.kind && x.timestamp === ev.timestamp)) {
            return cur
          }
          return [...cur, ev].slice(-300)
        })
      },
      () => setLiveStreaming(false),
    )
    return () => {
      controller.abort()
      stopSSE()
    }
  }, [open, projectId, selectedTaskId, liveStreaming])

  const body = (
    <div className="executor-subdetails-body" style={embedded ? { marginBlockStart: 0 } : undefined}>
      <div className="ccswitch-actions">
        <button type="button" className="button outline ccswitch-mini-btn" disabled={loading} onClick={() => void loadRuns()}>
          {loading ? '刷新中…' : '刷新审计记录'}
        </button>
        {selectedTaskId && (
          <button
            type="button"
            className={`button ${liveStreaming ? 'primary' : 'outline'} ccswitch-mini-btn`}
            onClick={() => setLiveStreaming((v) => !v)}
          >
            {liveStreaming ? '停止实时 SSE 流' : '连接实时 SSE 轨迹流'}
          </button>
        )}
      </div>
      {error && <p className="form-error" role="alert">{error}</p>}

      {runs.length === 0 ? (
        <p className="model-connection-note" style={{ margin: 0 }}>
          当前项目尚无 CLI 执行审计记录。当工作流步骤、盲审、选区改稿或只读副驾驶运行后，此处自动记录工具调用轨迹、缓存命中、联网验真 DOI 与门禁热修次数。
        </p>
      ) : (
        <ul className="trace-run-list">
          {runs.map((run) => {
            const roleInfo = ROLE_META[run.role as ExecutorRole]
            const isSel = selectedTaskId === run.taskId
            return (
              <li key={run.runId} className="trace-run-item" style={isSel ? { borderColor: 'var(--primary, var(--accent))' } : undefined}>
                <div className="trace-run-header">
                  <div className="trace-badges">
                    <strong>{roleInfo ? roleInfo.label : run.role}</strong>
                    <span className="trace-pill accent">{run.engine}</span>
                    {run.resolvedModel && <span className="trace-pill">{run.resolvedModel}</span>}
                    {run.complexityTier === 'deep_execute' && <span className="trace-pill warn">Beast Mode</span>}
                    {run.adversarialStatus === 'heterogeneous' && <span className="trace-pill ok">异构盲审 ✓</span>}
                    {run.adversarialStatus === 'same_model_waived' && <span className="trace-pill warn">同模型临时放行</span>}
                    <span className={`trace-pill ${run.gateStatus === 'passed' ? 'ok' : run.gateStatus === 'repaired_pass' ? 'warn' : 'err'}`}>
                      {run.gateStatus === 'passed' ? '门禁通过' : run.gateStatus === 'repaired_pass' ? `热修 ${run.repairAttempts} 次通过` : '门禁失败'}
                    </span>
                  </div>
                  <button
                    type="button"
                    className="button outline ccswitch-mini-btn"
                    onClick={() => setSelectedTaskId(run.taskId)}
                  >
                    {isSel ? '已展开轨迹' : '查看轨迹'}
                  </button>
                </div>
                <div className="ccswitch-profile-meta">
                  <span>步数: {run.numTurns}</span>
                  <span>Peer-MCP 咨询: {run.peerMcpCalls} 次</span>
                  <span>
                    {run.role === 'workflow_execute' && (run.gateStatus === 'passed' || run.gateStatus === 'repaired_pass')
                      ? `验真候选新 DOI（随步骤验收落库）: ${run.verifiedNewDois}`
                      : `初筛候选新 DOI（仅诊断未入库）: ${run.verifiedNewDois}`}
                  </span>
                  <span>Tokens: {run.inputTokens > 0 || run.outputTokens > 0 ? `${run.inputTokens} in (${run.cachedTokens} cached) / ${run.outputTokens} out` : '用量未知'}</span>
                  <span>耗时: {run.durationMs >= 1000 ? `${(run.durationMs / 1000).toFixed(1)}s` : `${run.durationMs}ms`}</span>
                </div>
              </li>
            )
          })}
        </ul>
      )}

      {selectedTaskId && (
        <div className="trace-event-timeline" role="log" aria-label="CLI 执行事件时间线">
          {events.length === 0 ? (
            <span className="model-connection-note">暂无事件明细（任务运行中可点击「连接实时 SSE 轨迹流」）。</span>
          ) : (
            events.map((ev, idx) => {
              const badge = EVENT_LABELS[ev.kind] ?? { label: ev.kind.toUpperCase(), cls: '' }
              return (
                <div key={`${ev.seq}-${idx}`} className="trace-event-row">
                  <span className={`trace-pill ${badge.cls}`}>{badge.label}</span>
                  <div style={{ minInlineSize: 0, overflowWrap: 'anywhere' }}>
                    {ev.toolName && <strong>[{ev.toolName}] </strong>}
                    {ev.text || ev.toolInput || (ev.usage ? `tokens: ${ev.usage.inputTokens} in / ${ev.usage.outputTokens} out (${ev.usage.durationMs}ms)` : ev.model || ev.sessionId || '')}
                  </div>
                </div>
              )
            })
          )}
        </div>
      )}
    </div>
  )

  if (embedded) return body

  return (
    <details className="executor-subdetails" open={open} onToggle={(e) => setOpen(e.currentTarget.open)}>
      <summary>
        CLI 执行轨迹与审计账本（{runs.length} 条记录{liveStreaming ? ' · SSE 实时监听中' : ''}）
      </summary>
      {body}
    </details>
  )
}
