import { lazy, Suspense, useEffect, useEffectEvent, useRef, useState } from 'react'
import type { MouseEvent } from 'react'
import type { ExecutorRole } from './executorApi'
import { CreateProjectForm } from './CreateProjectForm'
import type { CreateProjectLaunchOptions } from './CreateProjectForm'
import {
  ArchiveIcon, BrandMarkIcon, CheckShieldIcon, ChevronRightIcon, CopilotPaneIcon,
  CpuIcon, PlusIcon, ServerIcon, SidebarToggleIcon,
} from './Icons'
import { readReviewLink } from './notificationApi'
import type { ReviewLink } from './notificationApi'
import { Notifications } from './Notifications'
import type { ProjectDomainTab } from './ProjectDetails'
import { ProjectList, useProjectList } from './ProjectList'
import { ResearchStart } from './ResearchStart'
import type { ResearchPresetSelection } from './ResearchStart'
import { MeteorEffect } from './MeteorEffect'
import { listProjectTemplates } from './projectTemplates'
import type { ProjectTemplate } from './projectTemplates'
import { errorMessage } from './projects'
import type { Project } from './projects'
import type { TaskLink } from './tasks'
import type { WorkflowRunLink } from './WorkflowRunHistory'
import { WorkbenchAssistant } from './WorkbenchAssistant'
import type { AssistantQuickTarget } from './WorkbenchAssistant'
import { narrowSidebarQuery, useWorkbenchPreferences, WorkbenchPreferences } from './WorkbenchPreferences'
import { LocaleProvider, t } from './i18n'

const ProjectDetails = lazy(() => import('./ProjectDetails').then((m) => ({ default: m.ProjectDetails })))
const ModelConnection = lazy(() => import('./ModelConnection').then((m) => ({ default: m.ModelConnection })))
const ComputeNode = lazy(() => import('./ComputeNode').then((m) => ({ default: m.ComputeNode })))
const WorkspaceBackup = lazy(() => import('./WorkspaceBackup').then((m) => ({ default: m.WorkspaceBackup })))
const WorkspaceComponents = lazy(() => import('./WorkspaceComponents').then((m) => ({ default: m.WorkspaceComponents })))
const ProjectDraftPanel = lazy(() => import('./ProjectDraftPanel').then((m) => ({ default: m.ProjectDraftPanel })))
const ProjectArchiveImport = lazy(() => import('./ProjectArchiveImport').then((m) => ({ default: m.ProjectArchiveImport })))

type Catalog = { kind: 'loading' } | { kind: 'ready'; items: ProjectTemplate[] } | { kind: 'error'; message: string }
type SystemSection = 'model' | 'compute' | 'backup' | 'components'
type CreateModeTab = 'form' | 'draft' | 'import'

export type ProjectTarget =
  | (TaskLink & { workflowRunId?: never; reviewId?: never; scriptRunId?: never })
  | (WorkflowRunLink & { taskId?: never; reviewId?: never; scriptRunId?: never })
  | (ReviewLink & { taskId?: never; workflowRunId?: never; scriptRunId?: never })
  | { scriptRunId: string; taskId?: never; workflowRunId?: never; reviewId?: never }

type Selection = { projectId: string | null; target?: ProjectTarget }

function selectedFromUrl(): Selection {
  const params = new URLSearchParams(window.location.search)
  const projectId = params.get('project')
  const workflowRunId = params.get('workflowRun')
  const taskId = params.get('task')
  const scriptRunId = params.get('scriptRun')
  if (projectId && workflowRunId) return { projectId, target: { workflowRunId } }
  if (projectId && taskId) return { projectId, target: { taskId } }
  if (projectId && scriptRunId) return { projectId, target: { scriptRunId } }
  const target = readReviewLink(params.get('review'), params.get('reviewVersion'), params.get('reviewKind'))
  if (projectId && target) return { projectId, target }
  return { projectId }
}

function sameSelection(a: Selection, b: Selection) {
  const aReview = a.target?.reviewId ? a.target : undefined
  const bReview = b.target?.reviewId ? b.target : undefined
  return a.projectId === b.projectId && a.target?.taskId === b.target?.taskId
    && a.target?.workflowRunId === b.target?.workflowRunId
    && a.target?.scriptRunId === b.target?.scriptRunId
    && aReview?.reviewId === bReview?.reviewId && aReview?.reviewVersionId === bReview?.reviewVersionId
    && aReview?.reviewKind === bReview?.reviewKind
}

