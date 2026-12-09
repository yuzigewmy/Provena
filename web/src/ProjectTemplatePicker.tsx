import { useState } from 'react'
import { t, templateLabel, templateSummary, useLocale } from './i18n'
import { isTemplateId } from './projects'
import type { CreateProjectReviewOptions, TemplateId } from './projects'
import type { ProjectTemplate, TemplateDefaults } from './projectTemplates'
import { courseDisciplineLabels, courseMethodLabels, courseReportTypeLabels } from './workflow'
import './workflow.css'

const encoder = new TextEncoder()

export interface ReviewDraftOptions {
  maxRounds: string
  targetScore: string
  reviewPrompt: string
}

interface TemplatePickerProps {
  id: string
  items: ProjectTemplate[]
  value?: TemplateId
  disabled?: boolean
  onChange: (templateId: TemplateId) => void
  reviewDraft?: ReviewDraftOptions
  onReviewDraftChange?: (next: ReviewDraftOptions) => void
}

type TemplateCategory = 'all' | 'research' | 'academic' | 'data' | 'special'

const categoryMap: Record<TemplateId, Exclude<TemplateCategory, 'all'>> = {
  freeform: 'research',
  full_research: 'research',
  topic: 'research',
  literature_review: 'research',
  paper: 'research',
  chinese_paper: 'research',
  humanities_paper: 'research',
  existing_materials: 'research',
  automatic_review: 'research',
  proposal: 'academic',
  thesis: 'academic',
  course_paper: 'academic',
  course_report: 'academic',
  experiment: 'data',
  market_research: 'data',
  interactive_survey: 'data',
  math_modeling: 'data',
  big_data_contest: 'data',
  software_registration: 'special',
  patent_disclosure: 'special',
  engineering_project: 'special',
}

const degreeLabels = { bachelor: '本科', master: '硕士', doctor: '博士' }
const degreeTypeLabels = { academic: '学术学位', professional: '专业学位' }

function defaultSettings(defaults: TemplateDefaults) {
  const fields: Array<[string, string]> = []
  if (defaults.checkpoints !== undefined) fields.push(['确认检查点', defaults.checkpoints ? '开启' : '关闭'])
  if (defaults.language) fields.push(['稿件语言', defaults.language === 'zh' ? '中文' : '英文'])
  if (defaults.targetPaperCount !== undefined) fields.push(['目标文献数', `${defaults.targetPaperCount} 篇`])
  if (defaults.proposal) {
    const { degree, degreeType, targetCharacters, targetSources } = defaults.proposal
    fields.push(
      ['学历层次', degreeLabels[degree]],
      ['学位类型', degreeTypeLabels[degreeType]],
      ['目标正文字数', `${targetCharacters} 字`],
      ['目标文献数', `${targetSources} 条`],
    )
  }
  if (defaults.course) {
    const { targetCharacters, discipline, method, reportType } = defaults.course
    fields.push(['稿件语言', '中文'], ['目标正文字数', `${targetCharacters} 字`], ['学科方向', courseDisciplineLabels[discipline]])
    if (method) fields.push(['研究方法', courseMethodLabels[method]])
    if (reportType) fields.push(['报告类型', courseReportTypeLabels[reportType]])
  }
  if (defaults.software) fields.push(['软件版本号', defaults.software.version])
  if (defaults.maxRounds !== undefined) fields.push(['最多审稿轮次', `${defaults.maxRounds} 轮`])
  if (defaults.targetScore !== undefined) fields.push(['目标分数', `${defaults.targetScore} 分`])
  if (defaults.maxStepRetries !== undefined) fields.push(['单步失败重试上限', `${defaults.maxStepRetries} 次`])
  if (defaults.contestId) {
    const contest = defaults.contests?.find((item) => item.id === defaults.contestId)
    fields.push(['默认竞赛规格', contest ? contest.name : defaults.contestId])
  }
  if (defaults.contests?.length) fields.push(['内置公开赛事', `覆盖 ${defaults.contests.length} 项公开赛事（2026 规则校验）`])
  return fields
}

function integerInRange(value: number, minimum: number, maximum: number) {
  return Number.isInteger(value) && value >= minimum && value <= maximum
}

export function normalizeReviewDraft(draft: ReviewDraftOptions): CreateProjectReviewOptions | null {
  const maxRounds = Number(draft.maxRounds)
  const targetScore = Number(draft.targetScore)
  const reviewPrompt = draft.reviewPrompt.trim()
  if (!integerInRange(maxRounds, 1, 10) || !integerInRange(targetScore, 5, 10)
    || encoder.encode(reviewPrompt).length > 16384 || draft.reviewPrompt.includes('\0')) {
    return null
  }
  return { maxRounds, targetScore, reviewPrompt }
}

