import { createContext, useContext } from 'react'
import { projectStartModeHelp, projectStartModeLabels, templates } from './projects'
import type { ProjectStartMode, TemplateId } from './projects'
import { runStatusLabels, stepStatusLabels } from './workflow'

export type WorkbenchLanguage = 'zh-CN' | 'en'

const zhMessages = {
  // App & Masthead
  'app.title': 'Provena',
  'app.newProject': '新建项目',
  'app.projectDetails': '项目详情',
  'app.loadingCatalog': '正在读取模板目录…',
  'app.catalogErrorPrefix': '读取模板目录失败。',
  'app.retryCatalog': '重试读取模板',

  // Preferences
  'prefs.theme': '主题',
  'prefs.theme.system': '跟随系统',
  'prefs.theme.light': '浅色',
  'prefs.theme.dark': '深色',
  'prefs.language': '界面语言',
  'prefs.showProjects': '展开项目列表',
  'prefs.hideProjects': '收起项目列表',
  'prefs.meteorOn': '开启顶部流星特效',
  'prefs.meteorOff': '关闭顶部流星特效',

  // Notifications
  'notifications.title': '通知',
  'notifications.desktopUnsupported': '当前浏览器环境可使用站内通知。',
  'notifications.desktopDenied': '浏览器已禁止桌面通知。可在站点设置中修改权限，站内通知仍可使用。',
  'notifications.desktopEnabled': '当前标签页已开启桌面通知。',
  'notifications.desktopPrompt': '开启后，当前标签页可接收新的桌面通知。',
  'notifications.disableDesktop': '关闭桌面通知',
  'notifications.checkPermission': '检查通知权限',
  'notifications.enableDesktop': '开启桌面通知',
  'notifications.pushHeading': '后台推送（Service Worker）',
  'notifications.pushUnsupported': '当前浏览器环境不支持 Service Worker 后台推送，已自动保留站内通知。',
  'notifications.pushDenied': '浏览器已拒绝通知权限，无法开启后台推送；已自动降级保留站内通知。',
  'notifications.pushNoVapid': '服务端尚未配置 VAPID 推送密钥，暂不可创建 Web Push 订阅；已降级保留站内通知。',
  'notifications.pushSwReady': '后台服务（/sw.js）已注册。',
  'notifications.pushSwIdle': '后台服务（/sw.js）尚未注册。',
  'notifications.pushSubscribed': '已开启后台推送订阅。',
  'notifications.pushUnsubscribed': '尚未订阅后台推送。',
  'notifications.pushRegisterSw': '注册后台服务',
  'notifications.pushEnable': '开启后台推送',
  'notifications.pushDisable': '取消后台推送',
  'notifications.pushWorking': '正在处理后台推送…',
  'notifications.listLabel': '站内通知',
  'notifications.read': '已读',
  'notifications.unread': '未读',
  'notifications.openReview': '打开评审',
  'notifications.openWorkflow': '打开工作流',
  'notifications.openTask': '打开任务',
  'notifications.markingRead': '正在标记…',
  'notifications.markRead': '标为已读',
  'notifications.markFailed': '标记失败，请重试。',
  'notifications.empty': '暂无通知。',
  'notifications.loading': '正在读取通知…',
  'notifications.loadFailed': '读取通知失败，请重试。',
  'notifications.retryLoad': '重试读取通知',
  'notifications.loadOlderFailed': '读取较早通知失败，请重试。',
  'notifications.loadingMore': '正在读取…',
  'notifications.retryLoadMore': '重试加载更多',
  'notifications.loadMore': '加载更多',

  // Home collapsible sections
  'section.modelConnection': '模型连接',
  'section.modelCapabilityCatalog': '模型能力目录',
  'section.modelTest': '测试连接',
  'section.modelUnconfigured': '模型未配置。',
  'section.computeNode': '计算节点',
  'section.computeNodeCheck': '检查节点',
  'section.computeNodeConfigured': '计算节点已配置。',
  'section.workspaceBackup': '工作区备份',
  'section.workspaceBackupDownload': '下载工作区备份',
  'section.workspaceComponents': '组件检查',
  'section.workspaceComponentsCheck': '检查组件',
  'section.workspaceComponentsRecheck': '重新检查组件',
  'section.archiveImport': '导入项目归档（ZIP）',
  'section.archivePreview': '预览归档清单',
  'section.archiveVerifying': '正在校验归档…',

  // Create Project Form
  'create.softwareName': '软件全称',
  'create.patentName': '技术方案名称',
  'create.projectName': '项目名称',
  'create.contestLabel': '目标数学建模赛事',
  'create.startModeLabel': '建项起始方式',
  'create.submit': '创建项目',
  'create.submitting': '正在创建…',

  // Project List
  'projects.title': '项目列表',
  'projects.scopeGroup': '项目范围',
  'projects.scope.READY': '当前项目',
  'projects.scope.ARCHIVED': '归档项目',
  'projects.searchGroup': '项目检索',
  'projects.searchLabel': '搜索项目名称或题目',
  'projects.searchSubmit': '搜索',
  'projects.searchClear': '清除',
  'projects.loading': '正在加载项目…',
  'projects.emptySearch': '没有匹配的项目',
  'projects.emptyArchived': '暂无归档项目',
  'projects.emptyReady': '暂无当前项目',
  'projects.emptySearchHint': '可以换个关键词或切换项目范围。',
  'projects.emptyReadyHint': '新建的项目会显示在这里。',
  'projects.loadMore': '加载更多',

  // Project Details & Sub-panels
  'details.loading': '正在加载项目详情…',
  'details.retry': '重试',
  'details.researchTitle': '研究题目',
  'details.template': '项目模板',
  'details.goal': '研究目标',
  'details.deliverables': '预期交付物',
  'details.status': '状态',
  'details.status.archived': '已归档',
  'details.status.ready': '已保存',
  'details.capability.localReady': '本地编辑与检查可用',
  'details.capability.aiReady': 'AI 写作已就绪',
  'details.capability.aiPending': 'AI 写作待连接',
  'details.createdAt': '创建时间',
  'details.revision': '修订',

  'panel.administration': '项目管理',
  'panel.memorySummary': '研究记忆与来源链',
  'panel.backgroundTasks': '后台任务',
  'panel.conversation': '项目对话',
  'panel.researchPlan': '研究计划',
  'panel.turnTasks': '此对话的任务',
  'panel.restrictedScripts': '受限本机脚本（可信脚本）',
  'panel.textWorkspace': '文本工作区',
  'panel.diagramWorkspace': '图表工作区',
  'panel.diagramFlowMode': '流程图画布',
  'panel.diagramHtmlMode': 'HTML 可编辑图',
  'panel.materials': '项目资料',
  'panel.uploadFiles': '上传文件',
  'panel.uploading': '正在上传…',
  'panel.literature': '项目文献库',
  'literature.scope.metadataOnly': '书目信息已登记（Crossref 元数据）',
  'literature.scope.noObviousMismatch': '机器初筛：多源书目一致 · 未发现明显错配',
  'literature.scope.needsManualReview': '机器初筛：多源书目一致 · 待人工复核',
  'literature.author.confirmed': '作者已确认',
  'literature.author.unconfirmed': '待作者确认引用语境',
  'panel.survey': '问卷分析',
  'panel.artifacts': '项目成果库',
  'panel.workflow.completed': '本轮已完成',
  'panel.workflow.notStarted': '尚未启动',

  // In-page Assistant
  'assistant.title': '页内研究助手',
  'assistant.muted': '已静音',
  'assistant.mute': '静音提示',
  'assistant.collapse': '收起助手',
  'assistant.open': '展开助手',
  'assistant.desktopDenied': '浏览器桌面通知已被拒绝，已自动降级为站内通知提醒。',
  'assistant.desktopUnsupported': '当前环境不支持桌面通知，请使用顶部站内通知查看任务更新。',
  'assistant.mutedNotice': '页内助手提醒已静音，仍可通过下方快捷入口跳转。',
  'assistant.quickNav': '快捷入口',
  'assistant.navConversation': '跳转对话区',
  'assistant.navWorkflow': '跳转工作流',
  'assistant.navWorkspace': '跳转文本工作区',
  'assistant.navDiagrams': '跳转图表工作区',
  'assistant.emptyProjectHint': '打开或新建项目后，可在此快速跳转对话区、工作流与文本工作区。',
  'assistant.navNotifications': '查看未读通知',
  'assistant.navComponents': '环境组件检查',

  // New 3-Pane Shell & Navigation
  'shell.system': '工作台系统',
  'shell.backToWorkspace': '返回工作区',
  'shell.copilotOpen': '展开 AI 协同侧栏',
  'shell.copilotClose': '收起 AI 协同侧栏',
  'shell.copilotTitle': 'AI 科研协同',
  'shell.createSubtitle': '选择研究模板、用自然语言草拟，或导入已有项目归档 ZIP 快速开启本地隔离工作区。',
  'shell.createTabForm': '模板建项',
  'shell.createTabDraft': '对话草拟',
  'shell.createTabImport': '归档导入',
  'shell.templateCatAll': '全部模板',
  'shell.templateCatResearch': '科研与论文',
  'shell.templateCatAcademic': '学位与课程',
  'shell.templateCatData': '竞赛与实证',
  'shell.templateCatSpecial': '专项与工程',
  'shell.templateSteps': '步工作流',
  'shell.templateFreeform': '自由协同',
  'shell.systemTitle': '环境与系统配置',
  'shell.systemSubtitle': '管理自带模型连接、远程配对计算节点、工作区一致性备份与本机外部排版/计算组件。',

  // Project Domain Tabs
  'tab.overview': '总览与记忆',
  'tab.workflow': '自动工作流',
  'tab.manuscript': '稿件与排版',
  'tab.materials': '资料与文献',
  'tab.compute': '实验与市调',
  'tab.diagrams': '图表与成果',
  'tab.conversation': '对话协同',
  'tab.settings': '项目设置',

  // Evidence Review (E1)
  'evidence.scopeHeading': '配对证据核对范围',
  'evidence.openSourceVersion': '查看旧版稿件',
  'evidence.openTask': '查看配对任务',
  'evidence.jumpCandidateLine': '定位到当前稿第',
  'evidence.matchUnique': '当前稿唯一命中',
  'evidence.matchMultiple': '当前稿出现多处，需人工定位',
  'evidence.matchMissing': '当前稿未找到原句（已改写或删除）',
  'evidence.csvChangedBadge': '来源 CSV 已换版',
} as const