function projectUrl(projectId: string | null, target?: ProjectTarget) {
  const url = new URL(window.location.href)
  const previousProject = url.searchParams.get('project')
  if (projectId === null) url.searchParams.delete('project')
  else url.searchParams.set('project', projectId)
  if (projectId === null || projectId !== previousProject || target) {
    url.searchParams.delete('tab')
    url.searchParams.delete('scriptRun')
  }
  if (projectId !== null && target?.taskId) {
    url.searchParams.set('tab', 'compute')
    url.searchParams.set('task', target.taskId)
  } else {
    url.searchParams.delete('task')
  }
  if (projectId !== null && target?.workflowRunId) {
    url.searchParams.set('tab', 'workflow')
    url.searchParams.set('workflowRun', target.workflowRunId)
  } else {
    url.searchParams.delete('workflowRun')
  }
  if (projectId !== null && target?.scriptRunId) {
    url.searchParams.set('scriptRun', target.scriptRunId)
    url.searchParams.set('tab', 'compute')
  }
  if (projectId !== null && target?.reviewId) {
    url.searchParams.set('review', target.reviewId)
    url.searchParams.set('reviewVersion', target.reviewVersionId)
    url.searchParams.set('reviewKind', target.reviewKind)
  } else {
    url.searchParams.delete('review')
    url.searchParams.delete('reviewVersion')
    url.searchParams.delete('reviewKind')
  }
  url.hash = ''
  return url.href
}

const copilotKey = 'research-agent.appearance.copilot'
function readCopilotDefault(): boolean {
  try {
    const saved = localStorage.getItem(copilotKey)
    if (saved === 'open') return true
    if (saved === 'closed') return false
  } catch {
    // Fallback to responsive default.
  }
  return typeof window !== 'undefined' && window.innerWidth >= 1360
}

const QuestionnaireRespond = lazy(() => import('./QuestionnaireRespond'))

export function App() {
  const preferences = useWorkbenchPreferences()
  const publicId = new URLSearchParams(window.location.search).get('questionnaire')
  if (publicId === null) {
    return (
      <LocaleProvider value={preferences.language}>
        <Workbench preferences={preferences} />
      </LocaleProvider>
    )
  }

  return (
    <LocaleProvider value={preferences.language}>
      <Suspense fallback={<main className="workbench"><p role="status">{preferences.language === 'en' ? 'Loading questionnaire…' : '正在读取问卷…'}</p></main>}>
        <QuestionnaireRespond key={publicId} publicId={publicId} />
      </Suspense>
    </LocaleProvider>
  )
}

