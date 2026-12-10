import { useEffect, useId, useRef, useState } from 'react'
import type { FormEvent } from 'react'
import { t, useLocale } from './i18n'
import {
  connectionModelLabels,
  discoverAvailableModels,
  readModelConnection,
  saveModelConnectionConfig,
  testModelConnection,
} from './modelConnectionApi'
import type {
  ConnectionModelId,
  DiscoveredModel,
  ModelCapabilityCatalog,
  ModelConnectionStatus,
  ModelDiscoverResult,
} from './modelConnectionApi'
import { errorMessage } from './projects'
import { ExecutorRoutingConsole } from './ExecutorRoutingConsole'
import './model-connection.css'

type ConfigState = { kind: 'loading' } | { kind: 'ready'; status: ModelConnectionStatus } | { kind: 'error'; message: string }
type TestState = { kind: 'testing' | 'success' } | { kind: 'error'; message: string }
type SaveState = { kind: 'saving' } | { kind: 'saved'; message: string } | { kind: 'error'; message: string }
type DiscoverState =
  | { kind: 'probing' }
  | { kind: 'ready'; report: ModelDiscoverResult }
  | { kind: 'error'; message: string }

export function ModelConnection() {
  const locale = useLocale()
  const [open, setOpen] = useState(false)
  return <details className="model-connection" onToggle={(event) => {
    if (event.target === event.currentTarget) setOpen(event.currentTarget.open)
  }}>
    <summary>{t(locale, 'section.modelConnection')}</summary>
    {open && <ConnectionDetails />}
  </details>
}

function sameBaseOrigin(a?: string, b?: string): boolean {
  if (!a || !b) return false
  try {
    const ua = new URL(a.trim())
    const ub = new URL(b.trim())
    return ua.protocol === ub.protocol && ua.host.toLowerCase() === ub.host.toLowerCase()
  } catch {
    return false
  }
}

function formatLatency(ms?: number) {
  if (!ms || ms <= 0) return ''
  return ms >= 1000 ? `${(ms / 1000).toFixed(1)}s` : `${ms}ms`
}

