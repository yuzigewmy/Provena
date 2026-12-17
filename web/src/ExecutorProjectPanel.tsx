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
    label: '关键节点确认',
    desc: '推荐模式：在选题品味、数据图表核查与核心贡献边界三处关键节点暂停请您拍板，其余常规步骤自动推进。',
  },
  {
    mode: 'gate-auto',
    label: '全自动推进',
    desc: '连续自动串联写作与多轮审修；遇到连续修复失败、核心假设受阻、审稿分数停滞或预算触顶时自动暂停提醒。',
  },
  {
    mode: 'step-by-step',
    label: '逐步骤精修',
    desc: '每完成单个工作流步骤即暂停，由您审阅产物后再进入下一步。',
  },
]

const TICKET_BADGE: Readonly<Record<string, { label: string; cls: string }>> = {
  prose_only: { label: '文字润色（锁定实验数据）', cls: 'accent' },
  rerun_experiment: { label: '需补充实验或检验', cls: 'warn' },
  update_contract_ledger: { label: '收紧结论适用边界', cls: 'ok' },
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
            运行日志 ({runCount})
          </button>
          <button
            type="button"
            className={`executor-chip${activeTab === 'blackboard' ? ' active' : ''}`}
            aria-expanded={activeTab === 'blackboard'}
            onClick={() => toggleTab('blackboard')}
          >
            术语与符号锁定 ({bbCount})
          </button>
          <button
            type="button"
            className={`executor-chip${activeTab === 'tickets' ? ' active' : ''}`}
            aria-expanded={activeTab === 'tickets'}
            onClick={() => toggleTab('tickets')}
          >
            审稿修订清单 ({tickets.length})
          </button>
          <button
            type="button"
            className={`executor-chip${activeTab === 'lessons' ? ' active' : ''}`}
            aria-expanded={activeTab === 'lessons'}
            onClick={() => toggleTab('lessons')}
          >
            写作偏好沉淀 ({lessons.length})
          </button>
        </div>
      </div>

      {hitlNotice && <p className="model-config-saved executor-compact-msg" role="status">{hitlNotice}</p>}
      {hitlError && <p className="form-error executor-compact-msg" role="alert">{hitlError}</p>}

      {activeTab === 'trace' && (
        <div className="executor-drawer-body">
          <ExecutorTraceDrawer projectId={projectId} embedded onCountChange={setRunCount} />
        </div>
      )}

      {activeTab === 'blackboard' && (
        <div className="executor-drawer-body">
          <p className="model-connection-note" title={bbSha ? `快照摘要: ${bbSha}` : undefined}>
            在此锁定的数学符号、中英专业术语与核心实验数值，将在全稿分节撰写与多轮修改中强制保持一致，防止跨章节符号漂移或误改实测指标。
          </p>
          {bbMsg && <p className="model-config-saved" role="status">{bbMsg}</p>}
          <div className="blackboard-grid">
            <div className="blackboard-card">
              <h5>跨章节数学符号统一</h5>
              {bb.notation_table.map((item, i) => (
                <div key={`${item.symbol}-${i}`} className="blackboard-item-row">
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
              <form onSubmit={handleAddSymbol} className="blackboard-add-form">
                <input className="blackboard-input-sm" value={newSymbol} onChange={(e) => setNewSymbol(e.target.value)} placeholder="符号如 Q" />
                <input className="blackboard-input-lg" value={newMeaning} onChange={(e) => setNewMeaning(e.target.value)} placeholder="含义如模块度" />
                <button type="submit" className="button outline ccswitch-mini-btn" disabled={bbBusy}>+ 锁定</button>
              </form>
            </div>

            <div className="blackboard-card">
              <h5>核心中英术语统一</h5>
              {bb.locked_terms.map((item, i) => (
                <div key={`${item.canonical}-${i}`} className="blackboard-item-row">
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
              <form onSubmit={handleAddTerm} className="blackboard-add-form">
                <input className="blackboard-input-md" value={newTerm} onChange={(e) => setNewTerm(e.target.value)} placeholder="规范中文术语" />
                <input className="blackboard-input-md" value={newTermEn} onChange={(e) => setNewTermEn(e.target.value)} placeholder="English (可选)" />
                <button type="submit" className="button outline ccswitch-mini-btn" disabled={bbBusy}>+ 锁定</button>
              </form>
            </div>

            <div className="blackboard-card">
              <h5>核心实验指标真值锁定</h5>
              {bb.canonical_metrics.map((item, i) => (
                <div key={`${item.label}-${i}`} className="blackboard-item-row">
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
              <form onSubmit={handleAddMetric} className="blackboard-add-form">
                <input className="blackboard-input-md" value={newMetricLabel} onChange={(e) => setNewMetricLabel(e.target.value)} placeholder="指标名如 F1" />
                <input className="blackboard-input-sm" value={newMetricVal} onChange={(e) => setNewMetricVal(e.target.value)} placeholder="真值如 0.842" />
                <button type="submit" className="button outline ccswitch-mini-btn" disabled={bbBusy}>+ 锁定</button>
              </form>
            </div>
          </div>
        </div>
      )}

      {activeTab === 'tickets' && (
        <div className="executor-drawer-body">
          {tickets.length === 0 ? (
            <p className="model-connection-note">
              暂无待处理审稿项。完成模拟审稿后，系统会自动区分「纯文字润色（锁定实验数据）」「需补充实验」与「收紧结论边界」，避免改稿时误篡改实测结果。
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
                    <div className="ticket-detail-copy">
                      {tk.quote && <div className="model-connection-note ticket-quote-line">原文摘录：<code>{tk.quote}</code></div>}
                      <strong>问题：</strong>{tk.finding}<br />
                      <strong>建议：</strong>{tk.suggestion}
                    </div>
                    {onOpenResearchContext && (
                      <div className="ccswitch-actions ticket-action-row">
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
          <div className="ccswitch-actions lessons-toolbar">
            <span className="model-connection-note">晋升目标 Skill：</span>
            <select className="executor-compact-select" value={promoteSkill} onChange={(e) => setPromoteSkill(e.target.value)}>
              {(allowedSkills.length ? allowedSkills : ['section-drafting', 'academic-paper', 'lit-synthesis', 'manuscript-audit', 'publication-figure']).map((sk) => (
                <option key={sk} value={sk}>.agents/skills/{sk}/SKILL.md</option>
              ))}
            </select>
          </div>
          {promoteMsg && <p className="model-config-saved" role="status">{promoteMsg}</p>}
          {lessons.length === 0 ? (
            <p className="model-connection-note">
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
