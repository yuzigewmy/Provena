import { useEffect, useId, useMemo, useRef, useState } from 'react'
import type { FormEvent } from 'react'
import { diffWordsWithSpace } from 'diff'
import { errorMessage, ProjectApiError, request } from './projects'
import { isFileRecord } from './workspace'
import type { Document } from './workspace'

const QUICK_POLISH_PRESETS = [
  { label: '学术书面化润色', prompt: '[仅润色表述，严禁修改定量实验数据] 请提升学术书面表达的准确度与流畅度，保留全部数值、公式与引用键。' },
  { label: '收紧因果与边界', prompt: '[仅润色表述，严禁修改定量实验数据] 请消除过度绝对化的因果断言，明确表述结论的适用前提与样本边界。' },
  { label: '精简冗长句式', prompt: '[仅润色表述，严禁修改定量实验数据] 请删减重复赘述与空洞套话，使论证更紧凑锋利。' },
  { label: '逻辑衔接优化', prompt: '[仅润色表述，严禁修改定量实验数据] 请优化句子间的前后逻辑过渡与指代清晰度。' },
] as const

export interface SelectionEditRange {
  startByte: number
  endByte: number
  text: string
}

interface SelectionEditProps {
  projectId: string
  versionId: string
  selection?: SelectionEditRange | null
  prefillInstruction?: { text: string; seq: number }
  disabled: boolean
  onApplying: (pending: boolean) => void
  onApplied: (document: Document) => void
}

const statusLabels = {
  PROPOSED: '待确认',
  QUEUED: '建议已排队',
  RUNNING: '正在生成建议…',
  CANCELLING: '正在取消',
  CANCELLED: '建议生成已取消',
  SUCCEEDED: '建议已生成',
  FAILED: '生成建议失败',
  INTERRUPTED: '生成已中断',
} as const
const selectionLimit = 8 * 1024
export const selectionEditInstructionLimit = 2 * 1024
const encoder = new TextEncoder()

export type SelectionEditRecord = {
  editId: string
  versionId: string
  status: keyof typeof statusLabels
  original: string
  model?: string
  reasoningEffort?: string
  replacement?: string
  reason?: string
  unchanged?: boolean
  message?: string
  appliedVersionId?: string
}

type CreateEdit = Pick<SelectionEditRange, 'startByte' | 'endByte'> & {
  requestId: string
  instruction: string
}

function validId(value: unknown): value is string {
  return typeof value === 'string' && value.length > 0 && value !== '.' && value !== '..'
}

function isEditRecord(value: unknown): value is SelectionEditRecord {
  const edit = value as Partial<SelectionEditRecord> | null
  return !!edit && validId(edit.editId) && validId(edit.versionId) && typeof edit.original === 'string'
    && typeof edit.status === 'string' && Object.hasOwn(statusLabels, edit.status)
    && (edit.replacement === undefined || typeof edit.replacement === 'string')
    && (edit.reason === undefined || typeof edit.reason === 'string')
    && (edit.model === undefined || typeof edit.model === 'string')
    && (edit.reasoningEffort === undefined || typeof edit.reasoningEffort === 'string')
    && (edit.unchanged === undefined || typeof edit.unchanged === 'boolean')
    && (edit.message === undefined || typeof edit.message === 'string')
    && (edit.appliedVersionId === undefined || validId(edit.appliedVersionId))
}

function isDocument(value: unknown): value is Document {
  return isFileRecord(value) && 'content' in value && typeof value.content === 'string'
}

function active(edit?: SelectionEditRecord) {
  return edit?.status === 'QUEUED' || edit?.status === 'RUNNING' || edit?.status === 'CANCELLING'
}

function readSavedEdit(key: string) {
  try {
    const editId = sessionStorage.getItem(key)
    return validId(editId) ? editId : undefined
  } catch {
    return undefined
  }
}

function saveEdit(key: string, editId?: string) {
  try {
    if (editId) sessionStorage.setItem(key, editId)
    else sessionStorage.removeItem(key)
  } catch {
    // Browsing restrictions can disable storage. The live suggestion still works.
  }
}

function requestSignal(controller: AbortController) {
  return AbortSignal.any([controller.signal, AbortSignal.timeout(15_000)])
}