export type I18nKey = keyof typeof zhMessages

const enMessages: Record<I18nKey, string> = {
  // App & Masthead
  'app.title': 'Provena',
  'app.newProject': 'New Project',
  'app.projectDetails': 'Project Details',
  'app.loadingCatalog': 'Loading template catalog…',
  'app.catalogErrorPrefix': 'Failed to load template catalog. ',
  'app.retryCatalog': 'Retry Loading Templates',

  // Preferences
  'prefs.theme': 'Theme',
  'prefs.theme.system': 'System',
  'prefs.theme.light': 'Light',
  'prefs.theme.dark': 'Dark',
  'prefs.language': 'Language',
  'prefs.showProjects': 'Show Projects',
  'prefs.hideProjects': 'Hide Projects',
  'prefs.meteorOn': 'Turn on top meteor effect',
  'prefs.meteorOff': 'Turn off top meteor effect',

  // Notifications
  'notifications.title': 'Notifications',
  'notifications.desktopUnsupported': 'In-app notifications are available in this browser context.',
  'notifications.desktopDenied': 'Desktop notifications are blocked by the browser. You can change site permissions; in-app notifications remain active.',
  'notifications.desktopEnabled': 'Desktop notifications are enabled for this tab.',
  'notifications.desktopPrompt': 'Enable to receive desktop notifications in this tab.',
  'notifications.disableDesktop': 'Disable Desktop Notifications',
  'notifications.checkPermission': 'Check Notification Permission',
  'notifications.enableDesktop': 'Enable Desktop Notifications',
  'notifications.pushHeading': 'Background Push (Service Worker)',
  'notifications.pushUnsupported': 'Service Worker background push is unavailable in this browser context; in-app notifications remain active.',
  'notifications.pushDenied': 'Notification permission is blocked; background push is disabled while in-app notifications remain active.',
  'notifications.pushNoVapid': 'Server VAPID keys are not configured; Web Push subscription is unavailable and in-app notifications remain active.',
  'notifications.pushSwReady': 'Background worker (/sw.js) is registered.',
  'notifications.pushSwIdle': 'Background worker (/sw.js) is not registered yet.',
  'notifications.pushSubscribed': 'Background push subscription is active.',
  'notifications.pushUnsubscribed': 'Background push is not subscribed.',
  'notifications.pushRegisterSw': 'Register Service Worker',
  'notifications.pushEnable': 'Enable Background Push',
  'notifications.pushDisable': 'Disable Background Push',
  'notifications.pushWorking': 'Updating background push…',
  'notifications.listLabel': 'In-app notifications',
  'notifications.read': 'Read',
  'notifications.unread': 'Unread',
  'notifications.openReview': 'Open Review',
  'notifications.openWorkflow': 'Open Workflow',
  'notifications.openTask': 'Open Task',
  'notifications.markingRead': 'Marking…',
  'notifications.markRead': 'Mark as Read',
  'notifications.markFailed': 'Failed to mark as read. Please try again.',
  'notifications.empty': 'No notifications yet.',
  'notifications.loading': 'Loading notifications…',
  'notifications.loadFailed': 'Failed to load notifications. Please try again.',
  'notifications.retryLoad': 'Retry Loading Notifications',
  'notifications.loadOlderFailed': 'Failed to load earlier notifications. Please try again.',
  'notifications.loadingMore': 'Loading…',
  'notifications.retryLoadMore': 'Retry Loading More',
  'notifications.loadMore': 'Load More',

  // Home collapsible sections
  'section.modelConnection': 'Model Connection',
  'section.modelCapabilityCatalog': 'Model Capability Catalog',
  'section.modelTest': 'Test Connection',
  'section.modelUnconfigured': 'Model is not configured.',
  'section.computeNode': 'Compute Node',
  'section.computeNodeCheck': 'Check Node',
  'section.computeNodeConfigured': 'Compute node is configured.',
  'section.workspaceBackup': 'Workspace Backup',
  'section.workspaceBackupDownload': 'Download Workspace Backup',
  'section.workspaceComponents': 'Component Check',
  'section.workspaceComponentsCheck': 'Check Components',
  'section.workspaceComponentsRecheck': 'Recheck Components',
  'section.archiveImport': 'Import Project Archive (ZIP)',
  'section.archivePreview': 'Preview Archive Manifest',
  'section.archiveVerifying': 'Verifying archive…',

  // Create Project Form
  'create.softwareName': 'Software Full Name',
  'create.patentName': 'Technical Solution Name',
  'create.projectName': 'Project Name',
  'create.contestLabel': 'Target Math Modeling Contest',
  'create.startModeLabel': 'Project Start Mode',
  'create.submit': 'Create Project',
  'create.submitting': 'Creating…',

  // Project List
  'projects.title': 'Projects',
  'projects.scopeGroup': 'Project Scope',
  'projects.scope.READY': 'Active Projects',
  'projects.scope.ARCHIVED': 'Archived Projects',
  'projects.searchGroup': 'Project Search',
  'projects.searchLabel': 'Search projects',
  'projects.searchSubmit': 'Search',
  'projects.searchClear': 'Clear',
  'projects.loading': 'Loading projects…',
  'projects.emptySearch': 'No matching projects',
  'projects.emptyArchived': 'No archived projects',
  'projects.emptyReady': 'No active projects',
  'projects.emptySearchHint': 'Try another keyword or switch project scope.',
  'projects.emptyReadyHint': 'Newly created projects will appear here.',
  'projects.loadMore': 'Load More',

  // Project Details & Sub-panels
  'details.loading': 'Loading project details…',
  'details.retry': 'Retry',
  'details.researchTitle': 'Research Title',
  'details.template': 'Template',
  'details.goal': 'Research Goal',
  'details.deliverables': 'Deliverables',
  'details.status': 'Status',
  'details.status.archived': 'Archived',
  'details.status.ready': 'Saved',
  'details.capability.localReady': 'Local editing & checks ready',
  'details.capability.aiReady': 'AI writing ready',
  'details.capability.aiPending': 'AI writing pending setup',
  'details.createdAt': 'Created',
  'details.revision': 'Revision',

  'panel.administration': 'Project Administration',
  'panel.memorySummary': 'Research Memory & Provenance',
  'panel.backgroundTasks': 'Background Tasks',
  'panel.conversation': 'Conversation',
  'panel.researchPlan': 'Research Plan',
  'panel.turnTasks': 'Tasks for This Turn',
  'panel.restrictedScripts': 'Restricted Local Scripts (Trusted)',
  'panel.textWorkspace': 'Text Workspace',
  'panel.diagramWorkspace': 'Diagram Workspace',
  'panel.diagramFlowMode': 'Flowchart Canvas',
  'panel.diagramHtmlMode': 'Editable HTML Diagram',
  'panel.materials': 'Project Materials',
  'panel.uploadFiles': 'Upload Files',
  'panel.uploading': 'Uploading…',
  'panel.literature': 'Literature Library',
  'literature.scope.metadataOnly': 'Metadata registered (Crossref DOI)',
  'literature.scope.noObviousMismatch': 'Automated screen: multi-source metadata · no obvious mismatch',
  'literature.scope.needsManualReview': 'Automated screen: multi-source metadata · needs manual review',
  'literature.author.confirmed': 'Author confirmed',
  'literature.author.unconfirmed': 'Awaiting author confirmation',
  'panel.survey': 'Survey Analysis',
  'panel.artifacts': 'Project Artifacts',
  'panel.workflow.completed': 'Completed',
  'panel.workflow.notStarted': 'Not Started',

  // In-page Assistant
  'assistant.title': 'In-Page Assistant',
  'assistant.muted': 'Muted',
  'assistant.mute': 'Mute',
  'assistant.collapse': 'Collapse',
  'assistant.open': 'Open',
  'assistant.desktopDenied': 'Browser desktop notifications are blocked. In-app notification center remains active.',
  'assistant.desktopUnsupported': 'Desktop notifications are unavailable in this context; check the in-app notification center.',
  'assistant.mutedNotice': 'Assistant alerts are muted.',
  'assistant.quickNav': 'Quick Navigation',
  'assistant.navConversation': 'Conversation',
  'assistant.navWorkflow': 'Workflow',
  'assistant.navWorkspace': 'Text Workspace',
  'assistant.navDiagrams': 'Diagrams',
  'assistant.emptyProjectHint': 'Open or create a project to jump directly to conversation, workflow, or manuscript workspace.',
  'assistant.navNotifications': 'Notifications',
  'assistant.navComponents': 'Components',

  // New 3-Pane Shell & Navigation
  'shell.system': 'System',
  'shell.backToWorkspace': 'Back to Workspace',
  'shell.copilotOpen': 'Open AI Copilot',
  'shell.copilotClose': 'Close AI Copilot',
  'shell.copilotTitle': 'AI Research Copilot',
  'shell.createSubtitle': 'Start an isolated local workspace from a structured template, a conversational draft, or an exported project archive.',
  'shell.createTabForm': 'Templates',
  'shell.createTabDraft': 'Draft Chat',
  'shell.createTabImport': 'Import ZIP',
  'shell.templateCatAll': 'All Templates',
  'shell.templateCatResearch': 'Papers & Review',
  'shell.templateCatAcademic': 'Thesis & Course',
  'shell.templateCatData': 'Contests & Data',
  'shell.templateCatSpecial': 'Special & Apps',
  'shell.templateSteps': 'steps',
  'shell.templateFreeform': 'Flexible',
  'shell.systemTitle': 'System & Environment',
  'shell.systemSubtitle': 'Configure your model endpoints, compute nodes, workspace backups, and local rendering/compute components.',

  // Project Domain Tabs
  'tab.overview': 'Overview',
  'tab.workflow': 'Workflow',
  'tab.manuscript': 'Manuscripts',
  'tab.materials': 'Materials',
  'tab.compute': 'Lab & Survey',
  'tab.diagrams': 'Diagrams & Output',
  'tab.conversation': 'Conversation',
  'tab.settings': 'Settings',

  // Evidence Review (E1)
  'evidence.scopeHeading': 'Paired Evidence Check Scope',
  'evidence.openSourceVersion': 'Open Prior Manuscript',
  'evidence.openTask': 'Open Paired Task',
  'evidence.jumpCandidateLine': 'Jump to line',
  'evidence.matchUnique': 'Unique match in current version',
  'evidence.matchMultiple': 'Multiple matches; manual location required',
  'evidence.matchMissing': 'Original sentence modified or removed',
  'evidence.csvChangedBadge': 'Source CSV updated',
}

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

