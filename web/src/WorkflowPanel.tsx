import { useEffect, useEffectEvent, useId, useRef, useState } from 'react'
import {
  t, useLocale, workflowRunStatusLabel, workflowStepMessage,
  workflowStepStatusLabel, workflowStepTitle, workflowTitle,
} from './i18n'
import { errorMessage, ProjectApiError } from './projects'
import type { TemplateId } from './projects'
import { formatPrerequisites, getExecutorStatus } from './executorApi'
import type { ExecutorRole, RoleReadiness } from './executorApi'
import { WorkflowArtifactHistory } from './WorkflowArtifactHistory'
import { initialCourseDraft, prepareCourse, WorkflowCourseOptions, WorkflowCourseSummary } from './WorkflowCourseOptions'
import { WorkflowPatentFigureLinks } from './WorkflowPatentFigureLinks'
import { initialPatentDraft, preparePatent, WorkflowPatentOptions, WorkflowPatentSummary } from './WorkflowPatentOptions'
import { initialProposalDraft, prepareProposal, WorkflowProposalOptions, WorkflowProposalSummary } from './WorkflowProposalOptions'
import { RunDetail, WorkflowRunHistory } from './WorkflowRunHistory'
import type { WorkflowRunLink } from './WorkflowRunHistory'
import { WorkflowSkipStep } from './WorkflowSkipStep'
import { WorkflowSoftwareBundleDownload } from './WorkflowSoftwareBundleDownload'
import { initialSoftwareDraft, prepareSoftware, WorkflowSoftwareOptions, WorkflowSoftwareSummary } from './WorkflowSoftwareOptions'
import { WorkflowSoftwarePdfDownload } from './WorkflowSoftwarePdfDownload'
import type { SkipTarget } from './WorkflowSkipStep'
import { WorkflowStageAcceptance } from './WorkflowStageAcceptance'
import type { AcceptanceTarget } from './WorkflowStageAcceptance'
import {
  initialTemplateParams,
  normalizeTemplateParams,
  WorkflowTemplateOptions,
  WorkflowTemplateParamsSummary,
} from './WorkflowTemplateOptions'
import type { WorkflowTemplateParamsDraft } from './WorkflowTemplateOptions'
import { WorkflowSelectedTopic, WorkflowTopicChoice } from './WorkflowTopicChoice'
import type { TopicSelectionTarget } from './WorkflowTopicChoice'
import {
  acceptWorkflow, cancelWorkflow, continueWorkflow, getWorkflow, isExecutionPreview, isSoftwarePdfStep, isWorkflowActive, pauseWorkflow,
  previewWorkflow, rerunWorkflow, saveManuscript, selectWorkflowTopic, skipWorkflow, startWorkflow, workflowArtifactPath,
} from './workflow'
import type {
  AcceptWorkflowInput, ContinueWorkflowInput, ExecutionPreview, RerunWorkflowInput, SelectWorkflowTopicInput, SkipWorkflowInput,
  StartWorkflowInput, WorkflowModelId, WorkflowPreviewInput, WorkflowRun, WorkflowRunActionInput, WorkflowSnapshot,
} from './workflow'
import { ExecutionPreviewCard } from './ExecutionPreviewCard'
import { WorkspaceArtifactBundleAdd } from './WorkspaceBundle'
import type { BundleSelection } from './WorkspaceBundle'
import type { FileRecord } from './workspace'
import './workflow.css'

const pollInterval = 1_000
const requestTimeout = 10_000
const topicRequirementsLimit = 4 * 1024
const softwareRegistrationV2 = 'software-registration-v2'
const modelRunBudgetExceededMessage = '项目模型运行次数已达技术上限，请在「项目管理」调高上限后继续原步骤/对话。'

type Attempt =
  | { kind: 'start'; input: StartWorkflowInput }
  | { kind: 'continue'; input: ContinueWorkflowInput }
  | { kind: 'pause'; input: WorkflowRunActionInput }
  | { kind: 'cancel'; input: WorkflowRunActionInput }
  | { kind: 'rerun'; input: RerunWorkflowInput }
  | { kind: 'accept'; input: AcceptWorkflowInput }
  | { kind: 'skip'; input: SkipWorkflowInput }
  | { kind: 'select-topic'; input: SelectWorkflowTopicInput }

type CancelTarget = Omit<WorkflowRunActionInput, 'requestId'>
type RerunTarget = Omit<RerunWorkflowInput, 'requestId'>

function hasNewerRevision(current: WorkflowRun | null | undefined, incoming: WorkflowRun | null) {
  return !!current && !!incoming && current.runId === incoming.runId && current.revision > incoming.revision
}

function requestSignal(controller: AbortController) {
  return AbortSignal.any([controller.signal, AbortSignal.timeout(requestTimeout)])
}

function WorkflowRunContext({ run }: { run: WorkflowRun }) {
  const locale = useLocale()
  const en = locale === 'en'
  const skippedList = run.skippedSteps?.length
    ? (en ? ` · Skipped at start: ${run.skippedSteps.join(', ')}` : ` · 启动时跳过步骤：${run.skippedSteps.join('、')}`)
    : ''
  const customOrderList = run.stepOrder?.length
    ? (en
        ? ` · Custom step order: ${run.steps.map((s) => workflowStepTitle(locale, s.title)).join(' → ')}`
        : ` · 自定义步骤顺序：${run.steps.map((s) => s.title).join(' → ')}`)
    : ''
  return <>
    {run.projectTitle && <p className="workflow-note">{en ? 'Research title' : '本轮研究题目'} <bdi>{run.projectTitle}</bdi></p>}
    {run.contest && <p className="workflow-note">
      {en ? 'Contest spec' : '竞赛规格'} <bdi>{run.contest.name}</bdi>
      {en
        ? ` (${run.contest.language === 'en' ? 'English' : 'Chinese'} · Rules verified ${run.contest.verifiedAt})`
        : `（${run.contest.language === 'en' ? '英文' : '中文'} · 规则校验 ${run.contest.verifiedAt}）`}
    </p>}
    {(run.model || run.reasoningEffort) && <p className="workflow-note">
      {run.model && <>{en ? 'Model' : '本轮模型'} <bdi>{run.model}</bdi> · </>}
      {en ? 'Reasoning' : '推理档'} <bdi>{run.reasoningEffort || (en ? 'Default' : '默认')}</bdi>
    </p>}
    {(run.maxStepRetries !== undefined || (run.stepOrder && run.stepOrder.length > 0)) && <p className="workflow-note">
      {run.maxStepRetries !== undefined && (en ? <>Max step retries: {run.maxStepRetries}</> : <>单步重试上限 {run.maxStepRetries} 次</>)}
      {skippedList}
      {customOrderList}
    </p>}
    {run.evidenceTasks && run.evidenceTasks.length > 0 && <p className="workflow-note">
      {en
        ? `Linked ${run.evidenceTasks.length} paired compute receipt(s) (${run.evidenceTasks.map((item) => item.inputPath).join(', ')})`
        : `本轮已衔接配对计算回执 ${run.evidenceTasks.length} 份（${run.evidenceTasks.map((item) => item.inputPath).join('、')}）`}
    </p>}
  </>
}

