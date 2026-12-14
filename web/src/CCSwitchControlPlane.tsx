import { useCallback, useEffect, useState } from 'react'
import type { FormEvent } from 'react'
import {
  activateIsolatedCCSwitchDefault,
  deleteCCSwitchProfile,
  formatPrerequisites,
  getExecutorRouting,
  getExecutorStatus,
  importHostCCSwitchProfiles,
  listCCSwitchProfiles,
  probeCCSwitchProfile,
  ROLE_META,
  saveExecutorRouting,
  setSharedHostCCSwitchMode,
  upsertCCSwitchProfile,
} from './executorApi'
import { useLocale } from './i18n'
import type {
  CCSwitchHostStatus,
  CCSwitchProfile,
  EngineKind,
  ExecutorRole,
  ProbeResult,
  RoleReadiness,
  RoleRoute,
  RuntimeReport,
  UpsertCCSwitchProfileInput,
} from './executorApi'
import { errorMessage } from './projects'
import './executor-ui.css'

const ENGINE_OPTIONS: ReadonlyArray<{ value: EngineKind; label: string }> = [
  { value: 'claude-cli', label: 'Claude CLI' },
  { value: 'codex-cli', label: 'Codex CLI' },
]

const SOURCE_LABELS: Readonly<Record<string, string>> = {
  bundled: '内置 .provena/runtime/',
  builtin: 'Go 原生内建 (.provena/cc-switch/)',
  env: '环境变量覆盖',
  path: '显式开发回退 PATH',
  missing: '未内置（已与宿主机隔离）',
}

interface EditorDraft {
  id: string
  appType: 'claude' | 'codex'
  name: string
  baseUrl: string
  apiKey: string
  keepApiKey: boolean
  model: string
  authMode: 'api_key' | 'oauth'
  wireApi: 'responses' | 'chat'
  notes: string
}

const emptyDraft = (): EditorDraft => ({
  id: '',
  appType: 'claude',
  name: '',
  baseUrl: 'https://api.anthropic.com',
  apiKey: '',
  keepApiKey: false,
  model: 'claude-sonnet-4-6',
  authMode: 'api_key',
  wireApi: 'responses',
  notes: '',
})

export interface CCSwitchControlPlaneProps {
  targetRole?: ExecutorRole
  targetProjectId?: string | null
  targetProjectTitle?: string
  onResumeCaller?: () => void
  onReadinessChanged?: () => void
}

function routeSignature(r: RoleRoute): string {
  return [
    r.scope ?? 'global',
    r.role,
    r.engine,
    r.profileId,
    r.maxTurns,
    r.allowWebSearch ? '1' : '0',
    r.enablePeerMcp ? '1' : '0',
    r.adversarialPolicy ?? '',
  ].join('|')
}

