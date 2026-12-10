import { useEffect, useId, useState } from 'react'
import type { FormEvent } from 'react'
import {
  promoteProjectLesson,
  readProjectHITL,
  readTaskTrace,
  saveProjectHITL,
} from './executorApi'
import type { HITLMode, ProjectHITLState, TraceEntry } from './executorApi'
import { errorMessage } from './projects'
import type { WorkflowRun } from './workflow'

const hitlModes: ReadonlyArray<{ id: HITLMode; label: string; hint: string }> = [
  {
    id: 'co-pilot',
    label: '协同把关（默认推荐）',
    hint: '常规步骤自动推进，选题/大纲/定稿关键检查点暂停由研究者拍板。',
  },
  {
    id: 'gate-auto',
    label: '夜间托管（Gate-Auto）',
    hint: '中间检查点通过确定性门禁后自动续跑；触发四类异常条件时 SmartPause 自动熔断。',
  },
  {
    id: 'step-by-step',
    label: '逐精雕（Step-by-Step）',
    hint: '每完成一个工作流步骤均暂停，待人工审阅确认后再推进下一步。',
  },
]

const promotableSkills: ReadonlyArray<{ id: string; label: string }> = [
  { id: 'academic-paper', label: 'academic-paper（学术论文写作总纲）' },
  { id: 'section-drafting', label: 'section-drafting（分节撰写与符号黑板）' },
  { id: 'lit-synthesis', label: 'lit-synthesis（文献综述与三库验真）' },
  { id: 'manuscript-audit', label: 'manuscript-audit（独立盲审与预检规则）' },
  { id: 'experiment-design', label: 'experiment-design（实验设计与可复现校验）' },
  { id: 'publication-figure', label: 'publication-figure（出版级科研绘图规范）' },
  { id: 'complex-networks', label: 'complex-networks（复杂网络与相变分析）' },
]

const eventKindLabels: Readonly<Record<string, string>> = {
  session_init: '会话启动',
  thinking: '推理思考',
  assistant_text: '阶段输出',
  tool_call: '调用工具',
  tool_result: '工具回执',
  peer_critic: '异构互审 MCP',
  gate_repair: '门禁热修补 (--resume)',
  usage_done: '执行计量',
  stderr_warn: '运行时提示',
}