function TemplateSpecification({
  template,
  summaryId,
  disabled,
  reviewDraft,
  onReviewDraftChange,
}: {
  template: ProjectTemplate
  summaryId: string
  disabled?: boolean
  reviewDraft?: ReviewDraftOptions
  onReviewDraftChange?: (next: ReviewDraftOptions) => void
}) {
  const locale = useLocale()
  const { revision, summary, deliverables, steps } = template
  const localizedSummary = templateSummary(locale, template.id, summary)
  const editableReview = template.id === 'automatic_review' && !!reviewDraft && !!onReviewDraftChange
  const settings = defaultSettings(template.defaults)
  const delivery = deliverables.length > 0 && <p className="workflow-note">交付物 · <bdi>{deliverables.join('、')}</bdi></p>
  const invalidRounds = editableReview && !integerInRange(Number(reviewDraft.maxRounds), 1, 10)
  const invalidScore = editableReview && !integerInRange(Number(reviewDraft.targetScore), 5, 10)
  const invalidPrompt = editableReview
    && (encoder.encode(reviewDraft.reviewPrompt.trim()).length > 16384 || reviewDraft.reviewPrompt.includes('\0'))
  const defaultPrompt = template.defaults.reviewPrompt ?? ''
  return (
    <div style={{ display: 'grid', gap: '0.5rem' }}>
      <p id={summaryId} className="workflow-note" dir="auto">{localizedSummary}</p>
      {steps.length === 0 && delivery}
      {steps.length === 0 && settings.length === 0 && !editableReview ? (
        <p className="workflow-note">修订 <bdi>{revision}</bdi></p>
      ) : (
        <details className="workflow-artifact-history" open={editableReview || undefined}>
          <summary>模板规格 · 修订 <bdi>{revision}</bdi></summary>
          <div className="workflow-run-history-content">
            {steps.length > 0 && <>
              <ol className="workflow-steps" aria-label="模板步骤">
                {steps.map((step) => {
                  const attributes = [
                    step.optional && '可跳过',
                    step.checkpoint === 'confirm' && '确认检查点',
                    step.checkpoint === 'choose-topic' && '选择题目',
                    step.acceptMarkdown && '可用已有 Markdown 验收',
                    step.requiresModel ? '生成需要模型' : '无需模型',
                  ].filter(Boolean)
                  return <li key={step.key}>
                    <div className="workflow-step-heading"><strong dir="auto">{step.title}</strong></div>
                    <p className="workflow-note">{attributes.join(' · ')}</p>
                  </li>
                })}
              </ol>
              {delivery}
            </>}
            {editableReview ? (
              <div style={{ display: 'grid', gap: '0.75rem' }}>
                <strong>默认设置（可单独修改）</strong>
                <div className="workspace-actions">
                  <div className="field">
                    <label htmlFor={`${summaryId}-max-rounds`}>最多审稿轮次（1–10 轮）</label>
                    <input
                      id={`${summaryId}-max-rounds`}
                      type="number"
                      min={1}
                      max={10}
                      value={reviewDraft.maxRounds}
                      disabled={disabled}
                      aria-invalid={invalidRounds || undefined}
                      onChange={(event) => onReviewDraftChange({ ...reviewDraft, maxRounds: event.currentTarget.value })}
                    />
                  </div>
                  <div className="field">
                    <label htmlFor={`${summaryId}-target-score`}>目标分数（5–10 分，最高 10 分）</label>
                    <input
                      id={`${summaryId}-target-score`}
                      type="number"
                      min={5}
                      max={10}
                      value={reviewDraft.targetScore}
                      disabled={disabled}
                      aria-invalid={invalidScore || undefined}
                      onChange={(event) => onReviewDraftChange({ ...reviewDraft, targetScore: event.currentTarget.value })}
                    />
                  </div>
                </div>
                {(invalidRounds || invalidScore) && (
                  <p className="form-error" role="alert">最多审稿轮次须为 1 至 10 的整数，目标分数须为 5 至 10 的整数。</p>
                )}
                <div className="field">
                  <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: '0.5rem', flexWrap: 'wrap' }}>
                    <label htmlFor={`${summaryId}-review-prompt`}>默认审稿提示词</label>
                    {defaultPrompt && reviewDraft.reviewPrompt !== defaultPrompt && (
                      <button
                        type="button"
                        className="button outline"
                        style={{ padding: '0.2rem 0.6rem', fontSize: '0.75rem' }}
                        disabled={disabled}
                        onClick={() => onReviewDraftChange({ ...reviewDraft, reviewPrompt: defaultPrompt })}
                      >
                        恢复默认提示词
                      </button>
                    )}
                  </div>
                  <textarea
                    id={`${summaryId}-review-prompt`}
                    className="workspace-text"
                    rows={6}
                    dir="auto"
                    value={reviewDraft.reviewPrompt}
                    disabled={disabled}
                    aria-invalid={invalidPrompt || undefined}
                    onChange={(event) => onReviewDraftChange({ ...reviewDraft, reviewPrompt: event.currentTarget.value })}
                  />
                  <p className={invalidPrompt ? 'form-error' : 'workflow-note'}>
                    {invalidPrompt
                      ? '默认审稿提示词须在 16 KiB 以内且不含空字符。'
                      : '可自由修改；新建项目后会自动作为该项目多轮审稿的默认审稿提示词（最多 16 KiB）。'}
                  </p>
                </div>
              </div>
            ) : settings.length > 0 && <>
              <strong>默认设置</strong>
              <dl className="project-properties">
                {settings.map(([label, value], index) => <div key={`${label}-${index}`}><dt>{label}</dt><dd>{value}</dd></div>)}
              </dl>
            </>}
          </div>
        </details>
      )}
    </div>
  )
}

