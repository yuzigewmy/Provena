import { createContext, useContext } from 'react'
import {
  enMessages,
  enTemplateDeliverables,
  enTemplateLabels,
  enTemplateScenarioHints,
  enTemplateSummaries,
  zhMessages,
  zhTemplateScenarioHints,
} from './i18nMessages'
import type { I18nKey } from './i18nMessages'
import { projectStartModeHelp, projectStartModeLabels, templates } from './projects'
import type { ProjectStartMode, TemplateId } from './projects'
import { runStatusLabels, stepStatusLabels } from './workflow'

export type { I18nKey }
export type WorkbenchLanguage = 'zh-CN' | 'en'

const messages: Record<WorkbenchLanguage, Record<I18nKey, string>> = {
  'zh-CN': zhMessages,
  en: enMessages,
}

export type WorkflowTemplateId = Exclude<
  TemplateId,
  'freeform' | 'automatic_review' | 'interactive_survey' | 'engineering_project'
>

const workflowTitles: Record<WorkbenchLanguage, Record<WorkflowTemplateId, string>> = {
  'zh-CN': {
    experiment: '实验工作流',
    literature_review: '文献综述工作流',
    paper: '论文写作工作流',
    topic: '研究选题工作流',
    proposal: '开题报告工作流',
    course_paper: '课程论文工作流',
    course_report: '课程报告工作流',
    software_registration: '软件著作权材料工作流',
    patent_disclosure: '专利技术交底工作流',
    full_research: '科研全流程工作流',
    chinese_paper: '中文论文工作流',
    humanities_paper: '人文社科论文工作流',
    thesis: '学位论文工作流',
    existing_materials: '已有材料成稿工作流',
    market_research: '市场调查工作流',
    math_modeling: '数学建模竞赛工作流',
    big_data_contest: '大数据竞赛工作流',
  },
  en: {
    experiment: 'Experiment Workflow',
    literature_review: 'Literature Review Workflow',
    paper: 'Paper Writing Workflow',
    topic: 'Research Topic Workflow',
    proposal: 'Proposal Workflow',
    course_paper: 'Course Paper Workflow',
    course_report: 'Course Report Workflow',
    software_registration: 'Software Registration Workflow',
    patent_disclosure: 'Patent Disclosure Workflow',
    full_research: 'Full Research Workflow',
    chinese_paper: 'Chinese Paper Workflow',
    humanities_paper: 'Humanities Paper Workflow',
    thesis: 'Thesis Workflow',
    existing_materials: 'Existing Materials Workflow',
    market_research: 'Market Research Workflow',
    math_modeling: 'Math Modeling Workflow',
    big_data_contest: 'Big Data Contest Workflow',
  },
}

const LocaleContext = createContext<WorkbenchLanguage>('zh-CN')

export const LocaleProvider = LocaleContext.Provider

export function useLocale(): WorkbenchLanguage {
  return useContext(LocaleContext)
}

export function t(locale: WorkbenchLanguage, key: I18nKey): string {
  return messages[locale][key]
}

export function workflowTitle(locale: WorkbenchLanguage, templateId: WorkflowTemplateId): string {
  return workflowTitles[locale][templateId]
}

export function unreadCountLabel(locale: WorkbenchLanguage, count: number): string {
  if (count <= 0) return ''
  return locale === 'en' ? `${count} unread` : `${count} 条未读`
}

export function pushSubscriptionCountLabel(locale: WorkbenchLanguage, count: number): string {
  return locale === 'en' ? ` (${count} registered)` : `（已登记 ${count} 个订阅）`
}

const enStartModeLabels: Record<ProjectStartMode, string> = {
  save_only: 'Save Project Only (Default)',
  start_workflow: 'Start Workflow Immediately',
  collaborate: 'Enter Collaborative Chat',
}

const enStartModeHelp: Record<ProjectStartMode, string> = {
  save_only: 'Save project settings first and decide next steps inside the project workspace.',
  start_workflow: 'Launch the workflow immediately with default settings and show live run status.',
  collaborate: 'Set default collaboration mode to task proposals and focus the conversation pane.',
}

export function templateLabel(locale: WorkbenchLanguage, templateId: TemplateId, fallback?: string): string {
  if (locale === 'en') return enTemplateLabels[templateId] ?? fallback ?? templates[templateId]
  return fallback ?? templates[templateId]
}

export function templateSummary(locale: WorkbenchLanguage, templateId: TemplateId, fallback: string): string {
  if (locale === 'en') return enTemplateSummaries[templateId] ?? fallback
  return fallback
}