export function WorkflowExecutionConsole({ projectId, run }: {
  projectId: string
  run: WorkflowRun | null | undefined
}) {
  const id = useId()
  const [hitl, setHitl] = useState<ProjectHITLState | null>(null)
  const [savingHitl, setSavingHitl] = useState(false)
  const [hitlError, setHitlError] = useState('')

  // Trace drawer state
  const [traceOpen, setTraceOpen] = useState(false)
  const [selectedTaskId, setSelectedTaskId] = useState('')
  const [traceEvents, setTraceEvents] = useState<TraceEntry[]>([])
  const [traceActive, setTraceActive] = useState(false)
  const [traceError, setTraceError] = useState('')

  // Lesson promotion state
  const [promoteOpen, setPromoteOpen] = useState(false)
  const [targetSkill, setTargetSkill] = useState('academic-paper')
  const [ruleSummary, setRuleSummary] = useState('')
  const [promoting, setPromoting] = useState(false)
  const [promoteFeedback, setPromoteFeedback] = useState('')
  const [promoteError, setPromoteError] = useState('')

  // Refresh HITL state whenever project or workflow run status changes
  useEffect(() => {
    const controller = new AbortController()
    readProjectHITL(projectId, controller.signal)
      .then((state) => {
        if (!controller.signal.aborted) setHitl(state)
      })
      .catch(() => { /* optional enhancement */ })
    return () => controller.abort()
  }, [projectId, run?.runId, run?.status, run?.revision])

  // Pick default traceable step artifact/task ID from current run
  const traceableSteps = (run?.steps ?? []).filter((st) => !!st.artifactId)
  const effectiveTaskId = selectedTaskId && traceableSteps.some((s) => s.artifactId === selectedTaskId)
    ? selectedTaskId
    : (traceableSteps[traceableSteps.length - 1]?.artifactId ?? '')

  useEffect(() => {
    if (!traceOpen || !effectiveTaskId) return
    const controller = new AbortController()
    let es: EventSource | null = null
    setTraceError('')

    readTaskTrace(projectId, effectiveTaskId, controller.signal)
      .then((snap) => {
        if (controller.signal.aborted) return
        setTraceEvents(snap.events)
        setTraceActive(snap.active)
        if (snap.active && typeof EventSource !== 'undefined') {
          const streamUrl = `/api/v1/projects/${encodeURIComponent(projectId)}/tasks/${encodeURIComponent(effectiveTaskId)}/trace?stream=1`
          es = new EventSource(streamUrl)
          es.addEventListener('trace', (ev) => {
            try {
              const entry = JSON.parse((ev as MessageEvent<string>).data) as TraceEntry
              setTraceEvents((prev) => (prev.some((item) => item.seq === entry.seq) ? prev : [...prev, entry]))
            } catch { /* ignore malformed frame */ }
          })
          es.addEventListener('done', () => {
            setTraceActive(false)
            es?.close()
          })
          es.onerror = () => {
            setTraceActive(false)
            es?.close()
          }
        }
      })
      .catch((cause: unknown) => {
        if (!controller.signal.aborted) setTraceError(errorMessage(cause))
      })

    return () => {
      controller.abort()
      es?.close()
    }
  }, [projectId, traceOpen, effectiveTaskId, run?.revision])

  async function changeHitlMode(nextMode: HITLMode) {
    if (savingHitl) return
    setSavingHitl(true)
    setHitlError('')
    try {
      const updated = await saveProjectHITL(projectId, nextMode)
      setHitl(updated)
    } catch (cause) {
      setHitlError(errorMessage(cause))
    } finally {
      setSavingHitl(false)
    }
  }

  async function handlePromoteLesson(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (promoting || !ruleSummary.trim()) return
    setPromoting(true)
    setPromoteError('')
    setPromoteFeedback('')
    try {
      const receipt = await promoteProjectLesson(projectId, {
        targetSkill,
        ruleSummary: ruleSummary.trim(),
      })
      setRuleSummary('')
      setPromoteFeedback(`已将该避坑规则晋升写入全局 ${receipt.skillFile}。`)
    } catch (cause) {
      setPromoteError(errorMessage(cause))
    } finally {
      setPromoting(false)
    }
  }

  const activeMode = hitl?.mode ?? 'co-pilot'
  const activeModeMeta = hitlModes.find((m) => m.id === activeMode) ?? hitlModes[0]

  return (
    <div className="workflow-exec-console">
      {/* 3-Tier HITL Mode Switcher */}
      <div className="workflow-hitl-bar" role="group" aria-label="三级人机协同档位">
        <div className="workflow-hitl-header">
          <strong>人机协同档位（HITL）</strong>
          <div className="workflow-hitl-pills">
            {hitlModes.map((item) => (
              <button
                key={item.id}
                type="button"
                className={`workflow-hitl-pill${activeMode === item.id ? ' is-active' : ''}`}
                aria-pressed={activeMode === item.id}
                disabled={savingHitl}
                onClick={() => void changeHitlMode(item.id)}
              >
                {item.label}
              </button>
            ))}
          </div>
        </div>
        <p className="workflow-note">{activeModeMeta.hint}</p>
        {hitlError && <p className="form-error" role="alert">{hitlError}</p>}
      </div>

      {/* SmartPause Circuit Breaker Banner */}
      {hitl?.smartPaused && (
        <div className="workflow-smartpause-banner" role="alert">
          <div>
            <strong>SmartPause 智能熔断已触发（{hitl.smartPauseReason || '安全拦截'}）</strong>
            <p className="workflow-note">
              {hitl.smartPauseMessage || '检测到核心主张证伪、门禁自愈耗尽或审稿得分停滞，已自动暂停无人值守连跑，等待研究者人工拍板。'}
            </p>
          </div>
          <button
            type="button"
            className="button outline"
            disabled={savingHitl}
            onClick={() => void changeHitlMode('co-pilot')}
          >
            确认已知悉并恢复为协同把关
          </button>
        </div>
      )}

      {/* CLI Real-Time Execution Trace Drawer & Lesson Promotion */}
      <div className="workflow-exec-tools">
        <button
          type="button"
          className="button outline"
          aria-expanded={traceOpen}
          onClick={() => setTraceOpen((v) => !v)}
        >
          {traceOpen ? '收起 CLI 执行轨迹抽屉' : '查看 CLI 沙箱执行轨迹'}
          {traceActive ? ' · 实时推流中' : ''}
        </button>
        <button
          type="button"
          className="button outline"
          aria-expanded={promoteOpen}
          onClick={() => setPromoteOpen((v) => !v)}
        >
          {promoteOpen ? '收起经验晋升面板' : '晋升项目避坑经验至全局 Skill'}
        </button>
      </div>

      {traceOpen && (
        <div className="workflow-trace-drawer" aria-label="CLI 沙箱实时执行轨迹">
          <div className="workflow-trace-toolbar">
            <label htmlFor={`${id}-trace-step`}>选择已完成/运行步骤：</label>
            {traceableSteps.length > 0 ? (
              <select
                id={`${id}-trace-step`}
                value={effectiveTaskId}
                onChange={(e) => setSelectedTaskId(e.currentTarget.value)}
              >
                {traceableSteps.map((st) => (
                  <option key={st.key} value={st.artifactId}>
                    {st.title}（{st.status} · {st.artifactId}）
                  </option>
                ))}
              </select>
            ) : (
              <span className="workflow-note">启动并执行步骤后即可在此查看 CLI 推理、工具调用、Peer MCP 互审与热修补轨迹。</span>
            )}
          </div>
          {traceError && <p className="form-error" role="alert">{traceError}</p>}
          {effectiveTaskId && traceEvents.length === 0 && !traceError && (
            <p className="workflow-note">该步骤暂无 CLI 轨迹记录（或由旧版直连通道生成）。</p>
          )}
          {traceEvents.length > 0 && (
            <ol className="workflow-trace-list">
              {traceEvents.map((item) => {
                const ev = item.event
                const label = eventKindLabels[ev.kind] ?? ev.kind
                return (
                  <li key={item.seq} className={`workflow-trace-item kind-${ev.kind}`}>
                    <div className="workflow-trace-meta">
                      <span className="workflow-trace-badge">{label}</span>
                      {item.engine && <code>{item.engine}</code>}
                      {ev.model && <code>{ev.model}</code>}
                      {ev.toolName && <strong>{ev.toolName}</strong>}
                      {ev.repairRound ? <span>第 {ev.repairRound} 轮热修补</span> : null}
                      {ev.kind === 'usage_done' && (
                        <span>
                          输入 {ev.inputTokens ?? 0}（缓存命中 {ev.cachedTokens ?? 0}）· 输出 {ev.outputTokens ?? 0} tokens
                        </span>
                      )}
                    </div>
                    {(ev.text || ev.toolInput || ev.toolResult) && (
                      <pre className="workflow-trace-detail">
                        {ev.text || ev.toolInput || ev.toolResult}
                      </pre>
                    )}
                  </li>
                )
              })}
            </ol>
          )}
        </div>
      )}

      {promoteOpen && (
        <form className="workflow-promote-box" onSubmit={(e) => void handlePromoteLesson(e)}>
          <p className="workflow-note">
            当项目内 <code>research/lessons-learned.md</code> 沉淀了具有跨项目复用价值的门禁修复经验时，可在此人工审核并晋升至全局 Skill（系统绝不后台静默篡改全局 Skill）。
          </p>
          <div className="model-config-grid">
            <div className="field">
              <label htmlFor={`${id}-skill`}>目标全局 Skill</label>
              <select id={`${id}-skill`} value={targetSkill} disabled={promoting}
                onChange={(e) => setTargetSkill(e.currentTarget.value)}>
                {promotableSkills.map((sk) => (
                  <option key={sk.id} value={sk.id}>{sk.label}</option>
                ))}
              </select>
            </div>
            <div className="field">
              <label htmlFor={`${id}-rule`}>提炼后的通用避坑规则（写入目标 SKILL.md）</label>
              <input id={`${id}-rule`} type="text" value={ruleSummary} disabled={promoting} required
                placeholder="例如：在生成方法章节公式前必须先读取 MANUSCRIPT_BLACKBOARD.json 核对已锁定符号"
                onChange={(e) => setRuleSummary(e.currentTarget.value)} />
            </div>
          </div>
          <div className="workflow-actions">
            <button type="submit" className="button primary" disabled={promoting || !ruleSummary.trim()}>
              {promoting ? '正在晋升写入…' : '确认晋升至全局 Skill'}
            </button>
          </div>
          {promoteFeedback && <p className="model-config-saved" role="status">{promoteFeedback}</p>}
          {promoteError && <p className="form-error" role="alert">{promoteError}</p>}
        </form>
      )}
    </div>
  )
}
