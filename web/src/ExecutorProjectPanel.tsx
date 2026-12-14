import { useCallback, useEffect, useState } from 'react'
import type { FormEvent } from 'react'
import {
  getProjectBlackboard,
  getProjectHITLMode,
  getProjectLessons,
  listExecutorRuns,
  listProjectRevisionTickets,
  promoteProjectLesson,
  saveProjectBlackboard,
  setProjectHITLMode,
} from './executorApi'
import type {
  HITLMode,
  LessonEntry,
  ManuscriptBlackboard,
  ResearchContext,
  RevisionTicket,
} from './executorApi'
import { ExecutorTraceDrawer } from './ExecutorTraceDrawer'
import { errorMessage } from './projects'
import './executor-ui.css'

type DrawerTab = 'trace' | 'blackboard' | 'tickets' | 'lessons' | null

const HITL_OPTIONS: ReadonlyArray<{ mode: HITLMode; label: string; desc: string }> = [
  {
    mode: 'co-pilot',
    label: 'Co-Pilot',
    desc: '默认模式：在三道不可外包人类检查点（选题品味 / 数据图表核查 / 核心贡献边界）暂停确认，其余常规步骤自动推进。',
  },
  {
    mode: 'gate-auto',
    label: 'Gate-Auto',
    desc: '过夜自动：自动串联写作与多轮审修；触发 4 类 SmartPause 熔断（连修≥2次失败 / 核心主张证伪 / 审稿停滞≥2轮 / 预算触顶）自动挂起唤醒。',
  },
  {
    mode: 'step-by-step',
    label: 'Step-by-Step',
    desc: '逐段精雕：每完成任意单个工作流步骤即暂停，等待人工审阅与批注后再推进下一步。',
  },
]

const TICKET_BADGE: Readonly<Record<string, { label: string; cls: string }>> = {
  prose_only: { label: 'prose_only（禁改表格数据）', cls: 'accent' },
  rerun_experiment: { label: 'rerun_experiment（需补实验）', cls: 'warn' },
  update_contract_ledger: { label: 'update_contract_ledger（收缩主张）', cls: 'ok' },
}

