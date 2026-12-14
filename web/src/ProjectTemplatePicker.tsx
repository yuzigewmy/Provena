import { useState } from 'react'
import {
  t,
  templateDeliverables,
  templateLabel,
  templateScenarioHint,
  templateSummary,
  useLocale,
  workflowStepTitle,
} from './i18n'
import type { WorkbenchLanguage } from './i18n'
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

const degreeLabels: Record<WorkbenchLanguage, Record<'bachelor' | 'master' | 'doctor', string>> = {
  'zh-CN': { bachelor: '本科', master: '硕士', doctor: '博士' },
  en: { bachelor: 'Bachelor', master: 'Master', doctor: 'PhD' },
}
const degreeTypeLabels: Record<WorkbenchLanguage, Record<'academic' | 'professional', string>> = {
  'zh-CN': { academic: '学术学位', professional: '专业学位' },
  en: { academic: 'Academic Degree', professional: 'Professional Degree' },
}
const enCourseDisciplineLabels: Record<keyof typeof courseDisciplineLabels, string> = {
  auto: 'Auto-Detect',
  computing: 'Computing & Information Technology',
  humanities: 'Humanities & Social Sciences',
  business: 'Economics & Management',
  engineering: 'Engineering & Technology',
}
const enCourseMethodLabels: Record<keyof typeof courseMethodLabels, string> = {
  auto: 'Auto-Detect',
  experiment: 'Experimental Study',
  modeling: 'Mathematical Modeling',
  simulation: 'Simulation',
  clinical: 'Clinical Study',
  regression: 'Regression Analysis',
  survey: 'Questionnaire Survey',
  qualitative: 'Qualitative Study',
  textual: 'Textual Analysis',
  mixed: 'Mixed Methods',
}
const enCourseReportTypeLabels: Record<keyof typeof courseReportTypeLabels, string> = {
  auto: 'Auto-Detect',
  project: 'Project Report',
  experiment: 'Experiment Report',
  survey: 'Survey Report',
  literature: 'Literature Report',
}