function ConnectionDetails() {
  const locale = useLocale()
  const id = useId()
  const testErrorId = `${id}-error`
  const [config, setConfig] = useState<ConfigState>({ kind: 'loading' })
  const [reload, setReload] = useState(0)
  const [result, setResult] = useState<TestState>()
  const [saveState, setSaveState] = useState<SaveState>()
  const [confirmClear, setConfirmClear] = useState(false)
  const [discoverState, setDiscoverState] = useState<DiscoverState>()
  const [onlyAvailable, setOnlyAvailable] = useState(true)
  const [baseUrl, setBaseUrl] = useState('')
  const [apiKey, setApiKey] = useState('')
  const [modelName, setModelName] = useState('')
  const [reasoningEffort, setReasoningEffort] = useState('')
  const [modelId, setModelId] = useState<ConnectionModelId>('default')
  const activeTest = useRef<AbortController | null>(null)
  const activeSave = useRef<AbortController | null>(null)
  const activeDiscover = useRef<AbortController | null>(null)
  const options = config.kind === 'ready' ? config.status.modelOptions ?? [] : []
  const selected = options.find((option) => option.id === modelId) ?? options[0]
  const modelInfo = selected ?? (config.kind === 'ready' ? config.status : undefined)
  const vision = selected?.id === 'vision'
  const generation = selected?.id === 'image'

  useEffect(() => {
    const controller = new AbortController()
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(10_000)])
    void readModelConnection(signal).then((status) => {
      if (!controller.signal.aborted) {
        setConfig({ kind: 'ready', status })
        setBaseUrl(status.baseUrl ?? '')
        setModelName(status.model ?? '')
        setReasoningEffort(status.reasoningEffort ?? '')
      }
    }).catch((cause: unknown) => {
      if (!controller.signal.aborted) {
        setConfig({ kind: 'error', message: signal.aborted ? '读取模型配置超时，请重试。' : errorMessage(cause) })
      }
    })
    return () => controller.abort()
  }, [reload])

  useEffect(() => () => {
    activeTest.current?.abort()
    activeSave.current?.abort()
    activeDiscover.current?.abort()
  }, [])

  async function applyConfig(nextBaseUrl: string, nextModelName: string) {
    if (config.kind !== 'ready' || activeSave.current) return
    const trimmedBase = nextBaseUrl.trim()
    const trimmedKey = apiKey.trim()
    let isLoopback = false
    try {
      const host = new URL(trimmedBase).hostname.toLowerCase()
      isLoopback = host === 'localhost' || host === '::1' || host === '[::1]' || /^127(?:\.\d{1,3}){3}$/.test(host)
    } catch { /* invalid URL will be validated on submit */ }
    const canReuseKey = trimmedKey === '' && !!config.status.hasApiKey && sameBaseOrigin(trimmedBase, config.status.baseUrl)
    if (trimmedKey === '' && config.status.hasApiKey && !canReuseKey && !isLoopback) {
      setSaveState({ kind: 'error', message: '接口地址已更换，为防止泄露原密钥，请重新填写新服务商的 API 密钥。' })
      return
    }
    const controller = new AbortController()
    activeSave.current = controller
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(10_000)])
    setSaveState({ kind: 'saving' })
    setConfirmClear(false)
    setResult(undefined)
    try {
      const updated = await saveModelConnectionConfig({
        baseUrl: trimmedBase,
        apiKey: trimmedKey,
        model: nextModelName.trim(),
        reasoningEffort: reasoningEffort.trim(),
        keepApiKey: canReuseKey,
      }, signal)
      signal.throwIfAborted()
      setConfig({ kind: 'ready', status: updated })
      setBaseUrl(updated.baseUrl ?? '')
      setModelName(updated.model ?? '')
      setReasoningEffort(updated.reasoningEffort ?? '')
      setApiKey('')
      const persistHint = updated.persisted ? '（已同步写入本地启动脚本）' : '（当前服务会话内生效）'
      setSaveState({ kind: 'saved', message: `已将默认模型设为 ${updated.model || nextModelName.trim()} 并立即生效${persistHint}。` })
    } catch (cause) {
      if (!controller.signal.aborted) {
        setSaveState({ kind: 'error', message: signal.aborted ? '保存配置超时，请重试。' : errorMessage(cause) })
      }
    } finally {
      activeSave.current = null
    }
  }

  async function saveConfig(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    await applyConfig(baseUrl, modelName)
  }

  async function clearConfig() {
    if (config.kind !== 'ready' || activeSave.current) return
    const controller = new AbortController()
    activeSave.current = controller
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(10_000)])
    setSaveState({ kind: 'saving' })
    setConfirmClear(false)
    setResult(undefined)
    try {
      const updated = await saveModelConnectionConfig({
        baseUrl: '',
        apiKey: '',
        model: '',
        reasoningEffort: '',
        keepApiKey: false,
      }, signal)
      signal.throwIfAborted()
      setConfig({ kind: 'ready', status: updated })
      setBaseUrl('')
      setApiKey('')
      setModelName('')
      setReasoningEffort('')
      setDiscoverState(undefined)
      const persistHint = updated.persisted ? '并同步清理了本地启动脚本' : '（当前服务会话内已生效）'
      setSaveState({ kind: 'saved', message: `已清空模型配置${persistHint}。` })
    } catch (cause) {
      if (!controller.signal.aborted) {
        setSaveState({ kind: 'error', message: signal.aborted ? '清空配置超时，请重试。' : errorMessage(cause) })
      }
    } finally {
      activeSave.current = null
    }
  }

  async function runDiscover(probeAll: boolean) {
    if (config.kind !== 'ready' || activeDiscover.current) return
    const trimmedBase = baseUrl.trim()
    if (!trimmedBase) {
      setDiscoverState({ kind: 'error', message: '请先填写接口地址（例如 https://api.example.com/v1）。' })
      return
    }
    const trimmedKey = apiKey.trim()
    let isLoopback = false
    try {
      const host = new URL(trimmedBase).hostname.toLowerCase()
      isLoopback = host === 'localhost' || host === '::1' || host === '[::1]' || /^127(?:\.\d{1,3}){3}$/.test(host)
    } catch { /* backend validates URL format */ }
    const canReuseKey = trimmedKey === '' && !!config.status.hasApiKey && sameBaseOrigin(trimmedBase, config.status.baseUrl)
    if (trimmedKey === '' && config.status.hasApiKey && !canReuseKey && !isLoopback) {
      setDiscoverState({ kind: 'error', message: '接口地址已更换，为防止泄露原密钥，请重新填写新服务商的 API 密钥后再探测。' })
      return
    }
    const controller = new AbortController()
    activeDiscover.current = controller
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(probeAll ? 95_000 : 20_000)])
    setDiscoverState({ kind: 'probing' })
    setSaveState(undefined)
    setConfirmClear(false)
    try {
      const report = await discoverAvailableModels({
        baseUrl: trimmedBase,
        apiKey: trimmedKey,
        reasoningEffort: reasoningEffort.trim(),
        keepApiKey: canReuseKey,
        probeAll,
        maxProbe: probeAll ? 20 : undefined,
      }, signal)
      signal.throwIfAborted()
      setDiscoverState({ kind: 'ready', report })
      if (report.resolvedBaseUrl && report.resolvedBaseUrl !== trimmedBase) {
        setBaseUrl(report.resolvedBaseUrl)
      }
      const available = report.models.filter((item) => item.status === 'available')
      setOnlyAvailable(available.length > 0)
      const preferred = available[0] ?? report.models[0]
      if (preferred && !report.models.some((item) => item.id === modelName.trim())) {
        setModelName(preferred.id)
      }
    } catch (cause) {
      if (!controller.signal.aborted) {
        setDiscoverState({ kind: 'error', message: signal.aborted ? '探测可用模型超时，请重试。' : errorMessage(cause) })
      }
    } finally {
      activeDiscover.current = null
    }
  }

  function cancelDiscover() {
    activeDiscover.current?.abort()
    activeDiscover.current = null
    setDiscoverState(undefined)
  }

  async function test() {
    if (config.kind !== 'ready' || !config.status.configured || activeTest.current) return
    const controller = new AbortController()
    activeTest.current = controller
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(generation ? 125_000 : 35_000)])
    setResult({ kind: 'testing' })
    try {
      await testModelConnection(selected?.id, signal)
      signal.throwIfAborted()
      setResult({ kind: 'success' })
    } catch (cause) {
      if (!controller.signal.aborted) {
        setResult({ kind: 'error', message: signal.aborted ? '测试连接超时，请重试。' : errorMessage(cause) })
      }
    } finally {
      activeTest.current = null
    }
  }

  const busy = saveState?.kind === 'saving' || discoverState?.kind === 'probing'
  const discoveredModels: DiscoveredModel[] = discoverState?.kind === 'ready' ? discoverState.report.models : []
  const availableModels = discoveredModels.filter((item) => item.status === 'available')
  const visibleModels = onlyAvailable && availableModels.length > 0 ? availableModels : discoveredModels

  return <div className="model-connection-body">
    <ExecutorRoutingConsole />
    <details className="model-capability-catalog">
      <summary>兼容单网关快速配置（自动同步至 CC-Switch 默认档案）</summary>
      <div className="model-catalog-body">
    <p className="model-connection-note">
      填写接口地址与 API 密钥后，点击「仅拉取模型列表」或「拉取并测活（前 20 个）」即可获取可用模型，直接点选即可使用。
    </p>
    {config.kind === 'loading' && <p className="model-connection-note" role="status">正在读取模型配置…</p>}
    {config.kind === 'error' && <>
      <p className="form-error" role="alert">{config.message}</p>
      <button className="button outline" type="button" onClick={() => {
        setConfig({ kind: 'loading' })
        setReload((value) => value + 1)
      }}>重试读取配置</button>
    </>}
    {config.kind === 'ready' && config.status.canConfigure && <form className="model-config-form" onSubmit={(event) => void saveConfig(event)}>
      <h3 className="model-config-heading">API 接口配置</h3>
      <p className="model-connection-note">
        配置保存后将自动写入本地启动配置并立即热更新生效，无需手动重启服务。
      </p>
      <div className="model-config-grid">
        <div className="field">
          <label htmlFor={`${id}-base-url`}>接口地址</label>
          <input id={`${id}-base-url`} type="url" value={baseUrl} placeholder="https://api.example.com/v1"
            disabled={busy} autoComplete="off"
            onChange={(event) => setBaseUrl(event.currentTarget.value)} required />
        </div>
        <div className="field">
          <label htmlFor={`${id}-api-key`}>API 密钥</label>
          <input id={`${id}-api-key`} type="password" value={apiKey}
            placeholder={config.status.hasApiKey && sameBaseOrigin(baseUrl, config.status.baseUrl)
              ? '已配置密钥（留空则保持不变）'
              : 'sk-...（本地服务可留空）'}
            disabled={busy} autoComplete="new-password"
            onChange={(event) => setApiKey(event.currentTarget.value)} />
        </div>
        <div className="field">
          <label htmlFor={`${id}-model-name`}>默认模型</label>
          <input id={`${id}-model-name`} type="text" value={modelName} placeholder="点击下方「仅拉取模型列表」或「拉取并测活」后点选，或手动输入"
            disabled={busy} autoComplete="off"
            onChange={(event) => setModelName(event.currentTarget.value)} required />
        </div>
        <div className="field">
          <label htmlFor={`${id}-reasoning-effort`}>推理档（可选）</label>
          <input id={`${id}-reasoning-effort`} type="text" value={reasoningEffort} placeholder="留空默认，或填 low / medium / high"
            disabled={busy} autoComplete="off"
            onChange={(event) => setReasoningEffort(event.currentTarget.value)} />
        </div>
      </div>
      <div className="model-config-actions">
        <button className="button outline" type="button" disabled={busy || baseUrl.trim() === ''}
          onClick={() => void runDiscover(false)}>
          仅拉取模型列表
        </button>
        <button className="button outline" type="button" disabled={busy || baseUrl.trim() === ''}
          onClick={() => void runDiscover(true)}>
          {discoverState?.kind === 'probing' ? '正在探测并测试模型…' : '拉取并测活（前 20 个）'}
        </button>
        {discoverState?.kind === 'probing' && <button className="button outline" type="button" onClick={cancelDiscover}>取消探测</button>}
        <button className="button primary" type="submit" disabled={busy || baseUrl.trim() === '' || modelName.trim() === ''}>
          {saveState?.kind === 'saving' ? '正在保存…' : '保存并生效'}
        </button>
        {config.status.configured && (confirmClear ? <>
          <button className="button outline" type="button" style={{ color: 'var(--error)', borderColor: 'var(--error)' }}
            disabled={busy} onClick={() => void clearConfig()}>确认清空</button>
          <button className="button outline" type="button" disabled={busy}
            onClick={() => setConfirmClear(false)}>取消</button>
        </> : <button className="button outline" type="button" disabled={busy}
          onClick={() => setConfirmClear(true)}>清空配置</button>)}
      </div>
      {saveState?.kind === 'saved' && <p className="model-config-saved" role="status">{saveState.message}</p>}
      {saveState?.kind === 'error' && <p className="form-error" role="alert">{saveState.message}</p>}

      {discoverState && <div className="model-discover-panel">
        <div className="model-discover-header">
          <h4>可用模型测试与选择</h4>
          {discoverState.kind === 'ready' && discoverState.report.total > 0 && <div className="model-discover-filters">
            <button type="button" className={`model-discover-filter${onlyAvailable ? ' active' : ''}`}
              disabled={availableModels.length === 0}
              onClick={() => setOnlyAvailable(true)}>
              仅看可用（{discoverState.report.availableCount}）
            </button>
            <button type="button" className={`model-discover-filter${!onlyAvailable ? ' active' : ''}`}
              onClick={() => setOnlyAvailable(false)}>
              全部（{discoverState.report.total}）
            </button>
          </div>}
        </div>

        {discoverState.kind === 'probing' && <p className="model-connection-note" role="status">
          正在请求网关模型列表并并发测试每个模型的流式回复，请稍候…
        </p>}

        {discoverState.kind === 'error' && <p className="form-error" role="alert">{discoverState.message}</p>}

        {discoverState.kind === 'ready' && <>
          <p className="model-connection-note" role="status">
            共发现 <strong>{discoverState.report.total}</strong> 个模型，已实测 <strong>{discoverState.report.tested}</strong> 个，
            其中 <strong>{discoverState.report.availableCount}</strong> 个可用。
            {discoverState.report.autoCompletedV1 && <> 已自动补全接口路径为 <code>{discoverState.report.resolvedBaseUrl}</code>。</>}
          </p>
          {discoverState.report.total === 0
            ? <p className="model-connection-note">网关返回了空模型列表，请手动填写模型名称。</p>
            : <ul className="model-discover-list">
              {visibleModels.map((item) => {
                const isSelected = modelName.trim() === item.id
                const isCurrentActive = config.status.configured && config.status.model === item.id
                const isAvailable = item.status === 'available'
                const latency = formatLatency(item.latencyMs)
                return <li key={item.id} className={`model-discover-item status-${item.status}${isSelected ? ' selected' : ''}`}>
                  <div className="model-discover-info">
                    <span className="model-discover-name"><bdi>{item.id}</bdi></span>
                    <span className={`model-discover-badge status-${item.status}`}>
                      {isAvailable ? `可用${latency ? ` · ${latency}` : ''}`
                        : item.status === 'skipped' ? '未测活'
                          : item.status === 'untested' ? '未测试'
                            : `不可用${item.message ? ` · ${item.message}` : ''}`}
                    </span>
                    {isCurrentActive && <span className="model-discover-badge status-current">当前生效</span>}
                  </div>
                  <div className="model-discover-item-actions">
                    <button type="button" className="button outline model-discover-btn" disabled={busy}
                      onClick={() => setModelName(item.id)}>
                      {isSelected ? '已选中' : '选中'}
                    </button>
                    {(isAvailable || item.status === 'untested' || item.status === 'skipped') && <button type="button" className="button primary model-discover-btn" disabled={busy}
                      onClick={() => {
                        const targetBase = discoverState.report.resolvedBaseUrl || baseUrl
                        setBaseUrl(targetBase)
                        setModelName(item.id)
                        void applyConfig(targetBase, item.id)
                      }}>
                      选用并生效
                    </button>}
                  </div>
                </li>
              })}
            </ul>}
        </>}
      </div>}
    </form>}
    {config.kind === 'ready' && (config.status.configured ? <>
      {options.length > 1 && <div className="field model-connection-role">
        <label htmlFor={`${id}-role`}>模型用途</label>
        <select id={`${id}-role`} value={selected?.id} disabled={result?.kind === 'testing'} onChange={(event) => {
          const option = options.find(({ id }) => id === event.currentTarget.value)
          if (option) {
            setModelId(option.id)
            setResult(undefined)
          }
        }}>
          {options.map(({ id }) => <option key={id} value={id}>{connectionModelLabels[id]}</option>)}
        </select>
      </div>}
      <dl className="model-connection-settings">
        <div><dt>当前模型</dt><dd><bdi>{modelInfo?.model || '未提供'}</bdi></dd></div>
        {generation
          ? <div><dt>图片质量</dt><dd><bdi>{selected?.imageQuality}</bdi></dd></div>
          : <div><dt>推理档</dt><dd><bdi>{modelInfo?.reasoningEffort || '默认'}</bdi></dd></div>}
      </dl>
      <p className="model-connection-note">{generation
        ? '测试会生成一张 1024 × 1024 的 PNG 并检查文件。'
        : vision ? '测试会发送内置方块图，核对模型读取的数量。'
          : '测试会发送一条固定消息，验证所选模型的文本流式回复。'}</p>
      <button className="button outline" type="button" disabled={result?.kind === 'testing'}
        aria-describedby={result?.kind === 'error' ? testErrorId : undefined} onClick={() => void test()}>{t(locale, 'section.modelTest')}</button>
      {result?.kind === 'testing' && <p className="model-connection-note" role="status">正在测试连接…</p>}
      {result?.kind === 'success' && <p role="status">{generation ? '测试通过，已收到合格的 PNG。'
        : vision ? '测试通过，模型已读出图中方块的数量。' : '模型连接正常。'}</p>}
      {result?.kind === 'error' && <p className="form-error" id={testErrorId} role="alert">{result.message}</p>}
    </> : <p className="model-connection-note" role="status">{t(locale, 'section.modelUnconfigured')}</p>)}
    {config.kind === 'ready' && config.status.catalog && <CapabilityCatalog catalog={config.status.catalog} />}
      </div>
    </details>
  </div>
}

