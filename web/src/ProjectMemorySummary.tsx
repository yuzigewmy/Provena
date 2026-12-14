import { useEffect, useId, useRef, useState } from 'react'
import { t, templateLabel, useLocale } from './i18n'
import type { WorkbenchLanguage } from './i18n'
import { errorMessage, getProjectMemorySummary } from './projects'
import type { ProjectMemorySummary as MemorySummaryData, ProjectNextAction } from './projects'

export interface StoredLastEditPosition {
  path: string
  versionId: string
  line?: number
}

export function readLastEditPosition(projectId: string): StoredLastEditPosition | null {
  try {
    const raw = localStorage.getItem(`research.last-edit.${projectId}`)
    if (!raw) return null
    const parsed = JSON.parse(raw) as Partial<StoredLastEditPosition> | null
    if (!parsed || typeof parsed.path !== 'string' || typeof parsed.versionId !== 'string') return null
    const line = typeof parsed.line === 'number' && Number.isSafeInteger(parsed.line) && parsed.line >= 1
      ? parsed.line
      : undefined
    return { path: parsed.path, versionId: parsed.versionId, line }
  } catch {
    return null
  }
}

export function saveLastEditPosition(projectId: string, pos: StoredLastEditPosition) {
  try {
    localStorage.setItem(`research.last-edit.${projectId}`, JSON.stringify(pos))
  } catch {
    // Ignore storage quota restrictions.
  }
}

type MemoryState =
  | { kind: 'idle' }
  | { kind: 'loading'; data?: MemorySummaryData }
  | { kind: 'ready'; data: MemorySummaryData }
  | { kind: 'error'; message: string; data?: MemorySummaryData }

const workflowStatusLabels: Record<WorkbenchLanguage, Record<string, string>> = {
  'zh-CN': {
    READY: '就绪',
    QUEUED: '排队中',
    RUNNING: '运行中',
    WAITING_CONFIRMATION: '等待确认',
    WAITING_CHECKPOINT: '等待检查点确认',
    WAITING_TOPIC: '等待选定题目',
    RANGE_COMPLETED: '阶段区间已完成',
    PAUSING: '正在暂停',
    PAUSED: '已暂停',
    CANCELLING: '正在取消',
    SUCCEEDED: '已完成',
    COMPLETED: '已完成',
    IMPORTED: '导入的历史成果',
    FAILED: '失败',
    TIMED_OUT: '已超时',
    CANCELLED: '已取消',
    INTERRUPTED: '已中断',
  },
  en: {
    READY: 'Ready',
    QUEUED: 'Queued',
    RUNNING: 'Running',
    WAITING_CONFIRMATION: 'Awaiting Confirmation',
    WAITING_CHECKPOINT: 'Awaiting Checkpoint',
    WAITING_TOPIC: 'Awaiting Topic Selection',
    RANGE_COMPLETED: 'Stage Range Completed',
    PAUSING: 'Pausing',
    PAUSED: 'Paused',
    CANCELLING: 'Cancelling',
    SUCCEEDED: 'Completed',
    COMPLETED: 'Completed',
    IMPORTED: 'Imported History',
    FAILED: 'Failed',
    TIMED_OUT: 'Timed Out',
    CANCELLED: 'Cancelled',
    INTERRUPTED: 'Interrupted',
  },
}

const experimentDate = new Intl.DateTimeFormat('zh-CN', { dateStyle: 'short', timeStyle: 'short' })

