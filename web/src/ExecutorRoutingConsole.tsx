import { useEffect, useId, useState } from 'react'
import type { FormEvent } from 'react'
import {
  activateHostCCSwitchProfile,
  deleteCCSwitchProfile,
  importHostCCSwitchProfiles,
  listCCSwitchProfiles,
  probeCCSwitchProfile,
  readExecutorStatus,
  saveExecutorRouting,
  setCCSwitchMode,
  upsertCCSwitchProfile,
} from './executorApi'
import type {
  CCSwitchAppType,
  CCSwitchProfile,
  EngineKind,
  ExecutorRole,
  ExecutorRoleBinding,
  ExecutorStatusReport,
  UpsertRoutingSlotInput,
} from './executorApi'
import { errorMessage } from './projects'

const roleLabels: Readonly<Record<ExecutorRole, { title: string; hint: string }>> = {
  workflow_execute: {
    title: '研究主执行（17 项工作流）',
    hint: '沙箱可读写，自动挂载领域 Skill、代码与自查脚本，支持双 CLI Peer MCP 互审。',
  },
  deep_execute: {
    title: '重推演档（Beast Mode）',
    hint: '数学建模求解、定理推导与复杂仿真步自动升级至此重算力槽位。',
  },
  blind_review: {
    title: '独立对抗盲审',
    hint: '只读沙箱，推荐与主执行绑定异构模型家族以打破同源审稿盲区。',
  },
  revision: {
    title: '证据驱动改稿与复查',
    hint: '受 FAROS 修订工单门禁约束，无计算脚本产物时禁止凭空捏造实验数字。',
  },
  conversation: {
    title: '右侧 AI Copilot 会话',
    hint: '只读 CLI 沙箱，支持跨文件检索与联网核查，通过受控提案发起正式任务。',
  },
  selection_edit: {
    title: '编辑器选区秒级润色',
    hint: '单轮无工具直连通道，复用 CC-Switch 凭据池实现低延迟替换建议。',
  },
  multimodal: {
    title: '视觉审图与科研配图',
    hint: '多模态直连通道，用于 VLM 图表质量复查与科研概念图生成。',
  },
}

const engineLabels: Readonly<Record<EngineKind, string>> = {
  'claude-cli': 'Claude Code CLI（内置沙箱）',
  'codex-cli': 'OpenAI Codex CLI（内置沙箱）',
  'direct-http': 'Direct HTTP（单轮直连）',
  mock: 'Mock（测试桩）',
}

const orderedRoles: readonly ExecutorRole[] = [
  'workflow_execute',
  'deep_execute',
  'blind_review',
  'revision',
  'conversation',
  'selection_edit',
  'multimodal',
]