function editsPath(projectId: string, versionId: string) {
  return `/api/v1/projects/${encodeURIComponent(projectId)}/files/versions/${encodeURIComponent(versionId)}/edits`
}

function editPath(projectId: string, versionId: string, editId: string) {
  return `${editsPath(projectId, versionId)}/${encodeURIComponent(editId)}`
}

export function getSelectionEdit(projectId: string, versionId: string, editId: string, signal: AbortSignal) {
  return request(editPath(projectId, versionId, editId), (value): value is SelectionEditRecord =>
    isEditRecord(value) && value.editId === editId && value.versionId === versionId, { signal, cache: 'no-store' })
}

export function applySelectionEdit(projectId: string, versionId: string, editId: string, signal: AbortSignal, expectedPath?: string) {
  return request(`${editPath(projectId, versionId, editId)}/apply`, (value): value is Document =>
    isDocument(value) && (expectedPath === undefined || value.path === expectedPath), { method: 'POST', signal })
}

export function isSelectionEditVersionConflict(error: unknown) {
  return error instanceof ProjectApiError && error.status === 409
    && (error.code === 'VERSION' || error.code === 'VERSION_CONFLICT' || error.code === 'REVISION_CONFLICT')
}

export function EditModelReceipt({ model, reasoningEffort }: { model?: string; reasoningEffort?: string }) {
  return model ? <p className="workspace-note">
    改稿模型 <bdi>{model}</bdi> · 推理档 <bdi>{reasoningEffort || '默认'}</bdi>
  </p> : null
}

export function SelectionEditPreview({ edit }: { edit: SelectionEditRecord }) {
  const inlineDiff = useMemo(() => {
    if (edit.status !== 'SUCCEEDED' || edit.unchanged || edit.replacement === undefined) return null
    if (edit.original.length + edit.replacement.length > 16_000) return null
    return diffWordsWithSpace(edit.original, edit.replacement)
  }, [edit.original, edit.replacement, edit.status, edit.unchanged])

  return (
    <div className="selection-edit-result">
      <EditModelReceipt model={edit.model} reasoningEffort={edit.reasoningEffort} />
      {edit.status === 'SUCCEEDED' ? (
        edit.unchanged ? (
          <p className="workspace-note">模型认为原选区表述已足够清晰，建议保留原文。</p>
        ) : edit.replacement === undefined ? (
          <p className="form-error" role="alert">未收到替换文本，请重新生成建议。</p>
        ) : (
          <>
            {inlineDiff ? (
              <div className="inline-diff-box" tabIndex={0} aria-label="行内增删对照预览" dir="auto">
                {inlineDiff.map((part, idx) =>
                  part.added ? (
                    <ins key={idx} className="inline-diff-ins">{part.value}</ins>
                  ) : part.removed ? (
                    <del key={idx} className="inline-diff-del">{part.value}</del>
                  ) : (
                    <span key={idx}>{part.value}</span>
                  ),
                )}
              </div>
            ) : (
              <>
                <p className="workspace-note">建议替换文本</p>
                <pre className="workspace-text" tabIndex={0} aria-label="建议替换文本" dir="auto">{edit.replacement}</pre>
              </>
            )}
            {edit.replacement === '' && <p className="workspace-note">此建议会删除整个选区。</p>}
          </>
        )
      ) : (
        <pre className="workspace-text" tabIndex={0} aria-label="选区原文" dir="auto">{edit.original}</pre>
      )}
      {edit.reason && <p className="workspace-note selection-edit-reason">修改依据：<bdi>{edit.reason}</bdi></p>}
    </div>
  )
}

export function SelectionEdit(props: SelectionEditProps) {
  const { projectId, versionId } = props
  if (!validId(projectId) || !validId(versionId)) return null
  return <VersionSelectionEdit key={editsPath(projectId, versionId)} {...props} />
}