function WorkflowSteps({ projectId, run, rerun, softwarePdfConfigured, patentWordConfigured, bundleSelection }: {
  projectId: string
  run: WorkflowRun
  bundleSelection: BundleSelection
  softwarePdfConfigured?: boolean
  patentWordConfigured?: boolean
  rerun?: {
    selected?: string
    disabled: boolean
    pending: boolean
    retry: boolean
    onSelect: (target: RerunTarget) => void
    onConfirm: () => void
    onCancel: () => void
  }
}) {
  const locale = useLocale()
  const en = locale === 'en'
  const confirmationId = useId()
  const selectedButton = useRef<HTMLButtonElement>(null)
  const softwarePdfEnabled = softwarePdfConfigured === true
    && (run.workflowKey === 'software-registration-v1' || run.workflowKey === softwareRegistrationV2)
  return (
    <ol className="workflow-steps" aria-label={en ? 'Workflow steps' : '工作流步骤'}>
      {run.steps.map((step) => {
        const displayTitle = workflowStepTitle(locale, step.title)
        const selected = rerun?.selected === step.key
        const eligible = !!rerun && step.rerunnable === true
        const skipped = step.status === 'SKIPPED'
        const runLabel = skipped ? (en ? 'Run Step' : '运行此步骤') : (en ? 'Rerun Step' : '重跑此步骤')
        const canDownload = step.status === 'SUCCEEDED' && (!!rerun || !!step.artifactId)
        const downloadLabel = rerun
          ? (en ? 'Download Current Artifact' : '下载当前成果')
          : (en ? 'Download Run Artifact' : '下载该轮成果')
        const hasHistory = (step.artifactCount ?? 0) > 0 || step.status === 'SUCCEEDED' || step.status === 'STALE'
        const pdfStep = softwarePdfEnabled && isSoftwarePdfStep(step.key) ? step.key : undefined
        const patentFigures = run.workflowKey === 'patent-disclosure-v2' && step.key === 'figures'
        return <li key={step.key} data-workflow-step-key={step.key}>
          <div className="workflow-step-heading">
            <strong dir="auto">{displayTitle}</strong>
            <span className="workflow-step-status" data-status={step.status}>{workflowStepStatusLabel(locale, step.status)}</span>
          </div>
          {(step.model || step.reasoningEffort) && <p className="workflow-note">
            {step.model && <>{en ? 'Step model' : '步骤模型'} <bdi>{step.model}</bdi> · </>}
            {en ? 'Reasoning' : '推理档'} <bdi>{step.reasoningEffort || (en ? 'Default' : '默认')}</bdi>
          </p>}
          {step.message && <p className="workflow-note workflow-step-message" dir="auto">{workflowStepMessage(locale, step.message)}</p>}
          {step.source && <p className="workflow-note">
            {en ? 'Workspace source' : '工作区来源'} <bdi>{step.source.path}</bdi> · {en ? 'Version' : '版本'} <bdi>{step.source.versionId}</bdi>
          </p>}
          {(canDownload || eligible) && <div className="workflow-actions">
            {canDownload && <a className="workflow-download"
              href={workflowArtifactPath(projectId, run.runId, step.key, step.artifactId)}
              aria-label={en ? `${downloadLabel}: ${displayTitle}` : `${downloadLabel}：${displayTitle}`} download>{downloadLabel}</a>}
            {canDownload && <WorkspaceArtifactBundleAdd artifactId={step.artifactId} name={step.artifactName}
              size={step.artifactSize} selection={bundleSelection} />}
            {canDownload && pdfStep && step.artifactId && (
              <WorkflowSoftwarePdfDownload projectId={projectId} runId={run.runId} stepKey={pdfStep}
                stepTitle={displayTitle} artifactId={step.artifactId} />
            )}
            {canDownload && patentFigures && step.artifactId && (
              <WorkflowPatentFigureLinks projectId={projectId} runId={run.runId} artifactId={step.artifactId}
                wordEnabled={patentWordConfigured === true} />
            )}
            {rerun && eligible && <button className="button outline" type="button" disabled={rerun.disabled}
              aria-label={en ? `${runLabel}: ${displayTitle}` : `${runLabel}：${displayTitle}`} aria-expanded={selected}
              aria-controls={selected ? confirmationId : undefined} onClick={(event) => {
                if (selected) rerun.onCancel()
                else {
                  selectedButton.current = event.currentTarget
                  rerun.onSelect({ runId: run.runId, expectedRevision: run.revision, stepKey: step.key })
                }
              }}>{runLabel}</button>}
          </div>}
          {rerun && selected && <div className="workflow-rerun-confirm" id={confirmationId} role="group" aria-labelledby={`${confirmationId}-help`}>
            <p className="workflow-note" id={`${confirmationId}-help`}>
              {skipped
                ? (en ? `Run "${displayTitle}" only.` : `仅运行「${displayTitle}」。`)
                : (en
                    ? `Rerun "${displayTitle}" only. Previous artifacts remain downloadable from history, and downstream outputs will be marked for recomputation.`
                    : `仅重跑「${displayTitle}」。旧成果仍可从历史下载，后续已生成的成果会标为待重算。`)}
            </p>
            <div className="workflow-actions">
              <button className="button primary" type="button" disabled={!eligible || (rerun.disabled && !rerun.pending)}
                aria-disabled={rerun.pending} onClick={rerun.onConfirm}>
                {rerun.pending
                  ? (en ? 'Submitting…' : '正在提交…')
                  : en
                    ? `${rerun.retry ? 'Retry ' : 'Confirm '}${skipped ? 'Run' : 'Rerun'}`
                    : `${rerun.retry ? '重试' : '确认'}${skipped ? '运行' : '重跑'}`}
              </button>
              <button className="button outline" type="button" disabled={rerun.pending} onClick={() => {
                rerun.onCancel()
                selectedButton.current?.focus()
              }}>{en ? 'Cancel' : '取消'}</button>
            </div>
          </div>}
          {hasHistory && <WorkflowArtifactHistory projectId={projectId} runId={run.runId} stepKey={step.key}
            stepTitle={step.title} artifactId={step.artifactId} count={step.artifactCount}
            softwarePdfEnabled={pdfStep !== undefined} patentFigures={patentFigures}
            patentWordConfigured={patentWordConfigured} bundleSelection={bundleSelection} />}
        </li>
      })}
    </ol>
  )
}

function ManuscriptHandoff({ projectId, runId, artifactId, onSaved }: {
  projectId: string
  runId: string
  artifactId: string
  onSaved: (path: string) => void
}) {
  const locale = useLocale()
  const en = locale === 'en'
  const active = useRef<AbortController | null>(null)
  const [saving, setSaving] = useState(false)
  const [saved, setSaved] = useState(false)
  const [error, setError] = useState('')
  useEffect(() => () => active.current?.abort(), [])

  async function save() {
    if (active.current) return
    const controller = new AbortController()
    active.current = controller
    setSaving(true)
    setError('')
    try {
      const file = await saveManuscript(projectId, runId, requestSignal(controller), artifactId)
      if (controller.signal.aborted) return
      onSaved(file.path)
      setSaved(true)
    } catch (cause) {
      if (!controller.signal.aborted) setError(errorMessage(cause))
    } finally {
      active.current = null
      if (!controller.signal.aborted) setSaving(false)
    }
  }

  return <div className="workflow-actions">
    {saved ? <a className="workflow-download" href="#project-workspace">{en ? 'Go to Text Workspace' : '前往文本工作区'}</a> :
      <button className="button outline" type="button" disabled={saving} onClick={() => void save()}>
        {saving ? (en ? 'Saving manuscript…' : '正在保存稿件…') : (en ? 'Save Manuscript to Workspace' : '保存稿件到工作区')}
      </button>}
    {error && <p className="form-error" role="alert">{workflowStepMessage(locale, error)}</p>}
  </div>
}