const enTemplateLabels: Record<TemplateId, string> = {
  freeform: 'Freeform Research',
  topic: 'Research Topic Selection',
  proposal: 'Thesis Proposal',
  literature_review: 'Literature Review',
  paper: 'Academic Paper',
  course_paper: 'Course Paper',
  course_report: 'Course Report',
  software_registration: 'Software Copyright Materials',
  patent_disclosure: 'Patent Technical Disclosure',
  interactive_survey: 'Interactive Survey',
  engineering_project: 'Engineering Project',
  experiment: 'Experiment Plan',
  automatic_review: 'Multi-Round Manuscript Review',
  full_research: 'Full Research Pipeline',
  chinese_paper: 'Chinese Academic Paper',
  humanities_paper: 'Humanities & Social Sciences Paper',
  thesis: 'Degree Thesis',
  existing_materials: 'Draft from Existing Materials',
  market_research: 'Market Research',
  math_modeling: 'Math Modeling Contest',
  big_data_contest: 'Big Data Contest',
}

const enTemplateSummaries: Record<TemplateId, string> = {
  freeform: 'Start directly with project chat, materials, and standalone research tasks.',
  topic: 'Generate candidate topics from verified literature and select a research direction.',
  proposal: 'Draft a structured degree proposal section by section with defense preparation and delivery checks.',
  literature_review: 'Organize themes and evidence strictly from verified references in your literature library.',
  paper: 'Plan arguments from an outline, write the manuscript, and run structural consistency checks.',
  course_paper: 'Organize research methods and evidence to write a structured course paper with Word export.',
  course_report: 'Audit factual materials first, then draft implementation, observations, and reflections.',
  software_registration: 'Assemble versioned source documentation and user manuals with PDF and Word exports.',
  patent_disclosure: 'Synthesize technical disclosures from materials with schematic SVG figures and evidence checks.',
  interactive_survey: 'Author and publish interactive questionnaires, collect responses, and run survey analytics.',
  engineering_project: 'Edit static web prototypes in the workspace with version-pinned sandboxed HTML preview.',
  experiment: 'Define research scope and build an auditable experiment plan with optional checklists.',
  automatic_review: 'Review saved Markdown drafts across rounds with authorized revisions and re-evaluation.',
  full_research: 'End-to-end research pipeline from scope and literature to experiment plan, manuscript, and checks.',
  chinese_paper: 'Targeted at Chinese journals and conferences: scope, Chinese outline, manuscript, and checks.',
  humanities_paper: 'Tailored for humanities and social sciences: research framing, outline, manuscript, and checks.',
  thesis: 'Structured degree thesis drafting with literature grounding, chapters, and formatting checks.',
  existing_materials: 'Consolidate uploaded notes, data, and drafts into a cohesive verifiable manuscript.',
  market_research: 'Combine survey cleaning, statistical modeling, and structured market research reporting.',
  math_modeling: 'Contest-ready workflow supporting public math modeling rules, modeling, and paper delivery.',
  big_data_contest: 'Structured big data competition workflow from problem framing to methodology and delivery.',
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