export function templateScenarioHint(locale: WorkbenchLanguage, templateId: TemplateId): string | undefined {
  return locale === 'en' ? enTemplateScenarioHints[templateId] : zhTemplateScenarioHints[templateId]
}

export function templateDeliverables(
  locale: WorkbenchLanguage,
  templateId: TemplateId,
  fallback: readonly string[],
): readonly string[] {
  if (locale === 'en') return enTemplateDeliverables[templateId] ?? fallback
  return fallback
}

export function startModeLabel(locale: WorkbenchLanguage, mode: ProjectStartMode): string {
  return locale === 'en' ? enStartModeLabels[mode] : projectStartModeLabels[mode]
}

export function startModeHelp(locale: WorkbenchLanguage, mode: ProjectStartMode): string {
  return locale === 'en' ? enStartModeHelp[mode] : projectStartModeHelp[mode]
}

const dateFormatters = {
  'zh-CN': {
    date: new Intl.DateTimeFormat('zh-CN', { dateStyle: 'medium' }),
    shortTime: new Intl.DateTimeFormat('zh-CN', { dateStyle: 'medium', timeStyle: 'short' }),
    mediumTime: new Intl.DateTimeFormat('zh-CN', { dateStyle: 'medium', timeStyle: 'medium' }),
  },
  en: {
    date: new Intl.DateTimeFormat('en-US', { dateStyle: 'medium' }),
    shortTime: new Intl.DateTimeFormat('en-US', { dateStyle: 'medium', timeStyle: 'short' }),
    mediumTime: new Intl.DateTimeFormat('en-US', { dateStyle: 'medium', timeStyle: 'medium' }),
  },
} as const

export function formatLocaleDate(
  locale: WorkbenchLanguage,
  value: string,
  timeMode: false | 'short' | 'medium' = false,
): string {
  const group = dateFormatters[locale]
  const formatter = timeMode === 'medium' ? group.mediumTime : timeMode === 'short' ? group.shortTime : group.date
  return formatter.format(new Date(value))
}

const enRunStatusLabels: Record<keyof typeof runStatusLabels, string> = {
  QUEUED: 'Queued',
  RUNNING: 'Running',
  PAUSING: 'Pausing',
  PAUSED: 'Paused',
  CANCELLING: 'Cancelling',
  CANCELLED: 'Cancelled',
  WAITING_CHECKPOINT: 'Awaiting Confirmation',
  WAITING_TOPIC_CHOICE: 'Awaiting Topic Choice',
  RANGE_COMPLETED: 'Scope Completed',
  COMPLETED: 'All Steps Completed',
  IMPORTED: 'Imported Artifacts',
  FAILED: 'Failed',
  INTERRUPTED: 'Interrupted',
}

export function workflowRunStatusLabel(
  locale: WorkbenchLanguage,
  status: keyof typeof runStatusLabels,
): string {
  return locale === 'en' ? enRunStatusLabels[status] : runStatusLabels[status]
}

const enStepStatusLabels: Record<keyof typeof stepStatusLabels, string> = {
  PENDING: 'Not Started',
  QUEUED: 'Queued',
  RUNNING: 'Running',
  CANCELLING: 'Stopping',
  CANCELLED: 'Stopped',
  SUCCEEDED: 'Completed',
  SKIPPED: 'Skipped',
  STALE: 'Needs Recompute',
  FAILED: 'Failed',
  INTERRUPTED: 'Interrupted',
}

export function workflowStepStatusLabel(
  locale: WorkbenchLanguage,
  status: keyof typeof stepStatusLabels,
): string {
  return locale === 'en' ? enStepStatusLabels[status] : stepStatusLabels[status]
}

const enTaskStatusMap: Record<string, string> = {
  QUEUED: 'Queued',
  RUNNING: 'Running',
  CANCELLING: 'Cancelling',
  CANCELLED: 'Cancelled',
  SUCCEEDED: 'Completed',
  FAILED: 'Failed',
  INTERRUPTED: 'Interrupted',
}

export function localizedTaskStatus(locale: WorkbenchLanguage, status: string, zhFallback: string): string {
  return locale === 'en' ? (enTaskStatusMap[status] ?? zhFallback) : zhFallback
}

