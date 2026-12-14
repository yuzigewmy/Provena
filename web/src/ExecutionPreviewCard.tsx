import { useLocale, workflowStepTitle } from './i18n'
import type { ExecutionPreview } from './workflow'

function formatPauseReason(reason: string | undefined, en: boolean): string {
  switch (reason) {
    case 'STEP_BY_STEP_REVIEW':
      return en ? 'Pauses for step-by-step approval' : '逐步确认必停'
    case 'HARD_CHECKPOINT':
      return en ? 'Pauses at template checkpoint' : '模板检查点必停'
    case 'WAITING_TOPIC_CHOICE':
      return en ? 'Pauses for topic selection' : '入围选题确认必停'
    case 'TURN_CONFIRM_ALL':
      return en ? 'Pauses per turn confirmation policy' : '按对话逐步确认必停'
    case 'RANGE_COMPLETED':
      return en ? 'Stops at selected step range' : '本次设定终点停步'
    default:
      return en ? 'Pauses for confirmation' : '等待人工确认'
  }
}

export function ExecutionPreviewCard({
  preview,
  loading = false,
  differences,
  compact = false,
}: {
  preview: ExecutionPreview | null
  loading?: boolean
  differences?: readonly string[]
  compact?: boolean
}) {
  const locale = useLocale()
  const en = locale === 'en'

  if (loading && !preview) {
    return (
      <div className="workflow-bridge-banner" role="status">
        <span className="workflow-note">{en ? 'Computing execution & data scope preview…' : '正在生成执行审批与资料授权范围预览…'}</span>
      </div>
    )
  }
  if (!preview) return null

  return (
    <section
      className={`workflow-bridge-banner${differences?.length ? ' warn' : ''}`}
      aria-label={en ? 'Execution Approval & Context Scope Preview' : '执行审批与授权范围预览'}
      style={{ flexDirection: 'column', alignItems: 'stretch', gap: '0.5rem' }}
    >
      {differences && differences.length > 0 && (
        <div className="form-error" role="alert" style={{ margin: 0 }}>
          <strong>
            {en
              ? 'Context or model route changed since preview — please review the updated scope below and confirm again:'
              : '启动前检测到路由或项目资料已发生变更（已阻止静默扩大范围），请核对以下差异后重新确认启动：'}
          </strong>
          <ul style={{ margin: '0.25rem 0 0', paddingInlineStart: '1.2rem' }}>
            {differences.map((diff, idx) => (
              <li key={idx}>{diff}</li>
            ))}
          </ul>
        </div>
      )}

      <div style={{ display: 'flex', flexWrap: 'wrap', justifyContent: 'space-between', gap: '0.4rem', alignItems: 'center' }}>
        <strong>
          {en ? 'Pre-Run Scope & Pause Preview' : '启动前执行与外发范围预览'}
        </strong>
        <span className="workflow-note" style={{ margin: 0 }}>
          {en ? 'Role' : '角色'} <code>{preview.role}</code>
          {preview.model ? <> · {en ? 'Model' : '模型'} <code>{preview.model}</code></> : null}
          {preview.profileId ? <> ({preview.profileId})</> : null}
          {' · '}
          {preview.webSearch
            ? (en ? 'Web search: ON' : '联网检索：开启')
            : (en ? 'Web search: OFF' : '联网检索：已禁用')}
          {' · '}
          {preview.peerEnabled
            ? (en ? 'Peer review MCP: ON' : '步内同伴审稿：开启')
            : (en ? 'Peer review MCP: OFF' : '步内同伴审稿：关闭')}
        </span>
      </div>

      <div className="workflow-note" style={{ margin: 0 }}>
        <span>
          {en
            ? `Sandbox disk-readable items (${preview.accessibleItems.length}): `
            : `本机沙箱磁盘可读（共 ${preview.accessibleItems.length} 项，供 CLI 工具按需读取）：`}
        </span>
        {preview.accessibleItems.length === 0 ? (
          <strong>{en ? 'None (0 project files mounted)' : '零项目文件挂载（0 项）'}</strong>
        ) : (
          <span>
            {preview.accessibleItems.slice(0, compact ? 3 : 6).map((item) => (
              item.versionId ? `${item.label}@${item.versionId.slice(0, 8)}` : item.label
            )).join(en ? ', ' : '、')}
            {preview.accessibleItems.length > (compact ? 3 : 6)
              ? (en ? ` (+${preview.accessibleItems.length - (compact ? 3 : 6)} more)` : ` 等 ${preview.accessibleItems.length} 项`)
              : ''}
          </span>
        )}
      </div>

      <div className="workflow-note" style={{ margin: 0 }}>
        <span>
          {en
            ? `Explicitly placed in prompt (${preview.promptItems.length}): `
            : `明确放入请求提示词（共 ${preview.promptItems.length} 项）：`}
        </span>
        <span>
          {preview.promptItems.map((item) => item.label).join(en ? ', ' : '、')}
        </span>
      </div>

      {!compact && (
        <details className="workflow-artifact-history" style={{ margin: 0 }}>
          <summary>
            {en
              ? `Step approval plan (${preview.steps.filter((s) => s.willPause).length} scheduled pause(s)) & expected outputs (${preview.outputs.length})`
              : `查看步骤停顿计划（${preview.steps.filter((s) => s.willPause).length} 处必停检查点）、异常熔断条件与产出物（${preview.outputs.length} 项）`}
          </summary>
          <div className="workflow-run-history-content" style={{ marginBlockStart: '0.45rem' }}>
            <ol style={{ margin: '0 0 0.45rem', paddingInlineStart: '1.25rem' }}>
              {preview.steps.map((step) => (
                <li key={step.key} className="workflow-note" style={{ margin: '0.15rem 0' }}>
                  <strong>{workflowStepTitle(locale, step.title)}</strong>
                  {' · '}
                  {step.requiresModel ? (en ? 'Calls model' : '调用模型') : (en ? 'Local check' : '纯本地步骤')}
                  {step.willPause && (
                    <> · <strong>{formatPauseReason(step.reason, en)}</strong></>
                  )}
                </li>
              ))}
            </ol>
            <p className="workflow-note" style={{ margin: '0 0 0.3rem' }}>
              {en
                ? 'Conditional circuit breakers: SmartPause stops automatically on exhausted gate self-repairs, refuted claim-ledger entries, single-step output token cap, or project model-run budget.'
                : '条件暂停（SmartPause 熔断）：若单步门禁连续热修未过、主张账本出现被证伪项、单次输出达 Token 上限或项目调用次数耗尽，将在原步骤或后继前自动暂停。'}
            </p>
            <p className="workflow-note" style={{ margin: 0 }}>{preview.dynamicNote}</p>
          </div>
        </details>
      )}
    </section>
  )
}
