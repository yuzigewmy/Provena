import { useEffect, useId, useState } from 'react'
import { useLocale, workflowStepMessage, workflowStepTitle } from './i18n'
import { errorMessage } from './projects'
import { isWorkflowAcceptanceFile } from './workflow'
import { listFiles, readVersion } from './workspace'
import type { Document, FilePage, FileRecord } from './workspace'
import type { AcceptWorkflowInput } from './workflow'

export type AcceptanceTarget = Omit<AcceptWorkflowInput, 'requestId'>

type AcceptanceProps = {
  projectId: string
  target: Omit<AcceptanceTarget, 'sourceVersionId'>
  stepTitle: string
  disabled: boolean
  pending: boolean
  preferredFile?: FileRecord
  retryVersionId?: string
  submissionError?: { sourceVersionId: string; message: string }
  onConfirm: (target: AcceptanceTarget) => void
}

function requestSignal(controller: AbortController) {
  return AbortSignal.any([controller.signal, AbortSignal.timeout(10_000)])
}

export function WorkflowStageAcceptance(props: AcceptanceProps) {
  const locale = useLocale()
  const en = locale === 'en'
  const localizedStep = workflowStepTitle(locale, props.stepTitle)
  const id = useId()
  const [open, setOpen] = useState(!!props.preferredFile)
  return <section className="workflow-acceptance" aria-label={en ? `Manuscript acceptance: ${localizedStep}` : `稿件验收：${localizedStep}`}>
    <button className="button outline" type="button" aria-expanded={open} aria-controls={id}
      disabled={props.pending} onClick={() => setOpen((previous) => !previous)}>
      {en ? `Accept "${localizedStep}" with Saved Manuscript` : `用已保存稿件验收「${localizedStep}」`}
    </button>
    <div id={id} hidden={!open}>
      {open && <AcceptanceFiles {...props} />}
    </div>
  </section>
}

function AcceptanceFiles({ projectId, target, stepTitle, disabled, pending, preferredFile, retryVersionId, submissionError, onConfirm }: AcceptanceProps) {
  const locale = useLocale()
  const en = locale === 'en'
  const id = useId()
  const [page, setPage] = useState<FilePage>({ items: [] })
  const [query, setQuery] = useState<{ cursor?: string }>({})
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [selectedId, setSelectedId] = useState(preferredFile?.versionId ?? '')
  const files = preferredFile
    ? [preferredFile, ...page.items.filter((file) => file.versionId !== preferredFile.versionId)]
    : page.items
  const selected = files.find((file) => file.versionId === selectedId)

  useEffect(() => {
    const controller = new AbortController()
    void listFiles(projectId, requestSignal(controller), query.cursor, 'markdown').then((next) => {
      if (controller.signal.aborted) return
      setPage((previous) => {
        const items = new Map((query.cursor ? previous.items : []).map((file) => [file.versionId, file]))
        for (const file of next.items) if (isWorkflowAcceptanceFile(file)) items.set(file.versionId, file)
        return { ...next, items: [...items.values()] }
      })
    }).catch((error: unknown) => {
      if (!controller.signal.aborted) setError(errorMessage(error))
    }).finally(() => {
      if (!controller.signal.aborted) setLoading(false)
    })
    return () => controller.abort()
  }, [projectId, query])

  function load(cursor?: string) {
    setError('')
    setLoading(true)
    setQuery({ cursor })
  }

  return <div className="workflow-acceptance-fields">
    <div className="field">
      <label htmlFor={id}>{en ? 'Workspace Manuscript' : '工作区稿件'}</label>
      <select id={id} value={selectedId} disabled={pending || !files.length}
        aria-describedby={`${id}-requirements`} onChange={(event) => setSelectedId(event.currentTarget.value)}>
        <option value="">{en ? 'Select a manuscript' : '请选择稿件'}</option>
        {files.map((file) => <option key={file.versionId} value={file.versionId}>
          {file.path}{file.versionId === preferredFile?.versionId ? (en ? ' (applied revision)' : '（改稿应用版本）') : ''}
        </option>)}
      </select>
      <p className="workflow-note" id={`${id}-requirements`}>
        {en ? 'Supports non-empty Markdown files up to 32 KiB.' : '支持 32 KiB 以内的非空 Markdown 文件。'}
      </p>
    </div>
    {loading && <p className="workflow-note" role="status">{en ? 'Loading workspace files…' : '正在读取工作区文件…'}</p>}
    {error && <p className="form-error" role="alert">{workflowStepMessage(locale, error)}</p>}
    {!loading && !error && !files.length && <p className="workflow-note">{en ? 'No eligible manuscripts available.' : '暂无符合条件的稿件。'}</p>}
    {!loading && (error || page.nextCursor) && <div className="workflow-actions">
      <button className="button outline" type="button" disabled={pending} onClick={() => load(error ? query.cursor : page.nextCursor)}>
        {error ? (en ? 'Retry Loading Manuscripts' : '重试加载稿件') : (en ? 'Load More Manuscripts' : '加载更多稿件')}
      </button>
    </div>}
    {selected && <ManuscriptPreview key={selected.versionId} projectId={projectId} file={selected} stepTitle={stepTitle}
      disabled={disabled} pending={pending} retry={retryVersionId === selected.versionId}
      submissionError={submissionError?.sourceVersionId === selected.versionId ? submissionError.message : undefined}
      onConfirm={(sourceVersionId) => onConfirm({ ...target, sourceVersionId })} />}
  </div>
}

