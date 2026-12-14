import { useEffect, useRef, useState } from 'react'
import { errorMessage, request } from './projects'
import { isFileRecord } from './workspace'
import type { FileRecord } from './workspace'
import { saveComparisonReport } from './tasks'

export function ExperimentReportHandoff({ projectId, taskId, onSaved, onLinkToManuscript, remoteDigest }: {
  projectId: string
  taskId: string
  onSaved: (path: string) => void
  onLinkToManuscript?: (taskId: string) => void
  remoteDigest?: string
}) {
  const active = useRef<AbortController | null>(null)
  const [saving, setSaving] = useState(false)
  const [saved, setSaved] = useState(false)
  const [error, setError] = useState('')
  useEffect(() => () => active.current?.abort(), [])

  async function save() {
    if (active.current || saved) return
    const controller = new AbortController()
    active.current = controller
    setSaving(true)
    setError('')
    try {
      const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(15_000)])
      const file = remoteDigest
        ? await request(`/api/v1/projects/${encodeURIComponent(projectId)}/tasks/${encodeURIComponent(taskId)}/remote-comparison/result/workspace`,
          (value): value is FileRecord => isFileRecord(value) && value.sha256 === remoteDigest
            && value.path === `experiments/${taskId}/remote-comparison.json`, { method: 'POST', signal })
        : await saveComparisonReport(projectId, taskId, signal)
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

  return <>
    <button className="button outline" type="button" aria-disabled={saving || saved} onClick={() => void save()}>
      {saved ? '报告已保存' : saving ? '正在保存报告…' : '保存报告到工作区'}
    </button>
    {onLinkToManuscript && (
      <button className="button outline" type="button" onClick={() => onLinkToManuscript(taskId)}>
        关联到原句 →
      </button>
    )}
    {saved && <a className="button outline" href="#project-workspace">前往文本工作区</a>}
    {error && <p className="form-error" role="alert">{error}</p>}
  </>
}
