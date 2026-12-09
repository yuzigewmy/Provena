import { useEffect, useId, useState } from 'react'
import { formatLocaleDate, useLocale, workflowStepTitle } from './i18n'
import { errorMessage } from './projects'
import { WorkflowPatentFigureLinks } from './WorkflowPatentFigureLinks'
import { WorkflowSoftwarePdfDownload } from './WorkflowSoftwarePdfDownload'
import { isSoftwarePdfStep, listWorkflowArtifacts, workflowArtifactPath } from './workflow'
import type { WorkflowArtifactPage } from './workflow'
import { WorkspaceArtifactBundleAdd } from './WorkspaceBundle'
import type { BundleSelection } from './WorkspaceBundle'

type ArtifactSource = {
  projectId: string
  runId: string
  stepKey: string
  stepTitle: string
  bundleSelection: BundleSelection
  softwarePdfEnabled?: boolean
  patentFigures?: boolean
  patentWordConfigured?: boolean
}

export function WorkflowArtifactHistory({ artifactId, count, ...source }: ArtifactSource & { artifactId?: string; count?: number }) {
  const locale = useLocale()
  const en = locale === 'en'
  const [open, setOpen] = useState(false)
  return <details className="workflow-artifact-history" onToggle={(event) => setOpen(event.currentTarget.open)}>
    <summary>{en ? `Artifact History${count !== undefined ? ` (${count})` : ''}` : `成果历史${count !== undefined ? `（${count}）` : ''}`}</summary>
    {open && <ArtifactList key={`${source.runId}:${artifactId ?? ''}:${count ?? ''}`} {...source} />}
  </details>
}

function ArtifactList({ projectId, runId, stepKey, stepTitle, bundleSelection, softwarePdfEnabled, patentFigures,
  patentWordConfigured }: ArtifactSource) {
  const locale = useLocale()
  const en = locale === 'en'
  const localizedStep = workflowStepTitle(locale, stepTitle)
  const id = useId()
  const [page, setPage] = useState<WorkflowArtifactPage>({ items: [] })
  const [query, setQuery] = useState<{ cursor?: string }>({})
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')

  useEffect(() => {
    const controller = new AbortController()
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(10_000)])
    void listWorkflowArtifacts(projectId, runId, stepKey, signal, query.cursor).then((next) => {
      if (!controller.signal.aborted) setPage((current) => ({
        items: query.cursor ? [...current.items, ...next.items] : next.items,
        nextCursor: next.nextCursor,
      }))
    }).catch((cause: unknown) => {
      if (!controller.signal.aborted) setError(errorMessage(cause))
    }).finally(() => {
      if (!controller.signal.aborted) setLoading(false)
    })
    return () => controller.abort()
  }, [projectId, runId, stepKey, query])

  function load(cursor?: string) {
    setLoading(true)
    setError('')
    setQuery({ cursor })
  }

  return <div className="workflow-artifact-page">
    {page.items.length > 0 && <ul className="workflow-artifact-list" aria-label={en ? `${localizedStep} artifact versions` : `${localizedStep}成果版本`}>
      {page.items.map(({ artifactId, createdAt, current, name, size, source }, index) => {
        const date = formatLocaleDate(locale, createdAt, 'medium')
        const label = current ? (en ? 'Current Artifact' : '当前成果') : (en ? 'Past Artifact' : '历史成果')
        const versionLabelId = `${id}-version-${index}`
        return <li key={artifactId} data-workflow-artifact-id={artifactId}>
          <span className="workflow-note" id={versionLabelId}>{label} · <time dateTime={createdAt}>{date}</time></span>
          <a className="workflow-download" href={workflowArtifactPath(projectId, runId, stepKey, artifactId)}
            aria-label={en ? `Download ${label} version ${localizedStep} ${date}` : `下载${label}版本 ${localizedStep} ${date}`} download>
            {en ? 'Download Version' : '下载此版本'}
          </a>
          <WorkspaceArtifactBundleAdd artifactId={artifactId} name={name} size={size} selection={bundleSelection} />
          {softwarePdfEnabled && isSoftwarePdfStep(stepKey) && (
            <WorkflowSoftwarePdfDownload projectId={projectId} runId={runId} stepKey={stepKey} stepTitle={localizedStep}
              artifactId={artifactId} versionLabel={`${label} ${date}`} />
          )}
          {patentFigures && <WorkflowPatentFigureLinks projectId={projectId} runId={runId} artifactId={artifactId}
            wordEnabled={patentWordConfigured === true} versionLabelId={versionLabelId} />}
          {source && <span className="workflow-note">{en ? 'Workspace source' : '工作区来源'} <bdi>{source.path}</bdi> · {en ? 'Version' : '版本'} <bdi>{source.versionId}</bdi></span>}
        </li>
      })}
    </ul>}
    {loading && <p className="workflow-note" role="status">{en ? 'Loading artifact history…' : '正在加载成果历史…'}</p>}
    {error && <p className="form-error" role="alert">{error}</p>}
    {!loading && !error && !page.items.length && <p className="workflow-note">{en ? 'No downloadable artifacts yet.' : '暂无可下载的成果。'}</p>}
    {!loading && (error || page.nextCursor) && <button className="button outline" type="button"
      onClick={() => load(error ? query.cursor : page.nextCursor)}>
      {error ? (en ? 'Retry Loading Artifacts' : '重试加载成果历史') : (en ? 'Load More Artifacts' : '加载更多成果')}
    </button>}
  </div>
}