function ManuscriptPreview({ projectId, file, stepTitle, disabled, pending, retry, submissionError, onConfirm }: {
  projectId: string
  file: FileRecord
  stepTitle: string
  disabled: boolean
  pending: boolean
  retry: boolean
  submissionError?: string
  onConfirm: (sourceVersionId: string) => void
}) {
  const locale = useLocale()
  const en = locale === 'en'
  const localizedStep = workflowStepTitle(locale, stepTitle)
  const id = useId()
  const { path, versionId, sha256 } = file
  const [document, setDocument] = useState<Document>()
  const [error, setError] = useState('')
  const [attempt, setAttempt] = useState(0)

  useEffect(() => {
    const controller = new AbortController()
    void readVersion(projectId, versionId, requestSignal(controller)).then((next) => {
      if (controller.signal.aborted) return
      if (next.versionId !== versionId || next.path !== path || next.sha256 !== sha256) {
        setError(en ? 'Could not verify the selected manuscript version. Please reload.' : '未能核对所选稿件版本，请重新读取。')
      } else {
        setDocument(next)
      }
    }).catch((error: unknown) => {
      if (!controller.signal.aborted) setError(errorMessage(error))
    })
    return () => controller.abort()
  }, [attempt, en, path, projectId, sha256, versionId])

  if (error) return <>
    <p className="form-error" role="alert">{workflowStepMessage(locale, error)}</p>
    <div className="workflow-actions">
      <button className="button outline" type="button" onClick={() => {
        setError('')
        setAttempt((value) => value + 1)
      }}>{en ? 'Retry Reading Manuscript' : '重试读取稿件'}</button>
    </div>
  </>
  if (!document) return <p className="workflow-note" role="status">{en ? 'Reading selected manuscript…' : '正在读取所选稿件…'}</p>

  const usable = isWorkflowAcceptanceFile(document) && !!document.content.trim() && !document.content.includes('\0')
  return <>
    <p className="workflow-note">{en ? 'Manuscript' : '稿件'} <bdi>{document.path}</bdi></p>
    <p className="workflow-note">{en ? 'Version' : '版本'} <bdi>{document.versionId}</bdi> · SHA-256 <code title={document.sha256}>{document.sha256.slice(0, 12)}</code></p>
    <pre className="workspace-text" tabIndex={0} dir="auto" aria-label={en ? 'Manuscript content to accept' : '待验收的稿件原文'}>{document.content}</pre>
    {usable ? <>
      <p className="workflow-note" id={id}>
        {en ? `Once confirmed, this version becomes the output of "${localizedStep}".` : `确认后，此版本将成为「${localizedStep}」的成果。`}
      </p>
      <div className="workflow-actions">
        <button className="button primary" type="button" disabled={disabled && !pending}
          aria-disabled={pending} aria-describedby={id} onClick={() => {
            if (!disabled && !pending) onConfirm(document.versionId)
          }}>{pending ? (en ? 'Accepting…' : '正在验收…') : retry ? (en ? 'Retry Acceptance' : '重试验收') : (en ? 'Confirm Acceptance' : '确认验收')}</button>
      </div>
    </> : <p className="form-error" role="alert">{en ? 'This version does not meet acceptance requirements. Please select another manuscript.' : '此版本不符合验收要求，请选择其他稿件。'}</p>}
    {submissionError && <p className="form-error" role="alert">{workflowStepMessage(locale, submissionError)}</p>}
  </>
}