export function ExecutorProjectPanel({ projectId, onOpenResearchContext }: {
  projectId: string
  onOpenResearchContext?: (ctx: ResearchContext) => void
}) {
  const [hitlMode, setHitlMode] = useState<HITLMode>('co-pilot')
  const [hitlBusy, setHitlBusy] = useState(false)
  const [hitlNotice, setHitlNotice] = useState('')
  const [hitlError, setHitlError] = useState('')
  const [activeTab, setActiveTab] = useState<DrawerTab>(null)
  const [runCount, setRunCount] = useState(0)

  // Blackboard state
  const [bb, setBb] = useState<ManuscriptBlackboard>({ notation_table: [], locked_terms: [], canonical_metrics: [] })
  const [bbSha, setBbSha] = useState('')
  const [bbBusy, setBbBusy] = useState(false)
  const [bbMsg, setBbMsg] = useState('')
  const [newSymbol, setNewSymbol] = useState('')
  const [newMeaning, setNewMeaning] = useState('')
  const [newTerm, setNewTerm] = useState('')
  const [newTermEn, setNewTermEn] = useState('')
  const [newMetricLabel, setNewMetricLabel] = useState('')
  const [newMetricVal, setNewMetricVal] = useState('')

  // Revision tickets & Lessons state
  const [tickets, setTickets] = useState<RevisionTicket[]>([])
  const [lessons, setLessons] = useState<LessonEntry[]>([])
  const [allowedSkills, setAllowedSkills] = useState<string[]>([])
  const [promoteSkill, setPromoteSkill] = useState('section-drafting')
  const [promoteBusy, setPromoteBusy] = useState(false)
  const [promoteMsg, setPromoteMsg] = useState('')

  // Load lightweight summary counts + HITL mode on mount and refresh periodically while visible
  useEffect(() => {
    const controller = new AbortController()
    const sig = controller.signal
    const refreshSummary = () => {
      if (sig.aborted || document.hidden) return
      void listExecutorRuns(projectId, 20, sig)
        .then((res) => { if (!sig.aborted) setRunCount(res.items?.length ?? 0) })
        .catch(() => {})
      void listProjectRevisionTickets(projectId, undefined, sig)
        .then((res) => { if (!sig.aborted) setTickets(res.items ?? []) })
        .catch(() => {})
      void getProjectLessons(projectId, sig)
        .then((res) => {
          if (!sig.aborted) {
            setLessons(res.entries ?? [])
            setAllowedSkills(res.allowedSkills ?? [])
            if (res.allowedSkills?.length && !res.allowedSkills.includes(promoteSkill)) {
              setPromoteSkill(res.allowedSkills[0])
            }
          }
        })
        .catch(() => {})
    }
    void getProjectHITLMode(projectId, sig)
      .then((res) => { if (!sig.aborted) setHitlMode(res.hitlMode) })
      .catch(() => {})
    void getProjectBlackboard(projectId, sig)
      .then((res) => {
        if (!sig.aborted) {
          setBb(res.blackboard)
          setBbSha(res.sha256)
        }
      })
      .catch(() => {})
    refreshSummary()
    const timer = window.setInterval(refreshSummary, 8_000)
    const onFocus = () => refreshSummary()
    window.addEventListener('focus', onFocus)
    return () => {
      window.clearInterval(timer)
      window.removeEventListener('focus', onFocus)
      controller.abort()
    }
  }, [projectId])

  const loadBlackboard = useCallback(async (signal?: AbortSignal) => {
    try {
      const res = await getProjectBlackboard(projectId, signal)
      if (!signal?.aborted) {
        setBb(res.blackboard)
        setBbSha(res.sha256)
      }
    } catch { /* ignore */ }
  }, [projectId])

  useEffect(() => {
    if (activeTab === 'blackboard') {
      const controller = new AbortController()
      void loadBlackboard(controller.signal)
      return () => controller.abort()
    }
    if (activeTab === 'tickets') {
      const controller = new AbortController()
      void listProjectRevisionTickets(projectId, undefined, controller.signal)
        .then((res) => { if (!controller.signal.aborted) setTickets(res.items ?? []) })
        .catch(() => {})
      return () => controller.abort()
    }
    if (activeTab === 'lessons') {
      const controller = new AbortController()
      void getProjectLessons(projectId, controller.signal)
        .then((res) => {
          if (!controller.signal.aborted) {
            setLessons(res.entries ?? [])
            setAllowedSkills(res.allowedSkills ?? [])
            if (res.allowedSkills?.length && !res.allowedSkills.includes(promoteSkill)) {
              setPromoteSkill(res.allowedSkills[0])
            }
          }
        })
        .catch(() => {})
      return () => controller.abort()
    }
  }, [activeTab, projectId, loadBlackboard, promoteSkill])

  async function handleSelectHITL(mode: HITLMode) {
    if (mode === hitlMode || hitlBusy) return
    setHitlBusy(true)
    setHitlError('')
    setHitlNotice('')
    try {
      const res = await setProjectHITLMode(projectId, mode)
      setHitlMode(res.hitlMode)
      const matched = HITL_OPTIONS.find((o) => o.mode === res.hitlMode)
      setHitlNotice(`已切换协同档位：${matched?.label ?? res.hitlMode}（${matched?.desc ?? ''}）`)
    } catch (cause) {
      setHitlError(errorMessage(cause))
    } finally {
      setHitlBusy(false)
    }
  }

  async function persistBlackboard(next: ManuscriptBlackboard, msg: string) {
    setBbBusy(true)
    setBbMsg('')
    try {
      const res = await saveProjectBlackboard(projectId, next)
      setBb(res.blackboard)
      setBbSha(res.sha256)
      setBbMsg(msg)
    } catch (cause) {
      setBbMsg(`保存失败：${errorMessage(cause)}`)
    } finally {
      setBbBusy(false)
    }
  }

  function handleAddSymbol(e: FormEvent) {
    e.preventDefault()
    if (!newSymbol.trim() || !newMeaning.trim()) return
    const next: ManuscriptBlackboard = {
      ...bb,
      notation_table: [...bb.notation_table, { symbol: newSymbol.trim(), meaning: newMeaning.trim() }],
    }
    setNewSymbol('')
    setNewMeaning('')
    void persistBlackboard(next, '已锁入跨节数学符号到全稿黑板。')
  }

  function handleAddTerm(e: FormEvent) {
    e.preventDefault()
    if (!newTerm.trim()) return
    const next: ManuscriptBlackboard = {
      ...bb,
      locked_terms: [...bb.locked_terms, { canonical: newTerm.trim(), english: newTermEn.trim() || undefined }],
    }
    setNewTerm('')
    setNewTermEn('')
    void persistBlackboard(next, '已锁入标准双语术语到全稿黑板。')
  }

  function handleAddMetric(e: FormEvent) {
    e.preventDefault()
    if (!newMetricLabel.trim() || !newMetricVal.trim()) return
    const next: ManuscriptBlackboard = {
      ...bb,
      canonical_metrics: [...bb.canonical_metrics, { label: newMetricLabel.trim(), value: newMetricVal.trim() }],
    }
    setNewMetricLabel('')
    setNewMetricVal('')
    void persistBlackboard(next, '已锁入核心实验数值真值到全稿黑板。')
  }

  async function handlePromoteLesson(entry: LessonEntry) {
    if (!window.confirm(`确认将此项目避坑经验正式晋升至全局 Skill「${promoteSkill}」？\n\n触发问题：${entry.trigger}\n有效修复：${entry.fix}`)) {
      return
    }
    setPromoteBusy(true)
    setPromoteMsg('')
    try {
      const res = await promoteProjectLesson(projectId, {
        targetSkill: promoteSkill,
        title: entry.trigger.slice(0, 80),
        ruleBody: `- **场景/步骤**：${entry.step}\n- **避坑约束**：${entry.fix}`,
      })
      setPromoteMsg(`${res.message}（目标：.agents/skills/${res.targetSkill}/SKILL.md）`)
    } catch (cause) {
      setPromoteMsg(`晋升失败：${errorMessage(cause)}`)
    } finally {
      setPromoteBusy(false)
    }
  }

  const bbCount = bb.notation_table.length + bb.locked_terms.length + bb.canonical_metrics.length
  const toggleTab = (tab: Exclude<DrawerTab, null>) => setActiveTab((cur) => (cur === tab ? null : tab))

  return (
    <section className="executor-compact-panel" aria-label="项目执行控制与质量门禁">
      <div className="executor-compact-bar">
        <div className="hitl-mode-switcher" role="group" aria-label="选择人机协同模式">
          {HITL_OPTIONS.map((opt) => (
            <button
              key={opt.mode}
              type="button"
              className={`hitl-mode-btn${hitlMode === opt.mode ? ' active' : ''}`}
              aria-pressed={hitlMode === opt.mode}
              disabled={hitlBusy}
              title={opt.desc}
              onClick={() => void handleSelectHITL(opt.mode)}
            >
              {opt.label}
            </button>
          ))}
        </div>

        <div className="executor-chip-group" role="group" aria-label="按需展开审计与约束面板">
          <button
            type="button"
            className={`executor-chip${activeTab === 'trace' ? ' active' : ''}`}
            aria-expanded={activeTab === 'trace'}
            onClick={() => toggleTab('trace')}
          >
            执行轨迹 ({runCount})
          </button>
          <button
            type="button"
            className={`executor-chip${activeTab === 'blackboard' ? ' active' : ''}`}
            aria-expanded={activeTab === 'blackboard'}
            onClick={() => toggleTab('blackboard')}
          >
            全稿黑板 ({bbCount})
          </button>
          <button
            type="button"
            className={`executor-chip${activeTab === 'tickets' ? ' active' : ''}`}
            aria-expanded={activeTab === 'tickets'}
            onClick={() => toggleTab('tickets')}
          >
            审稿工单 ({tickets.length})
          </button>
          <button
            type="button"
            className={`executor-chip${activeTab === 'lessons' ? ' active' : ''}`}
            aria-expanded={activeTab === 'lessons'}
            onClick={() => toggleTab('lessons')}
          >
            避坑经验 ({lessons.length})
          </button>
        </div>
      </div>

      {hitlNotice && <p className="model-config-saved" role="status" style={{ margin: 0, fontSize: '0.78rem' }}>{hitlNotice}</p>}
      {hitlError && <p className="form-error" role="alert" style={{ margin: 0, fontSize: '0.78rem' }}>{hitlError}</p>}

      {activeTab === 'trace' && (
        <div className="executor-drawer-body">
          <ExecutorTraceDrawer projectId={projectId} embedded onCountChange={setRunCount} />
        </div>
      )}

      {activeTab === 'blackboard' && (
        <div className="executor-drawer-body">
          <p className="model-connection-note" style={{ margin: 0 }}>
            每次分节写作与审修前自动投射到沙箱 <code>.provena/MANUSCRIPT_BLACKBOARD.json</code>，出沙箱后由 <code>check_manuscript.py --blackboard</code> 强制核对跨节漂移。
            {bbSha && <> 当前摘要：<code>{bbSha.slice(0, 12)}</code></>}
          </p>
          {bbMsg && <p className="model-config-saved" role="status">{bbMsg}</p>}
          <div className="blackboard-grid">
            <div className="blackboard-card">
              <h5>数学符号表（notation_table）</h5>
              {bb.notation_table.map((item, i) => (
                <div key={`${item.symbol}-${i}`} style={{ display: 'flex', justifyContent: 'space-between', gap: '0.4rem' }}>
                  <span><code>{item.symbol}</code> — {item.meaning}</span>
                  <button
                    type="button"
                    className="button outline ccswitch-mini-btn"
                    disabled={bbBusy}
                    onClick={() => void persistBlackboard({
                      ...bb,
                      notation_table: bb.notation_table.filter((_, idx) => idx !== i),
                    }, '已移除符号条目。')}
                  >
                    移除
                  </button>
                </div>
              ))}
              <form onSubmit={handleAddSymbol} style={{ display: 'flex', gap: '0.35rem', flexWrap: 'wrap' }}>
                <input style={{ flex: '1 1 4rem' }} value={newSymbol} onChange={(e) => setNewSymbol(e.target.value)} placeholder="符号如 Q" />
                <input style={{ flex: '2 1 8rem' }} value={newMeaning} onChange={(e) => setNewMeaning(e.target.value)} placeholder="含义如模块度" />
                <button type="submit" className="button outline ccswitch-mini-btn" disabled={bbBusy}>+ 锁定</button>
              </form>
            </div>

            <div className="blackboard-card">
              <h5>锁定双语术语（locked_terms）</h5>
              {bb.locked_terms.map((item, i) => (
                <div key={`${item.canonical}-${i}`} style={{ display: 'flex', justifyContent: 'space-between', gap: '0.4rem' }}>
                  <span><strong>{item.canonical}</strong>{item.english ? ` (${item.english})` : ''}</span>
                  <button
                    type="button"
                    className="button outline ccswitch-mini-btn"
                    disabled={bbBusy}
                    onClick={() => void persistBlackboard({
                      ...bb,
                      locked_terms: bb.locked_terms.filter((_, idx) => idx !== i),
                    }, '已移除术语条目。')}
                  >
                    移除
                  </button>
                </div>
              ))}
              <form onSubmit={handleAddTerm} style={{ display: 'flex', gap: '0.35rem', flexWrap: 'wrap' }}>
                <input style={{ flex: '1 1 6rem' }} value={newTerm} onChange={(e) => setNewTerm(e.target.value)} placeholder="规范中文术语" />
                <input style={{ flex: '1 1 6rem' }} value={newTermEn} onChange={(e) => setNewTermEn(e.target.value)} placeholder="English (可选)" />
                <button type="submit" className="button outline ccswitch-mini-btn" disabled={bbBusy}>+ 锁定</button>
              </form>
            </div>

            <div className="blackboard-card">
              <h5>核心指标真值（canonical_metrics）</h5>
              {bb.canonical_metrics.map((item, i) => (
                <div key={`${item.label}-${i}`} style={{ display: 'flex', justifyContent: 'space-between', gap: '0.4rem' }}>
                  <span>{item.label}: <code>{item.value}{item.unit ? ` ${item.unit}` : ''}</code></span>
                  <button
                    type="button"
                    className="button outline ccswitch-mini-btn"
                    disabled={bbBusy}
                    onClick={() => void persistBlackboard({
                      ...bb,
                      canonical_metrics: bb.canonical_metrics.filter((_, idx) => idx !== i),
                    }, '已移除真值条目。')}
                  >
                    移除
                  </button>
                </div>
              ))}
              <form onSubmit={handleAddMetric} style={{ display: 'flex', gap: '0.35rem', flexWrap: 'wrap' }}>
                <input style={{ flex: '1 1 6rem' }} value={newMetricLabel} onChange={(e) => setNewMetricLabel(e.target.value)} placeholder="指标名如 F1" />
                <input style={{ flex: '1 1 5rem' }} value={newMetricVal} onChange={(e) => setNewMetricVal(e.target.value)} placeholder="真值如 0.842" />
                <button type="submit" className="button outline ccswitch-mini-btn" disabled={bbBusy}>+ 锁定</button>
              </form>
            </div>
          </div>
        </div>
      )}

      {activeTab === 'tickets' && (
        <div className="executor-drawer-body">
          {tickets.length === 0 ? (
            <p className="model-connection-note" style={{ margin: 0 }}>
              暂无编译工单。完成一次盲审或多轮审稿后，系统会自动将原始审稿意见归类为 <code>prose_only</code> / <code>rerun_experiment</code> / <code>update_contract_ledger</code>，防行文改稿捏造实验数据。
            </p>
          ) : (
            <ul className="trace-run-list">
              {tickets.map((tk) => {
                const badge = TICKET_BADGE[tk.category] ?? { label: tk.category, cls: '' }
                const statusCls = tk.recheckStatus === 'verified' ? 'ok' : tk.recheckStatus === 'blocked' ? 'warn' : ''
                const unlocatable = tk.targetStatus === 'ambiguous' || tk.targetStatus === 'unresolved' || !tk.sourceVersionId
                return (
                  <li key={tk.ticketId} className="trace-run-item">
                    <div className="trace-badges">
                      <span className={`trace-pill ${badge.cls}`}>{badge.label}</span>
                      {tk.roundNumber ? <span className="trace-pill">Round {tk.roundNumber}</span> : null}
                      {tk.sourceVersionId ? <span className="trace-pill" title={tk.sourceVersionId}>版本 {tk.sourceVersionId.slice(0, 8)}</span> : null}
                      {tk.targetStatus === 'historical' && <span className="trace-pill warn">历史稿件版本</span>}
                      {unlocatable && <span className="trace-pill warn">需人工核对原评审</span>}
                      <span className="trace-pill">Line {tk.lineStart}</span>
                      <span className={`trace-pill ${statusCls}`}>{tk.recheckStatus}</span>
                    </div>
                    <div style={{ fontSize: '0.8rem' }}>
                      {tk.quote && <div className="model-connection-note" style={{ marginBottom: '0.2rem' }}>原文摘录：<code>{tk.quote}</code></div>}
                      <strong>问题：</strong>{tk.finding}<br />
                      <strong>建议：</strong>{tk.suggestion}
                    </div>
                    {onOpenResearchContext && (
                      <div className="ccswitch-actions" style={{ marginTop: '0.35rem' }}>
                        {unlocatable ? (
                          <button
                            type="button"
                            className="button outline ccswitch-mini-btn"
                            onClick={() => onOpenResearchContext({
                              kind: 'ticket',
                              ticketId: tk.ticketId,
                              reviewRunId: tk.reviewId || tk.reviewRunId,
                              reviewKind: tk.reviewKind,
                              category: 'open_review',
                            })}
                          >
                            缺少唯一版本定位 · 打开原评审人工核对 →
                          </button>
                        ) : tk.category === 'prose_only' ? (
                          <button
                            type="button"
                            className="button outline ccswitch-mini-btn"
                            onClick={() => onOpenResearchContext({
                              kind: 'ticket',
                              ticketId: tk.ticketId,
                              versionId: tk.sourceVersionId,
                              path: tk.sourcePath,
                              line: tk.lineStart,
                              startByte: tk.startByte,
                              endByte: tk.endByte,
                              reviewRunId: tk.reviewId || tk.reviewRunId,
                              reviewKind: tk.reviewKind,
                              findingNumber: tk.findingNumber,
                              category: 'prose_only',
                              promptDraft: tk.suggestion,
                            })}
                          >
                            定位原句改表述（禁改数据） →
                          </button>
                        ) : tk.category === 'rerun_experiment' ? (
                          <button
                            type="button"
                            className="button outline ccswitch-mini-btn"
                            onClick={() => onOpenResearchContext({
                              kind: 'ticket',
                              ticketId: tk.ticketId,
                              versionId: tk.sourceVersionId,
                              reviewRunId: tk.reviewId || tk.reviewRunId,
                              category: 'rerun_experiment',
                              promptDraft: `[审稿工单 #${tk.findingNumber} · 补实验] ${tk.suggestion}`,
                            })}
                          >
                            前往实验与计算补实验 →
                          </button>
                        ) : (
                          <button
                            type="button"
                            className="button outline ccswitch-mini-btn"
                            onClick={() => onOpenResearchContext({
                              kind: 'ticket',
                              ticketId: tk.ticketId,
                              versionId: tk.sourceVersionId,
                              path: 'research/claim-ledger.md',
                              line: tk.lineStart,
                              reviewRunId: tk.reviewId || tk.reviewRunId,
                              category: 'update_contract_ledger',
                              promptDraft: `[审稿工单 #${tk.findingNumber} · 收缩主张] 请协助在主张账本与正文中限定结论适用边界：${tk.suggestion}`,
                            })}
                          >
                            前往主张账本收缩主张 →
                          </button>
                        )}
                      </div>
                    )}
                  </li>
                )
              })}
            </ul>
          )}
        </div>
      )}

      {activeTab === 'lessons' && (
        <div className="executor-drawer-body">
          <div className="ccswitch-actions" style={{ alignItems: 'center' }}>
            <span className="model-connection-note">晋升目标 Skill：</span>
            <select value={promoteSkill} onChange={(e) => setPromoteSkill(e.target.value)} style={{ fontSize: '0.78rem', padding: '0.25rem 0.45rem' }}>
              {(allowedSkills.length ? allowedSkills : ['section-drafting', 'academic-paper', 'lit-synthesis', 'manuscript-audit', 'publication-figure']).map((sk) => (
                <option key={sk} value={sk}>.agents/skills/{sk}/SKILL.md</option>
              ))}
            </select>
          </div>
          {promoteMsg && <p className="model-config-saved" role="status">{promoteMsg}</p>}
          {lessons.length === 0 ? (
            <p className="model-connection-note" style={{ margin: 0 }}>
              当本项目触发门禁热修（<code>--resume</code>）或复杂修复后，成功经验会自动沉淀到 <code>research/lessons-learned.md</code>（仅限当前项目生效），需经您人工审核后方可晋升到全局 Skill。
            </p>
          ) : (
            lessons.map((entry, idx) => (
              <div key={`${entry.timestamp}-${idx}`} className="lesson-card">
                <div className="trace-run-header">
                  <div className="trace-badges">
                    <strong>{entry.step || '通用步骤'}</strong>
                    <span className="trace-pill">{entry.timestamp}</span>
                  </div>
                  <button
                    type="button"
                    className="button outline ccswitch-mini-btn"
                    disabled={promoteBusy}
                    onClick={() => void handlePromoteLesson(entry)}
                  >
                    人工审核并晋升为全局 Skill
                  </button>
                </div>
                <div><strong>触发问题：</strong>{entry.trigger}</div>
                <div><strong>有效修复：</strong>{entry.fix}</div>
              </div>
            ))
          )}
        </div>
      )}
    </section>
  )
}