export function WorkflowPanel({ projectId, templateId, onManuscriptSaved, refreshVersion = 0,
  readinessRevision = 0, onConfigureModel,
  initialContestId, workflowRunLink, onDismissWorkflowRun, acceptanceDraft, onClearAcceptanceDraft, bundleSelection, onNavigateTab }: {
  projectId: string
  templateId: Exclude<TemplateId, 'freeform' | 'automatic_review' | 'interactive_survey' | 'engineering_project'>
  bundleSelection: BundleSelection
  onManuscriptSaved: (path: string) => void
  refreshVersion?: number
  readinessRevision?: number
  onConfigureModel?: (role: ExecutorRole) => void
  initialContestId?: string
  workflowRunLink?: WorkflowRunLink
  onDismissWorkflowRun?: () => void
  acceptanceDraft?: { file: FileRecord; openId: number }
  onClearAcceptanceDraft: (openId: number) => void
  onNavigateTab?: (tab: 'materials' | 'compute') => void
}) {
  const isReview = templateId === 'literature_review'
  const isPaper = templateId === 'paper'
  const isTopic = templateId === 'topic'
  const courseTemplate = templateId === 'course_paper' || templateId === 'course_report' ? templateId : null
  const isProposal = templateId === 'proposal'
  const isSoftware = templateId === 'software_registration'
  const isPatent = templateId === 'patent_disclosure'
  const isMathModeling = templateId === 'math_modeling'
  const defaultCheckpoints = isSoftware || isPatent
  const locale = useLocale()
  const en = locale === 'en'
  const title = workflowTitle(locale, templateId)
  const checkpointLabel = en ? {
    experiment: 'Pause for my confirmation after generating the experiment plan',
    literature_review: 'Pause for my confirmation after organizing themes',
    paper: 'Pause for my confirmation after drafting the outline',
    topic: 'Let me confirm the topic after shortlisting',
    proposal: 'Pause for my confirmation after proposal planning',
    course_paper: 'Pause for my confirmation after course writing plan',
    course_report: 'Pause for my confirmation after course writing plan',
    software_registration: 'Pause for my confirmation after user manual draft',
    patent_disclosure: 'Pause for my confirmation after technical solution outline',
    full_research: 'Pause for my confirmation after topic & research contract',
    chinese_paper: 'Pause for my confirmation after Chinese outline',
    humanities_paper: 'Pause for my confirmation after argumentation outline',
    thesis: 'Pause for my confirmation after table of contents & literature plan',
    existing_materials: 'Pause for my confirmation after compilation plan',
    market_research: 'Pause for my confirmation after questionnaire & coding design',
    math_modeling: 'Pause for my confirmation after problem decomposition & assumptions',
    big_data_contest: 'Pause for my confirmation after feature & baseline plan',
  }[templateId] : {
    experiment: '生成实验计划后，等待我确认再继续',
    literature_review: '整理主题后，等待我确认再继续',
    paper: '生成大纲后，等待我确认再继续',
    topic: '入围后由我确认选题',
    proposal: '完成开题规划后由我确认',
    course_paper: '完成课程写作规划后由我确认',
    course_report: '完成课程写作规划后由我确认',
    software_registration: '操作手册草稿完成后由我确认',
    patent_disclosure: '技术方案草案完成后由我确认',
    full_research: '完成选题与研究契约后由我确认',
    chinese_paper: '完成中文大纲后由我确认',
    humanities_paper: '完成论证大纲后由我确认',
    thesis: '完成目录与文献规划后由我确认',
    existing_materials: '完成成稿规划后由我确认',
    market_research: '完成问卷与编码设计后由我确认',
    math_modeling: '完成问题拆解与假设后由我确认',
    big_data_contest: '完成特征与基线方案后由我确认',
  }[templateId]
  const checkpointHint = en ? {
    experiment: 'Confirm the experiment plan to generate the acceptance checklist.',
    literature_review: 'Confirm the theme plan to draft the literature review.',
    paper: 'Confirm the paper outline to draft the manuscript.',
    topic: 'Confirm to continue topic generation.',
    proposal: 'Confirm the proposal outline to continue drafting.',
    course_paper: 'Confirm the course plan to begin section drafting.',
    course_report: 'Confirm the course plan to begin section drafting.',
    software_registration: 'Review the manual draft, then confirm to prepare program materials.',
    patent_disclosure: 'Review the solution outline, then confirm to draft the disclosure.',
    full_research: 'Confirm the topic & contract to advance experiments and drafting.',
    chinese_paper: 'Confirm the Chinese outline to start manuscript drafting.',
    humanities_paper: 'Confirm the argumentation outline to start chapter writing.',
    thesis: 'Confirm the outline & literature plan to draft main chapters.',
    existing_materials: 'Confirm the compilation plan to begin integrated writing.',
    market_research: 'Confirm the survey design to continue cleaning and statistical analysis.',
    math_modeling: 'Confirm decomposition & assumptions to enter modeling and solving.',
    big_data_contest: 'Confirm features & baseline to enter iteration and ablation.',
  }[templateId] : {
    experiment: '确认实验计划后生成验收清单。',
    literature_review: '确认主题规划后撰写综述。',
    paper: '确认论文大纲后生成正文。',
    topic: '确认后继续本轮选题。',
    proposal: '确认开题规划后继续撰写',
    course_paper: '确认课程写作规划后开始分节撰写。',
    course_report: '确认课程写作规划后开始分节撰写。',
    software_registration: '核对操作手册草稿后，确认继续整理程序材料。',
    patent_disclosure: '核对技术方案草案后，确认继续编写技术交底稿。',
    full_research: '确认选题与研究契约后推进实验与论文撰写。',
    chinese_paper: '确认中文大纲后开始正文撰写。',
    humanities_paper: '确认论证大纲后开始章节写作。',
    thesis: '确认目录与文献规划后开始主体章节撰写。',
    existing_materials: '确认成稿规划后开始整合撰写。',
    market_research: '确认问卷与编码设计后继续数据清洗与统计解读。',
    math_modeling: '确认问题拆解与假设后进入模型构建与求解验证。',
    big_data_contest: '确认特征与基线方案后进入模型迭代与消融验证。',
  }[templateId]
  const headingId = useId()
  const heading = useRef<HTMLHeadingElement>(null)
  const cancelButton = useRef<HTMLButtonElement>(null)
  const submission = useRef<AbortController | null>(null)
  const [snapshot, setSnapshot] = useState<WorkflowSnapshot | null>(null)
  const [preferredModelId, setPreferredModelId] = useState<WorkflowModelId>()
  const [stepModelChoices, setStepModelChoices] = useState(() => new Map<string, WorkflowModelId>())
  const [checkpoints, setCheckpoints] = useState(defaultCheckpoints)
  const [targetPaperCount, setTargetPaperCount] = useState('20')
  const [paperLanguage, setPaperLanguage] = useState<'zh' | 'en'>('zh')
  const [paperOutline, setPaperOutline] = useState('')
  const [topicRequirements, setTopicRequirements] = useState('')
  const [templateParamsDraft, setTemplateParamsDraft] = useState<WorkflowTemplateParamsDraft>(() => initialTemplateParams(templateId))
  const [proposalDraft, setProposalDraft] = useState(initialProposalDraft)
  const [courseDraft, setCourseDraft] = useState(() => initialCourseDraft(courseTemplate))
  const [softwareDraft, setSoftwareDraft] = useState(initialSoftwareDraft)
  const [patentDraft, setPatentDraft] = useState(initialPatentDraft)
  const [preferredContestId, setPreferredContestId] = useState(initialContestId ?? '')
  const [skippedSteps, setSkippedSteps] = useState<string[]>([])
  const [customStepOrder, setCustomStepOrder] = useState<string[]>([])
  const [maxStepRetriesText, setMaxStepRetriesText] = useState('2')
  const [throughStep, setThroughStep] = useState('')
  const [refreshing, setRefreshing] = useState(true)
  const [reload, setReload] = useState(0)
  const [readError, setReadError] = useState('')
  const [actionError, setActionError] = useState('')
  const [acceptError, setAcceptError] = useState<AcceptanceTarget & { message: string }>()
  const [feedback, setFeedback] = useState('')
  const [retry, setRetry] = useState<Attempt | null>(null)
  const [rerunTarget, setRerunTarget] = useState<RerunTarget | null>(null)
  const [cancelTarget, setCancelTarget] = useState<CancelTarget | null>(null)
  const [pending, setPending] = useState<Attempt['kind'] | null>(null)
  const [execReadiness, setExecReadiness] = useState<RoleReadiness>()
  const [explicitZeroFiles, setExplicitZeroFiles] = useState(false)
  const [allowWebSearch, setAllowWebSearch] = useState(true)
  const [execPreview, setExecPreview] = useState<ExecutionPreview | null>(null)
  const [previewLoading, setPreviewLoading] = useState(false)
  const [previewDiffs, setPreviewDiffs] = useState<string[]>([])
  const run = snapshot?.run ?? null
  const acceptStep = run?.steps.find((step) => step.key === run.acceptStepKey)
  const skipStep = run?.steps.find((step) => step.key === run.skipStepKey)
  const manuscript = run?.steps.find((step) => step.key === 'manuscript' && step.status === 'SUCCEEDED')
  const cancelled = run?.status === 'CANCELLED'
  const completedWithSkip = run?.status === 'COMPLETED' && run.steps.some((step) => step.status === 'SKIPPED')
  const canStart = snapshot !== null && (run === null || run.status === 'COMPLETED' || run.status === 'IMPORTED' || cancelled)
  const waiting = run?.status === 'WAITING_CHECKPOINT'
  const nextStepObj = run?.nextStepKey ? run.steps.find((s) => s.key === run.nextStepKey) : undefined
  const nextStepLabel = nextStepObj ? workflowStepTitle(locale, nextStepObj.title) : run?.nextStepKey
  const checkpointMessage = run?.pauseReason === 'STEP_BY_STEP_REVIEW'
    ? (en
        ? `Step-by-step approval: review the completed artifact, then click Continue to run "${nextStepLabel ?? 'the next step'}".`
        : `逐步确认模式：请审阅上方已完成的步骤产物，确认后点击「继续工作流」运行下一步「${nextStepLabel ?? '后续步骤'}」。`)
    : run?.confirmEachStep
      ? (en ? 'Review the completed artifact, then confirm to run the next step.' : '核对已完成的成果后，确认运行下一步。')
      : run?.workflowKey === softwareRegistrationV2
        ? (en
            ? 'Review the user manual draft, then confirm to prepare program materials. If no source code is available, the next step generates a Python sample for review.'
            : '核对操作手册草稿后，确认继续整理程序材料。若无可用源码，下一步会生成待核对的 Python 示例。')
        : checkpointHint
  const waitingTopic = run?.status === 'WAITING_TOPIC_CHOICE'
  const rangeCompleted = run?.status === 'RANGE_COMPLETED'
  const pausing = run?.status === 'PAUSING'
  const paused = run?.status === 'PAUSED'
  const canContinue = rangeCompleted || waiting || paused || run?.status === 'FAILED' || run?.status === 'INTERRUPTED'
  const canPause = run?.status === 'QUEUED' || run?.status === 'RUNNING'
  const canCancel = canPause || canContinue || waitingTopic
  const selectedCancel = canCancel && cancelTarget && run?.runId === cancelTarget.runId ? cancelTarget : null
  const confirmingCancel = selectedCancel !== null
  const cancelConfirmationId = `${headingId}-cancel-confirmation`
  const defaultStartSteps = snapshot?.steps ?? []
  const orderedStartSteps = (() => {
    if (!canStart || customStepOrder.length !== defaultStartSteps.length || customStepOrder.length === 0) {
      return defaultStartSteps
    }
    const byKey = new Map(defaultStartSteps.map((step) => [step.key, step]))
    const mapped = customStepOrder.map((key) => byKey.get(key)).filter((step): step is NonNullable<typeof step> => !!step)
    return mapped.length === defaultStartSteps.length ? mapped : defaultStartSteps
  })()
  const isCustomOrder = canStart && orderedStartSteps.some((step, idx) => step.key !== defaultStartSteps[idx]?.key)
  const steps = (canStart ? orderedStartSteps : run?.steps) ?? []
  const rangeStartIndex = rangeCompleted
    ? run.steps.findIndex((step) => step.status !== 'SUCCEEDED' && step.status !== 'SKIPPED')
    : canStart ? 0 : -1
  const rangeSteps = rangeStartIndex >= 0 ? steps.slice(rangeStartIndex) : []
  const firstStep = rangeSteps[0]
  const lastStep = rangeSteps.at(-1)
  const endStep = rangeSteps.some((step) => step.key === throughStep) ? throughStep : ''
  const modelOptions = snapshot?.modelOptions ?? []
  const startModel = modelOptions.find(({ id }) => id === preferredModelId) ?? modelOptions[0]
  const modelSteps = canStart && modelOptions.length > 1 ? steps.filter((step) => step.requiresModel) : []
  const modelSelectOptions = modelOptions.map(({ id, model, reasoningEffort }) => (
    <option key={id} value={id}>
      {en ? `${model} · Reasoning ${reasoningEffort || 'Default'}` : `${model} · 推理档 ${reasoningEffort || '默认'}`}
    </option>
  ))
  const retryStart = retry?.kind === 'start' && (retry.input.throughStep ?? '') === endStep
    && retry.input.modelId === startModel?.id ? retry : null
  const retryContinue = retry?.kind === 'continue' && retry.input.runId === run?.runId
    && retry.input.expectedRevision === run.revision && (retry.input.throughStep ?? '') === endStep ? retry : null
  const retryPause = retry?.kind === 'pause' && retry.input.runId === run?.runId
    && retry.input.expectedRevision === run.revision ? retry : null
  const retryCancel = retry?.kind === 'cancel' && selectedCancel
    && retry.input.runId === selectedCancel.runId && retry.input.expectedRevision === selectedCancel.expectedRevision ? retry : null
  const scopeStart = run?.steps.find((step) => step.key === run.scope.startStep)
  const scopeEnd = run?.steps.find((step) => step.key === run.scope.endStep)
  const modelUnavailable = snapshot?.modelConfigured === false
  const requestBlocked = refreshing || readError !== '' || pending !== null
  const topicSelectionDisabled = requestBlocked || (modelUnavailable && run?.scope.endStep !== 'shortlist')
  const actionDisabled = requestBlocked || modelUnavailable || ((canStart || rangeCompleted) && !firstStep)
  const rerunDisabled = requestBlocked || modelUnavailable
  const selectedRerun = rerunTarget && run?.runId === rerunTarget.runId ? rerunTarget : null
  const retryRerun = retry?.kind === 'rerun' && selectedRerun
    && retry.input.runId === selectedRerun.runId && retry.input.expectedRevision === selectedRerun.expectedRevision
    && retry.input.stepKey === selectedRerun.stepKey ? retry : null
  const retryAcceptance = retry?.kind === 'accept' && run?.runId === retry.input.runId
    && run.revision === retry.input.expectedRevision && acceptStep?.key === retry.input.stepKey ? retry : null
  const retrySkip = retry?.kind === 'skip' && run?.runId === retry.input.runId
    && run.revision === retry.input.expectedRevision && skipStep?.key === retry.input.stepKey ? retry : null
  const retryTopic = retry?.kind === 'select-topic' && waitingTopic && run.runId === retry.input.runId
    && run.revision === retry.input.expectedRevision ? retry : null
  const acceptanceError = acceptError && run?.runId === acceptError.runId
    && run.revision === acceptError.expectedRevision && acceptStep?.key === acceptError.stepKey ? acceptError : undefined
  const target = Number(targetPaperCount)
  const validTarget = !isReview || (Number.isInteger(target) && target >= 10 && target <= 80)
  const requirements = topicRequirements.trim()
  const invalidRequirements = isTopic && (new TextEncoder().encode(requirements).length > topicRequirementsLimit
    || requirements.includes('\0'))
  const proposal = isProposal ? prepareProposal(proposalDraft) : undefined
  const course = courseTemplate ? prepareCourse(courseTemplate, courseDraft) : undefined
  const software = isSoftware ? prepareSoftware(softwareDraft) : undefined
  const patent = isPatent ? preparePatent(patentDraft) : undefined
  const contests = snapshot?.contests ?? []
  const selectedContest = isMathModeling
    ? (contests.find((item) => item.id === preferredContestId) ?? contests[0])
    : undefined
  const optionalSteps = canStart ? steps.filter((step) => step.optional) : []
  const parsedRetries = Number(maxStepRetriesText)
  const invalidRetries = !Number.isInteger(parsedRetries) || parsedRetries < 1 || parsedRetries > 5
  const invalidStart = !validTarget || invalidRequirements || invalidRetries || proposal?.valid === false
    || course?.valid === false || software?.valid === false || !!patent?.descriptionError
  let modelInputNotice: string | undefined
  if (isPatent) {
    modelInputNotice = en
      ? 'When drafting the technical solution and disclosure, the solution title, description, and selected material excerpts are sent to the research model.'
      : '编写技术方案草案和交底稿时，技术方案名称、技术说明及所选资料的文字节选会发送给研究模型。'
  } else if (isSoftware) {
    modelInputNotice = en
      ? 'When drafting the user manual, the software name, version, description, and selected document excerpts are sent to the research model. Source code is processed locally.'
      : '编制操作手册时，软件名称、版本、说明、资料信息和说明文档节选会发送给研究模型。源码正文用于在本机整理程序材料。'
  } else if (courseTemplate) {
    modelInputNotice = en
      ? 'Once started, additional requirements, selected material excerpts, and verified literature metadata are sent to the research model.'
      : '启动后，补充要求、所选资料的文字节选和本轮文献元数据会发送给研究模型。'
  }
  const currentRun = useEffectEvent(() => run)

  useEffect(() => {
    const controller = new AbortController()
    let timer: number | undefined
    let active = isWorkflowActive(currentRun())

    async function read() {
      try {
        const next = await getWorkflow(projectId, requestSignal(controller))
        if (controller.signal.aborted) return
        const latest = currentRun()
        active = isWorkflowActive(hasNewerRevision(latest, next.run) ? latest : next.run)
        setSnapshot((current) => current && hasNewerRevision(current.run, next.run) ? { ...next, run: current.run } : next)
        setReadError('')
      } catch (error) {
        if (controller.signal.aborted) return
        if (error instanceof ProjectApiError && error.status > 0 && error.status < 500) active = false
        setReadError(errorMessage(error))
      } finally {
        if (!controller.signal.aborted) {
          setRefreshing(false)
          if (active) timer = window.setTimeout(read, pollInterval)
        }
      }
    }

    setRefreshing(true)
    void read()
    return () => {
      window.clearTimeout(timer)
      controller.abort()
    }
  }, [projectId, reload, refreshVersion, readinessRevision])

  useEffect(() => {
    const controller = new AbortController()
    void getExecutorStatus(projectId, requestSignal(controller)).then((st) => {
      if (!controller.signal.aborted) {
        setExecReadiness(st.roleReadiness?.workflow_execute)
      }
    }).catch(() => {
      // Optional readiness probe; snapshot.modelConfigured remains authoritative fallback.
    })
    return () => controller.abort()
  }, [projectId, reload, refreshVersion, readinessRevision])

  const activeSkippedForPreview = optionalSteps.map((step) => step.key).filter((key) => skippedSteps.includes(key))
  const customOrderForPreview = isCustomOrder ? orderedStartSteps.map((step) => step.key) : undefined
  const previewPayloadKey = canStart && !invalidStart
    ? JSON.stringify({
        checkpoints,
        modelId: startModel?.id,
        targetPaperCount: isReview ? target : undefined,
        paper: isPaper ? { language: paperLanguage, outline: paperOutline } : undefined,
        topic: isTopic ? { requirements: requirements || undefined } : undefined,
        proposal: proposal?.options,
        course: course?.options,
        software: software?.options,
        patent: patent?.options,
        contestId: selectedContest?.id,
        skippedSteps: activeSkippedForPreview.length ? activeSkippedForPreview : undefined,
        stepOrder: customOrderForPreview,
        maxStepRetries: parsedRetries !== 2 ? parsedRetries : undefined,
        templateParams: normalizeTemplateParams(templateId, templateParamsDraft),
        throughStep: endStep || undefined,
        explicitZeroFiles,
        allowWebSearch,
        readinessRevision,
      })
    : ''

  useEffect(() => {
    if (!previewPayloadKey) {
      setExecPreview(null)
      setPreviewLoading(false)
      return
    }
    const controller = new AbortController()
    const timer = window.setTimeout(() => {
      setPreviewLoading(true)
      const stepModelIds: Record<string, WorkflowModelId> = {}
      for (const { key } of modelSteps) {
        const modelId = stepModelChoices.get(key)
        if (modelId) stepModelIds[key] = modelId
      }
      const input: WorkflowPreviewInput = {
        checkpoints,
        modelId: startModel?.id,
        stepModelIds: Object.keys(stepModelIds).length ? stepModelIds : undefined,
        targetPaperCount: isReview ? target : undefined,
        paper: isPaper ? { language: paperLanguage, outline: paperOutline } : undefined,
        topic: isTopic ? { requirements: requirements || undefined } : undefined,
        proposal: proposal?.options,
        course: course?.options,
        software: software?.options,
        patent: patent?.options,
        contestId: selectedContest?.id,
        skippedSteps: activeSkippedForPreview.length ? activeSkippedForPreview : undefined,
        stepOrder: customOrderForPreview,
        maxStepRetries: parsedRetries !== 2 ? parsedRetries : undefined,
        templateParams: normalizeTemplateParams(templateId, templateParamsDraft),
        throughStep: endStep || undefined,
        workspaceVersionIds: explicitZeroFiles ? [] : undefined,
        materialIds: explicitZeroFiles ? [] : undefined,
        allowWebSearch,
      }
      void previewWorkflow(projectId, input, requestSignal(controller)).then((next) => {
        if (!controller.signal.aborted) {
          setExecPreview(next)
        }
      }).catch(() => {
        if (!controller.signal.aborted) setExecPreview(null)
      }).finally(() => {
        if (!controller.signal.aborted) setPreviewLoading(false)
      })
    }, 120)
    return () => {
      window.clearTimeout(timer)
      controller.abort()
    }
  }, [projectId, previewPayloadKey])

  useEffect(() => () => submission.current?.abort(), [])

  function refresh() {
    setRefreshing(true)
    setReload((value) => value + 1)
  }

  function canSwapStartSteps(indexA: number, indexB: number) {
    if (indexA < 0 || indexB >= orderedStartSteps.length || indexB !== indexA + 1) return false
    const first = orderedStartSteps[indexA]
    const second = orderedStartSteps[indexB]
    return !second.dependsOn?.includes(first.key)
  }

  function moveStartStep(index: number, delta: -1 | 1) {
    const targetIndex = index + delta
    const low = Math.min(index, targetIndex)
    const high = Math.max(index, targetIndex)
    if (!canSwapStartSteps(low, high)) return
    const nextOrder = orderedStartSteps.map((step) => step.key)
    const temp = nextOrder[low]
    nextOrder[low] = nextOrder[high]
    nextOrder[high] = temp
    setCustomStepOrder(nextOrder)
    if (retry?.kind === 'start') setRetry(null)
    setActionError('')
  }

  function changeStepModel(stepKey: string, value: string) {
    const modelId = modelOptions.find(({ id }) => id === value)?.id
    if ((value !== '' && !modelId) || modelId === stepModelChoices.get(stepKey)) return
    setStepModelChoices((current) => {
      const next = new Map(current)
      if (modelId) next.set(stepKey, modelId)
      else next.delete(stepKey)
      return next
    })
    if (retry?.kind === 'start') setRetry(null)
    setActionError('')
  }

  function toggleCancelConfirmation() {
    if (!run || !canCancel || requestBlocked || submission.current) return
    if (confirmingCancel) {
      setCancelTarget(null)
    } else {
      setRerunTarget(null)
      setCancelTarget({ runId: run.runId, expectedRevision: run.revision })
    }
  }

  async function submit(...[kind, stepTarget]:
    | [Exclude<Attempt['kind'], 'accept' | 'skip' | 'select-topic'>]
    | ['accept', AcceptanceTarget]
    | ['skip', SkipTarget]
    | ['select-topic', TopicSelectionTarget]
  ) {
    if (submission.current || requestBlocked) return
    if (kind === 'pause') {
      if (!canPause) return
    } else if (kind === 'cancel') {
      if (!selectedCancel) return
    } else if (kind === 'accept' || kind === 'skip') {
      const step = kind === 'accept' ? acceptStep : skipStep
      if (!run || stepTarget.runId !== run.runId || stepTarget.expectedRevision !== run.revision
        || stepTarget.stepKey !== step?.key) return
    } else if (kind === 'select-topic') {
      if (topicSelectionDisabled || !waitingTopic || stepTarget.runId !== run.runId
        || stepTarget.expectedRevision !== run.revision
        || !run.topicChoice?.candidates.some(({ number }) => number === stepTarget.candidateNumber)) return
    } else if (kind === 'rerun') {
      if (rerunDisabled || !selectedRerun || !run) return
      if (!run.steps.some((step) => step.key === selectedRerun.stepKey && step.rerunnable === true)) return
    } else if (actionDisabled || (kind === 'start' ? !canStart || invalidStart : !canContinue)) return
    const outline = paperOutline
    if (kind === 'start' && isPaper && new TextEncoder().encode(outline).length > 16_384) {
      setActionError(en ? 'Outline exceeds 16 KiB. Please shorten it before submitting.' : '大纲超过 16 KiB，请缩短后提交。')
      return
    }
    const controller = new AbortController()
    const control = document.activeElement
    submission.current = controller
    setPending(kind)
    setActionError('')
    setAcceptError(undefined)
    setFeedback('')
    let attempt: Attempt | null = {
      start: retryStart, continue: retryContinue, pause: retryPause, cancel: retryCancel, rerun: retryRerun,
      accept: kind === 'accept' && retryAcceptance?.input.sourceVersionId === stepTarget.sourceVersionId ? retryAcceptance : null,
      skip: kind === 'skip' && retrySkip?.input.reason === stepTarget.reason ? retrySkip : null,
      'select-topic': kind === 'select-topic' && retryTopic?.input.candidateNumber === stepTarget.candidateNumber ? retryTopic : null,
    }[kind]
    try {
      if (!attempt) {
        const requestId = crypto.randomUUID()
        if (kind === 'start') {
          setPreferredModelId(startModel?.id)
          const stepModelIds: Record<string, WorkflowModelId> = {}
          for (const { key } of modelSteps) {
            const modelId = stepModelChoices.get(key)
            if (modelId) stepModelIds[key] = modelId
          }
          const activeSkipped = optionalSteps.map((step) => step.key).filter((key) => skippedSteps.includes(key))
          attempt = { kind, input: {
            requestId, checkpoints, modelId: startModel?.id,
            stepModelIds: Object.keys(stepModelIds).length ? stepModelIds : undefined,
            targetPaperCount: isReview ? target : undefined,
            paper: isPaper ? { language: paperLanguage, outline } : undefined,
            topic: isTopic ? { requirements: requirements || undefined } : undefined,
            proposal: proposal?.options,
            course: course?.options,
            software: software?.options,
            patent: patent?.options,
            contestId: selectedContest?.id,
            skippedSteps: activeSkipped.length ? activeSkipped : undefined,
            stepOrder: isCustomOrder ? orderedStartSteps.map((step) => step.key) : undefined,
            maxStepRetries: parsedRetries !== 2 ? parsedRetries : undefined,
            templateParams: normalizeTemplateParams(templateId, templateParamsDraft),
            throughStep: endStep || undefined,
            previewHash: execPreview?.previewHash,
            workspaceVersionIds: explicitZeroFiles ? [] : undefined,
            materialIds: explicitZeroFiles ? [] : undefined,
            allowWebSearch,
          } }
        } else if (kind === 'rerun') {
          if (!selectedRerun) return
          attempt = { kind, input: { requestId, ...selectedRerun } }
        } else if (kind === 'cancel') {
          if (!selectedCancel) return
          attempt = { kind, input: { requestId, ...selectedCancel } }
        } else if (kind === 'accept') {
          attempt = { kind, input: { requestId, ...stepTarget } }
        } else if (kind === 'skip') {
          attempt = { kind, input: { requestId, ...stepTarget } }
        } else if (kind === 'select-topic') {
          attempt = { kind, input: { requestId, ...stepTarget } }
        } else {
          if (!run) return
          const input = { requestId, runId: run.runId, expectedRevision: run.revision }
          attempt = kind === 'pause' ? { kind, input }
            : { kind, input: { ...input, throughStep: rangeCompleted && endStep ? endStep : undefined } }
        }
      }
      const signal = requestSignal(controller)
      let updated: WorkflowRun
      switch (attempt.kind) {
        case 'start': updated = await startWorkflow(projectId, attempt.input, signal); break
        case 'continue': updated = await continueWorkflow(projectId, attempt.input, signal); break
        case 'pause': updated = await pauseWorkflow(projectId, attempt.input, signal); break
        case 'cancel': updated = await cancelWorkflow(projectId, attempt.input, signal); break
        case 'rerun': updated = await rerunWorkflow(projectId, attempt.input, signal); break
        case 'accept': updated = await acceptWorkflow(projectId, attempt.input, signal); break
        case 'skip': updated = await skipWorkflow(projectId, attempt.input, signal); break
        case 'select-topic': updated = await selectWorkflowTopic(projectId, attempt.input, signal); break
      }
      if (controller.signal.aborted) return
      setRetry(null)
      setPreviewDiffs([])
      setRerunTarget(null)
      setCancelTarget(null)
      setThroughStep('')
      if (attempt.kind === 'start') {
        setPreferredModelId(undefined)
        setStepModelChoices(new Map())
        setCheckpoints(defaultCheckpoints)
        setSkippedSteps([])
        setCustomStepOrder([])
        setMaxStepRetriesText('2')
        if (courseTemplate) setCourseDraft(initialCourseDraft(courseTemplate))
        if (isSoftware) setSoftwareDraft(initialSoftwareDraft())
        if (isPatent) setPatentDraft(initialPatentDraft())
      }
      if (attempt.kind === 'accept') {
        if (acceptanceDraft) onClearAcceptanceDraft(acceptanceDraft.openId)
        setFeedback(en ? 'Accepted the selected manuscript as the step artifact.' : '已将所选稿件验收为步骤成果。')
      }
      if (attempt.kind === 'skip') setFeedback(en ? 'Step skipped.' : '已跳过该步骤。')
      if (attempt.kind === 'select-topic') setFeedback(en ? 'Topic confirmed.' : '选题已确认。')
      setSnapshot((current) => current && !hasNewerRevision(current.run, updated) ? { ...current, run: updated } : current)
      if (control instanceof HTMLButtonElement && document.activeElement === control) heading.current?.focus()
      // A replay may return an earlier revision. Read the latest state before accepting another action.
      refresh()
    } catch (error) {
      if (controller.signal.aborted) return
      if (error instanceof ProjectApiError && error.code === 'PREVIEW_CHANGED') {
        setRetry(null)
        const rawDiffs = error.details?.differences
        setPreviewDiffs(Array.isArray(rawDiffs) ? rawDiffs.filter((d): d is string => typeof d === 'string') : [error.message])
        if (isExecutionPreview(error.details?.latestPreview)) {
          setExecPreview(error.details.latestPreview)
        }
        setActionError(error.message)
      } else if (error instanceof ProjectApiError && error.code !== 'WORKFLOW_MODEL_CONNECTION_CHANGED'
        && (error.status === 409 || error.code === 'REVISION_CONFLICT')) {
        setRetry(null)
        setRerunTarget(null)
        setCancelTarget(null)
        setFeedback(en ? 'Workflow state updated. Showing the latest progress.' : '工作流状态已更新，请查看最新进度。')
        if ((kind === 'cancel' || kind === 'accept' || kind === 'skip' || kind === 'select-topic')
          && document.activeElement === control) heading.current?.focus()
        refresh()
      } else {
        const budgetExceeded = error instanceof ProjectApiError && error.code === 'MODEL_RUN_BUDGET_EXCEEDED'
        const message = budgetExceeded ? modelRunBudgetExceededMessage : errorMessage(error)
        if (attempt?.kind === 'accept') setAcceptError({ ...attempt.input, message })
        else setActionError(message)
        const modelRejected = error instanceof ProjectApiError && error.code === 'MODEL_UNAVAILABLE'
        if (modelRejected) setSnapshot((current) => current && { ...current, modelConfigured: false })
        // Retain the full payload if the server may have applied it before the response failed.
        const rejected = modelRejected || budgetExceeded || (error instanceof ProjectApiError && error.status >= 400 && error.status < 500
          && error.status !== 408 && error.status !== 429)
        setRetry(rejected ? null : attempt)
      }
    } finally {
      submission.current = null
      if (!controller.signal.aborted) setPending(null)
    }
  }

  const renderRunSteps = (historicalRun: WorkflowRun) => <>
    <WorkflowSelectedTopic choice={historicalRun.topicChoice} />
    <WorkflowRunContext run={historicalRun} />
    <WorkflowProposalSummary run={historicalRun} />
    <WorkflowCourseSummary run={historicalRun} />
    <WorkflowSoftwareSummary run={historicalRun} />
    <WorkflowPatentSummary run={historicalRun} />
    <WorkflowSteps projectId={projectId} run={historicalRun} softwarePdfConfigured={snapshot?.softwarePdfConfigured}
      patentWordConfigured={snapshot?.patentWordConfigured} bundleSelection={bundleSelection} />
    <WorkflowSoftwareBundleDownload projectId={projectId} run={historicalRun} />
  </>

  const showLinkedRunDetail = !!workflowRunLink
    && !(refreshing && !snapshot)
    && workflowRunLink.workflowRunId !== run?.runId

  useEffect(() => {
    if (workflowRunLink && run && workflowRunLink.workflowRunId === run.runId) {
      heading.current?.focus()
    }
  }, [workflowRunLink, run])

  const scopeStartTitle = scopeStart ? workflowStepTitle(locale, scopeStart.title) : ''
  const scopeEndTitle = scopeEnd ? workflowStepTitle(locale, scopeEnd.title) : ''
  const firstStepTitle = firstStep ? workflowStepTitle(locale, firstStep.title) : ''
  const lastStepTitle = lastStep ? workflowStepTitle(locale, lastStep.title) : ''

  return (
    <section className="workflow-panel" id="project-workflow" aria-labelledby={headingId}
      data-workflow-run-id={run?.runId}>
      <div className="workflow-heading">
        <h4 id={headingId} ref={heading} tabIndex={-1}>{title}</h4>
        <p className="workflow-run-status" role="status" data-status={run?.status}>
          {completedWithSkip
            ? t(locale, 'panel.workflow.completed')
            : run
              ? workflowRunStatusLabel(locale, run.status)
              : snapshot && t(locale, 'panel.workflow.notStarted')}
        </p>
      </div>
      {showLinkedRunDetail && <div className="workflow-run-detail" data-workflow-run-id={workflowRunLink.workflowRunId}>
        <RunDetail key={workflowRunLink.workflowRunId} projectId={projectId} runId={workflowRunLink.workflowRunId}
          workflowRunLink={workflowRunLink} onClose={onDismissWorkflowRun} renderSteps={renderRunSteps} />
      </div>}
      {refreshing && !snapshot && (
        <div className="loading-state" role="status">
          <p>{en ? 'Loading workflow…' : '正在读取工作流…'}</p>
          <div className="loading-lines" aria-hidden="true"><span /><span /></div>
        </div>
      )}
      {scopeStart && scopeEnd && <p className="workflow-note">
        {en
          ? (scopeStart.key === scopeEnd.key
              ? `Current scope: "${scopeStartTitle}".`
              : `Current scope: "${scopeStartTitle}" through "${scopeEndTitle}".`)
          : (scopeStart.key === scopeEnd.key
              ? `本次范围为「${scopeStartTitle}」。`
              : `本次范围从「${scopeStartTitle}」到「${scopeEndTitle}」。`)}
        {canContinue && !rangeCompleted && (en ? ' Continuing keeps this scope.' : '继续时沿用此范围。')}
      </p>}
      {isReview && run?.sourceCount !== undefined && <p className="workflow-note">
        {en
          ? `Frozen ${run.sourceCount} verified source(s) for this run (limit: ${run.targetPaperCount}).`
          : `本轮已固定 ${run.sourceCount} 条来源，纳入上限为 ${run.targetPaperCount} 条。`}
      </p>}
      {run?.language && <p className="workflow-note">
        {en
          ? `Writing in ${run.language === 'zh' ? 'Chinese' : 'English'} with ${run.sourceCount ?? 0} verified source(s) included.`
          : `本轮使用${run.language === 'zh' ? '中文' : '英文'}写作，纳入 ${run.sourceCount ?? 0} 条已核验来源。`}
      </p>}
      {run && <WorkflowRunContext run={run} />}
      {run && <WorkflowProposalSummary run={run} />}
      {run && <WorkflowCourseSummary run={run} />}
      {run && <WorkflowSoftwareSummary run={run} />}
      {run && <WorkflowPatentSummary run={run} />}
      {run && <WorkflowTemplateParamsSummary params={run.templateParams} />}
      {isSoftware && snapshot?.softwarePdfConfigured === false && <p className="workflow-note">
        {en
          ? 'Note: PDF font export is not enabled yet; Markdown drafts, user manual, and program TXT materials can still be generated in full (configure fonts under System Settings → Component Check).'
          : '提示：当前未启用 PDF 字体导出，仍可完整生成所有 Markdown、操作手册与程序材料 TXT（如需 PDF 导出，可在「工作台系统 → 组件检查」中配置字体）。'}
      </p>}
      {isPatent && snapshot?.patentWordConfigured === false && <p className="workflow-note">
        {en
          ? 'Note: Word export with embedded figures is not enabled yet; the technical disclosure and both SVG figures can still be generated in full (configure under System Settings → Component Check).'
          : '提示：当前未启用带图 Word 导出，仍可完整生成技术交底稿及两张矢量附图 SVG（如需带图 Word，可在「工作台系统 → 组件检查」中启用）。'}
      </p>}
      {run?.workflowKey === 'proposal-v2' && <p className="workflow-note">
        {en ? 'Sections are saved individually. This run can resume from any incomplete section.' : '正文各节分别保存。本轮可从未完成的一节继续。'}
      </p>}
      {run && <WorkflowSteps projectId={projectId} run={run} softwarePdfConfigured={snapshot?.softwarePdfConfigured}
        patentWordConfigured={snapshot?.patentWordConfigured} bundleSelection={bundleSelection} rerun={{
        selected: selectedRerun?.stepKey,
        disabled: rerunDisabled,
        pending: pending === 'rerun',
        retry: retryRerun !== null,
        onSelect: (target) => {
          setCancelTarget(null)
          setRerunTarget(target)
        },
        onConfirm: () => void submit('rerun'),
        onCancel: () => setRerunTarget(null),
      }} />}
      {run && <WorkflowSoftwareBundleDownload projectId={projectId} run={run} />}
      {waitingTopic && run.topicChoice && <WorkflowTopicChoice
        key={JSON.stringify([projectId, run.runId, run.revision, reload])}
        choice={run.topicChoice} target={{ runId: run.runId, expectedRevision: run.revision }}
        disabled={topicSelectionDisabled} pending={pending === 'select-topic'} retryNumber={retryTopic?.input.candidateNumber}
        onConfirm={(target) => void submit('select-topic', target)} />}
      <WorkflowSelectedTopic choice={run?.topicChoice} />
      {run && manuscript?.artifactId && <ManuscriptHandoff key={manuscript.artifactId}
        projectId={projectId} runId={run.runId} artifactId={manuscript.artifactId} onSaved={onManuscriptSaved} />}
      {acceptanceDraft && !acceptStep && <p className="workflow-note" role="status">
        {refreshing
          ? (en ? 'Checking steps eligible for acceptance…' : '正在核对可验收的步骤…')
          : (en
              ? <>No step is currently awaiting acceptance. Selected manuscript: <bdi>{acceptanceDraft.file.path}</bdi>.</>
              : <>当前没有可验收的步骤。已选稿件为 <bdi>{acceptanceDraft.file.path}</bdi>。</>)}
      </p>}
      {run && acceptStep && <WorkflowStageAcceptance
        key={JSON.stringify([projectId, run.runId, run.revision, acceptStep.key, reload, acceptanceDraft?.openId])}
        projectId={projectId} target={{ runId: run.runId, expectedRevision: run.revision, stepKey: acceptStep.key }}
        stepTitle={acceptStep.title} disabled={requestBlocked} pending={pending === 'accept'} preferredFile={acceptanceDraft?.file}
        retryVersionId={retryAcceptance?.input.sourceVersionId} submissionError={acceptanceError}
        onConfirm={(target) => void submit('accept', target)} />}
      {run && skipStep && <WorkflowSkipStep key={JSON.stringify([projectId, run.runId, run.revision, skipStep.key, reload])}
        target={{ runId: run.runId, expectedRevision: run.revision, stepKey: skipStep.key }} stepTitle={skipStep.title}
        disabled={requestBlocked} pending={pending === 'skip'} retryReason={retrySkip?.input.reason}
        onConfirm={(target) => void submit('skip', target)} />}
      {waiting && <p className="workflow-note">{checkpointMessage}</p>}
      {pausing && <p className="workflow-note">{en ? 'You can resume once the current step stops.' : '当前步骤停止后即可继续运行。'}</p>}
      {paused && <p className="workflow-note">
        {run?.pauseMessage
          ? `${workflowStepMessage(locale, run.pauseMessage)}${nextStepLabel ? (en ? ` (Next step: ${nextStepLabel})` : `（待继续步骤：${nextStepLabel}）`) : ''}`
          : (en ? 'Resuming starts from the first incomplete step. Completed artifacts remain downloadable.' : '继续时从第一个未完成的步骤开始。已完成的成果仍可下载。')}
      </p>}
      {cancelled && <p className="workflow-note">{en ? 'Completed artifacts remain downloadable.' : '已完成的成果仍可下载。'}</p>}
      {readError && <p className="form-error" role="alert">{workflowStepMessage(locale, readError)}</p>}
      {actionError && <p className="form-error" role="alert">{workflowStepMessage(locale, actionError)}</p>}
      {isReview && onNavigateTab && (actionError.includes('文献') || (canStart && !run)) && (
        <div className={`workflow-bridge-banner${actionError ? ' warn' : ''}`} role="region" aria-label="文献库前置引导">
          <div className="workflow-bridge-copy">
            <strong>{actionError ? '需要先在项目文献库核验并保存至少 1 篇文献' : '文献综述基于项目文献库中的已核验来源生成'}</strong>
            <span className="workflow-note">
              前往「资料与文献」通过 Crossref 检索或输入 DOI 保存书目登记后，回到此处即可启动综述工作流（手动 DOI 登记与机器初筛不等同于主张已证实，正文引用仍待作者复核确认）。
            </span>
          </div>
          <button type="button" className="button primary" onClick={() => onNavigateTab('materials')}>
            前往「资料与文献」添加文献 →
          </button>
        </div>
      )}
      {feedback && <p className="workflow-note" role="status">{feedback}</p>}
      {(modelUnavailable || (execReadiness && !execReadiness.dispatchable)) && (
        <div className="workflow-bridge-banner warn" role="status">
          <div className="workflow-bridge-copy">
            <strong>
              {en
                ? `Workflow model is not ready (${formatPrerequisites(execReadiness?.prerequisites, true)})`
                : `工作流模型尚未就绪（缺项：${formatPrerequisites(execReadiness?.prerequisites, false)}）`}
            </strong>
            <span className="workflow-note">
              {en
                ? 'Connect a model for workflow_execute and return here; your current workflow settings stay intact and only start when you explicitly confirm.'
                : '配置工作流模型后返回此处会自动刷新就绪状态；当前选项与参数完整保留，不会自动启动，需再次显式确认。'}
            </span>
          </div>
          <div className="workflow-actions">
            {onConfigureModel && (
              <button type="button" className="button primary" onClick={() => onConfigureModel('workflow_execute')}>
                {en ? 'Connect Workflow Model →' : '连接工作流模型 →'}
              </button>
            )}
          </div>
        </div>
      )}
      {(canStart || canCancel || readError || modelUnavailable) && (
        <div className="workflow-controls">
          {canStart && startModel && (modelOptions.length > 1 ? <div className="field">
            <label htmlFor={`${headingId}-model`}>{en ? 'Workflow Model' : '工作流模型'}</label>
            <select id={`${headingId}-model`} value={startModel.id} disabled={actionDisabled}
              onChange={(event) => {
                const next = modelOptions.find(({ id }) => id === event.currentTarget.value)
                if (!next || next.id === startModel.id) return
                setPreferredModelId(next.id)
                if (retry?.kind === 'start') setRetry(null)
                setActionError('')
              }}>
              {modelSelectOptions}
            </select>
          </div> : <p className="workflow-note">
            {en ? 'Workflow model' : '工作流模型'} <bdi>{startModel.model}</bdi> · {en ? 'Reasoning' : '推理档'} <bdi>{startModel.reasoningEffort || (en ? 'Default' : '默认')}</bdi>
          </p>)}
          {modelSteps.length > 0 && <details className="workflow-artifact-history">
            <summary>{en ? 'Per-Step Models' : '步骤模型'}</summary>
            <div className="workflow-run-history-content">
              <p className="workflow-note">
                {en
                  ? 'Optionally pre-select models for individual steps in this run. Resuming or rerunning reuses your saved choices.'
                  : '可为本轮稍后运行的步骤提前选模。继续运行或重跑时沿用已保存的选择。'}
              </p>
              {modelSteps.map(({ key, title: stepTitle }) => {
                const selectId = `${headingId}-step-model-${key}`
                const localizedStep = workflowStepTitle(locale, stepTitle)
                return <div className="field" key={key}>
                  <label htmlFor={selectId}>{en ? `Model for ${localizedStep}` : `${localizedStep}的模型`}</label>
                  <select id={selectId} value={stepModelChoices.get(key) ?? ''} disabled={actionDisabled}
                    onChange={(event) => changeStepModel(key, event.currentTarget.value)}>
                    <option value="">{en ? 'Use Workflow Model' : '沿用工作流模型'}</option>
                    {modelSelectOptions}
                  </select>
                </div>
              })}
            </div>
          </details>}
          {canStart && courseTemplate && course && <WorkflowCourseOptions projectId={projectId} templateId={courseTemplate}
            draft={courseDraft} errors={course.errors} disabled={actionDisabled || retryStart !== null} onChange={setCourseDraft} />}
          {canStart && software && <WorkflowSoftwareOptions projectId={projectId} draft={softwareDraft}
            errors={software.errors} disabled={actionDisabled || retryStart !== null} onChange={setSoftwareDraft} />}
          {canStart && patent && <WorkflowPatentOptions projectId={projectId} draft={patentDraft}
            descriptionError={patent.descriptionError} disabled={actionDisabled || retryStart !== null} onChange={setPatentDraft} />}
          {canStart && proposal && <WorkflowProposalOptions draft={proposalDraft} errors={proposal.errors}
            disabled={actionDisabled || retryStart !== null} onChange={setProposalDraft} />}
          {canStart && isMathModeling && contests.length > 0 && selectedContest && (
            <div className="field">
              <label htmlFor={`${headingId}-contest`}>{en ? 'Math Modeling Contest Specification' : '数学建模竞赛规格'}</label>
              <select id={`${headingId}-contest`} value={selectedContest.id} disabled={actionDisabled || retryStart !== null}
                aria-describedby={`${headingId}-contest-help`}
                onChange={(event) => {
                  setPreferredContestId(event.currentTarget.value)
                  if (retry?.kind === 'start') setRetry(null)
                  setActionError('')
                }}>
                {contests.map((item) => (
                  <option key={item.id} value={item.id}>
                    {en
                      ? `${item.name} (${item.language === 'en' ? 'English' : 'Chinese'} · ${item.ruleYear})`
                      : `${item.name}（${item.language === 'en' ? '英文' : '中文'} · ${item.ruleYear}）`}
                  </option>
                ))}
              </select>
              <p className="workflow-note" id={`${headingId}-contest-help`}>
                {en
                  ? `Default language: ${selectedContest.language === 'en' ? 'English' : 'Chinese'} · Rules verified: ${selectedContest.verifiedAt} · Reminders: ${selectedContest.reminders.join('; ')}`
                  : `默认语言：${selectedContest.language === 'en' ? '英文' : '中文'} · 规则校验：${selectedContest.verifiedAt} · 交付提醒：${selectedContest.reminders.join('；')}`}
              </p>
            </div>
          )}
          {canStart && (
            <WorkflowTemplateOptions
              templateId={templateId}
              draft={templateParamsDraft}
              disabled={actionDisabled || retryStart !== null}
              onChange={(next) => {
                setTemplateParamsDraft(next)
                if (retry?.kind === 'start') setRetry(null)
              }}
              onOpenMaterials={onNavigateTab ? () => onNavigateTab('materials') : undefined}
              onOpenSurvey={onNavigateTab ? () => onNavigateTab('compute') : undefined}
            />
          )}
          {canStart && orderedStartSteps.length > 0 && (
            <div className="workflow-step-pills" aria-label={en ? 'Workflow step overview' : '本轮执行步骤总览'}>
              {orderedStartSteps.map((step, index) => (
                <span key={step.key} style={{ display: 'inline-flex', alignItems: 'center', gap: '0.35rem' }}>
                  {index > 0 && <span className="workflow-step-arrow" aria-hidden="true">→</span>}
                  <span className={`workflow-step-pill${step.optional ? ' optional' : ''}`}>
                    {index + 1}. {workflowStepTitle(locale, step.title)}
                    {step.optional ? (en ? ' (opt)' : '·可选') : ''}
                  </span>
                </span>
              ))}
            </div>
          )}
          {canStart && (orderedStartSteps.length > 1 || optionalSteps.length > 0) && (
            <details className="workflow-artifact-history">
              <summary>
                {en
                  ? `Advanced: Step order, optional skips (${skippedSteps.length}), & retry budget (${maxStepRetriesText})`
                  : `高级：自定义步骤顺序、可选跳过（已跳过 ${skippedSteps.length} 步）与重试上限（${maxStepRetriesText} 次）`}
              </summary>
              <div className="workflow-run-history-content" style={{ marginBlockStart: '0.6rem' }}>
                {orderedStartSteps.length > 1 && (
                  <div className="field workflow-step-order">
                    <div className="workflow-step-order-header">
                      <span>{en ? 'Step Execution Order (independent steps can be reordered)' : '执行步骤顺序（无前置依赖的步骤可调整）'}</span>
                      {isCustomOrder && (
                        <button className="button outline" type="button"
                          disabled={actionDisabled || retryStart !== null}
                          onClick={() => {
                            setCustomStepOrder([])
                            if (retry?.kind === 'start') setRetry(null)
                          }}>{en ? 'Reset Order' : '恢复默认顺序'}</button>
                      )}
                    </div>
                    <ol className="workflow-step-order-list" aria-label={en ? 'Custom step order' : '自定义步骤顺序'}>
                      {orderedStartSteps.map((step, index) => {
                        const canMoveUp = canSwapStartSteps(index - 1, index)
                        const canMoveDown = canSwapStartSteps(index, index + 1)
                        const localizedStep = workflowStepTitle(locale, step.title)
                        return (
                          <li key={step.key} className="workflow-step-order-item" data-step-order-key={step.key}>
                            <span className="workflow-step-order-title">
                              {index + 1}. {localizedStep}
                              {step.optional ? (en ? ' (optional)' : '（可选）') : ''}
                            </span>
                            <div className="workflow-step-order-controls">
                              <button className="button outline" type="button"
                                aria-label={en ? `Move step up: ${localizedStep}` : `上移步骤：${localizedStep}`}
                                disabled={actionDisabled || retryStart !== null || !canMoveUp}
                                onClick={() => moveStartStep(index, -1)}>{en ? 'Up' : '上移'}</button>
                              <button className="button outline" type="button"
                                aria-label={en ? `Move step down: ${localizedStep}` : `下移步骤：${localizedStep}`}
                                disabled={actionDisabled || retryStart !== null || !canMoveDown}
                                onClick={() => moveStartStep(index, 1)}>{en ? 'Down' : '下移'}</button>
                            </div>
                          </li>
                        )
                      })}
                    </ol>
                  </div>
                )}
                {optionalSteps.length > 0 && (
                  <div className="field">
                    <span>{en ? 'Optional Steps to Skip (configure before start)' : '可选跳过步骤（启动前自定义）'}</span>
                    {optionalSteps.map((step) => {
                      const localizedStep = workflowStepTitle(locale, step.title)
                      return (
                        <label className="workflow-checkpoint" key={step.key}>
                          <input type="checkbox" checked={skippedSteps.includes(step.key)}
                            disabled={actionDisabled || retryStart !== null}
                            onChange={(event) => {
                              const checked = event.currentTarget.checked
                              setSkippedSteps((current) => checked
                                ? (current.includes(step.key) ? current : [...current, step.key])
                                : current.filter((item) => item !== step.key))
                              if (retry?.kind === 'start') setRetry(null)
                            }} />
                          <span>{en ? `Skip "${localizedStep}" in this run` : `本轮跳过「${localizedStep}」`}</span>
                        </label>
                      )
                    })}
                  </div>
                )}
                <div className="field">
                  <label htmlFor={`${headingId}-max-retries`}>{en ? 'Max Retries per Failed Step (1–5, default 2)' : '单步失败重试上限（1–5 次，默认 2）'}</label>
                  <input id={`${headingId}-max-retries`} type="number" min={1} max={5} step={1}
                    value={maxStepRetriesText} disabled={actionDisabled || retryStart !== null}
                    aria-invalid={invalidRetries ? true : undefined}
                    onChange={(event) => {
                      setMaxStepRetriesText(event.currentTarget.value)
                      if (retry?.kind === 'start') setRetry(null)
                    }} />
                  {invalidRetries && <p className="form-error" role="alert">
                    {en ? 'Max step retries must be an integer from 1 to 5.' : '单步失败重试上限须为 1 至 5 的整数。'}
                  </p>}
                </div>
              </div>
            </details>
          )}
          {canStart && isTopic && <div className="field workflow-topic-requirements">
            <label htmlFor={`${headingId}-topic-requirements`}>{en ? 'Topic Requirements' : '选题要求'}</label>
            <textarea id={`${headingId}-topic-requirements`} rows={3} value={topicRequirements}
              readOnly={actionDisabled || retryStart !== null} aria-invalid={invalidRequirements || undefined}
              aria-describedby={`${headingId}-topic-input`} onChange={(event) => setTopicRequirements(event.currentTarget.value)} />
            <p id={`${headingId}-topic-input`} className={invalidRequirements ? 'form-error' : 'workflow-note'}>
              {invalidRequirements
                ? (en ? 'Topic requirements must be within 4 KiB without null characters.' : '选题要求须为 4 KiB 以内且不含空字符。')
                : (en ? 'Optional, up to 4 KiB (UTF-8). Sent to the research model along with verified literature metadata.' : '选填，最多 4 KiB（UTF-8）。选题要求和本轮文献元数据将发送给研究模型。')}
            </p>
          </div>}
          {canStart && isReview && <div className="field">
            <label htmlFor={`${headingId}-papers`}>{en ? 'Max Literature Sources to Include' : '纳入文献数量上限'}</label>
            <input id={`${headingId}-papers`} type="number" min={10} max={80} step={1} value={targetPaperCount}
              disabled={actionDisabled || retryStart !== null} aria-describedby={`${headingId}-sources`}
              onChange={(event) => setTargetPaperCount(event.currentTarget.value)} />
            <p className="workflow-note" id={`${headingId}-sources`}>
              {en ? 'Choose a limit from 10 to 80. Sources are included from most recently verified first.' : '从 10 至 80 中选择上限。当前文献库按核验时间从近到远纳入。'}
            </p>
          </div>}
          {canStart && isPaper && <>
            <div className="field">
              <label htmlFor={`${headingId}-language`}>{en ? 'Writing Language' : '写作语言'}</label>
              <select id={`${headingId}-language`} value={paperLanguage} disabled={actionDisabled || retryStart !== null}
                onChange={(event) => setPaperLanguage(event.currentTarget.value === 'en' ? 'en' : 'zh')}>
                <option value="zh">{en ? 'Chinese' : '中文'}</option>
                <option value="en">{en ? 'English' : '英文'}</option>
              </select>
            </div>
            <div className="field">
              <label htmlFor={`${headingId}-outline`}>{en ? 'Existing Outline (Optional)' : '已有大纲（可选）'}</label>
              <textarea id={`${headingId}-outline`} rows={4} maxLength={16_384} value={paperOutline}
                readOnly={actionDisabled || retryStart !== null} aria-describedby={`${headingId}-paper-input`}
                onChange={(event) => setPaperOutline(event.currentTarget.value)} />
              <p className="workflow-note" id={`${headingId}-paper-input`}>
                {en ? 'The outline and up to 20 most recently verified sources will be sent to the model.' : '大纲与最近核验的最多 20 条文献将随本轮写作请求发给模型。'}
              </p>
            </div>
          </>}
          {firstStep && lastStep && <div className="field">
            <label htmlFor={`${headingId}-through-step`}>{en ? 'Run Until Step (Optional)' : '本次终点（可选）'}</label>
            <select id={`${headingId}-through-step`} value={endStep}
              disabled={actionDisabled || ((!!courseTemplate || defaultCheckpoints) && !!retryStart)}
              aria-describedby={`${headingId}-range-help`} onChange={(event) => {
                setThroughStep(event.currentTarget.value)
                setRetry(null)
                setActionError('')
              }}>
              <option value="">
                {firstStep.key === lastStep.key
                  ? (en ? `Run "${lastStepTitle}" only` : `仅运行「${lastStepTitle}」`)
                  : (en ? `Run through final step "${lastStepTitle}"` : `运行至最后一步「${lastStepTitle}」`)}
              </option>
              {rangeSteps.slice(0, -1).map((step) => {
                const localizedStep = workflowStepTitle(locale, step.title)
                return (
                  <option key={step.key} value={step.key}>
                    {step.key === firstStep.key
                      ? (en ? `Run "${localizedStep}" only` : `仅运行「${localizedStep}」`)
                      : (en ? `Run through "${localizedStep}"` : `运行至「${localizedStep}」`)}
                  </option>
                )
              })}
            </select>
            <p className="workflow-note" id={`${headingId}-range-help`}>
              {en
                ? `Runs sequentially starting from "${firstStepTitle}".${rangeCompleted ? ' Subsequent steps reuse outputs completed earlier in this run.' : ''}`
                : `从「${firstStepTitle}」开始，按顺序运行。${rangeCompleted ? '后续步骤沿用本轮前面已完成的成果。' : ''}`}
            </p>
          </div>}
          {canStart && (
            <>
              <label className="workflow-checkpoint">
                <input type="checkbox" checked={checkpoints} disabled={actionDisabled || retryStart !== null}
                  onChange={(event) => {
                    setCheckpoints(event.currentTarget.checked)
                    setPreviewDiffs([])
                  }} />
                <span>{checkpointLabel}</span>
              </label>
              <label className="workflow-checkpoint">
                <input
                  type="checkbox"
                  checked={explicitZeroFiles}
                  disabled={actionDisabled || retryStart !== null}
                  onChange={(event) => {
                    setExplicitZeroFiles(event.currentTarget.checked)
                    setPreviewDiffs([])
                    if (retry?.kind === 'start') setRetry(null)
                  }}
                />
                <span>
                  {en
                    ? 'Restrict sandbox to zero project files (do not mount existing workspace manuscripts or materials)'
                    : '本轮限定为零项目文件挂载（不向沙箱挂载现有工作区稿件与上传资料）'}
                </span>
              </label>
              <label className="workflow-checkpoint">
                <input
                  type="checkbox"
                  checked={allowWebSearch}
                  disabled={actionDisabled || retryStart !== null}
                  onChange={(event) => {
                    setAllowWebSearch(event.currentTarget.checked)
                    setPreviewDiffs([])
                    if (retry?.kind === 'start') setRetry(null)
                  }}
                />
                <span>
                  {en
                    ? 'Allow external web search in this run (subject to 3-source citation verification)'
                    : '允许本轮发起外部联网检索（须受路由开关允许，新文献经三库验真）'}
                </span>
              </label>
              <ExecutionPreviewCard
                preview={execPreview}
                loading={previewLoading}
                differences={previewDiffs}
              />
            </>
          )}
          {canPause && <p className="workflow-note" id={`${headingId}-pause-help`}>
            {en ? 'Pausing stops the current step; resuming will re-execute that step.' : '暂停会停止当前步骤，继续时将重新执行该步骤。'}
          </p>}
          {canStart && modelInputNotice && <p id={`${headingId}-model-input`} className="workflow-note">
            {modelInputNotice}
          </p>}
          <div className="workflow-actions">
            {canStart && (
              <button className="button primary" type="button"
                disabled={invalidStart || (actionDisabled && pending !== 'start')}
                aria-disabled={pending === 'start'} aria-describedby={modelInputNotice ? `${headingId}-model-input` : undefined}
                onClick={() => void submit('start')}>
                {pending === 'start'
                  ? (en ? 'Starting…' : '正在启动…')
                  : retryStart
                    ? (en ? 'Retry Start' : '重试启动')
                    : run
                      ? (en ? 'Start New Run With Settings Above' : '按上方配置开始新一轮')
                      : (en ? 'Start Workflow' : '启动工作流')}
              </button>
            )}
            {canContinue && (
              <button className="button primary" type="button" disabled={actionDisabled && pending !== 'continue'}
                aria-disabled={pending === 'continue'} onClick={() => void submit('continue')}>
                {pending === 'continue'
                  ? (en ? 'Submitting…' : '正在提交…')
                  : retryContinue
                    ? (en ? 'Retry Continue' : '重试继续')
                    : waiting
                      ? (en ? 'Confirm & Continue' : '确认并继续')
                      : (en ? 'Continue Incomplete Steps' : '继续未完成的步骤')}
              </button>
            )}
            {canPause && (
              <button className="button outline" type="button" disabled={requestBlocked && pending !== 'pause'}
                aria-disabled={pending === 'pause'} aria-describedby={`${headingId}-pause-help`} onClick={() => void submit('pause')}>
                {pending === 'pause'
                  ? (en ? 'Pausing…' : '正在提交暂停…')
                  : retryPause
                    ? (en ? 'Retry Pause' : '重试暂停')
                    : (en ? 'Pause Workflow' : '暂停工作流')}
              </button>
            )}
            {canCancel && (
              <button className="button outline" type="button" ref={cancelButton} disabled={requestBlocked}
                aria-expanded={confirmingCancel} aria-controls={confirmingCancel ? cancelConfirmationId : undefined}
                onClick={toggleCancelConfirmation}>{en ? 'Cancel Run' : '取消本轮'}</button>
            )}
            {(readError || modelUnavailable) && (
              <button className="button outline" type="button" disabled={refreshing || pending !== null} onClick={refresh}>
                {refreshing ? (en ? 'Refreshing…' : '正在刷新…') : (en ? 'Refresh Workflow' : '刷新工作流状态')}
              </button>
            )}
          </div>
          {confirmingCancel && (
            <div className="workflow-cancel-confirm" id={cancelConfirmationId} role="group" aria-labelledby={`${cancelConfirmationId}-help`}>
              <p className="workflow-note" id={`${cancelConfirmationId}-help`}>
                {en
                  ? 'This ends only the current run. Any running step will stop, and completed artifacts remain downloadable.'
                  : '此操作只结束本轮。正在执行的步骤会停止，已完成的成果仍可下载。'}
              </p>
              <div className="workflow-actions">
                <button className="button outline workflow-cancel-action" type="button"
                  disabled={requestBlocked && pending !== 'cancel'} aria-disabled={pending === 'cancel'}
                  onClick={() => void submit('cancel')}>
                  {pending === 'cancel'
                    ? (en ? 'Cancelling…' : '正在提交取消…')
                    : retryCancel
                      ? (en ? 'Retry Cancel' : '重试取消本轮')
                      : (en ? 'Confirm Cancel' : '确认取消本轮')}
                </button>
                <button className="button outline" type="button" disabled={pending !== null} onClick={() => {
                  setCancelTarget(null)
                  cancelButton.current?.focus()
                }}>{en ? 'Back' : '返回'}</button>
              </div>
            </div>
          )}
        </div>
      )}
      <WorkflowRunHistory projectId={projectId} currentRunId={run?.runId} renderSteps={renderRunSteps} />
    </section>
  )
}