export function ProjectMemorySummary({
  projectId,
  active = false,
  eventTick = 0,
  onRunNextAction,
}: {
  projectId: string
  active?: boolean
  eventTick?: number
  onRunNextAction?: (action: ProjectNextAction) => void
}) {
  const locale = useLocale()
  const en = locale === 'en'
  const headingId = useId()
  const [open, setOpen] = useState(false)
  const [attempt, setAttempt] = useState(0)
  const [state, setState] = useState<MemoryState>({ kind: 'idle' })
  const wasActiveRef = useRef(false)
  const loadedOnceRef = useRef(false)

  useEffect(() => {
    if (active && !wasActiveRef.current) {
      wasActiveRef.current = true
      if (loadedOnceRef.current) {
        setAttempt((v) => v + 1)
      }
      return
    }
    if (!active) {
      wasActiveRef.current = false
    }
  }, [active])

  useEffect(() => {
    if (!active && !open) return
    loadedOnceRef.current = true
    const controller = new AbortController()
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(10_000)])
    setState((prev) => ({ kind: 'loading', data: 'data' in prev ? prev.data : undefined }))
    void getProjectMemorySummary(projectId, signal).then((data) => {
      if (!controller.signal.aborted) setState({ kind: 'ready', data })
    }).catch((cause: unknown) => {
      if (!controller.signal.aborted) {
        setState((prev) => ({
          kind: 'error',
          message: errorMessage(cause),
          data: 'data' in prev ? prev.data : undefined,
        }))
      }
    })
    return () => controller.abort()
  }, [projectId, active, open, attempt, eventTick])

  const data = 'data' in state ? state.data : undefined
  const nextAction = data?.nextAction
  const storedLastEdit = nextAction?.kind === 'resumeFile' ? readLastEditPosition(projectId) : null
  const resumeLine = storedLastEdit && storedLastEdit.versionId === nextAction?.versionId ? storedLastEdit.line : undefined

  const primaryActionLabel = (() => {
    if (!nextAction) return ''
    switch (nextAction.kind) {
      case 'workflow':
        return en ? 'Open Workflow Run →' : '前往工作流审阅 →'
      case 'reviewEvidence':
        return en ? 'Review Evidence in Manuscript →' : '前往稿件复核证据 →'
      case 'resumeFile':
        return resumeLine
          ? (en ? `Resume Editing (Line ${resumeLine}) →` : `继续编辑（第 ${resumeLine} 行） →`)
          : (en ? 'Resume Editing File →' : '继续编辑最近文稿 →')
      case 'start':
      default:
        return en ? 'Start First Step →' : '开始首项操作 →'
    }
  })()

  const recommendedMethodology = data?.methodologyFiles?.filter((m) => m.present || m.recommended !== false) ?? []
  const extraMethodology = data?.methodologyFiles?.filter((m) => !m.present && m.recommended === false) ?? []

  return (
    <>
      {nextAction && onRunNextAction && (
        <section
          className={`workflow-bridge-banner${nextAction.kind === 'reviewEvidence' ? ' warn' : ''}`}
          aria-label={en ? 'Recommended next step' : '当前推荐下一步'}
          style={{ marginBlockEnd: '0.85rem' }}
        >
          <div className="workflow-bridge-copy">
            <strong>
              {nextAction.kind === 'workflow' && (en ? 'Next Decision · Workflow Awaiting Review' : '下一步决策 · 工作流待审阅')}
              {nextAction.kind === 'reviewEvidence' && (en ? 'Next Decision · Manuscript Evidence Needs Review' : '下一步决策 · 稿件证据需重看')}
              {nextAction.kind === 'resumeFile' && (en ? 'Continue Where You Left Off' : '继续上次未完的编辑')}
              {nextAction.kind === 'start' && (en ? 'Recommended First Action' : '推荐首项本地操作')}
            </strong>
            <span className="workflow-note">
              {nextAction.reason}
              {nextAction.path && (
                <> · <code>{nextAction.path}</code></>
              )}
              {nextAction.versionId && (
                <> ({en ? 'version' : '版本'} <code>{nextAction.versionId.slice(0, 8)}</code>)</>
              )}
              {(nextAction.line || resumeLine) ? (
                <> · {en ? `Line ${nextAction.line || resumeLine}` : `第 ${nextAction.line || resumeLine} 行`}</>
              ) : null}
            </span>
          </div>
          <button
            type="button"
            className="button primary"
            onClick={() => onRunNextAction({
              ...nextAction,
              line: nextAction.line || resumeLine,
            })}
          >
            {primaryActionLabel}
          </button>
        </section>
      )}
      <details
        className="project-memory-summary"
        aria-labelledby={headingId}
        onToggle={(event) => {
          if (event.target === event.currentTarget) setOpen(event.currentTarget.open)
        }}
      >
      <summary id={headingId}>{t(locale, 'panel.memorySummary')}</summary>
      <div className="project-memory-body">
        <div className="project-management-actions">
          <button
            className="button outline"
            type="button"
            disabled={state.kind === 'loading'}
            onClick={() => setAttempt((value) => value + 1)}
          >
            {state.kind === 'loading' ? '正在汇总…' : '刷新研究记忆'}
          </button>
        </div>
        {state.kind === 'error' && <p className="form-error" role="alert">{state.message}</p>}
        {data && (
          <>
            <dl className="project-memory-stats">
              <div>
                <dt>项目模板</dt>
                <dd>{templateLabel(locale, data.project.templateId)}</dd>
              </div>
              {data.reviewDefaults && (
                <>
                  <div>
                    <dt>最多审稿轮次</dt>
                    <dd>{data.reviewDefaults.maxRounds} 轮</dd>
                  </div>
                  <div>
                    <dt>目标分数</dt>
                    <dd>{data.reviewDefaults.targetScore} / 10 分</dd>
                  </div>
                </>
              )}
              <div>
                <dt>已核验文献</dt>
                <dd>{data.verifiedCitationCount} 篇</dd>
              </div>
              <div>
                <dt>已完成配对计算报告</dt>
                <dd>{data.completedComparisonCount} 份</dd>
              </div>
              <div>
                <dt>最近工作流</dt>
                <dd>
                  {data.latestWorkflow
                    ? `${workflowStatusLabels[locale][data.latestWorkflow.status] ?? data.latestWorkflow.status}（${data.latestWorkflow.succeededSteps}/${data.latestWorkflow.totalSteps} ${locale === 'en' ? 'steps' : '步'}）`
                    : (locale === 'en' ? 'No runs yet' : '暂无运行记录')}
                </dd>
              </div>
              <div>
                <dt>受影响论点</dt>
                <dd>{data.affectedClaims.length} 处</dd>
              </div>
              <div>
                <dt>缺证据稿件</dt>
                <dd>{data.missingEvidenceFiles.length} 份</dd>
              </div>
            </dl>
            {(data.project.goal || data.project.deliverables) && (
              <div className="project-memory-section">
                <h5>研究目标与交付</h5>
                {data.project.goal && <p className="project-management-help">目标：{data.project.goal}</p>}
                {data.project.deliverables && <p className="project-management-help">交付物：{data.project.deliverables}</p>}
              </div>
            )}
            <div className="project-memory-section">
              <h5>研究简报（research/brief.md）</h5>
              {data.researchBrief ? (
                <>
                  <p className="project-management-help">
                    版本 <code>{data.researchBrief.versionId.slice(0, 8)}</code> · SHA-256{' '}
                    <code title={data.researchBrief.sha256}>{data.researchBrief.sha256.slice(0, 8)}</code>
                    {data.researchBrief.truncated ? '（已截取前 800 字）' : ''}
                  </p>
                  <pre className="project-memory-brief" dir="auto">{data.researchBrief.excerpt}</pre>
                </>
              ) : (
                <p className="project-management-help">尚未在工作区保存 <code>research/brief.md</code> 研究简报。</p>
              )}
            </div>
            <div className="project-memory-section" aria-label="主张-证据账本">
              <h5>主张-证据账本（research/claim-ledger.md）</h5>
              {data.claimLedger ? (
                <>
                  <p className="project-management-help">
                    版本 <code>{data.claimLedger.versionId.slice(0, 8)}</code> · 共 {data.claimLedger.total} 条主张：
                    已证 {data.claimLedger.verified} · 待证 {data.claimLedger.pending} · 部分成立 {data.claimLedger.partial} · 已推翻 {data.claimLedger.refuted}
                    {data.claimLedger.unverifiedEvidenceCount > 0 && (
                      <> · <span className="project-memory-warn">{data.claimLedger.unverifiedEvidenceCount} 条已证缺证据</span></>
                    )}
                  </p>
                  {data.claimLedger.issues.length > 0 && (
                    <ul className="project-memory-chain" role="list">
                      {data.claimLedger.issues.map((issue) => (
                        <li key={`${issue.claimId}-${issue.line}`} className="project-memory-chain-item">
                          <div className="project-memory-chain-head">
                            <span className="project-memory-warn">证据核验异常</span>
                            <code>{issue.claimId}</code>
                            <span className="project-management-help">第 {issue.line} 行</span>
                          </div>
                          <p className="project-management-help">{issue.message}</p>
                        </li>
                      ))}
                    </ul>
                  )}
                </>
              ) : (
                <p className="project-management-help">
                  尚未建立 <code>research/claim-ledger.md</code>。可在「稿件与排版」新建文件中选用「主张-证据账本」模板，将核心论点与数据/文献版本逐条绑定。
                </p>
              )}
            </div>
            {data.methodologyFiles && data.methodologyFiles.length > 0 && (
              <div className="project-memory-section" aria-label="研究方法论文档就绪度">
                <h5>
                  研究方法论文档（{recommendedMethodology.filter((item) => item.present).length}/{recommendedMethodology.length} 推荐项已建立）
                </h5>
                <ul className="project-methodology-chips" role="list">
                  {recommendedMethodology.map((item) => (
                    <li key={item.id} data-present={item.present} title={item.path}>
                      <span>{item.label}</span>
                      <span className="project-methodology-state">{item.present ? '已建' : '待建'}</span>
                    </li>
                  ))}
                </ul>
                {extraMethodology.length > 0 && (
                  <details style={{ marginBlockStart: '0.45rem' }}>
                    <summary className="project-management-help" style={{ cursor: 'pointer' }}>
                      展开其余领域专项文档清单（{extraMethodology.length} 项）
                    </summary>
                    <ul className="project-methodology-chips" role="list" style={{ marginBlockStart: '0.35rem' }}>
                      {extraMethodology.map((item) => (
                        <li key={item.id} data-present={item.present} title={item.path}>
                          <span>{item.label}</span>
                          <span className="project-methodology-state">{item.present ? '已建' : '选配'}</span>
                        </li>
                      ))}
                    </ul>
                  </details>
                )}
              </div>
            )}
            <div className="project-memory-section">
              <h5>跨阶段证据来源链（{data.evidenceChain.length} 条）</h5>
              {data.evidenceChain.length === 0 ? (
                <p className="project-management-help">
                  暂无稿件配对指标或 PDF/DOI 文献关联记录。可在工作区稿件中选中文字绑定证据。
                </p>
              ) : (
                <ul className="project-memory-chain" role="list">
                  {data.evidenceChain.map((item) => (
                    <li key={`${item.kind}-${item.linkId}`} className="project-memory-chain-item">
                      <div className="project-memory-chain-head">
                        <span className="project-memory-badge">
                          {item.kind === 'comparison' ? '配对指标证据' : 'PDF/文献证据'}
                        </span>
                        <code>{item.manuscriptPath}</code>
                        <span className="project-management-help">
                          稿件版本 <code>{item.manuscriptVersionId.slice(0, 8)}</code>
                        </span>
                        {item.manuscriptOutdated && (
                          <span className="project-memory-warn">稿件已换版</span>
                        )}
                        {item.sourceChanged && (
                          <span className="project-memory-warn">来源已换版，请复核</span>
                        )}
                      </div>
                      <p className="project-memory-chain-source">{item.sourceSummary}</p>
                      {item.citationTitle && (
                        <p className="project-management-help">关联文献：{item.citationTitle}</p>
                      )}
                      <p className="project-management-help">稿件节选：<q dir="auto">{item.selectedText}</q></p>
                    </li>
                  ))}
                </ul>
              )}
            </div>
            <div className="project-memory-section" aria-label="来源换版受影响论点">
              <h5>来源换版受影响论点（{data.affectedClaims.length} 处）</h5>
              {data.affectedClaims.length === 0 ? (
                <p className="project-management-help">当前已绑定的数据表与 PDF 来源均未发生换版。</p>
              ) : (
                <ul className="project-memory-chain" role="list">
                  {data.affectedClaims.map((claim) => (
                    <li key={`affected-${claim.kind}-${claim.linkId}`} className="project-memory-chain-item">
                      <div className="project-memory-chain-head">
                        <span className="project-memory-warn">来源已换版 · 请按范围复验</span>
                        <code>{claim.manuscriptPath}</code>
                        <span className="project-management-help">
                          版本 <code>{claim.manuscriptVersionId.slice(0, 8)}</code>
                        </span>
                      </div>
                      <p className="project-memory-chain-source">{claim.impactReason}</p>
                      <p className="project-management-help">受影响论点：<q dir="auto">{claim.selectedText}</q></p>
                      <p className="project-management-help">{claim.suggestedAction}</p>
                    </li>
                  ))}
                </ul>
              )}
            </div>
            <div className="project-memory-section" aria-label="结构化实验记录">
              <h5>结构化实验记录（{data.experimentLogs.length} 条）</h5>
              {data.experimentLogs.length === 0 ? (
                <p className="project-management-help">
                  暂无已完成或失败的配对计算与受限本机脚本执行记录。
                </p>
              ) : (
                <div className="project-memory-table-wrap">
                  <table className="project-memory-table" aria-label="结构化实验记录表">
                    <thead>
                      <tr>
                        <th scope="col">类型</th>
                        <th scope="col">说明 / 脚本路径</th>
                        <th scope="col">状态</th>
                        <th scope="col">输入 SHA-256</th>
                        <th scope="col">关键指标 / 退出码</th>
                        <th scope="col">时间</th>
                      </tr>
                    </thead>
                    <tbody>
                      {data.experimentLogs.map((log) => {
                        const timestamp = log.finishedAt || log.createdAt
                        const parsedTime = Date.parse(timestamp)
                        return (
                          <tr key={`${log.kind}-${log.id}`} data-experiment-log-kind={log.kind}>
                            <td>
                              <span className="project-memory-badge">
                                {log.kind === 'comparison' ? '配对计算' : '受限脚本'}
                              </span>
                            </td>
                            <td dir="auto">{log.title}</td>
                            <td>
                              <span className={log.status === 'SUCCEEDED' ? 'project-memory-badge' : 'project-memory-warn'}>
                                {workflowStatusLabels[locale][log.status] ?? log.status}
                              </span>
                            </td>
                            <td>
                              {log.inputPath && <code className="project-memory-path">{log.inputPath}</code>}
                              {log.inputSha256 && (
                                <code title={log.inputSha256}> {log.inputSha256.slice(0, 8)}</code>
                              )}
                            </td>
                            <td dir="auto">{log.metric}</td>
                            <td>
                              <time dateTime={timestamp}>
                                {Number.isFinite(parsedTime) ? experimentDate.format(new Date(parsedTime)) : timestamp}
                              </time>
                            </td>
                          </tr>
                        )
                      })}
                    </tbody>
                  </table>
                </div>
              )}
            </div>
            <div className="project-memory-section" aria-label="缺证据提醒">
              <h5>缺证据提醒（{data.missingEvidenceFiles.length} 份）</h5>
              {data.missingEvidenceFiles.length === 0 ? (
                <p className="project-management-help">已保存 Markdown 稿件均已关联证据来源或已核验文献。</p>
              ) : (
                <ul className="project-memory-chain" role="list">
                  {data.missingEvidenceFiles.map((file) => (
                    <li key={file.path} className="project-memory-chain-item" data-missing-evidence-path={file.path}>
                      <div className="project-memory-chain-head">
                        <span className="project-memory-warn">缺证据提醒</span>
                        <code>{file.path}</code>
                        <span className="project-management-help">
                          版本 <code>{file.versionId.slice(0, 8)}</code> · SHA-256 <code>{file.sha256.slice(0, 8)}</code>
                        </span>
                      </div>
                      <p className="project-management-help">{file.reason}</p>
                    </li>
                  ))}
                </ul>
              )}
            </div>
          </>
        )}
      </div>
    </details>
    </>
  )
}