const enStepTitles: Record<string, string> = {
  界定研究范围: 'Define Research Scope',
  编制实验计划: 'Draft Experiment Plan',
  生成验收清单: 'Generate Acceptance Checklist',
  固定已核验来源: 'Freeze Verified Sources',
  整理主题与证据: 'Organize Themes & Evidence',
  撰写综述稿件: 'Write Literature Review',
  编制论文大纲: 'Draft Paper Outline',
  撰写论文稿件: 'Write Paper Manuscript',
  核对稿件结构: 'Check Manuscript Structure',
  固定本轮文献: 'Freeze Run Literature',
  生成研究构想: 'Brainstorm Research Ideas',
  评估并筛选构想: 'Evaluate & Shortlist Ideas',
  编写研究方案: 'Write Research Contract',
  编制开题规划: 'Draft Proposal Outline',
  撰写开题报告: 'Write Proposal Report',
  汇编开题报告: 'Assemble Proposal Report',
  准备开题答辩: 'Prepare Proposal Defense',
  核对开题交付: 'Verify Proposal Deliverables',
  固定技术材料: 'Freeze Technical Materials',
  梳理技术方案草案: 'Outline Technical Solution',
  编写技术交底稿: 'Write Patent Disclosure',
  编制技术附图: 'Generate Technical Figures',
  核对交底成果: 'Verify Disclosure Deliverables',
  固定材料与来源: 'Freeze Materials & Sources',
  编制操作手册草稿: 'Draft User Manual',
  整理程序材料: 'Prepare Program Listing',
  生成申请信息核对单: 'Generate Application Checklist',
  研究边界: 'Research Boundary',
  文献与候选: 'Literature & Candidates',
  选题与研究契约: 'Topic & Research Contract',
  实验与验证计划: 'Experiment & Validation Plan',
  结果整理与论文撰写: 'Results & Paper Drafting',
  交付核对: 'Deliverable Verification',
  文体与研究范围: 'Genre & Research Scope',
  中文大纲: 'Chinese Outline',
  正文撰写: 'Manuscript Drafting',
  稿件结构核对: 'Manuscript Structure Check',
  议题与文献脉络: 'Topic & Literature Context',
  论证大纲: 'Argumentation Outline',
  章节写作: 'Chapter Writing',
  引注与结构核对: 'Citation & Structure Check',
  学位规格与框架: 'Degree Spec & Framework',
  目录与文献规划: 'Table of Contents & Literature Plan',
  主体章节撰写: 'Main Chapters Drafting',
  摘要与交付核对: 'Abstract & Deliverable Check',
  材料清点与缺口识别: 'Material Inventory & Gap Analysis',
  成稿规划: 'Compilation Plan',
  整合撰写: 'Integrated Writing',
  调研目标与样本计划: 'Survey Goals & Sampling Plan',
  问卷与编码设计: 'Questionnaire & Coding Design',
  数据清洗与统计解读: 'Data Cleaning & Statistical Analysis',
  调研报告与附录: 'Survey Report & Appendix',
  题意与数据剖析: 'Problem & Data Analysis',
  问题拆解与假设: 'Problem Decomposition & Assumptions',
  模型构建与求解验证: 'Model Building & Solver Validation',
  竞赛论文与摘要核对: 'Contest Paper & Abstract Check',
  赛题与数据探索: 'Task & Exploratory Data Analysis',
  特征与基线方案: 'Feature Engineering & Baseline Plan',
  模型迭代与消融验证: 'Model Iteration & Ablation Study',
  竞赛报告与代码核对: 'Contest Report & Code Check',
}

export function workflowStepTitle(locale: WorkbenchLanguage, title: string): string {
  if (locale !== 'en') return title
  return enStepTitles[title] ?? title
}

const enStepPhrasePairs: ReadonlyArray<readonly [string, string]> = [
  ['稿件引用了本轮来源清单之外的文献键。', "The output cited citation keys outside this run's verified source list."],
  ['阶段内容引用了本轮来源清单之外的文献键。', "The stage output cited citation keys outside this run's verified source list."],
  ['入围报告含有本轮来源清单之外的文献键。', "The shortlist report contains citation keys outside this run's verified source list."],
  ['综述结果缺少文献引用。', 'The literature review output is missing source citations.'],
  ['可以继续重试此步骤。', 'You can continue to retry this step.'],
  ['该运行记录不存在。', 'This workflow run record does not exist.'],
]

export function workflowStepMessage(locale: WorkbenchLanguage, message: string): string {
  if (locale !== 'en' || !message) return message
  let out = message
  for (const [zh, en] of enStepPhrasePairs) {
    if (out.includes(zh)) out = out.replaceAll(zh, en)
  }
  return out.replace(/\. ?(?=[A-Z])/g, '. ').replace(/。\s*(?=[A-Z])/g, '. ')
}
