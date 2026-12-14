import { useEffect, useRef, useState } from 'react'
import type { FormEvent } from 'react'
import { formatPrerequisites, getExecutorStatus } from './executorApi'
import type { ExecutorRole, RoleReadiness } from './executorApi'
import { ExecutionPreviewCard } from './ExecutionPreviewCard'
import { startModeHelp, startModeLabel, t, templateLabel, useLocale } from './i18n'
import { normalizeReviewDraft, ProjectTemplatePicker } from './ProjectTemplatePicker'
import type { ReviewDraftOptions } from './ProjectTemplatePicker'
import { createProject, errorMessage, ProjectApiError, projectStartModeLabels } from './projects'
import type { CreateProject, Project, ProjectStartMode, TemplateId } from './projects'
import type { ProjectTemplate } from './projectTemplates'
import type { ResearchLaunchIntent, ResearchPresetSelection } from './ResearchStart'
import { isExecutionPreview, previewTemplateWorkflow } from './workflow'
import type { ExecutionPreview } from './workflow'

const titleLimit = 200

export interface CreateProjectLaunchOptions {
  startMode?: ProjectStartMode
  contestId?: string
  intent?: ResearchLaunchIntent
}

function newRequestId() {
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), (byte) =>
    byte.toString(16).padStart(2, '0'),
  ).join('')
}

