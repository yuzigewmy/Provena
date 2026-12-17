import { lazy, Suspense, useCallback, useEffect, useRef, useState } from 'react'
import type { MouseEvent, ReactNode, RefObject } from 'react'
import {
  ChevronRightIcon, CloseIcon, CopilotPaneIcon, DiagramIcon, LabIcon, ManuscriptIcon,
  MaterialsIcon, OverviewIcon, SettingsIcon, SidebarToggleIcon, SparkleIcon, WorkflowIcon,
} from './Icons'
import { t, templateLabel, useLocale } from './i18n'
import { LoadingState, ProjectDate, RequestError } from './ui/Primitives'
import { formatPrerequisites, getExecutorStatus } from './executorApi'
import type { ExecutorRole, RoleReadiness } from './executorApi'
import type { CreateProjectLaunchOptions } from './CreateProjectForm'
import { isPDFEvidenceReference } from './ManuscriptPDFEvidence'
import type { ReviewLink } from './notificationApi'
import { ProjectEventsPanel } from './ProjectEventsPanel'
import { ProjectMemorySummary } from './ProjectMemorySummary'
import { ProjectNavigationContext, useProjectNavigationController } from './ProjectNavigationContext'
import { ProjectTaskQueue } from './ProjectTaskQueue'
import type { Project, ProjectNextAction } from './projects'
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

type ComputeSubTab = 'tasks' | 'scripts' | 'survey' | 'questionnaire'
type DiagramsSubTab = 'canvas' | 'artifacts' | 'preview'
type MaterialsSubTab = 'sources' | 'literature'

export interface ShellHeaderControls {
  sidebarHidden: boolean
  onToggleSidebar: () => void
  homeHref: string
  onGoHome: (event: MouseEvent<HTMLAnchorElement>) => void
  utilities: ReactNode
}

export { LoadingState, ProjectDate, RequestError }

type DetailState = { kind: 'loading' } | { kind: 'ready'; project: Project } | { kind: 'error'; message: string }

const copilotWideKey = 'research-agent.appearance.copilot-wide'

function readCopilotWide(): boolean {
  try {
    return localStorage.getItem(copilotWideKey) === 'true'
  } catch {
    return false
  }
}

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
    case 'automatic_review':
    case 'engineering_project':
      return 'manuscript'
    case 'interactive_survey':
      return 'compute'
    default:
      return 'workflow'
  }
}

function defaultComputeSubTab(
  templateId?: Project['templateId'],
  scriptRunLink?: { scriptRunId: string },
  intent?: CreateProjectLaunchOptions['intent'],
): ComputeSubTab {
  if (scriptRunLink) return 'scripts'
  if (intent === 'survey' || templateId === 'market_research') return 'survey'
  if (templateId === 'interactive_survey') return 'questionnaire'
  return 'tasks'
}

function initialDomainTab(
  launch?: CreateProjectLaunchOptions,
  taskLink?: TaskLink,
  workflowRunLink?: WorkflowRunLink,
  reviewLink?: ReviewLink,
  scriptRunLink?: { scriptRunId: string },
): Exclude<ProjectDomainTab, 'conversation'> {
  if (workflowRunLink || launch?.startMode === 'start_workflow') return 'workflow'
  if (taskLink || scriptRunLink) return 'compute'
  if (reviewLink) return 'overview'
  if (launch?.startMode === 'collaborate') return 'manuscript'
  if (launch?.intent === 'manuscript' || launch?.intent === 'topic') return 'manuscript'
  if (launch?.intent === 'comparison' || launch?.intent === 'example') return 'compute'
  if (launch?.intent === 'survey') return 'materials'
  const loc = tabFromLocation()
  if (loc === 'conversation') return 'manuscript'
  return loc ?? 'overview'
}