export function CCSwitchControlPlane({
  targetRole,
  targetProjectId,
  targetProjectTitle,
  onResumeCaller,
  onReadinessChanged,
}: CCSwitchControlPlaneProps = {}) {
  const locale = useLocale()
  const en = locale === 'en'
  const effectiveRole: ExecutorRole = targetRole ?? 'workflow_execute'
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [routeConflict, setRouteConflict] = useState('')
  const [boundReadyToResume, setBoundReadyToResume] = useState(false)
  const [guidedOpen, setGuidedOpen] = useState<boolean>(Boolean(targetRole))
  const [advancedOpen, setAdvancedOpen] = useState(false)
  const [guidedProfileKey, setGuidedProfileKey] = useState('')
  const [runtime, setRuntime] = useState<RuntimeReport>()
  const [hostStatus, setHostStatus] = useState<CCSwitchHostStatus>()
  const [profiles, setProfiles] = useState<CCSwitchProfile[]>([])
  const [routes, setRoutes] = useState<RoleRoute[]>([])
  const [loadedRoutesSnapshot, setLoadedRoutesSnapshot] = useState<RoleRoute[]>([])
  const [activeScope, setActiveScope] = useState<string>('global')
  const [roleReadiness, setRoleReadiness] = useState<Partial<Record<ExecutorRole, RoleReadiness>>>({})
  const [profileReadiness, setProfileReadiness] = useState<Record<string, RoleReadiness>>({})
  const [dispatchableProfiles, setDispatchableProfiles] = useState(0)
  const [busy, setBusy] = useState(false)
  const [probeMap, setProbeMap] = useState<Record<string, ProbeResult | 'probing'>>({})
  const [showEditor, setShowEditor] = useState(false)
  const [draft, setDraft] = useState<EditorDraft>(emptyDraft)

  useEffect(() => {
    if (targetRole) {
      setGuidedOpen(true)
      setBoundReadyToResume(false)
    }
  }, [targetRole, targetProjectId])

  const refreshAll = useCallback(async (signal?: AbortSignal) => {
    setError('')
    setRouteConflict('')
    try {
      const pid = targetProjectId || undefined
      const [status, list, routing] = await Promise.all([
        getExecutorStatus(pid, signal),
        listCCSwitchProfiles(signal),
        getExecutorRouting(pid, signal),
      ])
      if (signal?.aborted) return
      const hasProjectScope = Boolean(pid && routing.routes.some((r) => r.scope === pid))
      setActiveScope(hasProjectScope && pid ? pid : 'global')
      setRuntime(status.runtime)
      setHostStatus(list.hostStatus)
      setProfiles(list.profiles)
      setRoutes(routing.routes)
      setLoadedRoutesSnapshot(routing.routes)
      setRoleReadiness(status.roleReadiness ?? {})
      setProfileReadiness(status.profileReadiness ?? {})
      setDispatchableProfiles(
        status.dispatchableProfiles
        ?? Object.values(status.profileReadiness ?? {}).filter((pr) => pr.dispatchable).length,
      )
      setGuidedProfileKey((current) => {
        if (current && list.profiles.some((p) => `${p.appType}:${p.id}` === current)) return current
        const targetRoute = routing.routes.find((r) => r.role === effectiveRole)
        if (targetRoute?.profileId) {
          const app = targetRoute.engine === 'codex-cli' ? 'codex' : 'claude'
          if (list.profiles.some((p) => p.appType === app && p.id === targetRoute.profileId)) {
            return `${app}:${targetRoute.profileId}`
          }
        }
        const firstReady = list.profiles.find((p) => status.profileReadiness?.[`${p.appType}:${p.id}`]?.dispatchable)
        if (firstReady) return `${firstReady.appType}:${firstReady.id}`
        const first = list.profiles[0]
        return first ? `${first.appType}:${first.id}` : ''
      })
    } catch (cause) {
      if (!signal?.aborted) setError(errorMessage(cause))
    } finally {
      if (!signal?.aborted) setLoading(false)
    }
  }, [targetProjectId, effectiveRole])

  useEffect(() => {
    const controller = new AbortController()
    void refreshAll(controller.signal)
    return () => controller.abort()
  }, [refreshAll])

  async function handleImportHost() {
    setBusy(true)
    setError('')
    setNotice('')
    try {
      const res = await importHostCCSwitchProfiles()
      setHostStatus(res.hostStatus)
      setProfiles(res.profiles)
      setNotice(`已以严格只读方式从本机 ~/.cc-switch/cc-switch.db 导入 ${res.imported} 条档案至 .provena/cc-switch/cc-switch.db（未对本机配置做任何写入）。`)
    } catch (cause) {
      setError(errorMessage(cause))
    } finally {
      setBusy(false)
    }
  }

  async function handleToggleShared(next: boolean) {
    setBusy(true)
    setError('')
    setNotice('')
    try {
      const res = await setSharedHostCCSwitchMode(next)
      setHostStatus(res.hostStatus)
      setProfiles(res.profiles)
      setNotice(
        next
          ? '已开启只读共享本机 ~/.cc-switch/cc-switch.db（mode=ro + query_only=ON，仅读取不写入；任务沙箱与写入仍严格隔离在 .provena/ 内）。'
          : '已关闭本机共享，切回仅使用 .provena/cc-switch/cc-switch.db 独立库。',
      )
    } catch (cause) {
      setError(errorMessage(cause))
    } finally {
      setBusy(false)
    }
  }

  async function handleProbe(p: CCSwitchProfile) {
    const key = `${p.appType}:${p.id}`
    setProbeMap((cur) => ({ ...cur, [key]: 'probing' }))
    try {
      const res = await probeCCSwitchProfile(p.appType, p.id)
      setProbeMap((cur) => ({ ...cur, [key]: res }))
    } catch (cause) {
      setProbeMap((cur) => ({ ...cur, [key]: { ok: false, latencyMs: 0, message: errorMessage(cause) } }))
    }
  }

  async function handleActivateIsolated(p: CCSwitchProfile) {
    setBusy(true)
    setError('')
    setNotice('')
    try {
      const res = await activateIsolatedCCSwitchDefault(p.appType, p.id)
      setNotice(res.message)
      await refreshAll()
    } catch (cause) {
      setError(errorMessage(cause))
    } finally {
      setBusy(false)
    }
  }

  async function handleDelete(p: CCSwitchProfile) {
    if (!window.confirm(`确认删除供应商档案「${p.name}」(${p.appType}/${p.id})？`)) return
    setBusy(true)
    setError('')
    try {
      await deleteCCSwitchProfile(p.appType, p.id)
      setProfiles((cur) => cur.filter((x) => !(x.id === p.id && x.appType === p.appType)))
      setNotice(`已删除档案「${p.name}」。`)
    } catch (cause) {
      setError(errorMessage(cause))
    } finally {
      setBusy(false)
    }
  }

  function startEditProfile(p?: CCSwitchProfile) {
    if (!p) {
      setDraft(emptyDraft())
    } else {
      setDraft({
        id: p.id,
        appType: p.appType === 'codex' ? 'codex' : 'claude',
        name: p.name,
        baseUrl: p.baseUrl ?? '',
        apiKey: '',
        keepApiKey: p.configured,
        model: p.model ?? '',
        authMode: p.authMode === 'oauth' ? 'oauth' : 'api_key',
        wireApi: p.wireApi === 'chat' ? 'chat' : 'responses',
        notes: p.notes ?? '',
      })
    }
    setShowEditor(true)
  }

  async function handleSaveProfile(e: FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError('')
    setNotice('')
    try {
      const payload: UpsertCCSwitchProfileInput = {
        id: draft.id.trim() || undefined,
        appType: draft.appType,
        name: draft.name.trim(),
        baseUrl: draft.baseUrl.trim(),
        apiKey: draft.apiKey.trim() || undefined,
        keepApiKey: draft.apiKey.trim() === '' && draft.keepApiKey,
        model: draft.model.trim(),
        authMode: draft.authMode,
        wireApi: draft.wireApi,
        notes: draft.notes.trim() || undefined,
      }
      const res = await upsertCCSwitchProfile(payload)
      const editedKey = `${res.profile.appType}:${res.profile.id}`
      setProbeMap((cur) => {
        if (!(editedKey in cur)) return cur
        const next = { ...cur }
        delete next[editedKey]
        return next
      })
      setProfiles(res.profiles)
      setGuidedProfileKey(editedKey)
      setShowEditor(false)
      setNotice(`已保存 CC-Switch 供应商档案「${res.profile.name}」（模型：${res.profile.model || '默认'}）。请点击「测试连接」并确认角色绑定后生效。`)
      await refreshAll()
      onReadinessChanged?.()
    } catch (cause) {
      setError(errorMessage(cause))
    } finally {
      setBusy(false)
    }
  }

  function updateRoute(role: ExecutorRole, patch: Partial<RoleRoute>) {
    setRoutes((cur) => cur.map((r) => (r.role === role ? { ...r, ...patch } : r)))
  }

  async function handleBindTargetRole(p: CCSwitchProfile) {
    setBusy(true)
    setError('')
    setNotice('')
    setRouteConflict('')
    try {
      const pid = targetProjectId || undefined
      const latest = await getExecutorRouting(pid)
      const hasProjectOverride = Boolean(pid && latest.routes.some((r) => r.scope === pid))
      const scopeToSave = hasProjectOverride && pid ? pid : 'global'

      const snapshotByRole = new Map(loadedRoutesSnapshot.map((r) => [r.role, routeSignature(r)]))
      const otherRoleChanged = latest.routes.some((r) => {
        if (r.role === effectiveRole) return false
        const prevSig = snapshotByRole.get(r.role)
        return prevSig !== undefined && prevSig !== routeSignature(r)
      })
      if (otherRoleChanged) {
        setRouteConflict(
          en
            ? 'Other role routes changed since this panel opened. Refresh the latest routes first so existing blind-review or role bindings are not overwritten.'
            : '检测到其余角色路由已变更，请先点击「刷新最新路由」核对后再确认绑定，避免无意覆盖已有盲审或其他角色配置。',
        )
        return
      }

      const engine: EngineKind = p.appType === 'codex' ? 'codex-cli' : 'claude-cli'
      const nextRoutes: RoleRoute[] = latest.routes.map((r) => {
        if (r.role !== effectiveRole) return r
        return {
          ...r,
          engine,
          profileId: p.id,
        }
      })
      const res = await saveExecutorRouting(scopeToSave, nextRoutes)
      setRoutes(res.routes)
      setLoadedRoutesSnapshot(res.routes)
      setBoundReadyToResume(true)
      const roleLabel = ROLE_META[effectiveRole]?.label ?? effectiveRole
      const scopeLabel = scopeToSave === 'global'
        ? (en ? 'global default' : '全局默认')
        : (en ? `project override (${targetProjectTitle || scopeToSave})` : `当前项目覆盖（${targetProjectTitle || scopeToSave}）`)
      setNotice(
        en
          ? `Bound "${p.name}" (${engine}) strictly to role "${roleLabel}" (${scopeLabel}); other roles and blind-review policy were preserved.`
          : `已仅将「${roleLabel}」（${scopeLabel}）绑定到档案「${p.name}」（${engine}），其余角色与盲审策略保持不变。`,
      )
      await refreshAll()
      onReadinessChanged?.()
    } catch (cause) {
      setError(errorMessage(cause))
    } finally {
      setBusy(false)
    }
  }

  async function handleSaveRoutes(override?: RoleRoute[], customMsg?: string) {
    setBusy(true)
    setError('')
    setNotice('')
    setRouteConflict('')
    try {
      const payload = (override ?? routes).map((r) => ({
        ...r,
        engine: (r.engine === 'claude-cli' || r.engine === 'codex-cli' ? r.engine : 'codex-cli') as EngineKind,
      }))
      const res = await saveExecutorRouting(activeScope, payload)
      setRoutes(res.routes)
      setLoadedRoutesSnapshot(res.routes)
      setNotice(customMsg ?? (activeScope === 'global' ? '已保存全局角色执行器路由并立即生效。' : '已保存当前项目角色执行器路由并立即生效。'))
      await refreshAll()
      onReadinessChanged?.()
    } catch (cause) {
      setError(errorMessage(cause))
    } finally {
      setBusy(false)
    }
  }

  async function handleApplyAllRoles(p: CCSwitchProfile) {
    const engine: EngineKind = p.appType === 'codex' ? 'codex-cli' : 'claude-cli'
    const nextRoutes = routes.map((r) => ({
      ...r,
      engine,
      profileId: p.id,
    }))
    setBusy(true)
    setError('')
    setNotice('')
    try {
      const res = await saveExecutorRouting('global', nextRoutes)
      setRoutes(res.routes)
      try {
        await activateIsolatedCCSwitchDefault(p.appType, p.id)
      } catch {
        // Non-fatal: per-task isolated projection already uses the saved route.
      }
      setNotice(`已一键将「${p.name}」（${engine} / ${p.model || '默认'}）设为全部 7 个角色主力模型并立即生效。`)
      await refreshAll()
    } catch (cause) {
      setError(errorMessage(cause))
    } finally {
      setBusy(false)
    }
  }

  function encodeProfileChoice(engine: EngineKind, profileId: string) {
    if (!profileId) return ''
    return `${engine}::${profileId}`
  }

  function decodeProfileChoice(val: string): { engine: EngineKind; profileId: string } | null {
    const idx = val.indexOf('::')
    if (idx <= 0) return null
    const eng = val.slice(0, idx)
    const pid = val.slice(idx + 2)
    if ((eng === 'claude-cli' || eng === 'codex-cli') && pid) {
      return { engine: eng, profileId: pid }
    }
    return null
  }

  function handleQuickPrimaryChange(val: string) {
    const picked = decodeProfileChoice(val)
    if (!picked) return
    const prevPrimary = routes.find((r) => r.role === 'workflow_execute')?.profileId
    setRoutes((cur) => cur.map((r) => {
      if (r.role === 'blind_review' && r.profileId && r.profileId !== prevPrimary) {
        return r
      }
      return { ...r, engine: picked.engine, profileId: picked.profileId }
    }))
  }

  function handleQuickReviewChange(val: string) {
    if (!val) {
      const primary = routes.find((r) => r.role === 'workflow_execute')
      if (!primary) return
      updateRoute('blind_review', { engine: primary.engine, profileId: primary.profileId })
      return
    }
    const picked = decodeProfileChoice(val)
    if (picked) {
      updateRoute('blind_review', { engine: picked.engine, profileId: picked.profileId })
    }
  }

  // Live heterogeneous blind-review cross-check in the routing matrix
  const selectableProfiles = profiles.filter((p) => {
    const pr = profileReadiness[`${p.appType}:${p.id}`]
    return pr ? pr.dispatchable : p.configured
  })
  const execRoute = routes.find((r) => r.role === 'workflow_execute')
  const reviewRoute = routes.find((r) => r.role === 'blind_review')
  const execReady = roleReadiness.workflow_execute
  const reviewReady = roleReadiness.blind_review
  const execProfile = profiles.find((p) => p.id === (execReady?.resolvedProfileId || execRoute?.profileId))
  const reviewProfile = profiles.find((p) => p.id === (reviewReady?.resolvedProfileId || reviewRoute?.profileId))
  const execModel = execProfile?.model?.trim().toLowerCase()
  const reviewModel = reviewProfile?.model?.trim().toLowerCase()
  const sameModelRisk = Boolean(execModel && reviewModel && execModel === reviewModel)

  const targetMeta = ROLE_META[effectiveRole] ?? { label: effectiveRole, desc: '' }
  const targetReady = roleReadiness[effectiveRole]
  const guidedProfile = profiles.find((p) => `${p.appType}:${p.id}` === guidedProfileKey) ?? profiles[0]
  const guidedKey = guidedProfile ? `${guidedProfile.appType}:${guidedProfile.id}` : ''
  const guidedProbe = guidedKey ? probeMap[guidedKey] : undefined
  const guidedReadiness = guidedKey ? profileReadiness[guidedKey] : undefined
  const guidedDispatchable = guidedReadiness ? guidedReadiness.dispatchable : Boolean(guidedProfile?.configured)

  const editorForm = showEditor ? (
    <form className="model-config-form" onSubmit={(e) => void handleSaveProfile(e)}>
      <h4 className="model-config-heading">{draft.id ? `编辑档案：${draft.id}` : '新增 CC-Switch 供应商档案'}</h4>
      <div className="model-config-grid">
        <div className="field">
          <label>CLI 类型</label>
          <select
            value={draft.appType}
            onChange={(e) => {
              const next = e.currentTarget.value === 'codex' ? 'codex' : 'claude'
              setDraft((d) => ({
                ...d,
                appType: next,
                baseUrl: d.baseUrl || (next === 'codex' ? 'https://api.openai.com/v1' : 'https://api.anthropic.com'),
              }))
            }}
          >
            <option value="claude">Claude CLI (Anthropic 协议)</option>
            <option value="codex">Codex CLI (OpenAI Responses/Chat)</option>
          </select>
        </div>
        <div className="field">
          <label>档案名称</label>
          <input required value={draft.name} onChange={(e) => setDraft({ ...draft, name: e.currentTarget.value })} placeholder="例如 Anthropic Official / 智谱中转" />
        </div>
        <div className="field">
          <label>接口地址 Base URL</label>
          <input required value={draft.baseUrl} onChange={(e) => setDraft({ ...draft, baseUrl: e.currentTarget.value })} placeholder="https://api.anthropic.com" />
        </div>
        <div className="field">
          <label>默认模型 ID</label>
          <input required value={draft.model} onChange={(e) => setDraft({ ...draft, model: e.currentTarget.value })} placeholder="claude-sonnet-4-6 / gpt-5.3-codex" />
        </div>
        <div className="field">
          <label>鉴权模式</label>
          <select value={draft.authMode} onChange={(e) => setDraft({ ...draft, authMode: e.currentTarget.value === 'oauth' ? 'oauth' : 'api_key' })}>
            <option value="api_key">API Key（走本地回环零明文代理）</option>
            <option value="oauth">官方 CLI OAuth 登录态</option>
          </select>
        </div>
        {draft.authMode === 'api_key' && (
          <div className="field">
            <label>API Key {draft.keepApiKey ? '（留空沿用已有密钥）' : ''}</label>
            <input
              type="password"
              autoComplete="off"
              value={draft.apiKey}
              onChange={(e) => setDraft({ ...draft, apiKey: e.currentTarget.value })}
              placeholder={draft.keepApiKey ? '已保存，留空不修改' : '输入服务商 API Key'}
            />
          </div>
        )}
        {draft.appType === 'codex' && (
          <div className="field">
            <label>Codex 协议栈（wire_api）</label>
            <select value={draft.wireApi} onChange={(e) => setDraft({ ...draft, wireApi: e.currentTarget.value === 'chat' ? 'chat' : 'responses' })}>
              <option value="responses">responses（OpenAI 官方/Codex 默认）</option>
              <option value="chat">chat（第三方 Chat Completions 兼容中转）</option>
            </select>
          </div>
        )}
      </div>
      <div className="model-config-actions">
        <button type="submit" className="button primary ccswitch-mini-btn" disabled={busy}>保存档案</button>
        <button type="button" className="button outline ccswitch-mini-btn" onClick={() => setShowEditor(false)}>取消</button>
      </div>
    </form>
  ) : null

  if (loading) {
    return <section className="ccswitch-plane"><p className="model-connection-note" role="status">{en ? 'Loading local model runtime…' : '正在加载内置双 CLI 执行器与 CC-Switch 控制面…'}</p></section>
  }

  return (
    <section className="ccswitch-plane" aria-label={en ? 'Model Connection & CC-Switch Control Plane' : '内置双 CLI 执行器与 CC-Switch 控制面'}>
      <div className="ccswitch-header">
        <div>
          <h3>{en ? 'Model Connection & Isolated Runtime' : '模型连接与 .provena 隔离运行时'}</h3>
          <p className="model-connection-note">
            {en
              ? 'API keys are stored only in local .provena/cc-switch/cc-switch.db and OAuth sessions in .provena/homes/ (excluded from workspace backup ZIPs; never modifies host ~/.cc-switch, ~/.claude, or ~/.codex).'
              : '手工保存的 API Key 仅存于本机隔离库 .provena/cc-switch/cc-switch.db，OAuth 登录态存于 .provena/homes/（均不包含在工作区备份 ZIP 内，绝不修改宿主机 ~/.cc-switch / ~/.claude / ~/.codex）。'}
          </p>
          <p className="model-connection-note">
            {en
              ? 'Data boundary: distinguishes local sandbox mount (mounted count ≠ transmitted count), explicit prompt items, on-demand CLI tool reads sent to your chosen model provider, and external web search.'
              : '资料发送边界：区分「本机沙箱可访问」（挂载量不等于实际外发量）、「明确放入请求」、「可能按工具调用发送」及「联网检索」。'}
          </p>
        </div>
        <button type="button" className="button outline ccswitch-mini-btn" disabled={busy} onClick={() => void refreshAll()}>
          {en ? 'Refresh Status' : '刷新状态'}
        </button>
      </div>

      {error && <p className="form-error" role="alert">{error}</p>}
      {routeConflict && (
        <div className="same-model-warning-box" role="alert">
          <p style={{ margin: '0 0 0.45rem', fontSize: '0.8rem' }}>{routeConflict}</p>
          <button type="button" className="button outline ccswitch-mini-btn" disabled={busy} onClick={() => void refreshAll()}>
            {en ? 'Refresh Latest Routes' : '刷新最新路由'}
          </button>
        </div>
      )}
      {notice && <p className="model-config-saved" role="status">{notice}</p>}

      {/* R3 First-Screen 3-Choice Entry */}
      <div className="ccswitch-quick-box" role="region" aria-label={en ? 'Quick setup choices' : '快速开始选项'} style={{ marginBlockEnd: '0.85rem' }}>
        <div className="ccswitch-actions" style={{ flexWrap: 'wrap', gap: '0.55rem' }}>
          <button
            type="button"
            className="button outline"
            onClick={() => {
              if (onResumeCaller) onResumeCaller()
              else setGuidedOpen(false)
            }}
          >
            {en ? 'Use Local Features First' : '先使用本地功能'}
          </button>
          <button
            type="button"
            className="button primary"
            aria-expanded={guidedOpen}
            onClick={() => setGuidedOpen((v) => !v)}
          >
            {en ? 'Connect a Model' : '连接一个模型'}
          </button>
          <button
            type="button"
            className="button outline"
            aria-expanded={advancedOpen}
            onClick={() => setAdvancedOpen((v) => !v)}
          >
            {en ? 'Advanced Settings' : '高级设置'}
          </button>
          {onResumeCaller && (boundReadyToResume || targetReady?.dispatchable) && (
            <button type="button" className="button primary" onClick={onResumeCaller}>
              {en ? 'Return to Original Action →' : '已完成配置，返回原操作 →'}
            </button>
          )}
        </div>
        <p className="model-connection-note" style={{ margin: '0.45rem 0 0' }}>
          {en
            ? 'Local manuscript editing, numerical comparison checks, paired statistical tests, and bundle export work offline without any model.'
            : '本地稿件编辑、数字比对检查、配对统计检验与导出审阅包均无需连接模型即可直接使用。'}
        </p>

        {guidedOpen && (
          <div style={{ marginBlockStart: '0.75rem', paddingBlockStart: '0.75rem', borderBlockStart: '1px solid var(--border-subtle, rgba(128,128,128,0.25))' }}>
            <div className="ccswitch-header" style={{ marginBlockEnd: '0.4rem' }}>
              <div>
                <strong>
                  {en
                    ? `Target Role: ${effectiveRole}`
                    : `目标角色：${targetMeta.label}（${effectiveRole}）`}
                </strong>
                {targetProjectId && (
                  <span className="model-connection-note" style={{ marginInlineStart: '0.5rem' }}>
                    {activeScope === targetProjectId
                      ? (en ? `Scope: Project override (${targetProjectTitle || targetProjectId})` : `生效范围：当前项目覆盖（${targetProjectTitle || targetProjectId}）`)
                      : (en ? `Scope: Global default (preserves other roles)` : '生效范围：全局默认（不覆盖其余角色与盲审模型）')}
                  </span>
                )}
              </div>
              <span className={`trace-pill ${targetReady?.dispatchable ? 'ok' : 'warn'}`}>
                {targetReady?.dispatchable
                  ? (en ? 'Ready to dispatch' : '当前角色可调度')
                  : `${en ? 'Missing: ' : '待补前提：'}${formatPrerequisites(targetReady?.prerequisites, en)}`}
              </span>
            </div>

            <div className="field">
              <label htmlFor="guided-target-profile">
                {en ? '1. Choose or add a provider profile' : '1. 选择或新增供应商档案（保存密钥或确认本地隔离登录）'}
              </label>
              <div className="ccswitch-actions" style={{ flexWrap: 'wrap', gap: '0.45rem' }}>
                <select
                  id="guided-target-profile"
                  value={guidedKey}
                  disabled={busy || profiles.length === 0}
                  onChange={(e) => {
                    setGuidedProfileKey(e.currentTarget.value)
                    setBoundReadyToResume(false)
                  }}
                >
                  {profiles.length === 0 && <option value="">{en ? '(No profiles yet — add one)' : '（尚无档案，请点击右侧新增）'}</option>}
                  {profiles.map((p) => {
                    const key = `${p.appType}:${p.id}`
                    const pr = profileReadiness[key]
                    const statusText = pr?.dispatchable
                      ? (en ? 'Ready' : '本机可调度')
                      : formatPrerequisites(pr?.prerequisites, en)
                    return (
                      <option key={`guided:${key}`} value={key}>
                        [{p.appType === 'codex' ? 'Codex CLI' : 'Claude CLI'}] {p.name}{p.model ? ` (${p.model})` : ''} — {statusText}
                      </option>
                    )
                  })}
                </select>
                {guidedProfile && (
                  <button type="button" className="button outline ccswitch-mini-btn" disabled={busy} onClick={() => startEditProfile(guidedProfile)}>
                    {en ? 'Fill Key / Edit Profile' : '填写密钥 / 编辑档案'}
                  </button>
                )}
                <button type="button" className="button outline ccswitch-mini-btn" disabled={busy} onClick={() => startEditProfile()}>
                  {en ? '+ New Profile' : '+ 新增档案'}
                </button>
              </div>
            </div>

            {!advancedOpen && editorForm}

            {guidedProfile && (
              <div className="ccswitch-actions" style={{ flexWrap: 'wrap', gap: '0.5rem', marginBlockStart: '0.55rem' }}>
                <button
                  type="button"
                  className="button outline ccswitch-mini-btn"
                  disabled={busy || guidedProbe === 'probing'}
                  onClick={() => void handleProbe(guidedProfile)}
                >
                  {guidedProbe === 'probing'
                    ? (en ? 'Testing…' : '2. 正在测试连接…')
                    : (en ? '2. Test Connection' : '2. 主动测试连接')}
                </button>
                <button
                  type="button"
                  className="button primary ccswitch-mini-btn"
                  disabled={busy || !guidedDispatchable}
                  onClick={() => void handleBindTargetRole(guidedProfile)}
                >
                  {en
                    ? `3. Bind Only to "${effectiveRole}"`
                    : `3. 确认仅绑定到「${targetMeta.label}」`}
                </button>
                {!guidedDispatchable && (
                  <span className="model-connection-note">
                    {en
                      ? `Complete prerequisites before binding: ${formatPrerequisites(guidedReadiness?.prerequisites, true)}`
                      : `完成前提后即可确认绑定：${formatPrerequisites(guidedReadiness?.prerequisites, false)}`}
                  </span>
                )}
              </div>
            )}

            {guidedProbe && guidedProbe !== 'probing' && (
              <p
                className={!guidedProbe.ok ? 'form-error' : guidedProbe.verification === 'passed' ? 'model-config-saved' : 'model-connection-note'}
                style={{ margin: '0.45rem 0 0', fontSize: '0.78rem' }}
              >
                {!guidedProbe.ok
                  ? `${en ? 'Test failed: ' : '测试未通过：'}${guidedProbe.message}`
                  : guidedProbe.verification === 'local_only'
                    ? `${en ? 'Local check (remote service not verified): ' : '本地检查（未验证远端服务）：'}${guidedProbe.message}`
                    : `${en ? `Remote connectivity verified (${guidedProbe.latencyMs}ms): ` : `远端连通已验证（${guidedProbe.latencyMs}ms）：`}${guidedProbe.message}`}
              </p>
            )}
          </div>
        )}
      </div>

      <details
        className="executor-subdetails"
        open={advancedOpen}
        onToggle={(e) => {
          if (e.target === e.currentTarget) setAdvancedOpen(e.currentTarget.open)
        }}
      >
        <summary>{en ? 'Advanced Settings: Runtime Status, Full Profile Pool & 7-Role Routing Matrix' : '高级设置：运行时组件状态、全部供应商档案池与 7 角色路由矩阵'}</summary>
        <div style={{ marginBlockStart: '0.75rem' }}>
          {/* Bundled runtime status strip */}
          {runtime && (
            <div className="ccswitch-runtime-strip" aria-label="内置运行时组件状态">
              {runtime.components.map((comp) => (
                <div key={comp.id} className="ccswitch-runtime-pill">
                  <div className="ccswitch-runtime-pill-top">
                    <strong>{comp.name}</strong>
                    <span className={`trace-pill ${comp.ready ? 'ok' : 'warn'}`}>
                      {comp.ready ? '就绪' : '未就绪'}
                    </span>
                  </div>
                  <span className="model-connection-note">
                    {SOURCE_LABELS[comp.source] || comp.source}
                    {comp.version ? ` · ${comp.version}` : ''}
                    {comp.source === 'bundled' && comp.checksumOk ? ' · SHA-256 ✓' : ''}
                  </span>
                </div>
              ))}
            </div>
          )}

          <div className="ccswitch-grid">
            {/* Left Column: CC-Switch Provider Profile Pool */}
            <div className="ccswitch-column">
              <div className="ccswitch-header">
                <h4>供应商档案池（{dispatchableProfiles}/{profiles.length} 可调度）</h4>
                <button type="button" className="button primary ccswitch-mini-btn" disabled={busy} onClick={() => startEditProfile()}>
                  + 新增档案
                </button>
              </div>

              {hostStatus && (
                <div className="ccswitch-host-bar">
                  <span>
                    <strong>.provena 物理隔离已启用</strong> · 当前生效库：<code>{hostStatus.activeDbPath || '.provena/cc-switch/cc-switch.db'}</code>
                    {hostStatus.hostExists
                      ? ` · 检测到本机 ~/.cc-switch（${hostStatus.hostProfiles} 条档案，仅只读访问）`
                      : ' · 独立配置：.provena/homes/'}
                  </span>
                  {hostStatus.hostExists && (
                    <div className="ccswitch-actions">
                      <button
                        type="button"
                        className="button outline ccswitch-mini-btn"
                        disabled={busy}
                        onClick={() => void handleImportHost()}
                        title="以只读模式将本机 ~/.cc-switch 档案拷贝到 .provena/cc-switch/cc-switch.db"
                      >
                        一键导入本机档案
                      </button>
                      <label style={{ display: 'inline-flex', alignItems: 'center', gap: '0.25rem', cursor: 'pointer' }}>
                        <input
                          type="checkbox"
                          checked={hostStatus.sharedMode}
                          disabled={busy}
                          onChange={(e) => void handleToggleShared(e.currentTarget.checked)}
                        />
                        只读共享本机数据
                      </label>
                    </div>
                  )}
                </div>
              )}

              {advancedOpen && editorForm}

          <ul className="ccswitch-profile-list">
            {profiles.map((p) => {
              const pKey = `${p.appType}:${p.id}`
              const probe = probeMap[pKey]
              const readiness = profileReadiness[pKey]
              const isDispatchable = readiness ? readiness.dispatchable : false
              const hasCreds = readiness
                ? !readiness.prerequisites.includes('missing_key')
                  && !readiness.prerequisites.includes('missing_login')
                  && !readiness.prerequisites.includes('missing_profile')
                : p.configured
              const statusLabel = isDispatchable
                ? (p.authMode === 'oauth' ? '本机可调度（OAuth 本地登录）' : '本机可调度')
                : formatPrerequisites(readiness?.prerequisites)
              return (
                <li key={pKey} className="ccswitch-profile-card">
                  <div className="ccswitch-profile-top">
                    <div className="trace-badges">
                      <strong>{p.name}</strong>
                      <span className="trace-pill accent">{p.appType}</span>
                      {(execReady?.resolvedProfileId ? execReady.resolvedProfileId === p.id && (execReady.engine === 'codex-cli' ? p.appType === 'codex' : p.appType === 'claude') : execRoute?.profileId === p.id) && (
                        <span className="trace-pill ok">当前主力</span>
                      )}
                      {p.source === 'host-shared-ro' && <span className="trace-pill">本机只读共享</span>}
                      <span className={`trace-pill ${isDispatchable ? 'ok' : hasCreds ? 'warn' : ''}`}>
                        {statusLabel}
                      </span>
                    </div>
                    <div className="ccswitch-actions">
                      {isDispatchable && (
                        <button
                          type="button"
                          className="button primary ccswitch-mini-btn"
                          disabled={busy}
                          onClick={() => void handleApplyAllRoles(p)}
                          title="一键将全部 7 个执行角色切换到此档案并立即生效"
                        >
                          一键设为全部角色主力
                        </button>
                      )}
                      <button type="button" className="button outline ccswitch-mini-btn" disabled={busy} onClick={() => startEditProfile(p)}>
                        {p.source === 'host-shared-ro' ? '另存到 .provena' : '编辑'}
                      </button>
                      <button type="button" className="button outline ccswitch-mini-btn" disabled={busy || probe === 'probing'} onClick={() => void handleProbe(p)}>
                        {probe === 'probing' ? '探测中…' : '测活'}
                      </button>
                      <button type="button" className="button outline ccswitch-mini-btn" disabled={busy || !hasCreds} onClick={() => void handleActivateIsolated(p)} title="仅写入 .provena/homes/ 隔离默认配置，不影响本机 CLI">
                        设为 .provena 默认
                      </button>
                      {p.source !== 'host-shared-ro' && (
                        <button type="button" className="button outline ccswitch-mini-btn" disabled={busy} onClick={() => void handleDelete(p)}>删除</button>
                      )}
                    </div>
                  </div>
                  <div className="ccswitch-profile-meta">
                    <span>ID: <code>{p.id}</code></span>
                    {p.model && <span>模型: <code>{p.model}</code></span>}
                    {p.apiKeyHint && <span>密钥: <code>{p.apiKeyHint}</code></span>}
                    {p.baseUrl && <span>端点: <code>{p.baseUrl}</code></span>}
                  </div>
                  {probe && probe !== 'probing' && (
                    <p
                      className={!probe.ok ? 'form-error' : probe.verification === 'passed' ? 'model-config-saved' : 'model-connection-note'}
                      style={{ margin: 0, fontSize: '0.74rem' }}
                    >
                      {!probe.ok
                        ? `探测未通过：${probe.message}`
                        : probe.verification === 'local_only'
                          ? `本地检查（未验证远端服务）：${probe.message}`
                          : `远端连通已验证（${probe.latencyMs}ms）：${probe.message}`}
                    </p>
                  )}
                </li>
              )
            })}
          </ul>
        </div>

        {/* Right Column: Quick 2-Step Allocation + Collapsible 6+1 Advanced Matrix */}
        <div className="ccswitch-column">
          <div className="ccswitch-header">
            <h4>模型路由分配（快速配置）</h4>
            <button type="button" className="button primary ccswitch-mini-btn" disabled={busy} onClick={() => void handleSaveRoutes()}>
              保存路由
            </button>
          </div>

          <div className="ccswitch-quick-box">
            <div className="field">
              <label htmlFor="quick-primary-profile">主力执行模型（写作 / 工作流 / 副驾驶 / 选区改稿 / 审修）</label>
              <select
                id="quick-primary-profile"
                value={execRoute ? encodeProfileChoice(execRoute.engine === 'claude-cli' ? 'claude-cli' : 'codex-cli', execRoute.profileId) : ''}
                onChange={(e) => handleQuickPrimaryChange(e.currentTarget.value)}
              >
                <option value="">（自动选择本机可调度档案）</option>
                {selectableProfiles.map((p) => {
                  const eng: EngineKind = p.appType === 'codex' ? 'codex-cli' : 'claude-cli'
                  return (
                    <option key={`primary:${p.appType}:${p.id}`} value={encodeProfileChoice(eng, p.id)}>
                      [{p.appType === 'codex' ? 'Codex CLI' : 'Claude CLI'}] {p.name}{p.model ? ` (${p.model})` : ''}
                    </option>
                  )
                })}
              </select>
              {execReady && (
                <p className="model-connection-note" style={{ margin: '0.25rem 0 0', fontSize: '0.75rem' }}>
                  {execReady.dispatchable
                    ? `实际调度：${execReady.engine} · 档案 ${execReady.resolvedProfileId}${execReady.model ? ` (${execReady.model})` : ''}`
                    : `当前未就绪：${formatPrerequisites(execReady.prerequisites)}`}
                </p>
              )}
            </div>
            <div className="field">
              <label htmlFor="quick-review-profile">独立异构盲审模型（可选，推荐与主力不同家族）</label>
              <select
                id="quick-review-profile"
                value={reviewRoute ? encodeProfileChoice(reviewRoute.engine === 'claude-cli' ? 'claude-cli' : 'codex-cli', reviewRoute.profileId) : ''}
                onChange={(e) => handleQuickReviewChange(e.currentTarget.value)}
              >
                <option value="">（沿用主力模型 · 盲审时确认临时放行）</option>
                {selectableProfiles.map((p) => {
                  const eng: EngineKind = p.appType === 'codex' ? 'codex-cli' : 'claude-cli'
                  return (
                    <option key={`review:${p.appType}:${p.id}`} value={encodeProfileChoice(eng, p.id)}>
                      [{p.appType === 'codex' ? 'Codex CLI' : 'Claude CLI'}] {p.name}{p.model ? ` (${p.model})` : ''}
                    </option>
                  )
                })}
              </select>
            </div>
          </div>

          {sameModelRisk && (
            <div className="same-model-warning-box" role="alert">
              <div className="same-model-warning-header">⚠ 异构盲审提醒：生成模型与盲审模型相同</div>
              <p style={{ margin: 0, fontSize: '0.78rem' }}>
                当前主体撰写与独立盲审均指向 <code>{reviewModel}</code>。发起盲审时系统将弹出醒目告警并允许显式确认临时放行，建议为盲审绑定另一家族模型。
              </p>
            </div>
          )}

          <details className="executor-subdetails">
            <summary>高级：自定义全部 7 个角色路由（含 Beast Mode、联网搜索与 Peer-MCP）</summary>
            <div className="ccswitch-route-list" style={{ marginBlockStart: '0.6rem' }}>
              {routes.map((route) => {
                const meta = ROLE_META[route.role] ?? { label: route.role, desc: '' }
                const effectiveEngine: EngineKind = route.engine === 'claude-cli' ? 'claude-cli' : 'codex-cli'
                const matchingProfiles = profiles.filter((p) => (
                  effectiveEngine === 'claude-cli' ? p.appType === 'claude' : p.appType === 'codex'
                ))
                return (
                  <div key={route.role} className="ccswitch-route-row" data-role={route.role}>
                    <div className="ccswitch-route-title">
                      <div className="trace-badges">
                        <strong>{meta.label}</strong>
                        <code>{route.role}</code>
                        {meta.badge && <span className="trace-pill accent">{meta.badge}</span>}
                      </div>
                    </div>
                    <p className="model-connection-note" style={{ margin: 0, fontSize: '0.73rem' }}>{meta.desc}</p>
                    <div className="ccswitch-route-controls">
                      <select
                        aria-label={`${meta.label} 执行器引擎`}
                        value={effectiveEngine}
                        onChange={(e) => updateRoute(route.role, { engine: e.currentTarget.value as EngineKind })}
                      >
                        {ENGINE_OPTIONS.map((opt) => (
                          <option key={opt.value} value={opt.value}>{opt.label}</option>
                        ))}
                      </select>
                      <select
                        aria-label={`${meta.label} 供应商档案`}
                        value={route.profileId}
                        onChange={(e) => updateRoute(route.role, { profileId: e.currentTarget.value })}
                      >
                        <option value="">{route.role === 'deep_execute' ? '（未单独配置 · 自动沿用主体撰写）' : '（自动匹配已配置档案）'}</option>
                        {matchingProfiles.map((p) => {
                          const pr = profileReadiness[`${p.appType}:${p.id}`]
                          const suffix = pr && !pr.dispatchable ? ` [${formatPrerequisites(pr.prerequisites)}]` : ''
                          return (
                            <option key={`${p.appType}:${p.id}`} value={p.id}>
                              {p.name}{p.model ? ` (${p.model})` : ''}{suffix}
                            </option>
                          )
                        })}
                      </select>
                      <input
                        type="number"
                        min={1}
                        max={60}
                        aria-label={`${meta.label} 最大轮数`}
                        value={route.maxTurns}
                        onChange={(e) => updateRoute(route.role, { maxTurns: Math.max(1, Number(e.currentTarget.value) || 1) })}
                        title="CLI 最大代理步数 maxTurns"
                      />
                    </div>
                    <div className="ccswitch-route-flags">
                      <label>
                        <input
                          type="checkbox"
                          checked={route.allowWebSearch}
                          onChange={(e) => updateRoute(route.role, { allowWebSearch: e.currentTarget.checked })}
                        />
                        允许 CLI 联网搜索（出沙箱 3 源 2/3 验真）
                      </label>
                      <label>
                        <input
                          type="checkbox"
                          checked={route.enablePeerMcp}
                          onChange={(e) => updateRoute(route.role, { enablePeerMcp: e.currentTarget.checked })}
                        />
                        步内异构审稿 MCP 桥（≤2 次/步）
                      </label>
                    </div>
                  </div>
                )
              })}
            </div>
          </details>
        </div>
      </div>
        </div>
      </details>
    </section>
  )
}