function defaultSettings(defaults: TemplateDefaults, locale: WorkbenchLanguage) {
  const en = locale === 'en'
  const fields: Array<[string, string]> = []
  if (defaults.checkpoints !== undefined) {
    fields.push([
      en ? 'Checkpoints' : '确认检查点',
      defaults.checkpoints ? (en ? 'Enabled' : '开启') : (en ? 'Disabled' : '关闭'),
    ])
  }
  if (defaults.language) {
    fields.push([
      en ? 'Manuscript Language' : '稿件语言',
      defaults.language === 'zh' ? (en ? 'Chinese' : '中文') : (en ? 'English' : '英文'),
    ])
  }
  if (defaults.targetPaperCount !== undefined) {
    fields.push([
      en ? 'Target References' : '目标文献数',
      en ? `${defaults.targetPaperCount} papers` : `${defaults.targetPaperCount} 篇`,
    ])
  }
  if (defaults.proposal) {
    const { degree, degreeType, targetCharacters, targetSources } = defaults.proposal
    fields.push(
      [en ? 'Degree Level' : '学历层次', degreeLabels[locale][degree]],
      [en ? 'Degree Type' : '学位类型', degreeTypeLabels[locale][degreeType]],
      [en ? 'Target Length' : '目标正文字数', en ? `${targetCharacters} chars` : `${targetCharacters} 字`],
      [en ? 'Target References' : '目标文献数', en ? `${targetSources} items` : `${targetSources} 条`],
    )
  }
  if (defaults.course) {
    const { targetCharacters, discipline, method, reportType } = defaults.course
    fields.push(
      [en ? 'Manuscript Language' : '稿件语言', en ? 'Chinese' : '中文'],
      [en ? 'Target Length' : '目标正文字数', en ? `${targetCharacters} chars` : `${targetCharacters} 字`],
      [en ? 'Discipline' : '学科方向', en ? (enCourseDisciplineLabels[discipline] ?? courseDisciplineLabels[discipline]) : courseDisciplineLabels[discipline]],
    )
    if (method) {
      fields.push([
        en ? 'Research Method' : '研究方法',
        en ? (enCourseMethodLabels[method] ?? courseMethodLabels[method]) : courseMethodLabels[method],
      ])
    }
    if (reportType) {
      fields.push([
        en ? 'Report Type' : '报告类型',
        en ? (enCourseReportTypeLabels[reportType] ?? courseReportTypeLabels[reportType]) : courseReportTypeLabels[reportType],
      ])
    }
  }
  if (defaults.software) {
    fields.push([en ? 'Software Version' : '软件版本号', defaults.software.version])
  }
  if (defaults.maxRounds !== undefined) {
    fields.push([en ? 'Max Review Rounds' : '最多审稿轮次', en ? `${defaults.maxRounds} rounds` : `${defaults.maxRounds} 轮`])
  }
  if (defaults.targetScore !== undefined) {
    fields.push([en ? 'Target Score' : '目标分数', en ? `${defaults.targetScore} / 10` : `${defaults.targetScore} 分`])
  }
  if (defaults.maxStepRetries !== undefined) {
    fields.push([en ? 'Max Step Retries' : '单步失败重试上限', en ? `${defaults.maxStepRetries}` : `${defaults.maxStepRetries} 次`])
  }
  if (defaults.contestId) {
    const contest = defaults.contests?.find((item) => item.id === defaults.contestId)
    fields.push([en ? 'Default Contest Spec' : '默认竞赛规格', contest ? contest.name : defaults.contestId])
  }
  if (defaults.contests?.length) {
    fields.push([
      en ? 'Built-in Contests' : '内置公开赛事',
      en ? `${defaults.contests.length} public contests (2026 rules verified)` : `覆盖 ${defaults.contests.length} 项公开赛事（2026 规则校验）`,
    ])
  }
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
  const settings = defaultSettings(template.defaults, locale)
  const localizedDeliverables = templateDeliverables(locale, template.id, deliverables)
  const deliverySep = locale === 'en' ? ', ' : '、'
  const delivery = localizedDeliverables.length > 0 && (
    <p className="workflow-note">{t(locale, 'picker.deliverables')} · <bdi>{localizedDeliverables.join(deliverySep)}</bdi></p>
  )
  const invalidRounds = editableReview && !integerInRange(Number(reviewDraft.maxRounds), 1, 10)
  const invalidScore = editableReview && !integerInRange(Number(reviewDraft.targetScore), 5, 10)
  const invalidPrompt = editableReview
    && (encoder.encode(reviewDraft.reviewPrompt.trim()).length > 16384 || reviewDraft.reviewPrompt.includes('\0'))
  const defaultPrompt = template.defaults.reviewPrompt ?? ''
  return (
    <div className="template-spec-stack">
      <p id={summaryId} className="workflow-note" dir="auto">{localizedSummary}</p>
      {steps.length === 0 && delivery}
      {steps.length === 0 && settings.length === 0 && !editableReview ? (
        <p className="workflow-note">{t(locale, 'details.revision')} <bdi>{revision}</bdi></p>
      ) : (
        <details className="workflow-artifact-history" open={editableReview || undefined}>
          <summary>{t(locale, 'picker.specHeading')} · {t(locale, 'details.revision')} <bdi>{revision}</bdi></summary>
          <div className="workflow-run-history-content">
            {steps.length > 0 && <>
              <ol className="workflow-steps" aria-label={t(locale, 'picker.stepsAria')}>
                {steps.map((step) => {
                  const attributes = [
                    step.optional && t(locale, 'picker.stepOptional'),
                    step.checkpoint === 'confirm' && t(locale, 'picker.stepConfirm'),
                    step.checkpoint === 'choose-topic' && t(locale, 'picker.stepChooseTopic'),
                    step.acceptMarkdown && t(locale, 'picker.stepAcceptMd'),
                    step.requiresModel ? t(locale, 'picker.stepNeedsModel') : t(locale, 'picker.stepNoModel'),
                  ].filter(Boolean)
                  return <li key={step.key}>
                    <div className="workflow-step-heading"><strong dir="auto">{workflowStepTitle(locale, step.title)}</strong></div>
                    <p className="workflow-note">{attributes.join(' · ')}</p>
                  </li>
                })}
              </ol>
              {delivery}
            </>}
            {editableReview ? (
              <div className="template-review-editor">
                <strong>{t(locale, 'picker.defaultSettingsEditable')}</strong>
                <div className="workspace-actions">
                  <div className="field">
                    <label htmlFor={`${summaryId}-max-rounds`}>{t(locale, 'picker.maxRoundsLabel')}</label>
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
                    <label htmlFor={`${summaryId}-target-score`}>{t(locale, 'picker.targetScoreLabel')}</label>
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
                  <p className="form-error" role="alert">{t(locale, 'picker.invalidReviewRange')}</p>
                )}
                <div className="field">
                  <div className="template-prompt-header">
                    <label htmlFor={`${summaryId}-review-prompt`}>{t(locale, 'picker.reviewPromptLabel')}</label>
                    {defaultPrompt && reviewDraft.reviewPrompt !== defaultPrompt && (
                      <button
                        type="button"
                        className="button outline template-reset-btn"
                        disabled={disabled}
                        onClick={() => onReviewDraftChange({ ...reviewDraft, reviewPrompt: defaultPrompt })}
                      >
                        {t(locale, 'picker.restoreDefaultPrompt')}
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
                    {invalidPrompt ? t(locale, 'picker.invalidReviewPrompt') : t(locale, 'picker.reviewPromptHelp')}
                  </p>
                </div>
              </div>
            ) : settings.length > 0 && <>
              <strong>{t(locale, 'picker.defaultSettings')}</strong>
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
  const [query, setQuery] = useState('')
  const selected = items.find((item) => item.id === value)
  const summaryId = `${id}-summary`

  const needle = query.trim().toLowerCase()
  const visibleItems = items.filter((item) => {
    if (category !== 'all' && categoryMap[item.id] !== category) return false
    if (!needle) return true
    const enLabel = templateLabel('en', item.id, item.label)
    const enSummary = templateSummary('en', item.id, item.summary)
    const zhHint = templateScenarioHint('zh-CN', item.id) ?? ''
    const enHint = templateScenarioHint('en', item.id) ?? ''
    const hay = `${item.label} ${enLabel} ${item.summary} ${enSummary} ${zhHint} ${enHint} ${item.id}`.toLowerCase()
    return hay.includes(needle)
  })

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
        <span id={id} className="template-gallery-title">{t(locale, 'details.template')} ({visibleItems.length}/{items.length})</span>
        <div className="template-search-row">
          <input
            type="search"
            className="template-search-input"
            aria-label={t(locale, 'picker.searchAria')}
            value={query}
            placeholder={t(locale, 'picker.searchPlaceholder')}
            onChange={(e) => setQuery(e.currentTarget.value)}
          />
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
      </div>

      {items.length === 0 && <p className="workflow-note">{t(locale, 'picker.emptyTemplates')}</p>}
      {items.length > 0 && visibleItems.length === 0 && (
        <p className="workflow-note">
          {locale === 'en'
            ? `No templates matching "${query}". Try clearing the search or switching to All Templates.`
            : `没有匹配「${query}」的模板，试试清空搜索或切换全部分类。`}
        </p>
      )}
      {items.length > 0 && value !== undefined && !selected && (
        <p className="workflow-note">{locale === 'en' ? `Current template: ${templateLabel(locale, value)}` : `当前模板：${templateLabel(locale, value)}`}</p>
      )}

      {/* Interactive visual template gallery */}
      {visibleItems.length > 0 && (
        <div
          className="template-card-grid"
          role="group"
          aria-labelledby={id}
          aria-describedby={selected ? summaryId : undefined}
        >
          {visibleItems.map((item) => {
            const active = item.id === value
            const badgeText = item.steps.length > 0
              ? `${item.steps.length} ${t(locale, 'shell.templateSteps')}`
              : t(locale, 'shell.templateFreeform')
            const scenarioHint = templateScenarioHint(locale, item.id)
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
                {scenarioHint && (
                  <span className="workflow-note template-scenario-hint">
                    {scenarioHint}
                  </span>
                )}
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