export function ProjectTemplatePicker({ id, items, value, disabled, onChange, reviewDraft, onReviewDraftChange }: TemplatePickerProps) {
  const locale = useLocale()
  const [category, setCategory] = useState<TemplateCategory>('all')
  const selected = items.find((item) => item.id === value)
  const summaryId = `${id}-summary`

  const visibleItems = category === 'all'
    ? items
    : items.filter((item) => categoryMap[item.id] === category)

  const categories: ReadonlyArray<readonly [TemplateCategory, string]> = [
    ['all', t(locale, 'shell.templateCatAll')],
    ['research', t(locale, 'shell.templateCatResearch')],
    ['academic', t(locale, 'shell.templateCatAcademic')],
    ['data', t(locale, 'shell.templateCatData')],
    ['special', t(locale, 'shell.templateCatSpecial')],
  ]

  return (
    <div className="field template-gallery-section">
      <div className="template-gallery-bar">
        <label htmlFor={id}>{t(locale, 'details.template')}</label>
        {items.length > 0 && (
          <div className="template-cat-pills" role="group" aria-label={t(locale, 'details.template')}>
            {categories.map(([cat, label]) => (
              <button
                key={cat}
                type="button"
                className="cat-pill"
                aria-pressed={category === cat}
                onClick={() => setCategory(cat)}
              >
                {label}
              </button>
            ))}
          </div>
        )}
      </div>

      {/* Synchronized native select for keyboard/form ergonomics */}
      <select
        id={id}
        name="templateId"
        value={value ?? ''}
        disabled={disabled || items.length === 0}
        aria-describedby={selected ? summaryId : undefined}
        onChange={(event) => {
          const next = event.currentTarget.value
          if (isTemplateId(next) && items.some((item) => item.id === next)) onChange(next)
        }}
      >
        {value === undefined && <option value="" disabled>{locale === 'en' ? 'No templates available' : '暂无可选模板'}</option>}
        {value !== undefined && !selected && <option value={value} disabled>{templateLabel(locale, value)}</option>}
        {items.map((item) => <option key={item.id} value={item.id}>{templateLabel(locale, item.id, item.label)}</option>)}
      </select>

      {/* Interactive visual template gallery */}
      {visibleItems.length > 0 && (
        <div className="template-card-grid" role="group" aria-label={t(locale, 'details.template')}>
          {visibleItems.map((item) => {
            const active = item.id === value
            const badgeText = item.steps.length > 0
              ? `${item.steps.length} ${t(locale, 'shell.templateSteps')}`
              : t(locale, 'shell.templateFreeform')
            return (
              <button
                key={item.id}
                type="button"
                className="template-card"
                disabled={disabled}
                aria-pressed={active}
                onClick={() => onChange(item.id)}
              >
                <div className="template-card-top">
                  <span className="template-card-title">{templateLabel(locale, item.id, item.label)}</span>
                  <span className={`badge ${active ? 'badge-primary' : ''}`}>{badgeText}</span>
                </div>
                <span className="template-card-desc" dir="auto">{templateSummary(locale, item.id, item.summary)}</span>
              </button>
            )
          })}
        </div>
      )}

      {selected && <TemplateSpecification template={selected} summaryId={summaryId} disabled={disabled}
        reviewDraft={reviewDraft} onReviewDraftChange={onReviewDraftChange} />}
    </div>
  )
}