export function ProjectDetails({
  projectId,
  fallbackTitle,
  headingRef,
  shellHeader,
  launch,
  taskLink,
  workflowRunLink,
  reviewLink,
  scriptRunLink,
  onClearTarget,
  copilotOpen = false,
  onToggleCopilot,
  onEnsureCopilotOpen,
  requestedTab,
  readinessRevision = 0,
  onConfigureModel,
  onUpdated,
  onDeleted,
}: {
  projectId: string
  fallbackTitle?: string
  headingRef?: RefObject<HTMLHeadingElement | null>
  shellHeader?: ShellHeaderControls
  launch?: CreateProjectLaunchOptions
  taskLink?: TaskLink
  workflowRunLink?: WorkflowRunLink
  reviewLink?: ReviewLink
  scriptRunLink?: { scriptRunId: string }
  onClearTarget?: (replaceUrl?: boolean) => void
  copilotOpen?: boolean
  onToggleCopilot?: () => void
  onEnsureCopilotOpen?: () => void
  requestedTab?: { projectId: string; tab: ProjectDomainTab; seq: number }
  readinessRevision?: number
  onConfigureModel?: (role: ExecutorRole) => void
  onUpdated: (project: Project) => void
  onDeleted?: (projectId: string) => void
}) {
  const locale = useLocale()
  const [detail, setDetail] = useState<DetailState>({ kind: 'loading' })
  const [retry, setRetry] = useState(0)
  const hasExplicitTab = Boolean(
    workflowRunLink || taskLink || scriptRunLink || reviewLink
    || launch?.startMode === 'start_workflow' || launch?.startMode === 'collaborate'
    || launch?.intent
    || tabFromLocation()
    || !launch,
  )
  const smartTabApplied = useRef(hasExplicitTab)
  const [activeTab, setActiveTab] = useState<Exclude<ProjectDomainTab, 'conversation'>>(() =>
    initialDomainTab(launch, taskLink, workflowRunLink, reviewLink, scriptRunLink),
  )
  const [mountedTabs, setMountedTabs] = useState<ReadonlySet<Exclude<ProjectDomainTab, 'conversation'>>>(() =>
    new Set([initialDomainTab(launch, taskLink, workflowRunLink, reviewLink, scriptRunLink)]),
  )

  const [computeSubTab, setComputeSubTab] = useState<ComputeSubTab>(() =>
    defaultComputeSubTab(undefined, scriptRunLink, launch?.intent),
  )
  const [diagramsSubTab, setDiagramsSubTab] = useState<DiagramsSubTab>('canvas')
  const [materialsSubTab, setMaterialsSubTab] = useState<MaterialsSubTab>(() =>
    launch?.intent === 'survey' ? 'sources' : 'sources',
  )
  const [pendingExtractedDois, setPendingExtractedDois] = useState<{ dois: string[]; seq: number }>()
  const [copilotWide, setCopilotWide] = useState<boolean>(readCopilotWide)
  const [copilotEverOpened, setCopilotEverOpened] = useState<boolean>(
    () => copilotOpen || launch?.startMode === 'collaborate' || tabFromLocation() === 'conversation',
  )
  const infoPopoverRef = useRef<HTMLDetailsElement>(null)

  const referenceKey = `research.references.${projectId}`
  const manuscriptKey = `research.manuscript-selection.${projectId}`
  const [references, setReferences] = useState(() => readReferences(referenceKey))
  const [manuscriptSelections, setManuscriptSelections] = useState(() => readManuscriptSelections(manuscriptKey))
  const [publishedPaths, setPublishedPaths] = useState<string[]>([])
  const [bundleItems, setBundleItems] = useState<BundleEntry[]>([])
  const [acceptanceDraft, setAcceptanceDraft] = useState<{ file: FileRecord; openId: number }>()
  const [taskUpdates, setTaskUpdates] = useState<Task[]>([])
  const [aiReadiness, setAiReadiness] = useState<RoleReadiness>()

  useEffect(() => {
    if (copilotOpen) setCopilotEverOpened(true)
  }, [copilotOpen])

  // If URL initially asked for ?tab=conversation or #conversation-*, open docked Copilot immediately
  useEffect(() => {
    if (tabFromLocation() === 'conversation' || launch?.startMode === 'collaborate') {
      setCopilotEverOpened(true)
      onEnsureCopilotOpen?.()
    }
  }, [launch?.startMode, onEnsureCopilotOpen])

  // Dismiss project info popover on outside click
  useEffect(() => {
    function onPointerDown(event: PointerEvent) {
      if (infoPopoverRef.current?.open && event.target instanceof Node && !infoPopoverRef.current.contains(event.target)) {
        infoPopoverRef.current.open = false
      }
    }
    window.addEventListener('pointerdown', onPointerDown)
    return () => window.removeEventListener('pointerdown', onPointerDown)
  }, [])

  const selectTab = useCallback((nextTab: ProjectDomainTab, options?: { pushHistory?: boolean; hash?: string }) => {
    if (nextTab === 'conversation') {
      setCopilotEverOpened(true)
      onEnsureCopilotOpen?.()
      const focusTarget = options?.hash || '#conversation-title'
      window.setTimeout(() => focusFragmentTarget(focusTarget), 50)
      return
    }
    if (options?.hash === '#workspace-bundle' || options?.hash === '#advisor-bundle-preset') {
      // Keep direct deep-link into manuscript delivery or artifacts cleanly aligned
    }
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
  }, [onClearTarget, onEnsureCopilotOpen])

  const templateId = detail.kind === 'ready' ? detail.project.templateId : undefined
  const hasWorkflow = templateId !== undefined && templateId !== 'freeform'
    && templateId !== 'automatic_review' && templateId !== 'interactive_survey' && templateId !== 'engineering_project'
  const ready = detail.kind === 'ready'
  const effectiveTab: Exclude<ProjectDomainTab, 'conversation'> =
    ready && activeTab === 'workflow' && !hasWorkflow ? 'overview' : activeTab

  const nav = useProjectNavigationController({
    projectId,
    copilotOpen,
    selectTab,
  })
  const {
    workspaceReviewTarget,
    focusSourceLinkId,
    comparisonReviewTarget,
    conversationPrefill,
    taskProposalPrefill,
    workflowEventTick,
    taskEventTick,
    evidenceEventTick,
    memoryEventTick,
  } = nav.state

  // Auto-open Copilot whenever a prefill draft arrives
  useEffect(() => {
    if (conversationPrefill !== undefined) {
      setCopilotEverOpened(true)
      onEnsureCopilotOpen?.()
    }
  }, [conversationPrefill, onEnsureCopilotOpen])

  // Auto-route compute sub-tabs when targeted actions arrive
  useEffect(() => {
    if (scriptRunLink) setComputeSubTab('scripts')
    else if (taskLink || comparisonReviewTarget || taskProposalPrefill) setComputeSubTab('tasks')
  }, [scriptRunLink, taskLink, comparisonReviewTarget, taskProposalPrefill])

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
  }, [projectId, workflowEventTick, readinessRevision])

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
    else if (taskLink || scriptRunLink) {
      setActiveTab('compute')
      setComputeSubTab(scriptRunLink ? 'scripts' : 'tasks')
    } else if (reviewLink) setActiveTab('overview')
  }, [workflowRunLink, taskLink, reviewLink, scriptRunLink])

  useEffect(() => {
    if (requestedTab && requestedTab.projectId === projectId) {
      selectTab(requestedTab.tab, { pushHistory: true })
    }
  }, [requestedTab, projectId, selectTab])

  useEffect(() => {
    function syncTabFromUrl() {
      const urlTab = tabFromLocation()
      if (urlTab === 'conversation') {
        setCopilotEverOpened(true)
        onEnsureCopilotOpen?.()
      } else if (urlTab) {
        setActiveTab(urlTab)
      } else if (!window.location.hash) {
        setActiveTab('overview')
      }
      if (window.location.hash) focusFragmentTarget(window.location.hash)
    }
    window.addEventListener('popstate', syncTabFromUrl)
    window.addEventListener('hashchange', syncTabFromUrl)
    return () => {
      window.removeEventListener('popstate', syncTabFromUrl)
      window.removeEventListener('hashchange', syncTabFromUrl)
    }
  }, [onEnsureCopilotOpen])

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
    if (mappedTab === 'conversation') {
      setCopilotEverOpened(true)
      onEnsureCopilotOpen?.()
      window.setTimeout(() => focusFragmentTarget(hash), 40)
      return
    }
    selectTab(mappedTab, { pushHistory: true, hash })
  }, [onEnsureCopilotOpen, selectTab])

  const onTaskChanged = useCallback((task: Task) => {
    setTaskUpdates((previous) => {
      const newer = previous.find((item) => item.taskId === task.taskId && item.revision >= task.revision)
      return newer ? previous : [...previous.filter((item) => item.taskId !== task.taskId), task]
    })
  }, [])

  function reviewAppliedFile(file: FileRecord) {
    setAcceptanceDraft((current) => ({ file, openId: (current?.openId ?? 0) + 1 }))
    nav.bumpWorkflowRefresh()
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
      // Session selection stays active in memory.
    }
  }, [referenceKey, references])

  useEffect(() => {
    try {
      if (manuscriptSelections.length) {
        const saved = manuscriptSelections.length === 1 ? manuscriptSelections[0] : manuscriptSelections
        sessionStorage.setItem(manuscriptKey, JSON.stringify(saved))
      } else sessionStorage.removeItem(manuscriptKey)
    } catch {
      // Session selection stays active in memory.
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
    nav.prefillConversation(
      `请基于已选 PDF 节选（${material.name} 第 ${page} 页），提取其研究方法、核心假设与适用范围边界，并指出不可外推的条件。`,
      'selected',
    )
    setCopilotEverOpened(true)
    onEnsureCopilotOpen?.()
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

  function handleExtractedDoisFromPdf(dois: string[]) {
    if (!dois.length) return
    setPendingExtractedDois((prev) => ({ dois, seq: (prev?.seq ?? 0) + 1 }))
    setMaterialsSubTab('literature')
  }

  useEffect(() => {
    const controller = new AbortController()
    getProject(projectId, controller.signal).then((project) => {
      if (!controller.signal.aborted) {
        setDetail({ kind: 'ready', project })
        setComputeSubTab((prev) =>
          prev === 'tasks' ? defaultComputeSubTab(project.templateId, scriptRunLink, launch?.intent) : prev,
        )
        if (project.templateId === 'freeform') {
          setCopilotEverOpened(true)
          onEnsureCopilotOpen?.()
        }
        if (!smartTabApplied.current) {
          smartTabApplied.current = true
          const next = defaultTabForTemplate(project.templateId)
          setActiveTab(next === 'conversation' ? 'manuscript' : next)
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

  useEffect(() => {
    if (!ready) return
    setMountedTabs((current) => {
      if (current.has(effectiveTab)) return current
      const next = new Set(current)
      next.add(effectiveTab)
      return next
    })
  }, [ready, effectiveTab])

  const shouldMountTab = (tab: Exclude<ProjectDomainTab, 'conversation'>) =>
    tab === effectiveTab || mountedTabs.has(tab)

  useEffect(() => {
    if (!copilotOpen || !onToggleCopilot) return
    function onKeyDown(event: KeyboardEvent) {
      if (event.key !== 'Escape' || event.defaultPrevented) return
      if (!window.matchMedia('(max-width: 78rem)').matches) return
      event.preventDefault()
      onToggleCopilot?.()
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [copilotOpen, onToggleCopilot])

  function toggleCopilotWidth() {
    setCopilotWide((prev) => {
      const next = !prev
      try { localStorage.setItem(copilotWideKey, next ? 'true' : 'false') } catch { /* ignore */ }
      return next
    })
  }

  const projectTitleText = detail.kind === 'ready'
    ? (detail.project.displayName || detail.project.title)
    : (fallbackTitle || t(locale, 'app.projectDetails'))

  const overviewActive = effectiveTab === 'overview' || effectiveTab === 'workflow'
  const overviewTargetTab: Exclude<ProjectDomainTab, 'conversation'> = hasWorkflow ? 'workflow' : 'overview'

  const primaryTabs: Array<{
    id: string
    target: Exclude<ProjectDomainTab, 'conversation'>
    active: boolean
    label: string
    icon: typeof OverviewIcon
    badge?: number
  }> = [
    {
      id: 'overview-hub',
      target: overviewTargetTab,
      active: overviewActive,
      label: t(locale, 'tab.overviewHub'),
      icon: hasWorkflow ? WorkflowIcon : OverviewIcon,
    },
    {
      id: 'manuscript',
      target: 'manuscript',
      active: effectiveTab === 'manuscript',
      label: t(locale, 'tab.manuscript'),
      icon: ManuscriptIcon,
      badge: manuscriptSelections.length || undefined,
    },
    {
      id: 'materials',
      target: 'materials',
      active: effectiveTab === 'materials',
      label: t(locale, 'tab.materials'),
      icon: MaterialsIcon,
      badge: references.length || undefined,
    },
    {
      id: 'compute',
      target: 'compute',
      active: effectiveTab === 'compute',
      label: t(locale, 'tab.compute'),
      icon: LabIcon,
    },
    {
      id: 'diagrams',
      target: 'diagrams',
      active: effectiveTab === 'diagrams',
      label: t(locale, 'tab.diagrams'),
      icon: DiagramIcon,
      badge: bundleItems.length || undefined,
    },
  ]

  const statusTone = detail.kind !== 'ready'
    ? 'neutral'
    : detail.project.status === 'ARCHIVED'
      ? 'archived'
      : aiReadiness?.dispatchable
        ? 'ready'
        : 'local'

  return (
    <ProjectNavigationContext.Provider value={nav}>
      {/* Single 48px Global Sticky Contextual Project Header */}
      <header className="app-topbar app-topbar-project">
        <div className="topbar-left">
          {shellHeader && (
            <button
              className="icon-btn topbar-sidebar-toggle"
              type="button"
              aria-expanded={!shellHeader.sidebarHidden}
              aria-controls="project-index"
              aria-label={t(locale, shellHeader.sidebarHidden ? 'prefs.showProjects' : 'prefs.hideProjects')}
              title={t(locale, shellHeader.sidebarHidden ? 'prefs.showProjects' : 'prefs.hideProjects')}
              onClick={shellHeader.onToggleSidebar}
            >
              <SidebarToggleIcon size={16} />
            </button>
          )}
          <nav className="topbar-breadcrumb" aria-label="Breadcrumb">
            {shellHeader && (
              <>
                <a className="topbar-crumb-root" href={shellHeader.homeHref} onClick={shellHeader.onGoHome}>
                  {t(locale, 'app.title')}
                </a>
                <ChevronRightIcon size={13} className="topbar-crumb-sep" />
              </>
            )}
            <h1 id="workspace-title" ref={headingRef} tabIndex={-1} className="topbar-title" dir="auto" title={projectTitleText}>
              {projectTitleText}
            </h1>
          </nav>

          {detail.kind === 'ready' && (
            <details
              className="project-info-popover"
              ref={infoPopoverRef}
              onKeyDown={(e) => {
                if (e.key === 'Escape' && e.currentTarget.open) {
                  e.preventDefault()
                  e.currentTarget.open = false
                }
              }}
            >
              <summary className="project-info-pill" title={t(locale, 'project.infoSummary')}>
                <span className={`status-dot status-dot-${statusTone}`} aria-hidden="true" />
                <span className="project-info-template">{templateLabel(locale, detail.project.templateId)}</span>
              </summary>
              <div className="project-info-card">
                <div className="project-info-card-head">
                  <strong dir="auto">{detail.project.title}</strong>
                  <span className="project-info-rev">
                    {t(locale, 'details.revision')} #{detail.project.revision}
                  </span>
                </div>
                <div className="project-info-badges">
                  <span className="badge badge-primary">{templateLabel(locale, detail.project.templateId)}</span>
                  {detail.project.status === 'ARCHIVED'
                    ? <span className="badge badge-warning">{t(locale, 'details.status.archived')}</span>
                    : <span className="badge badge-success">{t(locale, 'details.status.ready')}</span>}
                  <span className="badge">{t(locale, 'details.capability.localReady')}</span>
                  {aiReadiness && (
                    aiReadiness.dispatchable
                      ? <span className="badge badge-success">{t(locale, 'details.capability.aiReady')}</span>
                      : (
                          <span
                            className="badge badge-warning"
                            title={formatPrerequisites(aiReadiness.prerequisites, locale === 'en')}
                          >
                            {t(locale, 'details.capability.aiPending')}
                          </span>
                        )
                  )}
                </div>
                {detail.project.goal && (
                  <p className="project-info-goal" dir="auto">{detail.project.goal}</p>
                )}
                <div className="project-info-meta-line">
                  <span>{t(locale, 'details.createdAt')}: <ProjectDate value={detail.project.createdAt} withTime /></span>
                </div>
                <div className="project-info-actions">
                  {aiReadiness && !aiReadiness.dispatchable && onConfigureModel && (
                    <button
                      type="button"
                      className="button primary project-info-btn"
                      onClick={() => {
                        if (infoPopoverRef.current) infoPopoverRef.current.open = false
                        onConfigureModel('workflow_execute')
                      }}
                    >
                      {t(locale, 'details.capability.aiPending')} →
                    </button>
                  )}
                  <button
                    type="button"
                    className="button outline project-info-btn"
                    onClick={() => {
                      if (infoPopoverRef.current) infoPopoverRef.current.open = false
                      selectTab('settings', { pushHistory: true })
                    }}
                  >
                    <SettingsIcon size={14} />
                    <span>{t(locale, 'project.openSettings')}</span>
                  </button>
                </div>
              </div>
            </details>
          )}
        </div>

        {/* Center 5-Module Sticky Workspace Switcher */}
        {detail.kind === 'ready' && (
          <div className="topbar-module-nav" role="tablist" aria-label={t(locale, 'app.projectDetails')}>
            {primaryTabs.map((tab) => {
              const IconComp = tab.icon
              return (
                <button
                  key={tab.id}
                  type="button"
                  role="tab"
                  className="topbar-module-tab"
                  aria-selected={tab.active}
                  onClick={() => selectTab(tab.target, { pushHistory: true })}
                >
                  <IconComp size={14} />
                  <span>{tab.label}</span>
                  {tab.badge ? <span className="topbar-tab-badge">{tab.badge}</span> : null}
                </button>
              )
            })}
          </div>
        )}

        {/* Right Contextual Actions & Global Utilities */}
        <div className="topbar-right">
          {detail.kind === 'ready' && (
            <button
              type="button"
              className="icon-btn"
              aria-pressed={effectiveTab === 'settings'}
              aria-label={t(locale, 'tab.settings')}
              title={t(locale, 'tab.settings')}
              onClick={() => selectTab('settings', { pushHistory: true })}
            >
              <SettingsIcon size={15} />
            </button>
          )}
          {onToggleCopilot && (
            <button
              className="ghost-btn topbar-copilot-btn"
              type="button"
              aria-pressed={copilotOpen}
              onClick={onToggleCopilot}
              title={`${t(locale, copilotOpen ? 'shell.copilotClose' : 'shell.copilotOpen')} (⌘J)`}
            >
              <CopilotPaneIcon size={15} />
              <span>{t(locale, 'shell.copilotTitle')}</span>
              <kbd className="topbar-kbd">⌘J</kbd>
            </button>
          )}
          {shellHeader && (
            <>
              <span className="topbar-divider" aria-hidden="true" />
              {shellHeader.utilities}
            </>
          )}
        </div>
      </header>

      {detail.kind === 'loading' && (
        <div className="project-tab-body">
          <LoadingState message={t(locale, 'details.loading')} />
        </div>
      )}

      {detail.kind === 'error' && (
        <div className="project-tab-body">
          <RequestError message={detail.message} onRetry={() => {
            setDetail({ kind: 'loading' })
            setRetry((value) => value + 1)
          }} />
        </div>
      )}

      {detail.kind === 'ready' && (() => {
        const { project } = detail
        return (
          <div
            className="workspace-split"
            data-copilot-open={copilotOpen}
            data-copilot-wide={copilotWide}
            data-active-module={effectiveTab}
            onClick={handleFragmentNavigation}
          >
            <div className="workspace-primary-col">
              <div className={`project-tab-body${effectiveTab === 'manuscript' ? ' project-tab-body-ide' : ''}`}>
                {launch?.intent && (
                  <div className="workflow-bridge-banner" role="region" aria-label={locale === 'en' ? 'Quick start guide' : '当前入口下一步操作引导'}>
                    <div className="workflow-bridge-copy">
                      {launch.intent === 'example' && (
                        <>
                          <strong>
                            {locale === 'en'
                              ? 'Example Walkthrough · Campus Pocket Green (0 Model Calls)'
                              : '示例引导 · 校园绿地（全程本机运行 · 0 模型调用）'}
                          </strong>
                          <span className="workflow-note">
                            {locale === 'en'
                              ? 'Step 1: Confirm the paired-comparison task below (variantMean = 12) → Step 2: Open "Manuscript IDE" (paper/main.md), bind line 5 to variantMean → Step 3: Run Detailed Check to catch 15 vs. 12.'
                              : '第 1 步：在下方任务卡点击「确认运行」算出均值 12 → 第 2 步：切到顶部「论文画布」打开 paper/main.md 绑定第 5 行 → 第 3 步：运行详细检查定位 15 与 12 差异。'}
                          </span>
                        </>
                      )}
                      {launch.intent === 'manuscript' && (
                        <>
                          <strong>{locale === 'en' ? 'Manuscript IDE Ready' : '已进入论文画布：导入初稿即可实时编辑与核查'}</strong>
                          <span className="workflow-note">
                            {locale === 'en'
                              ? 'Import Markdown, Word (.docx), or PDF on the left file rail, edit with live preview, and run checks side by side.'
                              : '在左侧文件栏导入 MD / Word / PDF 或新建文稿，即可开启自动保存、双栏预览与审稿核查。'}
                          </span>
                        </>
                      )}
                      {launch.intent === 'comparison' && (
                        <>
                          <strong>{locale === 'en' ? 'Paired CSV Comparison' : '配对指标对比：导入或保存 CSV 数据表后即可运行'}</strong>
                          <span className="workflow-note">
                            {locale === 'en'
                              ? 'Save a CSV with baseline & variant columns in Manuscript IDE (or import from folder below), then run local paired calculation.'
                              : '支持直接从下方「批量导入目录 CSV」或在「论文画布」新建含 baseline / variant 列的 CSV 后运行本机对比。'}
                          </span>
                        </>
                      )}
                      {launch.intent === 'survey' && (
                        <>
                          <strong>{locale === 'en' ? 'Survey Table Analytics' : '问卷数据表分析（上传表格后一键统计）'}</strong>
                          <span className="workflow-note">
                            {locale === 'en'
                              ? 'Step 1: Upload CSV/XLSX/SAV here → Step 2: Switch to "Lab & Data → Statistical & Survey Suite".'
                              : '第 1 步：在当前页上传 CSV/XLSX/SAV 数据表 → 第 2 步：切到「实验与数据 → 统计与问卷分析」直接选择该表。'}
                          </span>
                        </>
                      )}
                      {launch.intent === 'topic' && (
                        <>
                          <strong>{locale === 'en' ? 'Topic & Literature Studio' : '选题与文献整理（离线可直接保存）'}</strong>
                          <span className="workflow-note">
                            {locale === 'en'
                              ? 'Draft research notes in Manuscript IDE and batch-import references in Literature & Sources.'
                              : '可在当前论文画布记录选题构想，并前往「文献与资料」批量检索或导入 BibTeX/PDF 文献。'}
                          </span>
                        </>
                      )}
                    </div>
                    <div className="workflow-actions">
                      {(launch.intent === 'example' || launch.intent === 'comparison') && effectiveTab !== 'manuscript' && (
                        <button type="button" className="button outline" onClick={() => selectTab('manuscript', { pushHistory: true })}>
                          {locale === 'en' ? 'Open Manuscript IDE →' : '前往「论文画布」 →'}
                        </button>
                      )}
                      {(launch.intent === 'example' || launch.intent === 'survey') && effectiveTab !== 'compute' && (
                        <button type="button" className="button primary" onClick={() => {
                          if (launch.intent === 'survey') setComputeSubTab('survey')
                          selectTab('compute', { pushHistory: true })
                        }}>
                          {launch.intent === 'survey'
                            ? (locale === 'en' ? 'Open Statistical Suite →' : '前往「统计与问卷分析」 →')
                            : (locale === 'en' ? 'Open Compute Tasks →' : '前往「实验与数据」 →')}
                        </button>
                      )}
                    </div>
                  </div>
                )}

                {/* Sub-switcher when inside Flow & Overview on workflow-enabled projects */}
                {overviewActive && hasWorkflow && (
                  <div className="module-subnav-bar">
                    <div className="module-subnav-pills" role="tablist" aria-label={t(locale, 'tab.overviewHub')}>
                      <button
                        type="button"
                        role="tab"
                        className="module-subnav-pill"
                        aria-selected={effectiveTab === 'workflow'}
                        onClick={() => selectTab('workflow', { pushHistory: true })}
                      >
                        <WorkflowIcon size={14} />
                        <span>{t(locale, 'tab.overviewSubWorkflow')}</span>
                      </button>
                      <button
                        type="button"
                        role="tab"
                        className="module-subnav-pill"
                        aria-selected={effectiveTab === 'overview'}
                        onClick={() => selectTab('overview', { pushHistory: true })}
                      >
                        <OverviewIcon size={14} />
                        <span>{t(locale, 'tab.overviewSubMemory')}</span>
                      </button>
                    </div>
                  </div>
                )}

                {/* 1A. Overview & Memory */}
                {shouldMountTab('overview') && (
                  <div className="project-tab-panel" role="tabpanel" hidden={effectiveTab !== 'overview'}>
                    <ProjectMemorySummary
                      projectId={project.projectId}
                      active={effectiveTab === 'overview'}
                      eventTick={memoryEventTick}
                      onRunNextAction={(action: ProjectNextAction) => {
                        if (action.kind === 'workflow') {
                          selectTab('workflow', { pushHistory: true, hash: '#project-workflow' })
                          return
                        }
                        if (action.kind === 'reviewEvidence' && action.versionId) {
                          nav.focusWorkspaceReview(
                            {
                              versionId: action.versionId,
                              path: action.path,
                              sourceLinkId: action.sourceLinkId,
                              line: action.line && action.line > 0 ? action.line : undefined,
                            },
                            action.sourceLinkId ?? null,
                          )
                          selectTab('manuscript', { pushHistory: true })
                          return
                        }
                        if (action.kind === 'resumeFile' && action.versionId) {
                          nav.focusWorkspaceReview(
                            {
                              versionId: action.versionId,
                              path: action.path,
                              line: action.line && action.line > 0 ? action.line : undefined,
                            },
                            null,
                          )
                          selectTab('manuscript', { pushHistory: true })
                          return
                        }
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
                    {(project.goal || project.deliverables || (project.templateId === 'automatic_review' && project.reviewOptions)) && (
                      <dl className="project-properties">
                        {project.goal && <div><dt>{t(locale, 'details.goal')}</dt><dd className="turn-content" dir="auto">{project.goal}</dd></div>}
                        {project.deliverables && <div><dt>{t(locale, 'details.deliverables')}</dt><dd className="turn-content" dir="auto">{project.deliverables}</dd></div>}
                        {project.templateId === 'automatic_review' && project.reviewOptions && (
                          <>
                            <div>
                              <dt>{t(locale, 'details.maxReviewRounds')}</dt>
                              <dd>{locale === 'en' ? `${project.reviewOptions.maxRounds} rounds` : `${project.reviewOptions.maxRounds} 轮`}</dd>
                            </div>
                            <div>
                              <dt>{t(locale, 'details.targetScore')}</dt>
                              <dd>{locale === 'en' ? `${project.reviewOptions.targetScore} / 10` : `${project.reviewOptions.targetScore} / 10 分`}</dd>
                            </div>
                          </>
                        )}
                      </dl>
                    )}
                    {project.templateId === 'automatic_review' && project.reviewOptions?.reviewPrompt && (
                      <details className="workflow-artifact-history">
                        <summary>
                          {locale === 'en'
                            ? `${t(locale, 'picker.reviewPromptLabel')} (${project.reviewOptions.maxRounds} rounds · target ${project.reviewOptions.targetScore} / 10)`
                            : `${t(locale, 'picker.reviewPromptLabel')}（${project.reviewOptions.maxRounds} 轮 · 目标 ${project.reviewOptions.targetScore} / 10 分）`}
                        </summary>
                        <div className="workflow-run-history-content">
                          <p className="turn-content workspace-note review-prompt-pre" dir="auto">
                            {project.reviewOptions.reviewPrompt}
                          </p>
                        </div>
                      </details>
                    )}
                    {!hasWorkflow && (
                      <Suspense fallback={null}>
                        <ExecutorProjectPanel projectId={project.projectId} onOpenResearchContext={nav.openResearchContext} />
                      </Suspense>
                    )}
                    <ProjectTaskQueue projectId={project.projectId} active={effectiveTab === 'overview'} eventTick={taskEventTick} onStopped={nav.bumpWorkflowRefresh} />
                    <ProjectEventsPanel projectId={project.projectId} />
                  </div>
                )}

                {/* 1B. Automated Workflow */}
                {hasWorkflow && shouldMountTab('workflow') && (
                  <div className="project-tab-panel" role="tabpanel" hidden={effectiveTab !== 'workflow'}>
                    <Suspense fallback={<LoadingState message={t(locale, 'details.loading')} />}>
                      <ExecutorProjectPanel projectId={project.projectId} onOpenResearchContext={nav.openResearchContext} />
                      <WorkflowPanel
                        projectId={project.projectId}
                        templateId={templateId}
                        refreshVersion={workflowEventTick}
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

                {/* 2. Manuscript IDE Studio */}
                {shouldMountTab('manuscript') && (
                  <div className="project-tab-panel project-tab-panel-ide" role="tabpanel" hidden={effectiveTab !== 'manuscript'}>
                    <Suspense fallback={<LoadingState message={t(locale, 'details.loading')} />}>
                      <WorkspacePanel
                        projectId={project.projectId}
                        publishedPaths={publishedPaths}
                        onFileDeleted={(deletedPath) => setPublishedPaths((paths) => paths.filter((item) => item !== deletedPath))}
                        manuscriptIntake={project.templateId === 'automatic_review' || launch?.intent === 'manuscript'}
                        isEngineering={project.templateId === 'engineering_project'}
                        onOpenEngineeringPreview={project.templateId === 'engineering_project'
                          ? () => {
                              setDiagramsSubTab('preview')
                              selectTab('diagrams', { pushHistory: true })
                            }
                          : undefined}
                        manuscriptSelections={manuscriptSelections}
                        onManuscriptSelection={addManuscriptSelection}
                        pdfReferences={references.filter(isPDFEvidenceReference)}
                        bundleSelection={bundleSelection}
                        externalEvidenceRevision={evidenceEventTick}
                        focusSourceLinkId={focusSourceLinkId}
                        reviewTarget={workspaceReviewTarget}
                        onRequestComparisonRerun={nav.requestComparisonRerun}
                        onOpenResearchContext={nav.openResearchContext}
                      />
                    </Suspense>
                  </div>
                )}

                {/* 3. Literature & Sources Studio (enabled for ALL 21 templates!) */}
                {shouldMountTab('materials') && (
                  <div className="project-tab-panel" role="tabpanel" hidden={effectiveTab !== 'materials'}>
                    <div className="module-subnav-bar">
                      <div className="module-subnav-pills" role="tablist" aria-label={t(locale, 'tab.materials')}>
                        <button
                          type="button"
                          role="tab"
                          className="module-subnav-pill"
                          aria-selected={materialsSubTab === 'sources'}
                          onClick={() => setMaterialsSubTab('sources')}
                        >
                          <span>{t(locale, 'materials.subSources')}</span>
                          {references.length > 0 && <span className="topbar-tab-badge">{references.length}</span>}
                        </button>
                        <button
                          type="button"
                          role="tab"
                          className="module-subnav-pill"
                          aria-selected={materialsSubTab === 'literature'}
                          onClick={() => setMaterialsSubTab('literature')}
                        >
                          <span>{t(locale, 'materials.subLiterature')}</span>
                        </button>
                      </div>
                    </div>
                    <Suspense fallback={<LoadingState message={t(locale, 'details.loading')} />}>
                      <div hidden={materialsSubTab !== 'sources'}>
                        <MaterialPanel
                          key={project.projectId}
                          projectId={project.projectId}
                          onReference={toggleReference}
                          onPdfQuote={addPdfQuote}
                          onPdfMethodScope={extractPdfMethodScope}
                          onWordQuote={addWordQuote}
                          onExtractDoisToLiterature={handleExtractedDoisFromPdf}
                          references={references}
                          allowSoftwareFolder={project.templateId === 'software_registration'}
                          bundleSelection={bundleSelection}
                        />
                      </div>
                      <div hidden={materialsSubTab !== 'literature'}>
                        <LiteraturePanel
                          projectId={project.projectId}
                          incomingDois={pendingExtractedDois}
                        />
                      </div>
                    </Suspense>
                  </div>
                )}

                {/* 4. Lab, Compute & Statistical Suite (clean segmented sub-views, no 4-panel vertical dump) */}
                {shouldMountTab('compute') && (
                  <div className="project-tab-panel" role="tabpanel" hidden={effectiveTab !== 'compute'}>
                    <div className="module-subnav-bar">
                      <div className="module-subnav-pills" role="tablist" aria-label={t(locale, 'tab.compute')}>
                        <button
                          type="button"
                          role="tab"
                          className="module-subnav-pill"
                          aria-selected={computeSubTab === 'tasks'}
                          onClick={() => setComputeSubTab('tasks')}
                        >
                          <span>{t(locale, 'compute.subTasks')}</span>
                        </button>
                        <button
                          type="button"
                          role="tab"
                          className="module-subnav-pill"
                          aria-selected={computeSubTab === 'scripts'}
                          onClick={() => setComputeSubTab('scripts')}
                        >
                          <span>{t(locale, 'compute.subScripts')}</span>
                        </button>
                        <button
                          type="button"
                          role="tab"
                          className="module-subnav-pill"
                          aria-selected={computeSubTab === 'survey'}
                          onClick={() => setComputeSubTab('survey')}
                        >
                          <span>{t(locale, 'compute.subSurvey')}</span>
                        </button>
                        {(project.templateId === 'interactive_survey' || project.templateId === 'market_research') && (
                          <button
                            type="button"
                            role="tab"
                            className="module-subnav-pill"
                            aria-selected={computeSubTab === 'questionnaire'}
                            onClick={() => setComputeSubTab('questionnaire')}
                          >
                            <span>{t(locale, 'compute.subQuestionnaire')}</span>
                          </button>
                        )}
                      </div>
                    </div>
                    <Suspense fallback={<LoadingState message={t(locale, 'details.loading')} />}>
                      <div hidden={computeSubTab !== 'tasks'}>
                        <TaskPanel
                          projectId={project.projectId}
                          taskLink={taskLink}
                          sync={taskSync}
                          onReportSaved={addWorkspacePath}
                          onLinkResultToManuscript={(taskId) => nav.openResearchContext({ kind: 'result', taskId })}
                          defaultProposalKind={launch?.intent === 'comparison' ? 'experiment-comparison' : undefined}
                          prefillProposal={taskProposalPrefill}
                          comparisonReviewTarget={comparisonReviewTarget}
                          onDismissComparisonTarget={nav.dismissComparisonTarget}
                          onReturnToEvidenceReview={nav.returnToEvidenceReview}
                        />
                      </div>
                      <div hidden={computeSubTab !== 'scripts'}>
                        <RestrictedScriptPanel
                          projectId={project.projectId}
                          linkedRunId={scriptRunLink?.scriptRunId}
                          onArtifactPublished={addWorkspacePath}
                        />
                      </div>
                      <div hidden={computeSubTab !== 'survey'}>
                        <SurveyPanel projectId={project.projectId} />
                      </div>
                      {(project.templateId === 'interactive_survey' || project.templateId === 'market_research') && (
                        <div hidden={computeSubTab !== 'questionnaire'}>
                          <QuestionnairePanel projectId={project.projectId} archived={project.status === 'ARCHIVED'} />
                        </div>
                      )}
                    </Suspense>
                  </div>
                )}

                {/* 5. Figures, Artifacts & Delivery */}
                {shouldMountTab('diagrams') && (
                  <div className="project-tab-panel" role="tabpanel" hidden={effectiveTab !== 'diagrams'}>
                    <div className="module-subnav-bar">
                      <div className="module-subnav-pills" role="tablist" aria-label={t(locale, 'tab.diagrams')}>
                        <button
                          type="button"
                          role="tab"
                          className="module-subnav-pill"
                          aria-selected={diagramsSubTab === 'canvas'}
                          onClick={() => setDiagramsSubTab('canvas')}
                        >
                          <span>{t(locale, 'diagrams.subCanvas')}</span>
                        </button>
                        <button
                          type="button"
                          role="tab"
                          className="module-subnav-pill"
                          aria-selected={diagramsSubTab === 'artifacts'}
                          onClick={() => setDiagramsSubTab('artifacts')}
                        >
                          <span>{t(locale, 'diagrams.subArtifacts')}</span>
                          {bundleItems.length > 0 && <span className="topbar-tab-badge">{bundleItems.length}</span>}
                        </button>
                        {project.templateId === 'engineering_project' && (
                          <button
                            type="button"
                            role="tab"
                            className="module-subnav-pill"
                            aria-selected={diagramsSubTab === 'preview'}
                            onClick={() => setDiagramsSubTab('preview')}
                          >
                            <span>{t(locale, 'diagrams.subPreview')}</span>
                          </button>
                        )}
                      </div>
                    </div>
                    <Suspense fallback={<LoadingState message={t(locale, 'details.loading')} />}>
                      <div hidden={diagramsSubTab !== 'canvas'}>
                        <DiagramPanel projectId={project.projectId} />
                      </div>
                      <div hidden={diagramsSubTab !== 'artifacts'}>
                        <ProjectArtifacts
                          projectId={project.projectId}
                          bundleSelection={bundleSelection}
                          onOpenBundle={() => selectTab('manuscript', { pushHistory: true, hash: '#workspace-bundle' })}
                          onOpenAdvisorBundle={() => selectTab('manuscript', { pushHistory: true, hash: '#advisor-bundle-preset' })}
                        />
                      </div>
                      {project.templateId === 'engineering_project' && (
                        <div hidden={diagramsSubTab !== 'preview'}>
                          <EngineeringPreview
                            key={`${project.projectId}:${project.status}`}
                            projectId={project.projectId}
                            archived={project.status === 'ARCHIVED'}
                          />
                        </div>
                      )}
                    </Suspense>
                  </div>
                )}

                {/* 6. Project Administration & Settings */}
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

            {/* Persistent Right-Hand Docked AI Copilot Split Pane (never teleports!) */}
            {copilotOpen && <div className="copilot-backdrop" onClick={onToggleCopilot} aria-hidden="true" />}
            {(copilotEverOpened || copilotOpen) && (
              <aside className="copilot-pane" hidden={!copilotOpen} aria-label={t(locale, 'shell.copilotTitle')}>
                <header className="copilot-pane-header">
                  <span className="copilot-pane-title">
                    <SparkleIcon size={15} />
                    <span>{t(locale, 'shell.copilotTitle')}</span>
                  </span>
                  <div className="copilot-pane-actions">
                    <button
                      type="button"
                      className="icon-btn copilot-width-btn"
                      aria-pressed={copilotWide}
                      aria-label={t(locale, copilotWide ? 'copilot.collapseWidth' : 'copilot.expandWidth')}
                      title={t(locale, copilotWide ? 'copilot.collapseWidth' : 'copilot.expandWidth')}
                      onClick={toggleCopilotWidth}
                    >
                      <span className="copilot-width-glyph" aria-hidden="true">{copilotWide ? '⇥⇤' : '⇤⇥'}</span>
                    </button>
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
                  </div>
                </header>
                <div className="copilot-pane-body">
                  <Suspense fallback={<LoadingState message={t(locale, 'details.loading')} />}>
                    <Conversation
                      projectId={project.projectId}
                      defaultTurnMode={project.defaultTurnMode}
                      autoFocus={launch?.startMode === 'collaborate'}
                      references={references}
                      onClearReferences={clearReferences}
                      manuscriptSelections={manuscriptSelections}
                      onClearManuscriptSelections={clearManuscriptSelections}
                      onWorkflowConfirmed={nav.bumpWorkflowRefresh}
                      taskSync={taskSync}
                      readinessRevision={readinessRevision}
                      onConfigureModel={onConfigureModel}
                      prefillDraft={conversationPrefill}
                    />
                  </Suspense>
                </div>
              </aside>
            )}
          </div>
        )
      })()}
    </ProjectNavigationContext.Provider>
  )
}