const catalogStatusLabels = {
  configured: '已配置',
  inherited: '继承全局默认',
  unconfigured: '未配置',
}

const capabilityLabels = {
  text: '文本处理',
  vision: '图像识别',
  image: '图片生成',
}

const limitLabels: Readonly<Record<string, string>> = {
  conversationTime: '对话回复时限',
  conversationInput: '对话输入上限',
  conversationOutput: '对话输出上限',
  workflowStepTime: '工作流单步时限',
  reviewTime: '审稿时限',
  reviewSource: '审稿原稿大小上限',
  automaticReviewTime: '多轮审稿时限',
  automaticReviewRounds: '多轮审稿轮数上限',
  editTime: '改稿时限',
  editSelection: '改稿选区大小上限',
  visionTime: '视觉识别时限',
  visionImageBytes: '识别图片文件大小上限',
  visionImageEdge: '识别图片单边长度上限',
  visionImagePixels: '识别图片总像素上限',
  imageTime: '图片生成时限',
  imageBytes: '生成图片文件大小上限',
}

const limitUnits = { seconds: '秒', bytes: '字节', count: '次', pixels: '像素' }
const catalogNumber = new Intl.NumberFormat('zh-CN')

function CapabilityCatalog({ catalog }: { catalog: ModelCapabilityCatalog }) {
  const locale = useLocale()
  return <details className="model-capability-catalog">
    <summary>{t(locale, 'section.modelCapabilityCatalog')}</summary>
    <div className="model-catalog-body">
      <p className="model-connection-note">目录显示服务端配置与技术上限。连通性以「测试连接」结果为准。</p>
      <h2>模型角色</h2>
      <ul className="model-catalog-roles">
        {catalog.roles.map((role) => <li key={role.id} data-model-role={role.id} data-model-status={role.status}>
          <p className="model-catalog-role-heading">
            <strong>{connectionModelLabels[role.id]}</strong>
            <span>{catalogStatusLabels[role.status]}</span>
          </p>
          <dl className="model-catalog-settings">
            <div><dt>用途</dt><dd>{capabilityLabels[role.capability]}</dd></div>
            {role.model && <div><dt>模型</dt><dd><bdi>{role.model}</bdi></dd></div>}
            {role.reasoningEffort && <div><dt>推理档</dt><dd><bdi>{role.reasoningEffort}</bdi></dd></div>}
            {role.imageQuality && <div><dt>图片质量</dt><dd><bdi>{role.imageQuality}</bdi></dd></div>}
            <div><dt>连接测试时限</dt><dd>{catalogNumber.format(role.testSeconds)} 秒</dd></div>
          </dl>
        </li>)}
      </ul>
      <h2>模板默认模型</h2>
      <dl className="model-catalog-facts">
        {catalog.templateDefaults.map(({ templateId, label, modelId }) => {
          const role = catalog.roles.find(({ id }) => id === modelId)
          return <div key={templateId} data-template-id={templateId}>
            <dt>{label}</dt>
            <dd>{connectionModelLabels[modelId]} · {role?.model ? <bdi>{role.model}</bdi> : '未配置'}</dd>
          </div>
        })}
      </dl>
      <h2>技术上限</h2>
      <dl className="model-catalog-facts">
        {catalog.limits.map(({ id, value, unit }) => <div key={id} data-limit-id={id}>
          <dt>{Object.hasOwn(limitLabels, id) ? limitLabels[id] : id}</dt>
          <dd>{catalogNumber.format(value)} {unit === 'count' && id === 'automaticReviewRounds' ? '轮' : limitUnits[unit]}</dd>
        </div>)}
      </dl>
    </div>
  </details>
}