export function CreateProjectForm({
  templateItems,
  onCreated,
  readinessRevision = 0,
  onConfigureModel,
  presetSelection,
}: {
  templateItems: ProjectTemplate[]
  onCreated: (project: Project, options?: CreateProjectLaunchOptions) => void
  readinessRevision?: number
  onConfigureModel?: (role: ExecutorRole) => void
  presetSelection?: ResearchPresetSelection
}) {
  const locale = useLocale()
  const [title, setTitle] = useState('')
  const [goal, setGoal] = useState('')
  const [preferredTemplate, setTemplate] = useState<TemplateId>('freeform')
  const [startMode, setStartMode] = useState<ProjectStartMode>('save_only')
  const [preferredContestId, setContestId] = useState('')
  const [selectedIntent, setSelectedIntent] = useState<ResearchLaunchIntent>()

  useEffect(() => {
    if (!presetSelection) return
    setTemplate(presetSelection.templateId)
    setStartMode(presetSelection.startMode)
    setSelectedIntent(presetSelection.intent)
    setTitleError('')
    setSubmitError('')
  }, [presetSelection])
  const reviewTemplate = templateItems.find((item) => item.id === 'automatic_review')
  const [reviewDraft, setReviewDraft] = useState<ReviewDraftOptions>(() => ({
    maxRounds: String(reviewTemplate?.defaults.maxRounds ?? 4),
    targetScore: String(reviewTemplate?.defaults.targetScore ?? 6),
    reviewPrompt: reviewTemplate?.defaults.reviewPrompt ?? '',
  }))
  const reviewDraftEdited = useRef(false)

  useEffect(() => {
    if (!reviewTemplate || reviewDraftEdited.current) return
    setReviewDraft({
      maxRounds: String(reviewTemplate.defaults.maxRounds ?? 4),
      targetScore: String(reviewTemplate.defaults.targetScore ?? 6),
      reviewPrompt: reviewTemplate.defaults.reviewPrompt ?? '',
    })
  }, [reviewTemplate])

  const selectedTemplate = templateItems.find((item) => item.id === preferredTemplate) ?? templateItems[0]
  const template = selectedTemplate?.id
  const isWorkflowTemplate = selectedTemplate?.kind === 'workflow'
  const requiresVerifiedSources = template === 'literature_review'
  const contests = selectedTemplate?.id === 'math_modeling' ? (selectedTemplate.defaults.contests ?? []) : []
  const contest = contests.find((item) => item.id === preferredContestId)
    ?? contests.find((item) => item.id === selectedTemplate?.defaults.contestId)
    ?? contests[0]
  const effectiveStartMode: ProjectStartMode = !isWorkflowTemplate || (requiresVerifiedSources && startMode === 'start_workflow')
    ? 'save_only' : startMode
  const titleLabel = template === 'software_registration' ? t(locale, 'create.softwareName')
    : template === 'patent_disclosure' ? t(locale, 'create.patentName') : t(locale, 'create.projectName')
  const [pending, setPending] = useState(false)
  const [titleError, setTitleError] = useState('')
  const [submitError, setSubmitError] = useState('')
  const [workflowReadiness, setWorkflowReadiness] = useState<RoleReadiness>()
  const [conversationReadiness, setConversationReadiness] = useState<RoleReadiness>()
  const [startPreview, setStartPreview] = useState<ExecutionPreview | null>(null)
  const [startPreviewLoading, setStartPreviewLoading] = useState(false)
  const [startPreviewDiffs, setStartPreviewDiffs] = useState<string[]>([])
  const titleInput = useRef<HTMLInputElement>(null)
  const attempt = useRef<CreateProject | null>(null)
  const saving = useRef(false)

  useEffect(() => {
    const controller = new AbortController()
    void getExecutorStatus(undefined, controller.signal).then((st) => {
      if (!controller.signal.aborted) {
        setWorkflowReadiness(st.roleReadiness?.workflow_execute)
        setConversationReadiness(st.roleReadiness?.conversation)
      }
    }).catch(() => {
      // Optional status lookup; submission still validates authoritatively on server.
    })
    return () => controller.abort()
  }, [readinessRevision])

  useEffect(() => {
    if (effectiveStartMode !== 'start_workflow' || !template) {
      setStartPreview(null)
      setStartPreviewLoading(false)
      return
    }
    const controller = new AbortController()
    const timer = window.setTimeout(() => {
      setStartPreviewLoading(true)
      const defaultCheckpoints = template === 'software_registration' || template === 'patent_disclosure'
      void previewTemplateWorkflow({
        templateId: template,
        title: title.trim() || undefined,
        goal: goal.trim() || undefined,
        checkpoints: defaultCheckpoints,
        contestId: contest?.id,
      }, controller.signal).then((next) => {
        if (!controller.signal.aborted) setStartPreview(next)
      }).catch(() => {
        if (!controller.signal.aborted) setStartPreview(null)
      }).finally(() => {
        if (!controller.signal.aborted) setStartPreviewLoading(false)
      })
    }, 150)
    return () => {
      window.clearTimeout(timer)
      controller.abort()
    }
  }, [effectiveStartMode, template, title, goal, contest?.id, readinessRevision])

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (saving.current || !template) return

    const trimmed = title.trim()
    const length = Array.from(trimmed).length
    if (length === 0 || length > titleLimit) {
      setTitleError(
        length === 0
          ? (locale === 'en' ? `Please enter ${titleLabel.toLowerCase()}.` : `请输入${titleLabel}。`)
          : (locale === 'en' ? `${titleLabel} cannot exceed ${titleLimit} characters.` : `${titleLabel}不能超过 ${titleLimit} 个字符。`),
      )
      titleInput.current?.focus()
      return
    }

    setTitleError('')
    setSubmitError('')
    const previous = attempt.current
    const payloadStartMode = effectiveStartMode === 'save_only' ? undefined : effectiveStartMode
    const payloadWorkflowOptions = payloadStartMode === 'start_workflow'
      ? {
          ...(contest?.id ? { contestId: contest.id } : {}),
          ...(startPreview?.previewHash ? { previewHash: startPreview.previewHash } : {}),
        }
      : undefined
    const hasWorkflowOptions = payloadWorkflowOptions && Object.keys(payloadWorkflowOptions).length > 0
      ? payloadWorkflowOptions
      : undefined
    let payloadReviewOptions: CreateProject['reviewOptions']
    if (template === 'automatic_review') {
      const normalized = normalizeReviewDraft(reviewDraft)
      if (!normalized) {
        setSubmitError(t(locale, 'create.errorReviewOptions'))
        return
      }
      payloadReviewOptions = normalized
    }
    // The same payload can be retried if the server stored it before the response was lost.
    const trimmedGoal = goal.trim() || undefined
    const input: CreateProject = previous?.title === trimmed
      && previous.goal === trimmedGoal
      && previous.templateId === template
      && previous.startMode === payloadStartMode
      && previous.workflowOptions?.contestId === hasWorkflowOptions?.contestId
      && previous.workflowOptions?.previewHash === hasWorkflowOptions?.previewHash
      && previous.reviewOptions?.maxRounds === payloadReviewOptions?.maxRounds
      && previous.reviewOptions?.targetScore === payloadReviewOptions?.targetScore
      && previous.reviewOptions?.reviewPrompt === payloadReviewOptions?.reviewPrompt
      ? previous
      : {
          requestId: newRequestId(),
          title: trimmed,
          goal: trimmedGoal,
          templateId: template,
          startMode: payloadStartMode,
          workflowOptions: hasWorkflowOptions,
          reviewOptions: payloadReviewOptions,
        }
    attempt.current = input
    saving.current = true
    setPending(true)
    try {
      const project = await createProject(input)
      const launch: CreateProjectLaunchOptions = {
        startMode: effectiveStartMode,
        contestId: contest?.id,
        intent: selectedIntent,
      }
      attempt.current = null
      setTitle('')
      setGoal('')
      setTemplate('freeform')
      setStartMode('save_only')
      setContestId('')
      setSelectedIntent(undefined)
      reviewDraftEdited.current = false
      setReviewDraft({
        maxRounds: String(reviewTemplate?.defaults.maxRounds ?? 4),
        targetScore: String(reviewTemplate?.defaults.targetScore ?? 6),
        reviewPrompt: reviewTemplate?.defaults.reviewPrompt ?? '',
      })
      setStartPreviewDiffs([])
      onCreated(project, launch)
    } catch (error) {
      if (error instanceof ProjectApiError && error.code === 'PREVIEW_CHANGED') {
        attempt.current = null
        const rawDiffs = error.details?.differences
        setStartPreviewDiffs(Array.isArray(rawDiffs) ? rawDiffs.filter((d): d is string => typeof d === 'string') : [error.message])
        if (isExecutionPreview(error.details?.latestPreview)) {
          setStartPreview(error.details.latestPreview)
        }
      }
      setSubmitError(errorMessage(error))
    } finally {
      saving.current = false
      setPending(false)
    }
  }

  return (
    <form className="create-form" onSubmit={submit} noValidate aria-busy={pending}>
      <div className="field">
        <label htmlFor="project-title">{titleLabel}</label>
        <input
          id="project-title"
          name="title"
          type="text"
          value={title}
          ref={titleInput}
          required
          readOnly={pending}
          aria-invalid={titleError ? true : undefined}
          aria-describedby={titleError ? 'project-title-error' : undefined}
          onChange={(event) => {
            setTitle(event.currentTarget.value)
            setTitleError('')
            setSubmitError('')
          }}
        />
        {titleError && <p className="form-error" id="project-title-error" role="alert">{titleError}</p>}
      </div>
      <div className="field">
        <label htmlFor="project-goal">{t(locale, 'create.goalLabel')}</label>
        <textarea
          id="project-goal"
          name="goal"
          rows={2}
          maxLength={4000}
          value={goal}
          readOnly={pending}
          placeholder={t(locale, 'create.goalPlaceholder')}
          onChange={(event) => {
            setGoal(event.currentTarget.value)
            setSubmitError('')
          }}
        />
      </div>
      <ProjectTemplatePicker id="project-template" items={templateItems} value={template} disabled={pending}
        reviewDraft={reviewDraft}
        onReviewDraftChange={(next) => {
          reviewDraftEdited.current = true
          setReviewDraft(next)
          setSubmitError('')
        }}
        onChange={(next) => {
          setTemplate(next)
          setSelectedIntent(undefined)
          setTitleError('')
          setSubmitError('')
        }} />
      {contests.length > 0 && contest && (
        <div className="field">
          <label htmlFor="project-contest">{t(locale, 'create.contestLabel')}</label>
          <select id="project-contest" name="contestId" value={contest.id} disabled={pending}
            aria-describedby="project-contest-help"
            onChange={(event) => setContestId(event.currentTarget.value)}>
            {contests.map((item) => (
              <option key={item.id} value={item.id}>
                {item.name} ({item.language === 'en' ? (locale === 'en' ? 'English' : '英文') : (locale === 'en' ? 'Chinese' : '中文')} · {item.ruleYear})
              </option>
            ))}
          </select>
          <p className="workflow-note" id="project-contest-help">
            {locale === 'en'
              ? `Default language: ${contest.language === 'en' ? 'English' : 'Chinese'} · Rules verified: ${contest.verifiedAt} · Reminders: ${contest.reminders.join('; ')}`
              : `默认语言：${contest.language === 'en' ? '英文' : '中文'} · 规则校验：${contest.verifiedAt} · 交付提醒：${contest.reminders.join('；')}`}
          </p>
        </div>
      )}
      {isWorkflowTemplate && (
        <div className="field">
          <label htmlFor="project-start-mode">{t(locale, 'create.startModeLabel')}</label>
          <select id="project-start-mode" name="startMode" value={effectiveStartMode} disabled={pending}
            aria-describedby={requiresVerifiedSources ? 'project-start-mode-help project-start-source-help' : 'project-start-mode-help'}
            onChange={(event) => {
              const value = event.currentTarget.value
              if (value === 'save_only' || value === 'start_workflow' || value === 'collaborate') setStartMode(value)
            }}>
            {(Object.keys(projectStartModeLabels) as ProjectStartMode[])
              .filter((value) => !requiresVerifiedSources || value !== 'start_workflow')
              .map((value) => <option key={value} value={value}>{startModeLabel(locale, value)}</option>)}
          </select>
          <p className="workflow-note" id="project-start-mode-help">{startModeHelp(locale, effectiveStartMode)}</p>
          {effectiveStartMode === 'start_workflow' && workflowReadiness && !workflowReadiness.dispatchable && (
            <div className="workflow-bridge-banner warn" role="status">
              <div className="workflow-bridge-copy">
                <strong>
                  {locale === 'en'
                    ? `Workflow model is not ready (${formatPrerequisites(workflowReadiness.prerequisites, true)})`
                    : `当前 AI 工作流执行尚未就绪（缺项：${formatPrerequisites(workflowReadiness.prerequisites, false)}）`}
                </strong>
                <span className="workflow-note">
                  {locale === 'en'
                    ? `Connect a model for workflow_execute and return to this form with your inputs preserved, or switch to "${startModeLabel(locale, 'save_only')}" to use local editing and checks first.`
                    : `可先配置工作流模型并原处返回继续（当前填写的题目、目标、模板与选项将完整保留），或改选「${startModeLabel(locale, 'save_only')}」直接使用本地编辑、数字检查与配对计算。`}
                </span>
              </div>
              <div className="workflow-actions">
                {onConfigureModel && (
                  <button type="button" className="button primary" onClick={() => onConfigureModel('workflow_execute')}>
                    {locale === 'en' ? 'Connect Workflow Model →' : '连接工作流模型 →'}
                  </button>
                )}
                <button type="button" className="button outline" onClick={() => {
                  setStartMode('save_only')
                  setSubmitError('')
                }}>
                  {locale === 'en' ? `Switch to "${startModeLabel(locale, 'save_only')}"` : `改选「${startModeLabel(locale, 'save_only')}」`}
                </button>
              </div>
            </div>
          )}
          {effectiveStartMode === 'collaborate' && conversationReadiness && !conversationReadiness.dispatchable && (
            <div className="workflow-bridge-banner warn" role="status">
              <div className="workflow-bridge-copy">
                <strong>
                  {locale === 'en'
                    ? `Conversation model is not ready (${formatPrerequisites(conversationReadiness.prerequisites, true)})`
                    : `当前对话副驾驶尚未就绪（缺项：${formatPrerequisites(conversationReadiness.prerequisites, false)}）`}
                </strong>
                <span className="workflow-note">
                  {locale === 'en'
                    ? `Connect a model for conversation and return here, or switch to "${startModeLabel(locale, 'save_only')}" to create the project locally without calling a model.`
                    : `可连接对话模型后原处返回继续，或改选「${startModeLabel(locale, 'save_only')}」仅保存本地项目（不调用模型）。`}
                </span>
              </div>
              <div className="workflow-actions">
                {onConfigureModel && (
                  <button type="button" className="button primary" onClick={() => onConfigureModel('conversation')}>
                    {locale === 'en' ? 'Connect Conversation Model →' : '连接对话模型 →'}
                  </button>
                )}
                <button type="button" className="button outline" onClick={() => {
                  setStartMode('save_only')
                  setSubmitError('')
                }}>
                  {locale === 'en' ? `Switch to "${startModeLabel(locale, 'save_only')}"` : `改选「${startModeLabel(locale, 'save_only')}」`}
                </button>
              </div>
            </div>
          )}
          {effectiveStartMode === 'start_workflow' && (
            <ExecutionPreviewCard
              preview={startPreview}
              loading={startPreviewLoading}
              differences={startPreviewDiffs}
              compact
            />
          )}
          {requiresVerifiedSources && <p className="workflow-note" id="project-start-source-help">
            {t(locale, 'create.sourceRequiredNote')}
          </p>}
        </div>
      )}
      {submitError && <p className="form-error" role="alert">{submitError}</p>}
      <div className="create-form-sticky-bar">
        <span className="workflow-note sticky-bar-note">
          {t(locale, 'create.selectedTemplate')}
          <strong>
            {selectedTemplate
              ? templateLabel(locale, selectedTemplate.id, selectedTemplate.label)
              : t(locale, 'create.noTemplate')}
          </strong>
          {title.trim() ? ` · ${title.trim()}` : ` · ${t(locale, 'create.enterTitleHint')}`}
        </span>
        <button type="submit" className="button primary" disabled={!template} aria-disabled={pending || !template}>
          {pending ? t(locale, 'create.submitting') : t(locale, 'create.submit')}
        </button>
      </div>
    </form>
  )
}
