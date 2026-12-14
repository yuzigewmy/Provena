import { useRef, useState } from 'react'
import { templateLabel, useLocale } from './i18n'
import { createProject, errorMessage } from './projects'
import type { Project, ProjectStartMode, TemplateId } from './projects'
import { listTasks, proposeTask } from './tasks'
import { listFiles, saveText } from './workspace'

export type ResearchLaunchIntent = 'manuscript' | 'comparison' | 'survey' | 'topic' | 'example'

export interface ResearchPresetSelection {
  intent: Exclude<ResearchLaunchIntent, 'example'>
  templateId: TemplateId
  startMode: ProjectStartMode
  seq: number
}

const EXAMPLE_CSV_CONTENT = 'baseline,variant\n10,12\n8,11\n12,13\n'
const EXAMPLE_MANUSCRIPT_CONTENT = [
  '# 校园口袋绿地改造对停留时长的影响',
  '',
  '## 1. 数据与样本',
  '本研究采集了改造前后的日均停留时长配对样本（n = 3）。',
  '实验组日均停留 15 分钟。',
  '',
].join('\n')

function newExampleRequestId() {
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), (byte) =>
    byte.toString(16).padStart(2, '0'),
  ).join('')
}

export function ResearchStart({
  recentProjects,
  activeIntent,
  onSelectPreset,
  onOpenProject,
  onExampleCreated,
}: {
  recentProjects: readonly Project[]
  activeIntent?: ResearchLaunchIntent
  onSelectPreset: (preset: ResearchPresetSelection) => void
  onOpenProject: (projectId: string) => void
  onExampleCreated: (project: Project) => void
}) {
  const locale = useLocale()
  const en = locale === 'en'
  const [seq, setSeq] = useState(0)
  const [exampleBusy, setExampleBusy] = useState(false)
  const [exampleError, setExampleError] = useState('')
  const exampleRequestIdRef = useRef<string>('')

  function pick(intent: Exclude<ResearchLaunchIntent, 'example'>, templateId: TemplateId) {
    const nextSeq = seq + 1
    setSeq(nextSeq)
    onSelectPreset({
      intent,
      templateId,
      startMode: 'save_only',
      seq: nextSeq,
    })
  }

  async function handleStartExample() {
    if (exampleBusy) return
    setExampleBusy(true)
    setExampleError('')
    const controller = new AbortController()
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(15_000)])
    try {
      if (!exampleRequestIdRef.current) {
        exampleRequestIdRef.current = `example-campus-green-${newExampleRequestId().slice(0, 16)}`
      }
      const reqId = exampleRequestIdRef.current
      const project = await createProject({
        requestId: reqId,
        title: en ? 'Example · Campus Pocket Green' : '示例 · 校园绿地',
        goal: en
          ? 'Local walkthrough: paired comparison (mean 12), sentence evidence binding, and line-5 mismatch detection (0 model calls).'
          : '本机体验示例：3 行配对统计（方案均值 12）、正文原句证据绑定与第 5 行数字不一致检查（全程 0 模型调用，演示项目不计入正式试点登记）。',
        templateId: 'paper',
      })

      // Idempotent file seeding: never overwrite files if the user already modified them on retry.
      const existingFiles = await listFiles(project.projectId, signal)
      let csvVersionId = existingFiles.items.find((f) => f.path === 'data/visits.csv')?.versionId
      if (!csvVersionId) {
        const savedCsv = await saveText(project.projectId, 'data/visits.csv', EXAMPLE_CSV_CONTENT, '', signal)
        csvVersionId = savedCsv.versionId
      }
      const existingMd = existingFiles.items.find((f) => f.path === 'paper/main.md')
      if (!existingMd) {
        await saveText(project.projectId, 'paper/main.md', EXAMPLE_MANUSCRIPT_CONTENT, '', signal)
      }

      const existingTasks = await listTasks(project.projectId, signal)
      const hasComparison = existingTasks.items.some((t) => t.kind === 'experiment-comparison')
      if (!hasComparison && csvVersionId) {
        await proposeTask(
          project.projectId,
          {
            requestId: `${reqId}-propose`,
            kind: 'experiment-comparison',
            instruction: en
              ? 'Verify mean visit duration before vs. after campus pocket green renovation'
              : '核对校园绿地改造前后日均停留时长均值',
            inputVersionIds: [csvVersionId],
          },
          signal,
        )
      }
      exampleRequestIdRef.current = ''
      onExampleCreated(project)
    } catch (cause) {
      setExampleError(errorMessage(cause))
    } finally {
      setExampleBusy(false)
    }
  }

  return (
    <section
      className="surface-card"
      aria-label={en ? 'Start from your research materials' : '按手头科研材料快速开始'}
      style={{ marginBlockEnd: '1rem', display: 'grid', gap: '0.85rem' }}
    >
      {recentProjects.length > 0 && (
        <div
          className="workflow-bridge-banner"
          role="region"
          aria-label={en ? 'Resume recent work' : '继续最近研究项目'}
          style={{ alignItems: 'center' }}
        >
          <div className="workflow-bridge-copy">
            <strong>{en ? 'Continue Recent Work' : '继续最近研究'}</strong>
            <span className="workflow-note">
              {en
                ? 'Jump straight back into an existing project, or stay below to create a new one.'
                : '可直接回到最近正在推进的项目，或留在下方按手头材料新建项目。'}
            </span>
          </div>
          <div className="workflow-actions" style={{ flexWrap: 'wrap' }}>
            {recentProjects.slice(0, 3).map((proj) => (
              <button
                key={proj.projectId}
                type="button"
                className="button outline"
                onClick={() => onOpenProject(proj.projectId)}
              >
                <bdi>{proj.displayName || proj.title}</bdi>
                <span className="badge" style={{ marginInlineStart: '0.35rem' }}>
                  {templateLabel(locale, proj.templateId)}
                </span>
              </button>
            ))}
          </div>
        </div>
      )}

      <div>
        <h3 style={{ margin: '0 0 0.25rem', fontSize: '1rem' }}>
          {en ? 'What do you have on hand right now?' : '从你手头已有的材料开始（无需先配模型即可建项）'}
        </h3>
        <p className="workflow-note" style={{ margin: 0 }}>
          {en
            ? 'Pick an entry to pre-fill the recommended template below (your typed title and goal stay intact), or try the offline 3-row example.'
            : '点击下方入口仅预填推荐模板与本地保存模式，不会清空你已填写的题目与研究目标；完整 21 个模板、对话草拟与归档导入仍可随时切换。'}
        </p>
      </div>

      <div className="template-card-grid" role="group" aria-label={en ? 'Task-first research entries' : '按手头任务选择入口'}>
        <div className="template-card" style={{ cursor: 'default', display: 'grid', gap: '0.45rem' }}>
          <div className="template-card-top">
            <strong className="template-card-title">{en ? '1. Have a Draft Manuscript' : '1. 有初稿，检查或修改'}</strong>
            <span className={`badge ${activeIntent === 'manuscript' ? 'badge-primary' : ''}`}>
              {en ? 'Local Check Ready' : '本地可直接检查'}
            </span>
          </div>
          <span className="template-card-desc">
            {en
              ? 'Import Markdown, Word (.docx), or text PDF into the workspace and run detailed structure & numerical consistency checks offline.'
              : '导入 Markdown、Word 或文字版 PDF 到稿件工作区，无需模型即可运行结构、题注与数字证据一致性检查。'}
          </span>
          <div className="workflow-actions">
            <button
              type="button"
              className={`button ${activeIntent === 'manuscript' ? 'primary' : 'outline'}`}
              onClick={() => pick('manuscript', 'paper')}
            >
              {en ? 'Pre-select Manuscript Entry' : '选用「有初稿」入口'}
            </button>
          </div>
        </div>

        <div className="template-card" style={{ cursor: 'default', display: 'grid', gap: '0.45rem' }}>
          <div className="template-card-top">
            <strong className="template-card-title">{en ? '2. Have a Dataset or Table' : '2. 有数据，跑统计或问卷分析'}</strong>
            <span className={`badge ${activeIntent === 'comparison' || activeIntent === 'survey' ? 'badge-primary' : ''}`}>
              {en ? '2 Table Formats' : '区分两类数据表'}
            </span>
          </div>
          <span className="template-card-desc">
            {en
              ? 'Paired baseline/variant CSV runs exact local paired metrics; ordinary survey CSV/TSV goes straight to uploaded-table analysis without requiring an online questionnaire.'
              : '含 baseline / variant 两列的实验表走本机精确配对统计；普通调查表直接上传后做问卷清洗分析，不强制先发互动问卷。'}
          </span>
          <div className="workflow-actions" style={{ flexWrap: 'wrap' }}>
            <button
              type="button"
              className={`button ${activeIntent === 'comparison' ? 'primary' : 'outline'}`}
              onClick={() => pick('comparison', 'experiment')}
            >
              {en ? 'Paired CSV (baseline/variant)' : '配对对比 CSV'}
            </button>
            <button
              type="button"
              className={`button ${activeIntent === 'survey' ? 'primary' : 'outline'}`}
              onClick={() => pick('survey', 'market_research')}
            >
              {en ? 'Ordinary Survey Table' : '普通问卷数据表'}
            </button>
          </div>
        </div>

        <div className="template-card" style={{ cursor: 'default', display: 'grid', gap: '0.45rem' }}>
          <div className="template-card-top">
            <strong className="template-card-title">{en ? '3. Only Have a Topic Direction' : '3. 只有方向，整理选题'}</strong>
            <span className={`badge ${activeIntent === 'topic' ? 'badge-primary' : ''}`}>
              {en ? 'Offline Brief' : '离线可保存'}
            </span>
          </div>
          <span className="template-card-desc">
            {en
              ? 'Record your research question, boundary notes, and verified references locally first; connect a model later whenever needed.'
              : '先在本地记录研究问题、选题简报与参考文献资料，未连接模型也可完整保存项目。'}
          </span>
          <div className="workflow-actions">
            <button
              type="button"
              className={`button ${activeIntent === 'topic' ? 'primary' : 'outline'}`}
              onClick={() => pick('topic', 'topic')}
            >
              {en ? 'Pre-select Topic Entry' : '选用「整理选题」入口'}
            </button>
          </div>
        </div>
      </div>

      <div className="workflow-bridge-banner" role="region" aria-label={en ? 'Skippable local example' : '可跳过的纯本机示例'}>
        <div className="workflow-bridge-copy">
          <strong>
            {en
              ? 'Try Offline Example · "Campus Pocket Green" (Skippable · 0 Model Calls)'
              : '试用本机示例 ·「示例 · 校园绿地」（可跳过 · 0 次模型调用）'}
          </strong>
          <span className="workflow-note">
            {en
              ? 'Creates a standalone deletable example project with 3 paired rows (mean = 12) and a draft claiming 15 on line 5 so you can confirm calculation, bind sentence evidence, and see the mismatch check in 30 seconds.'
              : '仅在你点击右侧按钮后新建一个独立可删除的示例项目（含 3 行配对数据与第 5 行故意写错为 15 分钟的短稿），30 秒体验「确认本机计算 → 绑定原句证据 → 揪出 15 vs 12 数字不一致」。'}
          </span>
          {exampleError && <p className="form-error" role="alert" style={{ margin: '0.25rem 0 0' }}>{exampleError}</p>}
        </div>
        <button
          type="button"
          className="button outline"
          disabled={exampleBusy}
          onClick={() => void handleStartExample()}
        >
          {exampleBusy
            ? (en ? 'Preparing Example…' : '正在准备示例…')
            : (en ? 'Create Local Example →' : '新建本机示例项目 →')}
        </button>
      </div>
    </section>
  )
}