function Workbench({ preferences }: { preferences: ReturnType<typeof useWorkbenchPreferences> }) {
  const [selection, setSelection] = useState(selectedFromUrl)
  const { projectId: selectedId, target } = selection
  const [projectLaunch, setProjectLaunch] = useState<(CreateProjectLaunchOptions & { projectId: string }) | undefined>()
  const [catalog, setCatalog] = useState<Catalog>({ kind: 'loading' })
  const [systemSection, setSystemSection] = useState<SystemSection | null>(null)
  const [systemMounted, setSystemMounted] = useState(false)
  const [mountedCreateTabs, setMountedCreateTabs] = useState<ReadonlySet<CreateModeTab>>(() => new Set(['form']))
  const [modelSetupContext, setModelSetupContext] = useState<{
    role: ExecutorRole
    projectId: string | null
    projectTitle?: string
  } | null>(null)
  const [readinessRevision, setReadinessRevision] = useState(0)
  const [createTab, setCreateTab] = useState<CreateModeTab>('form')
  const [presetSelection, setPresetSelection] = useState<ResearchPresetSelection>()
  const [copilotOpen, setCopilotOpen] = useState<boolean>(readCopilotDefault)
  const [requestedTab, setRequestedTab] = useState<{ projectId: string; tab: ProjectDomainTab; seq: number } | undefined>()
  const list = useProjectList()
  const heading = useRef<HTMLHeadingElement>(null)
  const focusOnNavigate = useRef(false)
  const creating = selectedId === null
  const catalogLoading = catalog.kind === 'loading'
  const templateItems = catalog.kind === 'ready' ? catalog.items : []

  useEffect(() => {
    if (!creating || !catalogLoading) return
    const controller = new AbortController()
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(10_000)])
    void listProjectTemplates(signal).then(({ items }) => {
      if (!controller.signal.aborted) setCatalog({ kind: 'ready', items })
    }).catch((cause: unknown) => {
      if (!controller.signal.aborted) setCatalog({ kind: 'error', message: errorMessage(cause) })
    })
    return () => controller.abort()
  }, [creating, catalogLoading])

  function leaveSystemView() {
    setSystemSection((prev) => {
      if (prev === 'model') setReadinessRevision((rev) => rev + 1)
      return null
    })
  }

  const syncSelection = useEffectEvent(() => {
    const next = selectedFromUrl()
    if (sameSelection(next, selection)) return
    leaveSystemView()
    setRequestedTab(undefined)
    focusOnNavigate.current = true
    setSelection(next)
  })

  useEffect(() => {
    const onPopState = () => syncSelection()
    window.addEventListener('popstate', onPopState)
    return () => window.removeEventListener('popstate', onPopState)
  }, [])

  useEffect(() => {
    if (focusOnNavigate.current) {
      heading.current?.focus()
      focusOnNavigate.current = false
    }
  }, [selection, systemSection])

  function closeSidebarOnNarrow() {
    if (typeof window !== 'undefined' && window.matchMedia(narrowSidebarQuery).matches && !preferences.sidebarHidden) {
      preferences.closeSidebarTransient()
    }
  }

  function navigate(projectId: string | null, nextTarget?: ProjectTarget) {
    leaveSystemView()
    setRequestedTab(undefined)
    closeSidebarOnNarrow()
    const next = { projectId, target: nextTarget }
    if (!sameSelection(next, selectedFromUrl())) window.history.pushState(null, '', projectUrl(projectId, nextTarget))
    else if (!nextTarget) {
      heading.current?.focus()
      return
    }
    focusOnNavigate.current = true
    setSelection(next)
  }

  function clearTarget(replaceUrl = true) {
    if (replaceUrl && typeof window !== 'undefined') {
      const url = new URL(window.location.href)
      url.searchParams.delete('workflowRun')
      url.searchParams.delete('task')
      url.searchParams.delete('scriptRun')
      url.searchParams.delete('review')
      url.searchParams.delete('reviewVersion')
      url.searchParams.delete('reviewKind')
      if (url.href !== window.location.href) {
        window.history.replaceState(null, '', url.href)
      }
    }
    setSelection((current) => current.target ? { projectId: current.projectId } : current)
  }

  function followProjectLink(event: MouseEvent<HTMLAnchorElement>, projectId: string | null, nextTarget?: ProjectTarget) {
    if (event.defaultPrevented || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return
    event.preventDefault()
    navigate(projectId, nextTarget)
  }

  function handleCreated(project: Project, options?: CreateProjectLaunchOptions) {
    list.refresh()
    setProjectLaunch(options ? { projectId: project.projectId, ...options } : undefined)
    if (options?.startMode === 'collaborate') setCopilotOpen(true)
    if (selectedFromUrl().projectId === null) navigate(project.projectId)
  }

  function toggleCopilot() {
    setCopilotOpen((current) => {
      const next = !current
      try { localStorage.setItem(copilotKey, next ? 'open' : 'closed') } catch { /* ignore */ }
      return next
    })
  }

  function selectCreateTab(tab: CreateModeTab) {
    setCreateTab(tab)
    setMountedCreateTabs((prev) => {
      if (prev.has(tab)) return prev
      const next = new Set(prev)
      next.add(tab)
      return next
    })
  }

  function openSystem(section: SystemSection, options?: { forceOpen?: boolean; preserveModelContext?: boolean }) {
    const opening = options?.forceOpen ? true : systemSection !== section
    if (opening) setSystemMounted(true)
    if (!opening && systemSection === 'model') {
      setReadinessRevision((rev) => rev + 1)
    }
    if (opening && section === 'model' && !options?.preserveModelContext) {
      setModelSetupContext(null)
    }
    setSystemSection(opening ? section : null)
    closeSidebarOnNarrow()
    if (!opening) return
    const selector = section === 'model' ? '.model-connection'
      : section === 'compute' ? '.compute-node'
        : section === 'backup' ? '.workspace-backup' : '.workspace-components'
    let attempts = 8
    const focusSection = () => {
      const el = document.querySelector<HTMLDetailsElement>(selector)
      if (el) {
        el.open = true
        el.scrollIntoView({ behavior: 'smooth', block: 'start' })
      } else if (attempts-- > 0) {
        window.setTimeout(focusSection, 40)
      }
    }
    window.setTimeout(focusSection, 40)
  }

  function handleConfigureModel(role: ExecutorRole) {
    const proj = selectedId ? list.items.find((p) => p.projectId === selectedId) : undefined
    setModelSetupContext({
      role,
      projectId: selectedId,
      projectTitle: proj?.displayName || proj?.title,
    })
    openSystem('model', { forceOpen: true, preserveModelContext: true })
  }

  function handleQuickNavigate(quick: AssistantQuickTarget) {
    if (quick === 'components') {
      openSystem('components', { forceOpen: true })
      return
    }
    leaveSystemView()
    if (selectedId === null) return
    setRequestedTab((prev) => ({ projectId: selectedId, tab: quick, seq: (prev?.seq ?? 0) + 1 }))
  }

  const locale = preferences.language
  const currentProject = selectedId ? list.items.find((p) => p.projectId === selectedId) : undefined
  const activeHeading = systemSection !== null
    ? t(locale, 'shell.systemTitle')
    : selectedId === null
      ? t(locale, 'app.newProject')
      : (currentProject?.displayName || currentProject?.title || t(locale, 'app.projectDetails'))

  return (
      <div className="app-shell" data-sidebar-hidden={preferences.sidebarHidden}>
        {/* Left Collapsible Navigation & Project Sidebar */}
        <aside className="app-sidebar" hidden={preferences.sidebarHidden} aria-label={t(locale, 'projects.title')}>
          <div className="sidebar-brand">
            <a className="brand-link" href={projectUrl(null)} onClick={(e) => followProjectLink(e, null)}>
              <span className="brand-mark"><BrandMarkIcon size={18} /></span>
              <span>{t(locale, 'app.title')}</span>
            </a>
            <button
              className="icon-btn"
              type="button"
              aria-label={t(locale, 'prefs.hideProjects')}
              title={t(locale, 'prefs.hideProjects')}
              onClick={preferences.toggleSidebar}
            >
              <SidebarToggleIcon size={16} />
            </button>
          </div>

          <div className="sidebar-create-wrap">
            <a
              className="button primary sidebar-create-btn"
              href={projectUrl(null)}
              onClick={(event) => {
                selectCreateTab('form')
                followProjectLink(event, null)
              }}
            >
              <PlusIcon size={15} />
              <span>{t(locale, 'app.newProject')}</span>
            </a>
          </div>

          <div className="sidebar-projects-scroll">
            <ProjectList
              list={list}
              hidden={preferences.sidebarHidden}
              selectedId={systemSection === null ? selectedId : null}
              hrefFor={projectUrl}
              onOpen={followProjectLink}
            />
          </div>

          <nav className="sidebar-footer" aria-label={t(locale, 'shell.system')}>
            <span className="sidebar-section-label">{t(locale, 'shell.system')}</span>
            <button type="button" className="sidebar-nav-btn" data-active={systemSection === 'model'}
              onClick={() => openSystem('model')}>
              <CpuIcon size={15} />
              <span>{t(locale, 'section.modelConnection')}</span>
            </button>
            <button type="button" className="sidebar-nav-btn" data-active={systemSection === 'compute'}
              onClick={() => openSystem('compute')}>
              <ServerIcon size={15} />
              <span>{t(locale, 'section.computeNode')}</span>
            </button>
            <button type="button" className="sidebar-nav-btn" data-active={systemSection === 'backup'}
              onClick={() => openSystem('backup')}>
              <ArchiveIcon size={15} />
              <span>{t(locale, 'section.workspaceBackup')}</span>
            </button>
            <button type="button" className="sidebar-nav-btn" data-active={systemSection === 'components'}
              onClick={() => openSystem('components')}>
              <CheckShieldIcon size={15} />
              <span>{t(locale, 'section.workspaceComponents')}</span>
            </button>
          </nav>
        </aside>
        {!preferences.sidebarHidden && (
          <div
            className="sidebar-backdrop"
            onClick={preferences.toggleSidebar}
            aria-hidden="true"
          />
        )}

        {/* Main Right Column: Topbar + Stage */}
        <div className="app-main-col">
          <header className="app-topbar">
            <MeteorEffect enabled={preferences.meteors} />
            <div className="topbar-left">
              <button
                className="icon-btn"
                type="button"
                aria-expanded={!preferences.sidebarHidden}
                aria-controls="project-index"
                aria-label={t(locale, preferences.sidebarHidden ? 'prefs.showProjects' : 'prefs.hideProjects')}
                title={t(locale, preferences.sidebarHidden ? 'prefs.showProjects' : 'prefs.hideProjects')}
                onClick={preferences.toggleSidebar}
              >
                <SidebarToggleIcon size={16} />
              </button>
              <nav className="topbar-breadcrumb" aria-label="Breadcrumb">
                <a className="topbar-crumb-root" href={projectUrl(null)} onClick={(e) => followProjectLink(e, null)}>
                  {t(locale, 'app.title')}
                </a>
                <ChevronRightIcon size={14} className="topbar-crumb-sep" />
                <h1 id="workspace-title" ref={heading} tabIndex={-1} className="topbar-title" dir="auto">
                  {activeHeading}
                </h1>
              </nav>
            </div>

            <div className="topbar-right">
              {selectedId !== null && systemSection === null && (
                <button
                  className="ghost-btn"
                  type="button"
                  aria-pressed={copilotOpen}
                  onClick={toggleCopilot}
                  title={t(locale, copilotOpen ? 'shell.copilotClose' : 'shell.copilotOpen')}
                >
                  <CopilotPaneIcon size={15} />
                  <span>{t(locale, 'shell.copilotTitle')}</span>
                </button>
              )}
              <WorkbenchPreferences
                theme={preferences.theme}
                chooseTheme={preferences.chooseTheme}
                language={preferences.language}
                chooseLanguage={preferences.chooseLanguage}
                meteors={preferences.meteors}
                toggleMeteors={preferences.toggleMeteors}
              />
              <Notifications hrefFor={projectUrl} onOpen={followProjectLink} onNavigate={navigate} language={locale} />
            </div>
          </header>

          <main className="app-stage">
            {/* System Settings View (keeps all 4 system panels mounted or cleanly revealed) */}
            <section className="system-canvas" hidden={systemSection === null} aria-label={t(locale, 'shell.systemTitle')}>
              <header className="system-header">
                <div className="system-header-copy">
                  <h2>{t(locale, 'shell.systemTitle')}</h2>
                  <p className="home-subtitle">{t(locale, 'shell.systemSubtitle')}</p>
                </div>
                <button type="button" className="button outline" onClick={leaveSystemView}>
                  {t(locale, 'shell.backToWorkspace')}
                </button>
              </header>
              <div className="system-sections">
                {(systemMounted || systemSection !== null) && (
                  <Suspense fallback={<p className="workspace-note" role="status">{t(locale, 'details.loading')}</p>}>
                    <ModelConnection
                      targetRole={modelSetupContext?.role}
                      targetProjectId={modelSetupContext?.projectId ?? selectedId}
                      targetProjectTitle={modelSetupContext?.projectTitle ?? (currentProject?.displayName || currentProject?.title)}
                      forceOpen={systemSection === 'model' && modelSetupContext !== null}
                      onResumeCaller={leaveSystemView}
                    />
                    <ComputeNode />
                    <WorkspaceBackup />
                    <WorkspaceComponents />
                  </Suspense>
                )}
              </div>
            </section>

            {/* Home / New Project Creation View */}
            <section className="home-canvas" hidden={!creating || systemSection !== null} aria-labelledby="home-create-heading">
              <header className="home-header">
                <h2 id="home-create-heading">{t(locale, 'app.newProject')}</h2>
                <p className="home-subtitle">{t(locale, 'shell.createSubtitle')}</p>
              </header>

              <ResearchStart
                recentProjects={list.items}
                activeIntent={presetSelection?.intent}
                onSelectPreset={(preset) => {
                  selectCreateTab('form')
                  setPresetSelection(preset)
                }}
                onOpenProject={(pid) => navigate(pid)}
                onExampleCreated={(project) => handleCreated(project, { startMode: 'save_only', intent: 'example' })}
              />

              <div className="segmented-tabs" role="tablist" aria-label={t(locale, 'app.newProject')}>
                <button type="button" role="tab" className="segmented-tab"
                  aria-selected={createTab === 'form'} onClick={() => selectCreateTab('form')}>
                  {t(locale, 'shell.createTabForm')}
                </button>
                <button type="button" role="tab" className="segmented-tab"
                  aria-selected={createTab === 'draft'} onClick={() => selectCreateTab('draft')}>
                  {t(locale, 'shell.createTabDraft')}
                </button>
                <button type="button" role="tab" className="segmented-tab"
                  aria-selected={createTab === 'import'} onClick={() => selectCreateTab('import')}>
                  {t(locale, 'shell.createTabImport')}
                </button>
              </div>

              {catalog.kind === 'loading' && (
                <p className="workspace-note" role="status">{t(locale, 'app.loadingCatalog')}</p>
              )}
              {catalog.kind === 'error' && (
                <div className="request-error">
                  <p role="alert">{t(locale, 'app.catalogErrorPrefix')}{catalog.message}</p>
                  <button className="button outline" type="button" onClick={() => setCatalog({ kind: 'loading' })}>
                    {t(locale, 'app.retryCatalog')}
                  </button>
                </div>
              )}

              <div className="surface-card" hidden={createTab !== 'form'}>
                <CreateProjectForm
                  templateItems={templateItems}
                  onCreated={(project, opts) => {
                    setPresetSelection(undefined)
                    handleCreated(project, opts)
                  }}
                  readinessRevision={readinessRevision}
                  onConfigureModel={handleConfigureModel}
                  presetSelection={presetSelection}
                />
              </div>
              {mountedCreateTabs.has('draft') && (
                <div className="surface-card" hidden={createTab !== 'draft'}>
                  <Suspense fallback={<p className="workspace-note" role="status">{t(locale, 'details.loading')}</p>}>
                    <ProjectDraftPanel templateItems={templateItems} onCreated={handleCreated} />
                  </Suspense>
                </div>
              )}
              {mountedCreateTabs.has('import') && (
                <div className="surface-card" hidden={createTab !== 'import'}>
                  <Suspense fallback={<p className="workspace-note" role="status">{t(locale, 'details.loading')}</p>}>
                    <ProjectArchiveImport onImported={handleCreated} />
                  </Suspense>
                </div>
              )}
            </section>

            {/* Selected Project Workspace (kept mounted when hidden to preserve tabs & unsaved drafts) */}
            {selectedId !== null && (
              <div className="project-stage-host" hidden={systemSection !== null}>
                <Suspense fallback={<div className="project-tab-body"><p className="workspace-note" role="status">{t(locale, 'details.loading')}</p></div>}>
                  <ProjectDetails
                    key={selectedId}
                    projectId={selectedId}
                    launch={projectLaunch?.projectId === selectedId ? projectLaunch : undefined}
                    taskLink={target?.taskId ? target : undefined}
                    workflowRunLink={target?.workflowRunId ? target : undefined}
                    reviewLink={target?.reviewId ? target : undefined}
                    scriptRunLink={target?.scriptRunId ? target : undefined}
                    onClearTarget={clearTarget}
                    copilotOpen={copilotOpen}
                    onToggleCopilot={toggleCopilot}
                    requestedTab={requestedTab}
                    readinessRevision={readinessRevision}
                    onConfigureModel={handleConfigureModel}
                    onUpdated={list.refresh}
                    onDeleted={() => {
                      list.refresh()
                      navigate(null)
                    }}
                  />
                </Suspense>
              </div>
            )}
          </main>
        </div>

        {selectedId === null && systemSection !== null && (
          <WorkbenchAssistant projectId={null} language={locale} onQuickNavigate={handleQuickNavigate} />
        )}
      </div>
  )
}
