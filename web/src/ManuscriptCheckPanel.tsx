import { useEffect, useId, useRef, useState } from 'react'
import { t, useLocale } from './i18n'
import { errorMessage, request } from './projects'
import type { Document } from './workspace'

type CheckStage = 'plan' | 'draft' | 'final'
type SeverityFilter = 'all' | 'error' | 'warning' | 'info'

const checkStages: ReadonlyArray<readonly [CheckStage, string]> = [
  ['plan', '规划'],
  ['draft', '初稿'],
  ['final', '终稿'],
]

const severityLabels: Record<string, string> = {
  error: '错误',
  warning: '警告',
  info: '提示',
}

const ruleLabels: Record<string, string> = {
  section_missing: '缺少章节',
  placeholder: '待补标记',
  duplicate_caption: '重复题注',
  caption_sequence_gap: '图号跳号',
  caption_unreferenced: '孤儿图表',
  heading_level_jump: '标题跳级',
  citation_missing: '未登记引文',
  length_short: '篇幅偏短',
  overclaim_warning: '过强断言',
  evidence_source_changed: '来源换版',
  evidence_number_mismatch: '数值不符',
  evidence_multiple_numbers: '多数字需人工确认',
  claim_ledger_unverified: '账本缺证据',
  claim_ledger_pending: '账本待证',
}

interface PaperCheckSection {
  name: string
  found: boolean
  required: boolean
  line?: number
}

interface PaperCheckDiagnostic {
  line: number
  severity: string
  rule: string
  message: string
}

interface PaperCheckClaimLedger {
  path: string
  total: number
  verified: number
  pending: number
  partial: number
  refuted: number
  unverifiedEvidenceCount: number
}

const evidenceMetricLabels: Record<string, string> = {
  baselineMean: '基线均值',
  variantMean: '方案均值',
  meanDifference: '平均差',
}

export interface EvidenceReviewItem {
  sourceLinkId: string
  sourceVersionId: string
  sourcePath: string
  inputPath?: string
  inputVersionId: string
  taskId: string
  metric: string
  value: string
  text: string
  match: 'unique' | 'multiple' | 'missing' | string
  sourceChanged: boolean
  startByte?: number
  endByte?: number
  line?: number
}

export interface EvidenceReviewSummary {
  linked: number
  compared: number
  mismatched: number
  pendingCount: number
  sourceChangedCount: number
  recentLinkedVersionId?: string
  items: EvidenceReviewItem[]
}

interface PaperCheckReport {
  sourceVersionId?: string
  sourcePath?: string
  sourceSha256: string
  stage: CheckStage
  summary: string
  markdown: string
  stats: {
    chineseChars: number
    englishWords: number
    totalLines: number
  }
  sections: PaperCheckSection[]
  citations: {
    matched: string[]
    missing: string[]
  }
  claimLedger?: PaperCheckClaimLedger
  evidenceReview?: EvidenceReviewSummary
  diagnostics: PaperCheckDiagnostic[]
}

function isPaperCheckReport(value: unknown): value is PaperCheckReport {
  const report = value as Partial<PaperCheckReport> | null
  return !!report && typeof report.sourceSha256 === 'string' && typeof report.stage === 'string'
    && typeof report.summary === 'string' && typeof report.markdown === 'string'
    && !!report.stats && typeof report.stats.chineseChars === 'number'
    && Array.isArray(report.sections) && Array.isArray(report.diagnostics)
    && !!report.citations && Array.isArray(report.citations.matched) && Array.isArray(report.citations.missing)
}

