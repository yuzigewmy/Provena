import { lazy, Suspense, useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import type { MouseEvent } from 'react'
import { createPortal } from 'react-dom'
import {
  ChatIcon, CloseIcon, DiagramIcon, LabIcon, ManuscriptIcon, MaterialsIcon,
  OverviewIcon, SettingsIcon, SparkleIcon, WorkflowIcon,
} from './Icons'
import { t, templateLabel, useLocale } from './i18n'
import { LoadingState, ProjectDate, RequestError } from './ui/Primitives'
import { formatPrerequisites, getExecutorStatus } from './executorApi'
import type { ExecutorRole, ResearchContext, RoleReadiness } from './executorApi'
import type { CreateProjectLaunchOptions } from './CreateProjectForm'
import { isPDFEvidenceReference } from './ManuscriptPDFEvidence'
import type { ReviewLink } from './notificationApi'
import type { ComparisonReviewTarget } from './EvidenceReview'
import { ProjectEventsPanel } from './ProjectEventsPanel'
import { ProjectMemorySummary } from './ProjectMemorySummary'
import { ProjectTaskQueue } from './ProjectTaskQueue'
import type { Project, ProjectNextAction } from './projects'
import type { WorkspaceReviewTarget } from './WorkspacePanel'
import { ReviewNoticeDetail } from './ReviewNoticeDetail'
import type { Task, TaskLink } from './tasks'
import type { WorkflowRunLink } from './WorkflowRunHistory'
import { bundleAddState } from './WorkspaceBundle'
import type { BundleEntry, BundleSelection } from './WorkspaceBundle'
import type { Material } from './materials'
import { errorMessage, getProject, ProjectApiError } from './projects'
import {
  isManuscriptSelection, isManuscriptSelections, isTurnReferences, manuscriptSelectionLimit, sameManuscriptSelection, turnReferenceLimit,
} from './turns'
import type { ManuscriptSelection, ManuscriptSelectionInput, TurnReference } from './turns'
import { workspaceBundleItemKey } from './workspace'
import type { FileRecord } from './workspace'

const Conversation = lazy(() => import('./Conversation').then((m) => ({ default: m.Conversation })))
const ExecutorProjectPanel = lazy(() => import('./ExecutorProjectPanel').then((m) => ({ default: m.ExecutorProjectPanel })))
const TaskPanel = lazy(() => import('./TaskPanel').then((m) => ({ default: m.TaskPanel })))
const RestrictedScriptPanel = lazy(() => import('./RestrictedScriptPanel').then((m) => ({ default: m.RestrictedScriptPanel })))
const QuestionnairePanel = lazy(() => import('./QuestionnairePanel').then((m) => ({ default: m.QuestionnairePanel })))
const ProjectArtifacts = lazy(() => import('./ProjectArtifacts').then((m) => ({ default: m.ProjectArtifacts })))
const ProjectAdministration = lazy(() => import('./ProjectAdministration').then((m) => ({ default: m.ProjectAdministration })))
const EngineeringPreview = lazy(() => import('./EngineeringPreview').then((m) => ({ default: m.EngineeringPreview })))
const WorkflowPanel = lazy(() => import('./WorkflowPanel').then((m) => ({ default: m.WorkflowPanel })))
const WorkspacePanel = lazy(() => import('./WorkspacePanel').then((m) => ({ default: m.WorkspacePanel })))
const MaterialPanel = lazy(() => import('./MaterialPanel').then((m) => ({ default: m.MaterialPanel })))
const LiteraturePanel = lazy(() => import('./LiteraturePanel').then((m) => ({ default: m.LiteraturePanel })))
const SurveyPanel = lazy(() => import('./SurveyPanel').then((m) => ({ default: m.SurveyPanel })))
const DiagramPanel = lazy(() => import('./DiagramPanel').then((m) => ({ default: m.DiagramPanel })))

export type ProjectDomainTab =
  | 'overview'
  | 'workflow'
  | 'manuscript'
  | 'materials'
  | 'compute'
  | 'diagrams'
  | 'conversation'
  | 'settings'

export { LoadingState, ProjectDate, RequestError }

type DetailState = { kind: 'loading' } | { kind: 'ready'; project: Project } | { kind: 'error'; message: string }

function readReferences(key: string): TurnReference[] {
  try {
    const saved: unknown = JSON.parse(sessionStorage.getItem(key) ?? 'null')
    return isTurnReferences(saved) ? saved : []
  } catch {
    return []
  }
}

function readManuscriptSelections(key: string): ManuscriptSelection[] {
  try {
    const saved: unknown = JSON.parse(sessionStorage.getItem(key) ?? 'null')
    if (isManuscriptSelections(saved)) return saved
    return isManuscriptSelection(saved) ? [saved] : []
  } catch {
    return []
  }
}

const validDomainTabs = new Set<ProjectDomainTab>([
  'overview', 'workflow', 'manuscript', 'materials', 'compute', 'diagrams', 'conversation', 'settings',
])

function tabFromHash(hash: string): ProjectDomainTab | undefined {
  const id = hash.replace(/^#/, '')
  if (id === 'conversation-title' || id.startsWith('conversation-turn-')) return 'conversation'
  switch (id) {
    case 'project-workspace':
    case 'workspace-bundle':
    case 'advisor-bundle-preset':
    case 'manuscript-evidence-anchor':
    case 'manuscript-check-anchor':
      return 'manuscript'
    case 'project-workflow':
      return 'workflow'
    case 'project-diagrams':
      return 'diagrams'
    default:
      return undefined
  }
}

function tabFromLocation(): ProjectDomainTab | undefined {
  if (typeof window === 'undefined') return undefined
  const hashTab = tabFromHash(window.location.hash)
  if (hashTab) return hashTab
  const params = new URLSearchParams(window.location.search)
  const param = params.get('tab')
  if (param && validDomainTabs.has(param as ProjectDomainTab)) return param as ProjectDomainTab
  if (params.get('scriptRun')) return 'compute'
  return undefined
}

function focusFragmentTarget(hash: string, attemptsLeft = 10) {
  const id = hash.replace(/^#/, '')
  if (!id) return
  window.requestAnimationFrame(() => {
    const target = document.getElementById(id)
    if (!target) {
      if (attemptsLeft > 0) window.setTimeout(() => focusFragmentTarget(hash, attemptsLeft - 1), 40)
      return
    }
    let ancestor = target.parentElement?.closest('details')
    while (ancestor) {
      ancestor.open = true
      ancestor = ancestor.parentElement?.closest('details')
    }
    if (target instanceof HTMLDetailsElement) target.open = true
    target.scrollIntoView({ behavior: 'smooth', block: 'start' })
    if (target instanceof HTMLDetailsElement) {
      target.querySelector<HTMLElement>('summary')?.focus()
    } else if (target.tabIndex >= 0 || target.matches('a,button,input,select,textarea')) {
      target.focus()
    } else {
      target.querySelector<HTMLElement>('h2,h3,h4,summary,button,a,input')?.focus()
    }
  })
}

function defaultTabForTemplate(templateId: Project['templateId']): ProjectDomainTab {
  switch (templateId) {
    case 'freeform':
      return 'conversation'
    case 'automatic_review':
    case 'engineering_project':
      return 'manuscript'
    case 'interactive_survey':
      return 'compute'
    default:
      return 'workflow'
  }
}

function initialDomainTab(
  launch?: CreateProjectLaunchOptions,
  taskLink?: TaskLink,
  workflowRunLink?: WorkflowRunLink,
  reviewLink?: ReviewLink,
  scriptRunLink?: { scriptRunId: string },
): ProjectDomainTab {
  if (workflowRunLink || launch?.startMode === 'start_workflow') return 'workflow'
  if (taskLink || scriptRunLink) return 'compute'
  if (reviewLink) return 'overview'
  if (launch?.startMode === 'collaborate') return 'conversation'
  if (launch?.intent === 'manuscript' || launch?.intent === 'topic') return 'manuscript'
  if (launch?.intent === 'comparison' || launch?.intent === 'example') return 'compute'
  if (launch?.intent === 'survey') return 'materials'
  return tabFromLocation() ?? 'overview'
}

export function ProjectDetails({
  projectId, launch, taskLink, workflowRunLink, reviewLink, scriptRunLink,
  onClearTarget,
  copilotOpen = false, onToggleCopilot, requestedTab,
  readinessRevision = 0, onConfigureModel,
  onUpdated, onDeleted,
}: {
  projectId: string
  launch?: CreateProjectLaunchOptions
  taskLink?: TaskLink
  workflowRunLink?: WorkflowRunLink
  reviewLink?: ReviewLink
  scriptRunLink?: { scriptRunId: string }
  onClearTarget?: (replaceUrl?: boolean) => void
  copilotOpen?: boolean
  onToggleCopilot?: () => void
  requestedTab?: { projectId: string; tab: ProjectDomainTab; seq: number }
  readinessRevision?: number
  onConfigureModel?: (role: ExecutorRole) => void
  onUpdated: (project: Project) => void
  onDeleted?: (projectId: string) => void
}) {
  const locale = useLocale()
  const [detail, setDetail] = useState<DetailState>({ kind: 'loading' })
  const [retry, setRetry] = useState(0)
  // Returning to an existing project without an explicit URL/deep-link or fresh creation launch
  // opens Overview so the single primary Next Action card prompts the user to resume their exact version/decision.
  const hasExplicitTab = Boolean(
    workflowRunLink || taskLink || scriptRunLink || reviewLink
    || launch?.startMode === 'start_workflow' || launch?.startMode === 'collaborate'
    || launch?.intent
    || tabFromLocation()
    || !launch,
  )
  const smartTabApplied = useRef(hasExplicitTab)
  const [activeTab, setActiveTab] = useState<ProjectDomainTab>(() =>
    initialDomainTab(launch, taskLink, workflowRunLink, reviewLink, scriptRunLink),
  )
  const [mountedTabs, setMountedTabs] = useState<ReadonlySet<ProjectDomainTab>>(() =>
    new Set([initialDomainTab(launch, taskLink, workflowRunLink, reviewLink, scriptRunLink)]),
  )
  const referenceKey = `research.references.${projectId}`
  const manuscriptKey = `research.manuscript-selection.${projectId}`
  const [references, setReferences] = useState(() => readReferences(referenceKey))
  const [manuscriptSelections, setManuscriptSelections] = useState(() => readManuscriptSelections(manuscriptKey))
  const [publishedPaths, setPublishedPaths] = useState<string[]>([])
  const [bundleItems, setBundleItems] = useState<BundleEntry[]>([])
  const [workflowRefresh, setWorkflowRefresh] = useState(0)
  const [acceptanceDraft, setAcceptanceDraft] = useState<{ file: FileRecord; openId: number }>()
  const [taskUpdates, setTaskUpdates] = useState<Task[]>([])
  const [aiReadiness, setAiReadiness] = useState<RoleReadiness>()
  const [comparisonReviewTarget, setComparisonReviewTarget] = useState<ComparisonReviewTarget>()
  const [focusSourceLinkId, setFocusSourceLinkId] = useState<string>()
  const [workspaceReviewTarget, setWorkspaceReviewTarget] = useState<WorkspaceReviewTarget>()
  const [externalEvidenceRevision, setExternalEvidenceRevision] = useState(0)
  const [conversationPrefill, setConversationPrefill] = useState<{ text: string; contextScope?: 'project' | 'selected'; seq: number }>()
  const [taskProposalPrefill, setTaskProposalPrefill] = useState<{ instruction: string; seq: number }>()

  useEffect(() => {
    const controller = new AbortController()
    void getExecutorStatus(projectId, controller.signal).then((st) => {
      if (!controller.signal.aborted) {
        setAiReadiness(st.roleReadiness?.workflow_execute)
      }
    }).catch(() => {
      // Executor bridge may be disabled in legacy-only mode; keep local UI functional.
    })
    return () => controller.abort()
  }, [projectId, workflowRefresh, readinessRevision])

  const selectTab = useCallback((nextTab: ProjectDomainTab, options?: { pushHistory?: boolean; hash?: string }) => {
    setActiveTab(nextTab)
    onClearTarget?.(false)
    if (options?.pushHistory !== false && typeof window !== 'undefined') {
      const url = new URL(window.location.href)
      const beforeHref = url.href
      const nextHash = options?.hash ? (options.hash.startsWith('#') ? options.hash : `#${options.hash}`) : ''
      url.searchParams.delete('workflowRun')
      url.searchParams.delete('task')
      url.searchParams.delete('scriptRun')
      url.searchParams.delete('review')
      url.searchParams.delete('reviewVersion')
      url.searchParams.delete('reviewKind')
      if (nextTab === 'overview') url.searchParams.delete('tab')
      else url.searchParams.set('tab', nextTab)
      url.hash = nextHash
      if (url.href !== beforeHref) window.history.pushState(null, '', url.href)
    }
    if (options?.hash) focusFragmentTarget(options.hash)
  }, [onClearTarget])

  useEffect(() => {
    if (typeof window === 'undefined') return
    const url = new URL(window.location.href)
    const rawTab = url.searchParams.get('tab')
    if (rawTab !== null && !validDomainTabs.has(rawTab as ProjectDomainTab)) {
      url.searchParams.delete('tab')
      window.history.replaceState(null, '', url.href)
    }
  }, [])

  useEffect(() => {
    if (workflowRunLink) setActiveTab('workflow')
    else if (taskLink || scriptRunLink) setActiveTab('compute')
    else if (reviewLink) setActiveTab('overview')
  }, [workflowRunLink, taskLink, reviewLink, scriptRunLink])

  useEffect(() => {
    if (requestedTab && requestedTab.projectId === projectId) {
      selectTab(requestedTab.tab, { pushHistory: true })
    }
  }, [requestedTab, projectId, selectTab])

  useEffect(() => {
    function syncTabFromUrl() {
      const urlTab = tabFromLocation()
      if (urlTab) setActiveTab(urlTab)
      else if (!window.location.hash) setActiveTab('overview')
      if (window.location.hash) focusFragmentTarget(window.location.hash)
    }
    window.addEventListener('popstate', syncTabFromUrl)
    window.addEventListener('hashchange', syncTabFromUrl)
    return () => {
      window.removeEventListener('popstate', syncTabFromUrl)
      window.removeEventListener('hashchange', syncTabFromUrl)
    }
  }, [])

  const handleFragmentNavigation = useCallback((event: MouseEvent<HTMLDivElement>) => {
    if (event.defaultPrevented || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return
    const target = event.target
    if (!(target instanceof Element)) return
    const anchor = target.closest<HTMLAnchorElement>('a[href^="#"]')
    if (!anchor) return
    const hash = anchor.getAttribute('href') ?? ''
    const mappedTab = tabFromHash(hash)
    if (!mappedTab) return
    event.preventDefault()
    if (mappedTab === 'conversation' && copilotOpen) {
      focusFragmentTarget(hash)
      return
    }
    selectTab(mappedTab, { pushHistory: true, hash })
  }, [copilotOpen, selectTab])

  const refreshWorkflow = useCallback(() => setWorkflowRefresh((version) => version + 1), [])

  const onTaskChanged = useCallback((task: Task) => {
    setTaskUpdates((previous) => {
      const newer = previous.find((item) => item.taskId === task.taskId && item.revision >= task.revision)
      return newer ? previous : [...previous.filter((item) => item.taskId !== task.taskId), task]
    })
  }, [])

  const templateId = detail.kind === 'ready' ? detail.project.templateId : undefined
  const hasWorkflow = templateId !== undefined && templateId !== 'freeform'
    && templateId !== 'automatic_review' && templateId !== 'interactive_survey' && templateId !== 'engineering_project'

  function reviewAppliedFile(file: FileRecord) {
    setAcceptanceDraft((current) => ({ file, openId: (current?.openId ?? 0) + 1 }))
    refreshWorkflow()
    if (hasWorkflow) selectTab('workflow', { pushHistory: true, hash: '#project-workflow' })
  }

  function addWorkspacePath(path: string) {
    setPublishedPaths((paths) => paths.includes(path) ? paths : [path, ...paths])
  }

  const taskSync = { updates: taskUpdates, onTaskChanged, onReviewAppliedFile: hasWorkflow ? reviewAppliedFile : undefined }
  const bundleSelection: BundleSelection = {
    items: bundleItems,
    onAdd: (item) => setBundleItems((current) => bundleAddState(current, item) === 'available' ? [...current, item] : current),
    onRemove: (item) => {
      const key = workspaceBundleItemKey(item)
      setBundleItems((current) => current.filter((entry) => workspaceBundleItemKey(entry) !== key))
    },
  }

  useEffect(() => {
    try {
      if (references.length) sessionStorage.setItem(referenceKey, JSON.stringify(references))
      else sessionStorage.removeItem(referenceKey)
    } catch {
      // The selected references remain available when session storage is restricted.
    }
  }, [referenceKey, references])

  useEffect(() => {
    try {
      if (manuscriptSelections.length) {
        const saved = manuscriptSelections.length === 1 ? manuscriptSelections[0] : manuscriptSelections
        sessionStorage.setItem(manuscriptKey, JSON.stringify(saved))
      } else sessionStorage.removeItem(manuscriptKey)
    } catch {
      // The current selection remains available when session storage is restricted.
    }
  }, [manuscriptKey, manuscriptSelections])

  function addManuscriptSelection(selection: ManuscriptSelection) {
    setManuscriptSelections((current) => {
      if (current.some(({ path }) => path === selection.path)) {
        return current.map((item) => item.path === selection.path ? selection : item)
      }
      return current.length < manuscriptSelectionLimit ? [...current, selection] : current
    })
  }

  const clearManuscriptSelections = useCallback((sent: readonly ManuscriptSelectionInput[]) => {
    setManuscriptSelections((current) => current.filter((item) =>
      !sent.some((selection) => sameManuscriptSelection(item, selection))))
  }, [])

  const clearReferences = useCallback((matches: (reference: TurnReference) => boolean) => {
    setReferences((current) => current.filter((reference) => !matches(reference)))
  }, [])

  function addReferenceQuote(selection: TurnReference) {
    setReferences((current) => {
      if (current.some((reference) => reference.materialId === selection.materialId)) {
        return current.map((reference) => reference.materialId === selection.materialId ? selection : reference)
      }
      return current.length < turnReferenceLimit ? [...current, selection] : current
    })
  }

  function addPdfQuote({ materialId, name, sha256 }: Material, page: number, quote: string, renderedPdfSha256?: string) {
    addReferenceQuote({ materialId, name, sha256, page, quote, ...(renderedPdfSha256 ? { renderedPdfSha256 } : {}) })
  }

  function extractPdfMethodScope(material: Material, page: number, quote: string) {
    addPdfQuote(material, page, quote)
    setConversationPrefill((prev) => ({
      text: `请基于已选 PDF 节选（${material.name} 第 ${page} 页），提取其研究方法、核心假设与适用范围边界，并指出不可外推的条件。`,
      contextScope: 'selected',
      seq: (prev?.seq ?? 0) + 1,
    }))
    if (!copilotOpen) {
      selectTab('conversation', { pushHistory: true, hash: '#conversation-title' })
    }
  }

  function handleOpenResearchContext(ctx: ResearchContext) {
    if (ctx.kind === 'file' || ctx.kind === 'pdf') {
      if (ctx.promptDraft) {
        setConversationPrefill((prev) => ({
          text: ctx.promptDraft!,
          contextScope: 'selected',
          seq: (prev?.seq ?? 0) + 1,
        }))
      }
      if (!copilotOpen) {
        selectTab('conversation', { pushHistory: true, hash: '#conversation-title' })
      }
      return
    }
    if (ctx.kind === 'result') {
      setWorkspaceReviewTarget((prev) => ({
        versionId: '',
        fallbackToFirstMarkdown: true,
        seq: (prev?.seq ?? 0) + 1,
      }))
      selectTab('manuscript', { pushHistory: true, hash: '#manuscript-evidence-anchor' })
      return
    }
    // ctx.kind === 'ticket'
    if (ctx.category === 'rerun_experiment') {
      if (ctx.promptDraft) {
        setTaskProposalPrefill((prev) => ({
          instruction: ctx.promptDraft!,
          seq: (prev?.seq ?? 0) + 1,
        }))
      }
      selectTab('compute', { pushHistory: true })
      return
    }
    if (ctx.category === 'update_contract_ledger') {
      setWorkspaceReviewTarget((prev) => ({
        versionId: '',
        path: ctx.path || 'research/claim-ledger.md',
        seq: (prev?.seq ?? 0) + 1,
      }))
      if (ctx.promptDraft) {
        setConversationPrefill((prev) => ({
          text: ctx.promptDraft!,
          contextScope: 'project',
          seq: (prev?.seq ?? 0) + 1,
        }))
      }
      selectTab('manuscript', { pushHistory: true })
      return
    }
    if (ctx.category === 'open_review' || !ctx.versionId) {
      setWorkspaceReviewTarget((prev) => ({
        versionId: '',
        openReviewOnly: true,
        fallbackToFirstMarkdown: true,
        seq: (prev?.seq ?? 0) + 1,
      }))
      selectTab('manuscript', { pushHistory: true })
      return
    }
    // prose_only with uniquely resolved sourceVersionId
    setWorkspaceReviewTarget((prev) => ({
      versionId: ctx.versionId!,
      path: ctx.path,
      line: ctx.line,
      startByte: ctx.startByte,
      endByte: ctx.endByte,
      finding: ctx.reviewKind === 'manuscript' && ctx.reviewRunId && ctx.findingNumber
        ? { reviewId: ctx.reviewRunId, number: ctx.findingNumber }
        : undefined,
      editInstruction: ctx.promptDraft ? `[仅润色表述，严禁修改定量实验数据] ${ctx.promptDraft}` : undefined,
      seq: (prev?.seq ?? 0) + 1,
    }))
    selectTab('manuscript', { pushHistory: true })
  }

  function addWordQuote({ materialId, name, sha256 }: Material, wordQuote: string) {
    addReferenceQuote({ materialId, name, sha256, wordQuote })
  }

  function toggleReference({ materialId, name, sha256 }: Material) {
    const fullReference = { materialId, name, sha256 }
    setReferences((current) => {
      const existing = current.find((reference) => reference.materialId === materialId)
      if (existing?.wordQuote !== undefined) {
        return current.map((reference) => reference === existing ? fullReference : reference)
      }
      if (existing) return current.filter((reference) => reference !== existing)
      return current.length < turnReferenceLimit ? [...current, fullReference] : current
    })
  }

  useEffect(() => {
    const controller = new AbortController()
    getProject(projectId, controller.signal).then((project) => {
      if (!controller.signal.aborted) {
        setDetail({ kind: 'ready', project })
        if (!smartTabApplied.current) {
          smartTabApplied.current = true
          setActiveTab(defaultTabForTemplate(project.templateId))
        }
      }
    }).catch((error: unknown) => {
      if (controller.signal.aborted) return
      const message = error instanceof ProjectApiError && error.status === 404
        ? '找不到此项目，请检查链接或从项目列表打开。'
        : errorMessage(error)
      setDetail({ kind: 'error', message })
    })
    return () => controller.abort()
  }, [projectId, retry])

  const [conversationHost] = useState(() => {
    const el = document.createElement('div')
    el.className = 'conversation-portal-host'
    return el
  })
  const conversationTabSlotRef = useRef<HTMLDivElement>(null)
  const copilotSlotRef = useRef<HTMLDivElement>(null)
  const ready = detail.kind === 'ready'
  const effectiveTab: ProjectDomainTab = ready && activeTab === 'workflow' && !hasWorkflow ? 'overview' : activeTab
  const showDockedCopilot = copilotOpen && effectiveTab !== 'conversation'

  useEffect(() => {
    if (!ready) return
    setMountedTabs((current) => {
      if (current.has(effectiveTab)) return current
      const next = new Set(current)
      next.add(effectiveTab)
      return next
    })
  }, [ready, effectiveTab])

  const shouldMountTab = (tab: ProjectDomainTab) => tab === effectiveTab || mountedTabs.has(tab)

  useLayoutEffect(() => {
    if (!ready) return
    const target = showDockedCopilot ? copilotSlotRef.current : conversationTabSlotRef.current
    if (target && conversationHost.parentNode !== target) {
      target.appendChild(conversationHost)
    }
  }, [ready, showDockedCopilot, conversationHost])

  useEffect(() => () => {
    conversationHost.remove()
  }, [conversationHost])

  useEffect(() => {
    if (!showDockedCopilot || !onToggleCopilot) return
    function onKeyDown(event: KeyboardEvent) {
      if (event.key !== 'Escape' || event.defaultPrevented) return
      if (!window.matchMedia('(max-width: 78rem)').matches) return
      event.preventDefault()
      onToggleCopilot?.()
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [showDockedCopilot, onToggleCopilot])

  if (detail.kind === 'loading') {
    return (
      <div className="project-tab-body">
        <LoadingState message={t(locale, 'details.loading')} />
      </div>
    )
  }
  if (detail.kind === 'error') {
    return (
      <div className="project-tab-body">
        <RequestError message={detail.message} onRetry={() => {
          setDetail({ kind: 'loading' })
          setRetry((value) => value + 1)
        }} />
      </div>
    )
  }

  const { project } = detail
  const hasLiterature = project.templateId === 'literature_review' || project.templateId === 'paper'
    || project.templateId === 'topic' || project.templateId === 'proposal'
    || project.templateId === 'course_paper' || project.templateId === 'course_report'
    || project.templateId === 'full_research' || project.templateId === 'chinese_paper'
    || project.templateId === 'humanities_paper' || project.templateId === 'thesis'
    || project.templateId === 'existing_materials'


  const tabs: Array<{ id: ProjectDomainTab; label: string; icon: typeof OverviewIcon; badge?: number }> = [
    { id: 'overview', label: t(locale, 'tab.overview'), icon: OverviewIcon },
    ...(hasWorkflow ? [{ id: 'workflow' as const, label: t(locale, 'tab.workflow'), icon: WorkflowIcon }] : []),
    { id: 'manuscript', label: t(locale, 'tab.manuscript'), icon: ManuscriptIcon, badge: manuscriptSelections.length || undefined },
    { id: 'materials', label: t(locale, 'tab.materials'), icon: MaterialsIcon, badge: references.length || undefined },
    { id: 'compute', label: t(locale, 'tab.compute'), icon: LabIcon },
    { id: 'diagrams', label: t(locale, 'tab.diagrams'), icon: DiagramIcon, badge: bundleItems.length || undefined },
    { id: 'conversation', label: t(locale, 'tab.conversation'), icon: ChatIcon },
    { id: 'settings', label: t(locale, 'tab.settings'), icon: SettingsIcon },
  ]

  const shouldMountConversation = showDockedCopilot
    || effectiveTab === 'conversation'
    || mountedTabs.has('conversation')
    || conversationPrefill !== undefined

  const conversationElement = shouldMountConversation ? (
    <Suspense fallback={<LoadingState message={t(locale, 'details.loading')} />}>
      <Conversation
        projectId={project.projectId}
        defaultTurnMode={project.defaultTurnMode}
        autoFocus={launch?.startMode === 'collaborate'}
        references={references}
        onClearReferences={clearReferences}
        manuscriptSelections={manuscriptSelections}
        onClearManuscriptSelections={clearManuscriptSelections}
        onWorkflowConfirmed={refreshWorkflow}
        taskSync={taskSync}
        readinessRevision={readinessRevision}
        onConfigureModel={onConfigureModel}
        prefillDraft={conversationPrefill}
      />
    </Suspense>
  ) : null

  return (
    <div className="workspace-split" data-copilot-open={showDockedCopilot} onClick={handleFragmentNavigation}>
      <div className="workspace-primary-col">
        {/* Project Context Banner & Horizontal Domain Tab Rail */}
        <header className="project-banner">
          <div className="project-banner-top">
            <div className="project-banner-heading">
              <h2 dir="auto">{project.displayName || project.title}</h2>
              <span className="badge badge-primary">{templateLabel(locale, project.templateId)}</span>
              {project.status === 'ARCHIVED'
                ? <span className="badge badge-warning">{t(locale, 'details.status.archived')}</span>
                : <span className="badge badge-success">{t(locale, 'details.status.ready')}</span>}
              <span className="badge">{t(locale, 'details.capability.localReady')}</span>
              {aiReadiness && (
                aiReadiness.dispatchable
                  ? <span className="badge badge-success" title={`${aiReadiness.engine ?? ''} · ${aiReadiness.resolvedProfileId ?? ''}`}>{t(locale, 'details.capability.aiReady')}</span>
                  : onConfigureModel
                    ? (
                        <button
                          type="button"
                          className="badge badge-warning"
                          style={{ cursor: 'pointer' }}
                          title={formatPrerequisites(aiReadiness.prerequisites, locale === 'en')}
                          onClick={() => onConfigureModel('workflow_execute')}
                        >
                          {t(locale, 'details.capability.aiPending')}
                        </button>
                      )
                    : <span className="badge badge-warning" title={formatPrerequisites(aiReadiness.prerequisites, locale === 'en')}>{t(locale, 'details.capability.aiPending')}</span>
              )}
            </div>
            <div className="project-banner-meta">
              <span>{t(locale, 'details.revision')} #{project.revision}</span>
              <span aria-hidden="true">·</span>
              <ProjectDate value={project.createdAt} withTime />
            </div>
          </div>

          <div className="domain-tabbar" role="tablist" aria-label={t(locale, 'app.projectDetails')}>
            {tabs.map((tab) => {
              const IconComp = tab.icon
              return (
                <button
                  key={tab.id}
                  type="button"
                  role="tab"
                  className="domain-tab"
                  aria-selected={effectiveTab === tab.id}
                  onClick={() => selectTab(tab.id, { pushHistory: true })}
                >
                  <IconComp size={15} />
                  <span>{tab.label}</span>
                  {tab.badge ? <span className="badge badge-primary">{tab.badge}</span> : null}
                </button>
              )
            })}
          </div>
        </header>

        {/* Tabbed Domain Content (lazy-mounted on first visit; hidden preserves all in-memory drafts & state) */}
        <div className="project-tab-body">
          {launch?.intent && (
            <div className="workflow-bridge-banner" role="region" aria-label={locale === 'en' ? 'Quick start guide' : '当前入口下一步操作引导'}>
              <div className="workflow-bridge-copy">
                {launch.intent === 'example' && (
                  <>
                    <strong>
                      {locale === 'en'
                        ? 'Example Walkthrough · Campus Pocket Green (0 Model Calls)'
                        : '示例引导 · 校园绿地（全程本机运行 · 0 模型调用 · 不计入正式试点登记）'}
                    </strong>
                    <span className="workflow-note">
                      {locale === 'en'
                        ? 'Step 1: Confirm the proposed paired-comparison task below (variantMean = 12) → Step 2: Open "Manuscripts" (paper/main.md), bind line 5 to variantMean → Step 3: Click "Detailed Check" to catch the 15 vs. 12 mismatch.'
                        : '第 1 步：在「实验与计算」任务卡点击「确认运行」算出方案均值 12 → 第 2 步：前往「稿件与排版」打开 paper/main.md，将第 5 行句子绑定到方案均值（12） → 第 3 步：点击「详细检查」定位 15 与 12 的不一致。'}
                    </span>
                  </>
                )}
                {launch.intent === 'manuscript' && (
                  <>
                    <strong>{locale === 'en' ? 'Draft Manuscript Ready for Import' : '已进入稿件工作区：导入初稿即可运行本地检查'}</strong>
                    <span className="workflow-note">
                      {locale === 'en'
                        ? 'Import your Markdown, Word (.docx), or text PDF file below, save it to the workspace, and run Detailed Check immediately.'
                        : '点击下方「导入稿件（MD / Word / PDF）」转换并保存后，即可直接运行详细结构与数字证据一致性检查。'}
                    </span>
                  </>
                )}
                {launch.intent === 'comparison' && (
                  <>
                    <strong>{locale === 'en' ? 'Paired CSV Comparison Workflow' : '配对对比数据入口：先保存含 baseline / variant 的 CSV，再确认运行'}</strong>
                    <span className="workflow-note">
                      {locale === 'en'
                        ? 'Save your CSV containing baseline and variant columns in Manuscripts/Workspace, then select that version in the Paired Metric Comparison selector below.'
                        : '先在「稿件与排版」保存含 baseline 与 variant 列的 CSV 文件，再回到「实验与计算」配对指标对比中选择该版本运行本机计算。'}
                    </span>
                  </>
                )}
                {launch.intent === 'survey' && (
                  <>
                    <strong>{locale === 'en' ? 'Ordinary Survey Table Analysis (No Online Questionnaire Required)' : '普通问卷数据表分析（无需先发或填写互动问卷）'}</strong>
                    <span className="workflow-note">
                      {locale === 'en'
                        ? 'Step 1: Upload your survey CSV/TSV file under "Materials & Literature" → Step 2: Switch to "Lab & Compute → Survey Analysis" and select the uploaded table directly.'
                        : '第 1 步：在当前「资料与文献」上传已回收的问卷 CSV/TSV 数据表 → 第 2 步：切到「实验与计算 → 问卷统计分析」直接选择已上传文件分析。'}
                    </span>
                  </>
                )}
                {launch.intent === 'topic' && (
                  <>
                    <strong>{locale === 'en' ? 'Offline Topic & Literature Organization' : '选题与资料整理（离线可直接保存）'}</strong>
                    <span className="workflow-note">
                      {locale === 'en'
                        ? 'Create a research brief or notes in the workspace and upload existing papers under Materials & Literature without needing a model connection.'
                        : '可直接在下方新建研究简报记录研究问题，并在「资料与文献」保存已有参考资料，未连接模型也可完整保存。'}
                    </span>
                  </>
                )}
              </div>
              <div className="workflow-actions">
                {(launch.intent === 'example' || launch.intent === 'comparison') && effectiveTab !== 'manuscript' && (
                  <button type="button" className="button outline" onClick={() => selectTab('manuscript', { pushHistory: true })}>
                    {locale === 'en' ? 'Open Manuscripts (CSV / Draft) →' : '前往「稿件与排版」 →'}
                  </button>
                )}
                {(launch.intent === 'example' || launch.intent === 'survey') && effectiveTab !== 'compute' && (
                  <button type="button" className="button primary" onClick={() => selectTab('compute', { pushHistory: true })}>
                    {launch.intent === 'survey'
                      ? (locale === 'en' ? 'Open Survey Analysis →' : '前往「问卷统计分析」 →')
                      : (locale === 'en' ? 'Open Paired Calculation →' : '前往「实验与计算」 →')}
                  </button>
                )}
              </div>
            </div>
          )}
          {/* 1. Overview & Memory */}
          {shouldMountTab('overview') && (
            <div className="project-tab-panel" role="tabpanel" hidden={effectiveTab !== 'overview'}>
              <ProjectMemorySummary
                projectId={project.projectId}
                active={effectiveTab === 'overview'}
                onRunNextAction={(action: ProjectNextAction) => {
                  if (action.kind === 'workflow') {
                    // Navigate to the workflow run only; never auto-execute Continue!
                    selectTab('workflow', { pushHistory: true, hash: '#project-workflow' })
                    return
                  }
                  if (action.kind === 'reviewEvidence' && action.versionId) {
                    setFocusSourceLinkId(action.sourceLinkId)
                    setWorkspaceReviewTarget((prev) => ({
                      versionId: action.versionId!,
                      path: action.path,
                      sourceLinkId: action.sourceLinkId,
                      line: action.line && action.line > 0 ? action.line : undefined,
                      seq: (prev?.seq ?? 0) + 1,
                    }))
                    selectTab('manuscript', { pushHistory: true })
                    return
                  }
                  if (action.kind === 'resumeFile' && action.versionId) {
                    setFocusSourceLinkId(undefined)
                    setWorkspaceReviewTarget((prev) => ({
                      versionId: action.versionId!,
                      path: action.path,
                      line: action.line && action.line > 0 ? action.line : undefined,
                      seq: (prev?.seq ?? 0) + 1,
                    }))
                    selectTab('manuscript', { pushHistory: true })
                    return
                  }
                  // action.kind === 'start'
                  if (project.templateId === 'market_research' || project.templateId === 'literature_review') {
                    selectTab('materials', { pushHistory: true })
                  } else if (project.templateId === 'interactive_survey') {
                    selectTab('compute', { pushHistory: true })
                  } else {
                    selectTab('manuscript', { pushHistory: true })
                  }
                }}
              />
              {reviewLink && <ReviewNoticeDetail projectId={project.projectId} reviewLink={reviewLink} />}
              <dl className="project-properties">
                {project.displayName && project.displayName !== project.title && (
                  <div><dt>{t(locale, 'details.researchTitle')}</dt><dd dir="auto">{project.title}</dd></div>
                )}
                <div><dt>{t(locale, 'details.template')}</dt><dd>{templateLabel(locale, project.templateId)}</dd></div>
                {project.templateId === 'automatic_review' && project.reviewOptions && <>
                  <div><dt>最多审稿轮次</dt><dd>{project.reviewOptions.maxRounds} 轮</dd></div>
                  <div><dt>目标分数</dt><dd>{project.reviewOptions.targetScore} / 10 分</dd></div>
                </>}
                {project.goal && <div><dt>{t(locale, 'details.goal')}</dt><dd className="turn-content" dir="auto">{project.goal}</dd></div>}
                {project.deliverables && <div><dt>{t(locale, 'details.deliverables')}</dt><dd className="turn-content" dir="auto">{project.deliverables}</dd></div>}
                <div>
                  <dt>{t(locale, 'details.status')}</dt>
                  <dd>{project.status === 'ARCHIVED' ? t(locale, 'details.status.archived') : <span className="ready-label">{t(locale, 'details.status.ready')}</span>}</dd>
                </div>
                <div><dt>{t(locale, 'details.createdAt')}</dt><dd><ProjectDate value={project.createdAt} withTime /></dd></div>
                <div><dt>{t(locale, 'details.revision')}</dt><dd>{project.revision}</dd></div>
              </dl>
              {project.templateId === 'automatic_review' && project.reviewOptions?.reviewPrompt && (
                <details className="workflow-artifact-history">
                  <summary>默认审稿提示词（{project.reviewOptions.maxRounds} 轮 · 目标 {project.reviewOptions.targetScore} / 10 分）</summary>
                  <div className="workflow-run-history-content">
                    <p className="turn-content workspace-note" dir="auto" style={{ whiteSpace: 'pre-wrap' }}>
                      {project.reviewOptions.reviewPrompt}
                    </p>
                  </div>
                </details>
              )}
              {!hasWorkflow && (
                <Suspense fallback={null}>
                  <ExecutorProjectPanel projectId={project.projectId} onOpenResearchContext={handleOpenResearchContext} />
                </Suspense>
              )}
              <ProjectTaskQueue projectId={project.projectId} active={effectiveTab === 'overview'} onStopped={refreshWorkflow} />
              <ProjectEventsPanel projectId={project.projectId} />
            </div>
          )}

          {/* 2. Automated Workflow */}
          {hasWorkflow && shouldMountTab('workflow') && (
            <div className="project-tab-panel" role="tabpanel" hidden={effectiveTab !== 'workflow'}>
              <Suspense fallback={<LoadingState message={t(locale, 'details.loading')} />}>
                <ExecutorProjectPanel projectId={project.projectId} onOpenResearchContext={handleOpenResearchContext} />
                <WorkflowPanel
                  projectId={project.projectId}
                  templateId={templateId}
                  refreshVersion={workflowRefresh}
                  readinessRevision={readinessRevision}
                  onConfigureModel={onConfigureModel}
                  initialContestId={launch?.contestId}
                  workflowRunLink={workflowRunLink}
                  onDismissWorkflowRun={workflowRunLink ? () => onClearTarget?.(true) : undefined}
                  acceptanceDraft={acceptanceDraft}
                  onClearAcceptanceDraft={(openId) => setAcceptanceDraft((current) =>
                    current?.openId === openId ? undefined : current)}
                  onManuscriptSaved={addWorkspacePath}
                  bundleSelection={bundleSelection}
                  onNavigateTab={(tab) => selectTab(tab, { pushHistory: true })}
                />
              </Suspense>
            </div>
          )}

          {/* 3. Manuscripts & Typesetting */}
          {shouldMountTab('manuscript') && (
            <div className="project-tab-panel" role="tabpanel" hidden={effectiveTab !== 'manuscript'}>
              <Suspense fallback={<LoadingState message={t(locale, 'details.loading')} />}>
                <WorkspacePanel
                  projectId={project.projectId}
                  publishedPaths={publishedPaths}
                  onFileDeleted={(deletedPath) => setPublishedPaths((paths) => paths.filter((item) => item !== deletedPath))}
                  manuscriptIntake={project.templateId === 'automatic_review' || launch?.intent === 'manuscript'}
                  isEngineering={project.templateId === 'engineering_project'}
                  onOpenEngineeringPreview={project.templateId === 'engineering_project'
                    ? () => selectTab('diagrams', { pushHistory: true })
                    : undefined}
                  manuscriptSelections={manuscriptSelections}
                  onManuscriptSelection={addManuscriptSelection}
                  pdfReferences={references.filter(isPDFEvidenceReference)}
                  bundleSelection={bundleSelection}
                  externalEvidenceRevision={externalEvidenceRevision}
                  focusSourceLinkId={focusSourceLinkId}
                  reviewTarget={workspaceReviewTarget}
                  onRequestComparisonRerun={(target) => {
                    setComparisonReviewTarget(target)
                    selectTab('compute', { pushHistory: true })
                  }}
                  onOpenResearchContext={handleOpenResearchContext}
                />
              </Suspense>
            </div>
          )}

          {/* 4. Materials & Literature */}
          {shouldMountTab('materials') && (
            <div className="project-tab-panel" role="tabpanel" hidden={effectiveTab !== 'materials'}>
              <Suspense fallback={<LoadingState message={t(locale, 'details.loading')} />}>
                <MaterialPanel
                  key={project.projectId}
                  projectId={project.projectId}
                  onReference={toggleReference}
                  onPdfQuote={addPdfQuote}
                  onPdfMethodScope={extractPdfMethodScope}
                  onWordQuote={addWordQuote}
                  references={references}
                  allowSoftwareFolder={project.templateId === 'software_registration'}
                  bundleSelection={bundleSelection}
                />
                {hasLiterature && <LiteraturePanel projectId={project.projectId} />}
              </Suspense>
            </div>
          )}

          {/* 5. Lab, Compute & Survey (Survey/Questionnaire prioritized at top for interactive_survey & market_research) */}
          {shouldMountTab('compute') && (
            <div className="project-tab-panel" role="tabpanel" hidden={effectiveTab !== 'compute'}>
              <Suspense fallback={<LoadingState message={t(locale, 'details.loading')} />}>
                {project.templateId === 'interactive_survey' && (
                  <>
                    <QuestionnairePanel projectId={project.projectId} archived={project.status === 'ARCHIVED'} />
                    <SurveyPanel projectId={project.projectId} />
                  </>
                )}
                {project.templateId === 'market_research' && (
                  <>
                    <SurveyPanel projectId={project.projectId} />
                    <QuestionnairePanel projectId={project.projectId} archived={project.status === 'ARCHIVED'} />
                  </>
                )}
                <TaskPanel
                  projectId={project.projectId}
                  taskLink={taskLink}
                  sync={taskSync}
                  onReportSaved={addWorkspacePath}
                  onLinkResultToManuscript={(taskId) => handleOpenResearchContext({ kind: 'result', taskId })}
                  defaultProposalKind={launch?.intent === 'comparison' ? 'experiment-comparison' : undefined}
                  prefillProposal={taskProposalPrefill}
                  comparisonReviewTarget={comparisonReviewTarget}
                  onDismissComparisonTarget={() => setComparisonReviewTarget(undefined)}
                  onReturnToEvidenceReview={(target) => {
                    setFocusSourceLinkId(target.sourceLinkId)
                    setExternalEvidenceRevision((rev) => rev + 1)
                    selectTab('manuscript', { pushHistory: true })
                  }}
                />
                <RestrictedScriptPanel projectId={project.projectId} linkedRunId={scriptRunLink?.scriptRunId} onArtifactPublished={addWorkspacePath} />
                {project.templateId !== 'interactive_survey' && project.templateId !== 'market_research' && (
                  <SurveyPanel projectId={project.projectId} />
                )}
              </Suspense>
            </div>
          )}

          {/* 6. Diagrams & Output Artifacts */}
          {shouldMountTab('diagrams') && (
            <div className="project-tab-panel" role="tabpanel" hidden={effectiveTab !== 'diagrams'}>
              <Suspense fallback={<LoadingState message={t(locale, 'details.loading')} />}>
                <DiagramPanel projectId={project.projectId} />
                <ProjectArtifacts
                  projectId={project.projectId}
                  bundleSelection={bundleSelection}
                  onOpenBundle={() => selectTab('manuscript', { pushHistory: true, hash: '#workspace-bundle' })}
                  onOpenAdvisorBundle={() => selectTab('manuscript', { pushHistory: true, hash: '#advisor-bundle-preset' })}
                />
                {project.templateId === 'engineering_project' && (
                  <EngineeringPreview
                    key={`${project.projectId}:${project.status}`}
                    projectId={project.projectId}
                    archived={project.status === 'ARCHIVED'}
                  />
                )}
              </Suspense>
            </div>
          )}

          {/* 7. Full-Width Conversation Tab (single persistent Conversation instance reparented via portal) */}
          <div className="project-tab-panel" role="tabpanel" hidden={effectiveTab !== 'conversation'}>
            <div className="conversation-portal-host" ref={conversationTabSlotRef} />
          </div>

          {/* 8. Project Administration & Settings */}
          {shouldMountTab('settings') && (
            <div className="project-tab-panel" role="tabpanel" hidden={effectiveTab !== 'settings'}>
              <Suspense fallback={<LoadingState message={t(locale, 'details.loading')} />}>
                <ProjectAdministration
                  project={project}
                  onUpdated={(updated) => {
                    setDetail({ kind: 'ready', project: updated })
                    onUpdated(updated)
                  }}
                  onDeleted={onDeleted}
                />
              </Suspense>
            </div>
          )}
        </div>
      </div>

      {/* Optional Right-Hand Docked AI Copilot Split Pane */}
      {showDockedCopilot && (
        <>
          <div className="copilot-backdrop" onClick={onToggleCopilot} aria-hidden="true" />
          <aside className="copilot-pane" aria-label={t(locale, 'shell.copilotTitle')}>
            <header className="copilot-pane-header">
              <span className="copilot-pane-title">
                <SparkleIcon size={15} />
                <span>{t(locale, 'shell.copilotTitle')}</span>
              </span>
              {onToggleCopilot && (
                <button
                  type="button"
                  className="icon-btn"
                  aria-label={t(locale, 'shell.copilotClose')}
                  title={t(locale, 'shell.copilotClose')}
                  onClick={onToggleCopilot}
                >
                  <CloseIcon size={15} />
                </button>
              )}
            </header>
            <div className="copilot-pane-body" ref={copilotSlotRef} />
          </aside>
        </>
      )}
      {createPortal(conversationElement, conversationHost)}
    </div>
  )
}