export function ExecutorRoutingConsole() {
  const id = useId()
  const [status, setStatus] = useState<ExecutorStatusReport | null>(null)
  const [profiles, setProfiles] = useState<CCSwitchProfile[]>([])
  const [draftSlots, setDraftSlots] = useState<Record<string, UpsertRoutingSlotInput>>({})
  const [loading, setLoading] = useState(true)
  const [busy, setBusy] = useState(false)
  const [feedback, setFeedback] = useState('')
  const [error, setError] = useState('')
  const [probeMsg, setProbeMsg] = useState<Record<string, { ok: boolean; text: string }>>({})
  const [reloadTick, setReloadTick] = useState(0)

  // Profile editor form state
  const [showProfileForm, setShowProfileForm] = useState(false)
  const [editingExisting, setEditingExisting] = useState(false)
  const [profAppType, setProfAppType] = useState<CCSwitchAppType>('claude')
  const [profId, setProfId] = useState('')
  const [profName, setProfName] = useState('')
  const [profAuthMode, setProfAuthMode] = useState<'api_key' | 'official_login'>('api_key')
  const [profBaseUrl, setProfBaseUrl] = useState('')
  const [profApiKey, setProfApiKey] = useState('')
  const [profModel, setProfModel] = useState('')
  const [profWireApi, setProfWireApi] = useState('responses')

  useEffect(() => {
    const controller = new AbortController()
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(12_000)])
    setLoading(true)
    Promise.all([readExecutorStatus(undefined, signal), listCCSwitchProfiles(undefined, signal)])
      .then(([execReport, profReport]) => {
        if (controller.signal.aborted) return
        setStatus(execReport)
        setProfiles(profReport.profiles)
        setDraftSlots(buildDraftMap(execReport.routing))
        setError('')
      })
      .catch((cause: unknown) => {
        if (!controller.signal.aborted) setError(errorMessage(cause))
      })
      .finally(() => {
        if (!controller.signal.aborted) setLoading(false)
      })
    return () => controller.abort()
  }, [reloadTick])

  function buildDraftMap(bindings: ExecutorRoleBinding[]): Record<string, UpsertRoutingSlotInput> {
    const next: Record<string, UpsertRoutingSlotInput> = {}
    for (const b of bindings) {
      next[b.role] = {
        role: b.role,
        engine: b.engine === 'mock' ? 'claude-cli' : b.engine,
        appType: b.appType,
        ccswitchProfileId: b.ccswitchProfileId,
        modelOverride: b.modelOverride ?? '',
        maxTurns: b.maxTurns || 12,
        allowWebSearch: b.allowWebSearch,
      }
    }
    return next
  }

  function updateSlot(role: ExecutorRole, patch: Partial<UpsertRoutingSlotInput>) {
    setDraftSlots((prev) => {
      const current = prev[role] ?? {
        role,
        engine: role === 'blind_review' ? 'codex-cli' : (role === 'selection_edit' || role === 'multimodal' ? 'direct-http' : 'claude-cli'),
        appType: role === 'blind_review' ? 'codex' : 'claude',
        ccswitchProfileId: '',
        modelOverride: '',
        maxTurns: role === 'selection_edit' || role === 'multimodal' ? 1 : 12,
        allowWebSearch: role !== 'selection_edit' && role !== 'multimodal',
      }
      const next = { ...current, ...patch }
      if (patch.engine === 'claude-cli') next.appType = 'claude'
      if (patch.engine === 'codex-cli') next.appType = 'codex'
      if (patch.ccswitchProfileId) {
        const matched = profiles.find((p) => p.id === patch.ccswitchProfileId && (!next.appType || p.appType === next.appType))
          ?? profiles.find((p) => p.id === patch.ccswitchProfileId)
        if (matched) next.appType = matched.appType
      }
      return { ...prev, [role]: next }
    })
  }

  function openNewProfile(appType: CCSwitchAppType) {
    setEditingExisting(false)
    setProfAppType(appType)
    setProfId(appType === 'claude' ? 'claude-custom' : 'codex-custom')
    setProfName(appType === 'claude' ? 'Claude 研究执行卡' : 'Codex 异构审稿卡')
    setProfAuthMode('api_key')
    setProfBaseUrl(appType === 'claude' ? 'https://api.anthropic.com' : 'https://api.openai.com/v1')
    setProfApiKey('')
    setProfModel(appType === 'claude' ? 'claude-sonnet-4-5' : 'gpt-5.3-codex')
    setProfWireApi('responses')
    setShowProfileForm(true)
  }

  function openEditProfile(p: CCSwitchProfile) {
    setEditingExisting(true)
    setProfAppType(p.appType)
    setProfId(p.id)
    setProfName(p.name)
    setProfAuthMode(p.authMode === 'official_login' ? 'official_login' : 'api_key')
    setProfBaseUrl(p.baseUrl ?? '')
    setProfApiKey('')
    setProfModel(p.model ?? '')
    setProfWireApi(p.wireApi || 'responses')
    setShowProfileForm(true)
  }

  async function submitProfile(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (busy) return
    setBusy(true)
    setError('')
    setFeedback('')
    try {
      await upsertCCSwitchProfile({
        id: profId.trim(),
        appType: profAppType,
        name: profName.trim(),
        authMode: profAuthMode,
        baseUrl: profAuthMode === 'official_login' ? '' : profBaseUrl.trim(),
        apiKey: profAuthMode === 'official_login' ? '' : profApiKey.trim(),
        keepApiKey: editingExisting && profAuthMode === 'api_key' && profApiKey.trim() === '',
        model: profModel.trim(),
        wireApi: profAppType === 'codex' ? profWireApi : undefined,
        isCurrent: true,
      })
      setShowProfileForm(false)
      setProfApiKey('')
      setFeedback(`已保存 CC-Switch 档案「${profName.trim()}」（${profAppType}）。`)
      setReloadTick((n) => n + 1)
    } catch (cause) {
      setError(errorMessage(cause))
    } finally {
      setBusy(false)
    }
  }

  async function handleProbe(p: CCSwitchProfile) {
    const key = `${p.appType}:${p.id}`
    setProbeMsg((prev) => ({ ...prev, [key]: { ok: true, text: '正在测活…' } }))
    try {
      const report = await probeCCSwitchProfile(p.appType, p.id)
      setProbeMsg((prev) => ({
        ...prev,
        [key]: { ok: report.ok, text: `${report.message}${report.latencyMs ? `（${report.latencyMs}ms）` : ''}` },
      }))
    } catch (cause) {
      setProbeMsg((prev) => ({ ...prev, [key]: { ok: false, text: errorMessage(cause) } }))
    }
  }

  async function handleDelete(p: CCSwitchProfile) {
    if (busy) return
    setBusy(true)
    setError('')
    try {
      await deleteCCSwitchProfile(p.appType, p.id)
      setFeedback(`已移除档案「${p.name}」。`)
      setReloadTick((n) => n + 1)
    } catch (cause) {
      setError(errorMessage(cause))
    } finally {
      setBusy(false)
    }
  }

  async function handleActivateHost(p: CCSwitchProfile) {
    if (busy) return
    setBusy(true)
    setError('')
    try {
      const res = await activateHostCCSwitchProfile(p.appType, p.id)
      const files = res.writtenFiles?.length ? `（已更新 ${res.writtenFiles.join('、')}）` : ''
      setFeedback(`已将「${p.name}」设为本机终端 CLI 默认配置${files}。`)
    } catch (cause) {
      setError(errorMessage(cause))
    } finally {
      setBusy(false)
    }
  }

  async function handleImportHost() {
    if (busy) return
    setBusy(true)
    setError('')
    try {
      await importHostCCSwitchProfiles()
      setFeedback('已从本机 ~/.cc-switch 导入供应商档案池。')
      setReloadTick((n) => n + 1)
    } catch (cause) {
      setError(errorMessage(cause))
    } finally {
      setBusy(false)
    }
  }

  async function handleToggleShareHost(share: boolean) {
    if (busy) return
    setBusy(true)
    setError('')
    try {
      await setCCSwitchMode(share)
      setFeedback(share ? '已切换为共享本机 ~/.cc-switch 数据库模式。' : '已切换为 Provena 隔离凭据库模式。')
      setReloadTick((n) => n + 1)
    } catch (cause) {
      setError(errorMessage(cause))
    } finally {
      setBusy(false)
    }
  }

  async function handleSaveRouting() {
    if (busy) return
    const slots = orderedRoles
      .map((role) => draftSlots[role])
      .filter((item): item is UpsertRoutingSlotInput => !!item && !!item.ccswitchProfileId)
    if (slots.length === 0) {
      setError('请先在上方保存至少一张已配置密钥的 CC-Switch 档案，并在路由矩阵中选择绑定。')
      return
    }
    setBusy(true)
    setError('')
    setFeedback('')
    try {
      const updated = await saveExecutorRouting(slots)
      if (status) setStatus({ ...status, routing: updated.items })
      setDraftSlots(buildDraftMap(updated.items))
      setFeedback('已保存角色解耦路由矩阵，所有 CLI 沙箱任务与只读 Copilot 立即按新路由执行。')
    } catch (cause) {
      setError(errorMessage(cause))
    } finally {
      setBusy(false)
    }
  }

  const execSlot = draftSlots.workflow_execute
  const reviewSlot = draftSlots.blind_review
  const execModel = resolveSlotModel(execSlot, profiles)
  const reviewModel = resolveSlotModel(reviewSlot, profiles)
  const sameModelWarning = !!execModel && !!reviewModel && execModel.toLowerCase() === reviewModel.toLowerCase()

  return (
    <section className="executor-routing-console" aria-labelledby={`${id}-title`}>
      <div className="executor-console-header">
        <div>
          <h3 className="model-config-heading" id={`${id}-title`}>双 CLI 执行器与 CC-Switch 角色路由中枢</h3>
          <p className="model-connection-note">
            内置 Node + Claude Code + Codex + CC-Switch 运行时；子进程零明文密钥（本地回环代理动态注入），支持主执行与盲审异构对抗。
          </p>
        </div>
        <button type="button" className="button outline model-discover-btn" disabled={busy || loading}
          onClick={() => setReloadTick((n) => n + 1)}>
          刷新状态
        </button>
      </div>

      {loading && <p className="model-connection-note" role="status">正在自检内置 CLI 运行时与 CC-Switch 档案池…</p>}

      {status && (
        <div className="executor-runtime-strip" role="list" aria-label="内置运行时组件健康度">
          {status.runtime.map((item) => {
            const ok = item.status === 'ready' || item.status === 'fallback'
            return (
              <div key={item.componentId} role="listitem" className={`executor-runtime-lamp ${ok ? 'is-ready' : 'is-missing'}`}>
                <span className="executor-lamp-dot" aria-hidden="true" />
                <strong>{item.componentId}</strong>
                <span>{item.version ? `v${item.version.replace(/^v/, '')}` : item.status}</span>
                <span className="executor-source-tag">{item.source === 'bundled' ? '内置' : item.source}</span>
              </div>
            )
          })}
        </div>
      )}

      {/* CC-Switch Profile Pool */}
      <div className="executor-card-block">
        <div className="model-discover-header">
          <h4>1. CC-Switch 供应商档案池（{profiles.filter((p) => p.configured).length} 张可用 / 共 {profiles.length} 张）</h4>
          <div className="model-discover-item-actions">
            <button type="button" className="button outline model-discover-btn" disabled={busy}
              onClick={() => openNewProfile('claude')}>+ 新增 Claude 档案</button>
            <button type="button" className="button outline model-discover-btn" disabled={busy}
              onClick={() => openNewProfile('codex')}>+ 新增 Codex / OpenAI 档案</button>
            {status?.ccswitch.hostDbDetected && (
              <>
                <button type="button" className="button outline model-discover-btn" disabled={busy}
                  onClick={() => void handleImportHost()}>导入本机 CC-Switch</button>
                <button type="button" className="button outline model-discover-btn" disabled={busy}
                  onClick={() => void handleToggleShareHost(status.ccswitch.activeMode !== 'host_shared')}>
                  {status.ccswitch.activeMode === 'host_shared' ? '切换为隔离库' : '共享本机库'}
                </button>
              </>
            )}
          </div>
        </div>

        {showProfileForm && (
          <form className="executor-profile-form" onSubmit={(e) => void submitProfile(e)}>
            <div className="model-config-grid">
              <div className="field">
                <label htmlFor={`${id}-app`}>CLI 协议族</label>
                <select id={`${id}-app`} value={profAppType} disabled={editingExisting || busy}
                  onChange={(e) => setProfAppType(e.currentTarget.value as CCSwitchAppType)}>
                  <option value="claude">claude（Anthropic Messages / 兼容网关）</option>
                  <option value="codex">codex（OpenAI Responses / Chat 兼容网关）</option>
                </select>
              </div>
              <div className="field">
                <label htmlFor={`${id}-pid`}>档案代号（英文/连字符）</label>
                <input id={`${id}-pid`} type="text" value={profId} disabled={editingExisting || busy} required
                  onChange={(e) => setProfId(e.currentTarget.value)} />
              </div>
              <div className="field">
                <label htmlFor={`${id}-pname`}>显示名称</label>
                <input id={`${id}-pname`} type="text" value={profName} disabled={busy} required
                  onChange={(e) => setProfName(e.currentTarget.value)} />
              </div>
              <div className="field">
                <label htmlFor={`${id}-pauth`}>认证方式</label>
                <select id={`${id}-pauth`} value={profAuthMode} disabled={busy}
                  onChange={(e) => setProfAuthMode(e.currentTarget.value as 'api_key' | 'official_login')}>
                  <option value="api_key">API 密钥（官方或第三方中转站）</option>
                  <option value="official_login">官方订阅登录态（本机 OAuth 凭据隔离拷贝）</option>
                </select>
              </div>
              {profAuthMode === 'api_key' && (
                <>
                  <div className="field">
                    <label htmlFor={`${id}-purl`}>网关 Base URL</label>
                    <input id={`${id}-purl`} type="url" value={profBaseUrl} disabled={busy} required
                      placeholder="https://api.anthropic.com 或 https://api.openai.com/v1"
                      onChange={(e) => setProfBaseUrl(e.currentTarget.value)} />
                  </div>
                  <div className="field">
                    <label htmlFor={`${id}-pkey`}>API 密钥</label>
                    <input id={`${id}-pkey`} type="password" value={profApiKey} disabled={busy}
                      placeholder={editingExisting ? '留空保持原密钥不变' : '填写 API Token（仅驻留宿主内存代理）'}
                      autoComplete="new-password"
                      onChange={(e) => setProfApiKey(e.currentTarget.value)} />
                  </div>
                </>
              )}
              <div className="field">
                <label htmlFor={`${id}-pmodel`}>默认模型名</label>
                <input id={`${id}-pmodel`} type="text" value={profModel} disabled={busy} required
                  placeholder="claude-sonnet-4-5 / gpt-5.3-codex / deepseek-chat"
                  onChange={(e) => setProfModel(e.currentTarget.value)} />
              </div>
              {profAppType === 'codex' && (
                <div className="field">
                  <label htmlFor={`${id}-pwire`}>Codex Wire 协议</label>
                  <select id={`${id}-pwire`} value={profWireApi} disabled={busy}
                    onChange={(e) => setProfWireApi(e.currentTarget.value)}>
                    <option value="responses">responses（OpenAI Responses API）</option>
                    <option value="chat">chat（Chat Completions 兼容网关）</option>
                  </select>
                </div>
              )}
            </div>
            <div className="model-config-actions">
              <button type="submit" className="button primary model-discover-btn" disabled={busy}>保存档案</button>
              <button type="button" className="button outline model-discover-btn" disabled={busy}
                onClick={() => setShowProfileForm(false)}>取消</button>
            </div>
          </form>
        )}

        <ul className="model-discover-list" aria-label="CC-Switch 供应商档案列表">
          {profiles.map((p) => {
            const pKey = `${p.appType}:${p.id}`
            const probe = probeMsg[pKey]
            return (
              <li key={pKey} className="model-discover-item">
                <div className="model-discover-info">
                  <span className={`model-discover-badge ${p.appType === 'claude' ? 'status-current' : 'status-available'}`}>
                    {p.appType.toUpperCase()}
                  </span>
                  <strong><bdi>{p.name}</bdi></strong>
                  <code className="executor-mono-tag">{p.id}</code>
                  {p.model && <span className="model-discover-name"><bdi>{p.model}</bdi></span>}
                  <span className={`model-discover-badge ${p.configured ? 'status-available' : 'status-untested'}`}>
                    {p.configured ? (p.authMode === 'official_login' ? '官方登录态' : '密钥已就绪') : '待配置凭据'}
                  </span>
                  {probe && (
                    <span className={`model-discover-badge ${probe.ok ? 'status-available' : 'status-unavailable'}`}>
                      {probe.text}
                    </span>
                  )}
                </div>
                <div className="model-discover-item-actions">
                  <button type="button" className="button outline model-discover-btn" disabled={busy || !p.configured}
                    onClick={() => void handleProbe(p)}>测活</button>
                  <button type="button" className="button outline model-discover-btn" disabled={busy}
                    onClick={() => openEditProfile(p)}>配置</button>
                  {p.configured && (
                    <button type="button" className="button outline model-discover-btn" disabled={busy}
                      title="仅在点击时将此档案同步到本机终端 ~/.claude 或 ~/.codex；Provena 沙箱运行本身无需改动宿主文件"
                      onClick={() => void handleActivateHost(p)}>设为终端默认</button>
                  )}
                  <button type="button" className="button outline model-discover-btn" disabled={busy}
                    onClick={() => void handleDelete(p)}>删除</button>
                </div>
              </li>
            )
          })}
        </ul>
      </div>

      {/* 6+1 Role Routing Matrix */}
      <div className="executor-card-block">
        <div className="model-discover-header">
          <h4>2. 研究角色解耦路由矩阵（6 大职责 + Beast Mode 重推演槽）</h4>
          {execModel && reviewModel && (
            <span className={`model-discover-badge ${sameModelWarning ? 'status-untested' : 'status-available'}`}>
              {sameModelWarning
                ? `同模型审稿预警：主执行与盲审均为 ${execModel}`
                : `跨模型异构对抗已启用：${execModel} ⇄ ${reviewModel}`}
            </span>
          )}
        </div>

        <div className="executor-routing-table">
          {orderedRoles.map((role) => {
            const meta = roleLabels[role]
            const slot = draftSlots[role]
            if (!slot) return null
            const isDirectOnly = role === 'selection_edit' || role === 'multimodal'
            const candidateProfiles = profiles.filter((p) => {
              if (slot.engine === 'claude-cli') return p.appType === 'claude'
              if (slot.engine === 'codex-cli') return p.appType === 'codex'
              return true
            })
            return (
              <div key={role} className="executor-routing-row" data-executor-role={role}>
                <div className="executor-role-meta">
                  <strong>{meta.title}</strong>
                  <span className="model-connection-note">{meta.hint}</span>
                </div>
                <div className="executor-role-controls">
                  <select aria-label={`${meta.title} 执行引擎`} value={slot.engine} disabled={busy}
                    onChange={(e) => updateSlot(role, { engine: e.currentTarget.value as EngineKind })}>
                    {!isDirectOnly && <option value="claude-cli">{engineLabels['claude-cli']}</option>}
                    {!isDirectOnly && <option value="codex-cli">{engineLabels['codex-cli']}</option>}
                    <option value="direct-http">{engineLabels['direct-http']}</option>
                  </select>
                  <select aria-label={`${meta.title} 绑定档案`} value={slot.ccswitchProfileId} disabled={busy}
                    onChange={(e) => updateSlot(role, { ccswitchProfileId: e.currentTarget.value })}>
                    <option value="">-- 选择 CC-Switch 档案 --</option>
                    {candidateProfiles.map((p) => (
                      <option key={`${p.appType}:${p.id}`} value={p.id}>
                        [{p.appType}] {p.name} ({p.model || '未指定模型'}{p.configured ? '' : ' · 待配密钥'})
                      </option>
                    ))}
                  </select>
                  <input type="text" aria-label={`${meta.title} 覆盖模型名`}
                    placeholder="可选：覆盖模型名"
                    value={slot.modelOverride ?? ''}
                    disabled={busy}
                    onChange={(e) => updateSlot(role, { modelOverride: e.currentTarget.value })} />
                </div>
              </div>
            )
          })}
        </div>

        <div className="model-config-actions">
          <button type="button" className="button primary" disabled={busy}
            onClick={() => void handleSaveRouting()}>
            {busy ? '正在保存…' : '保存角色路由矩阵'}
          </button>
        </div>
      </div>

      {feedback && <p className="model-config-saved" role="status">{feedback}</p>}
      {error && <p className="form-error" role="alert">{error}</p>}
    </section>
  )
}

function resolveSlotModel(slot: UpsertRoutingSlotInput | undefined, profiles: CCSwitchProfile[]): string {
  if (!slot) return ''
  if (slot.modelOverride && slot.modelOverride.trim()) return slot.modelOverride.trim()
  const matched = profiles.find((p) => p.id === slot.ccswitchProfileId && (!slot.appType || p.appType === slot.appType))
    ?? profiles.find((p) => p.id === slot.ccswitchProfileId)
  return matched?.model?.trim() ?? ''
}