export function ManuscriptCheckPanel({ projectId, file, dirty, evidenceRevision = 0, onJumpToLine, onInspectVersion }: {
  projectId: string
  file: Document
  dirty: boolean
  evidenceRevision?: number
  onJumpToLine: (line: number) => void
  onInspectVersion?: (versionId: string) => void
}) {
  const id = useId()
  const locale = useLocale()
  const [stage, setStage] = useState<CheckStage>('final')
  const [severityFilter, setSeverityFilter] = useState<SeverityFilter>('all')
  const [report, setReport] = useState<PaperCheckReport>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const active = useRef<AbortController | null>(null)
  const lastEvidenceRev = useRef(evidenceRevision)

  useEffect(() => () => active.current?.abort(), [])

  const stale = !!report && (
    (report.sourceVersionId ? report.sourceVersionId !== file.versionId : false)
    || report.sourceSha256 !== file.sha256
  )

  async function runCheck(targetStage: CheckStage = stage) {
    if (active.current) {
      active.current.abort()
      active.current = null
    }
    const controller = new AbortController()
    active.current = controller
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(15_000)])
    setBusy(true)
    setError('')
    try {
      const route = `/api/v1/projects/${encodeURIComponent(projectId)}/files/versions/${encodeURIComponent(file.versionId)}/check`
      const next = await request(route, isPaperCheckReport, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ stage: targetStage }),
        signal,
      })
      if (!controller.signal.aborted) setReport(next)
    } catch (cause) {
      if (!controller.signal.aborted) setError(errorMessage(cause))
    } finally {
      if (active.current === controller) active.current = null
      if (!controller.signal.aborted) setBusy(false)
    }
  }

  useEffect(() => {
    if (lastEvidenceRev.current === evidenceRevision) return
    lastEvidenceRev.current = evidenceRevision
    if (!report) return
    const reportMatchesCurrentVersion = report.sourceVersionId
      ? report.sourceVersionId === file.versionId
      : report.sourceSha256 === file.sha256
    if (reportMatchesCurrentVersion) {
      void runCheck(report.stage)
    }
  }, [evidenceRevision])

  return <section className="workspace-subpanel workspace-paper-check" aria-labelledby={`${id}-title`}>
    <div className="workspace-heading">
      <h5 id={`${id}-title`}>分阶段稿件检查</h5>
      {stale && <span className="workspace-stale-badge" data-stale="true">已过期</span>}
    </div>
    <div className="workspace-actions">
      <div className="field">
        <label htmlFor={`${id}-stage`}>检查阶段</label>
        <select id={`${id}-stage`} value={stage} disabled={busy}
          onChange={(event) => setStage(event.currentTarget.value as CheckStage)}>
          {checkStages.map(([value, label]) => <option key={value} value={value}>{label}</option>)}
        </select>
      </div>
      <button className="button outline" type="button" disabled={busy}
        onClick={() => void runCheck()}>
        {busy ? '正在检查稿件…' : '运行稿件检查'}
      </button>
    </div>
    {dirty && <p className="workspace-note">当前有未保存修改；检查仅作用于已保存版本（版本 <code>{file.versionId.slice(0, 12)}</code> · SHA-256 <code>{file.sha256.slice(0, 12)}</code>），保存后请重新检查。</p>}
    {stale && <p className="workspace-stale-banner" role="alert" data-stale="true">
      当前检查报告已过期（对应旧版本 <code>{(report.sourceVersionId ?? report.sourceSha256).slice(0, 12)}</code>），请重新检查
    </p>}
    {error && <p className="form-error" role="alert">{error}</p>}
    {report && <div className="workspace-check-report">
      {report.evidenceReview && <div className="workspace-evidence-scope" role="region" aria-label={t(locale, 'evidence.scopeHeading')}>
        <p className="workspace-note" role="status">
          <strong>
            {report.evidenceReview.pendingCount > 0
              ? `本版已比对 ${report.evidenceReview.compared} 项，最近关联版有 ${report.evidenceReview.pendingCount} 项待复核`
              : `本版已比对 ${report.evidenceReview.compared} 项，暂无历史待复核项`}
          </strong>
          {' · '}本版有效关联 {report.evidenceReview.linked} 项
          {' · '}数值不符 {report.evidenceReview.mismatched} 项
          {' · '}历史待复核 {report.evidenceReview.pendingCount} 项
          {report.evidenceReview.sourceChangedCount > 0 && ` · 来源已换版 ${report.evidenceReview.sourceChangedCount} 项`}
        </p>
        {report.evidenceReview.items.length > 0 && (
          <ul className="manuscript-evidence-list workspace-evidence-pending-list" role="list" aria-label="历史待复核配对证据">
            {report.evidenceReview.items.map((item) => (
              <li key={item.sourceLinkId} data-source-link-id={item.sourceLinkId}>
                <p>
                  <strong>{evidenceMetricLabels[item.metric] ?? item.metric}</strong>{' '}
                  <code className="manuscript-evidence-value">{item.value}</code>
                  {' · '}
                  <span>
                    {item.match === 'unique'
                      ? `${t(locale, 'evidence.matchUnique')}（第 ${item.line} 行）`
                      : item.match === 'multiple'
                        ? t(locale, 'evidence.matchMultiple')
                        : t(locale, 'evidence.matchMissing')}
                  </span>
                  {item.sourceChanged && <> · <span className="workspace-stale-badge" data-stale="true">{t(locale, 'evidence.csvChangedBadge')}</span></>}
                </p>
                <pre className="workspace-text" tabIndex={0} aria-label="旧版关联原句" dir="auto">{item.text}</pre>
                <p className="workspace-note">
                  旧版稿件 <code>{item.sourceVersionId.slice(0, 12)}</code>
                  {item.inputPath && <> · CSV <bdi>{item.inputPath}</bdi></>}
                  {' · '}数据版本 <code>{item.inputVersionId.slice(0, 12)}</code>
                </p>
                <div className="workspace-actions">
                  {item.match === 'unique' && item.line && (
                    <button className="button outline" type="button" onClick={() => onJumpToLine(item.line!)}>
                      {t(locale, 'evidence.jumpCandidateLine')} {item.line} {locale === 'en' ? '' : '行'}
                    </button>
                  )}
                  {onInspectVersion && (
                    <button className="button outline" type="button" onClick={() => onInspectVersion(item.sourceVersionId)}>
                      {t(locale, 'evidence.openSourceVersion')}
                    </button>
                  )}
                  <a className="button outline" href={`?${new URLSearchParams({ project: projectId, task: item.taskId })}`} target="_blank" rel="noopener">
                    {t(locale, 'evidence.openTask')}
                  </a>
                </div>
              </li>
            ))}
          </ul>
        )}
      </div>}
      <p className="workspace-note" role="status">{report.summary}</p>
      <p className="workspace-note">
        检查来源版本 SHA-256 <code>{report.sourceSha256.slice(0, 12)}</code> ·
        篇幅：中文 {report.stats.chineseChars} 字 / 英文 {report.stats.englishWords} 词 / {report.stats.totalLines} 行
      </p>
      <ul className="workspace-section-chips" role="list" aria-label="章节识别结果">
        {report.sections.map((sec) => (
          <li key={sec.name} data-found={sec.found}>
            {sec.found && sec.line ? (
              <button className="workspace-chip-button" type="button" onClick={() => onJumpToLine(sec.line!)}>
                {sec.name} · 第 {sec.line} 行
              </button>
            ) : (
              <span>{sec.name} · {sec.required ? '缺失' : '可选'}</span>
            )}
          </li>
        ))}
      </ul>
      {(report.citations.matched.length > 0 || report.citations.missing.length > 0) && (
        <p className="workspace-note">
          引用键核对：已匹配 {report.citations.matched.length} 项
          {report.citations.matched.length > 0 && <>（{report.citations.matched.join('、')}）</>}
          ；未登记 {report.citations.missing.length} 项
          {report.citations.missing.length > 0 && <>（{report.citations.missing.join('、')}）</>}
        </p>
      )}
      {report.claimLedger && (
        <p className="workspace-note workspace-ledger-strip">
          主张-证据账本（<code>{report.claimLedger.path}</code>）：共 {report.claimLedger.total} 条（已证 {report.claimLedger.verified} / 待证 {report.claimLedger.pending} / 部分成立 {report.claimLedger.partial} / 已推翻 {report.claimLedger.refuted}）
        </p>
      )}
      {report.diagnostics.length === 0 ? (
        <p className="workspace-note">当前阶段未发现结构或引用异常。</p>
      ) : (
        <>
          <div className="workspace-perspective-bar" role="group" aria-label="按严重级别筛选诊断">
            {([
              ['all', `全部 (${report.diagnostics.length})`],
              ['error', `错误 (${report.diagnostics.filter((d) => d.severity === 'error').length})`],
              ['warning', `警告 (${report.diagnostics.filter((d) => d.severity === 'warning').length})`],
              ['info', `提示 (${report.diagnostics.filter((d) => d.severity === 'info').length})`],
            ] as const).map(([key, label]) => (
              <button
                key={key}
                type="button"
                className="workspace-perspective-pill"
                aria-pressed={severityFilter === key}
                onClick={() => setSeverityFilter(key)}
              >
                {label}
              </button>
            ))}
          </div>
          <ul className="workspace-diagnostic-list" role="list" aria-label="稿件检查诊断">
            {report.diagnostics
              .filter((diag) => severityFilter === 'all' || diag.severity === severityFilter)
              .map((diag, idx) => (
                <li key={`${diag.rule}-${diag.line}-${idx}`} data-severity={diag.severity}>
                  <button className="button outline workspace-line-jump" type="button"
                    onClick={() => onJumpToLine(diag.line)}>
                    第 {diag.line} 行
                  </button>
                  <span className="workspace-diag-severity" data-severity={diag.severity}>
                    {severityLabels[diag.severity] ?? diag.severity}
                  </span>
                  <span className="workspace-diag-rule">{ruleLabels[diag.rule] ?? diag.rule}</span>
                  <span>{diag.message}</span>
                </li>
              ))}
          </ul>
        </>
      )}
    </div>}
  </section>
}