function VersionSelectionEdit({ projectId, versionId, selection, prefillInstruction, disabled, onApplying, onApplied }: SelectionEditProps) {
  const route = editsPath(projectId, versionId)
  const id = useId()
  const storageKey = `research.selection-edit:${route}`
  const [editId, setEditId] = useState(() => readSavedEdit(storageKey))
  const [edit, setEdit] = useState<SelectionEditRecord>()
  const [instruction, setInstruction] = useState(() => prefillInstruction?.text ?? '')
  const appliedPrefillSeq = useRef(prefillInstruction?.seq ?? 0)
  useEffect(() => {
    if (!prefillInstruction || prefillInstruction.seq === appliedPrefillSeq.current) return
    appliedPrefillSeq.current = prefillInstruction.seq
    setInstruction(prefillInstruction.text)
  }, [prefillInstruction])
  const [pending, setPending] = useState<'create' | 'apply'>()
  const [loadError, setLoadError] = useState('')
  const [actionError, setActionError] = useState('')
  const [conflict, setConflict] = useState(false)
  const mutation = useRef<AbortController | null>(null)
  const attempt = useRef<CreateEdit | undefined>(undefined)
  const canRead = !!editId && (!edit || active(edit)) && !loadError
  const selectedBytes = selection ? selection.endByte - selection.startByte : 0
  const hasSelection = !!selection?.text && Number.isSafeInteger(selection.startByte)
    && Number.isSafeInteger(selection.endByte) && selection.startByte >= 0 && selectedBytes > 0
  const cleanedInstruction = instruction.trim()
  const instructionTooLong = encoder.encode(cleanedInstruction).length > selectionEditInstructionLimit
  const generationBlocked = disabled || !!pending || (!!editId && !edit) || active(edit) || conflict
  const canGenerate = !generationBlocked && hasSelection && selectedBytes <= selectionLimit
    && !!cleanedInstruction && !instructionTooLong
  const canApply = !disabled && !pending && !conflict && edit?.status === 'SUCCEEDED'
    && !edit.unchanged && edit.replacement !== undefined && !edit.appliedVersionId

  useEffect(() => {
    if (!editId || !canRead) return
    const currentId = editId
    const controller = new AbortController()
    let timer: number | undefined

    async function poll() {
      try {
        const next = await getSelectionEdit(projectId, versionId, currentId, requestSignal(controller))
        if (controller.signal.aborted) return
        setEdit(next)
        if (active(next)) timer = window.setTimeout(() => void poll(), 2_000)
      } catch (error) {
        if (!controller.signal.aborted) setLoadError(errorMessage(error))
      }
    }

    void poll()
    return () => {
      window.clearTimeout(timer)
      controller.abort()
    }
  }, [canRead, editId, projectId, versionId])

  const applyingRef = useRef(false)
  const onApplyingRef = useRef(onApplying)
  onApplyingRef.current = onApplying

  function releaseApplying() {
    if (!applyingRef.current) return
    applyingRef.current = false
    onApplyingRef.current(false)
  }

  useEffect(() => () => {
    mutation.current?.abort()
    releaseApplying()
  }, [])

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!canGenerate || !selection || mutation.current) return
    const controller = new AbortController()
    mutation.current = controller
    setPending('create')
    setActionError('')
    try {
      const { startByte, endByte } = selection
      const previous = attempt.current
      const input = previous?.startByte === startByte && previous.endByte === endByte
        && previous.instruction === cleanedInstruction ? previous
        : { startByte, endByte, instruction: cleanedInstruction, requestId: crypto.randomUUID() }
      attempt.current = input
      const next = await request(route, (value): value is SelectionEditRecord =>
        isEditRecord(value) && value.versionId === versionId, {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(input), signal: requestSignal(controller),
      })
      if (controller.signal.aborted) return
      attempt.current = undefined
      setLoadError('')
      setEdit(next)
      setEditId(next.editId)
      saveEdit(storageKey, next.editId)
    } catch (error) {
      if (!controller.signal.aborted) setActionError(errorMessage(error))
    } finally {
      mutation.current = null
      if (!controller.signal.aborted) setPending(undefined)
    }
  }

  async function apply() {
    if (!canApply || !edit || mutation.current) return
    const controller = new AbortController()
    mutation.current = controller
    setPending('apply')
    applyingRef.current = true
    onApplying(true)
    setActionError('')
    try {
      const next = await applySelectionEdit(projectId, versionId, edit.editId, requestSignal(controller))
      if (controller.signal.aborted) return
      setEdit({ ...edit, appliedVersionId: next.versionId })
      onApplied(next)
    } catch (error) {
      if (controller.signal.aborted) return
      if (error instanceof ProjectApiError && error.status === 409 && error.code === 'REVISION_CONFLICT') {
        setConflict(true)
      } else setActionError(errorMessage(error))
    } finally {
      mutation.current = null
      releaseApplying()
      if (!controller.signal.aborted) {
        setPending(undefined)
      }
    }
  }

  function dismissUnavailable() {
    saveEdit(storageKey)
    setEdit(undefined)
    setEditId(undefined)
    setLoadError('')
  }

  return <section className="selection-edit-card" aria-labelledby={`${id}-heading`}>
    <div className="selection-edit-head">
      <strong id={`${id}-heading`}>AI 选区局部改写（行内 Diff 审阅）</strong>
      {hasSelection && selectedBytes <= selectionLimit && (
        <span className="badge badge-primary">已框选 {selection.text.length} 字</span>
      )}
    </div>
    <div className="selection-preset-chips" role="group" aria-label="快捷改稿指令">
      {QUICK_POLISH_PRESETS.map((preset) => (
        <button
          key={preset.label}
          type="button"
          className="selection-preset-chip"
          disabled={!!pending}
          onClick={() => setInstruction(preset.prompt)}
        >
          ✦ {preset.label}
        </button>
      ))}
    </div>
    <form className="field" onSubmit={(event) => void submit(event)}>
      <div className="selection-input-row">
        <input
          id={`${id}-instruction`}
          aria-label="修改要求"
          placeholder="输入改写指令（如：精简因果表述、改为被动学术语态…）"
          value={instruction}
          required
          readOnly={!!pending}
          aria-invalid={instructionTooLong || undefined}
          onChange={(event) => setInstruction(event.currentTarget.value)}
        />
        <button className="button primary" type="submit" disabled={!canGenerate}>
          {pending === 'create' ? '生成中…' : '生成 Diff'}
        </button>
      </div>
      {disabled ? <p className="workspace-note">正在自动同步最新保存状态，或请先保存当前稿件。</p>
        : !hasSelection ? <p className="workspace-note">在左侧编辑器中拖选任意句子或段落，即可在此生成红绿增删对照。</p>
        : selectedBytes > selectionLimit ? <p className="form-error">选区超过 8 KiB，请缩小选区范围。</p>
        : null}
      {instructionTooLong && <p className="form-error" role="alert">修改要求不能超过 2 KiB。</p>}
    </form>
    {editId && !edit && !loadError && <p className="workspace-note" role="status">正在加载修改建议…</p>}
    {loadError && <div className="workspace-preview">
      <p className="form-error" role="alert">{loadError}</p>
      <div className="workspace-actions">
        <button className="button outline" type="button" onClick={() => setLoadError('')}>重新查询</button>
        <button className="button outline" type="button" onClick={dismissUnavailable}>关闭</button>
      </div>
    </div>}
    {edit && <div className="workspace-preview selection-diff-panel">
      <div className="selection-diff-bar">
        <span className="workspace-note" role="status">{edit.appliedVersionId ? '✓ 已写入稿件' : statusLabels[edit.status]}</span>
        <div className="workspace-actions">
          {edit.status === 'SUCCEEDED' && !edit.unchanged && !edit.appliedVersionId && (
            <button className="button primary" type="button" disabled={!canApply}
              onClick={() => void apply()}>{pending === 'apply' ? '正在应用…' : '✓ 接受并写入稿件'}</button>
          )}
          {!active(edit) && (
            <button className="button outline" type="button" onClick={dismissUnavailable}>
              {edit.appliedVersionId ? '清除记录' : '✕ 放弃'}
            </button>
          )}
        </div>
      </div>
      {edit.message && <p className="workspace-note" dir="auto">{edit.message}</p>}
      <SelectionEditPreview edit={edit} />
    </div>}
    {conflict && <p className="form-error" role="alert">稿件已有更新，请重新选中最新文字后再生成建议。</p>}
    {actionError && <p className="form-error" role="alert">{actionError}</p>}
  </section>
}
