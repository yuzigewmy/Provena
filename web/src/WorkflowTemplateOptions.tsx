import { useId } from 'react'
import type { TemplateId } from './projects'

export type WorkflowTemplateParamsDraft = Record<string, string>

interface FieldDef {
  key: string
  label: string
  kind: 'text' | 'number' | 'select' | 'textarea'
  placeholder?: string
  defaultValue?: string
  options?: ReadonlyArray<{ value: string; label: string }>
  fullWidth?: boolean
  rows?: number
}

const TEMPLATE_FIELD_DEFS: Partial<Record<TemplateId, ReadonlyArray<FieldDef>>> = {
  paper: [
    { key: '目标期刊或会议', label: '目标期刊 / 会议（可选）', kind: 'text', placeholder: '例如 IEEE TNNLS / Nature Comms / 计算机学报' },
    { key: '目标篇幅与字数', label: '目标字数 / 篇幅', kind: 'text', defaultValue: '8000 字 / 约 10 页', placeholder: '例如 8000 字 / 8 页双栏' },
    { key: '核心贡献与补充说明', label: '核心贡献或写作补充要求（可选）', kind: 'textarea', fullWidth: true, rows: 2, placeholder: '简述本文拟解决的核心问题、主要方法与希望突出的创新点…' },
  ],
  experiment: [
    { key: '核心研究假设与待测指标', label: '研究假设与核心评估指标', kind: 'text', placeholder: '例如 F1 / AUC / 模块度 Q / 渗流阈值 p_c' },
    { key: '基线方法与消融维度', label: '对照基线与消融维度（可选）', kind: 'text', placeholder: '例如 配置模型零模型、ER 随机图、移除注意力模块' },
    { key: '实验背景与约束说明', label: '实验背景、数据集与资源约束', kind: 'textarea', fullWidth: true, rows: 3, placeholder: '说明拟验证的科学问题、数据集来源、硬件/时间限制及需要规避的泄露风险…' },
  ],
  full_research: [
    { key: '学科领域', label: '学科领域', kind: 'text', placeholder: '例如 复杂网络 / 人工智能 / 生物信息 / 管理科学' },
    { key: '写作语言', label: '成稿语言', kind: 'select', defaultValue: '中文', options: [
      { value: '中文', label: '中文' },
      { value: '英文', label: '英文' },
    ] },
    { key: '目标投稿档位', label: '目标投稿期刊 / 会议（可选）', kind: 'text', placeholder: '例如 SCI 一区 / CCF-A / CSSCI 核心' },
    { key: '研究问题与初步设想', label: '研究问题、数据基础与初步设想', kind: 'textarea', fullWidth: true, rows: 3, placeholder: '描述你的核心研究方向、手头已有的数据或代码基础，以及希望验证的关键科学问题…' },
  ],
  chinese_paper: [
    { key: '目标期刊级别', label: '目标中文期刊类型', kind: 'select', defaultValue: '北大核心 / CSSCI / CSCD', options: [
      { value: '北大核心 / CSSCI / CSCD', label: '北大核心 / CSSCI / CSCD' },
      { value: '中文 EI / 卓越期刊', label: '中文 EI / 卓越期刊' },
      { value: '普通学术期刊 / 会议', label: '普通学术期刊 / 会议' },
    ] },
    { key: '目标正文字数', label: '目标正文字数', kind: 'number', defaultValue: '8000', placeholder: '8000' },
    { key: '引注规范', label: '参考文献体例', kind: 'select', defaultValue: 'GB/T 7714 顺序编码制', options: [
      { value: 'GB/T 7714 顺序编码制', label: 'GB/T 7714 顺序编码制' },
      { value: 'GB/T 7714 著者-出版年制', label: 'GB/T 7714 著者-出版年制' },
    ] },
    { key: '研究主题与创新点说明', label: '研究主题、方法与投稿要求说明', kind: 'textarea', fullWidth: true, rows: 3, placeholder: '说明拟投稿期刊名称、核心研究问题、实证/理论方法与特殊格式要求…' },
  ],
  humanities_paper: [
    { key: '学科门类', label: '人文社科学科门类', kind: 'select', defaultValue: '社会学 / 传播学', options: [
      { value: '社会学 / 传播学', label: '社会学 / 传播学' },
      { value: '文学 / 语言学', label: '文学 / 语言学' },
      { value: '历史学 / 考古学', label: '历史学 / 考古学' },
      { value: '哲学 / 伦理学', label: '哲学 / 伦理学' },
      { value: '法学 / 政治学', label: '法学 / 政治学' },
      { value: '教育学 / 管理学', label: '教育学 / 管理学' },
    ] },
    { key: '论证范式', label: '主要论证范式', kind: 'select', defaultValue: '理论思辨与文献互证', options: [
      { value: '理论思辨与文献互证', label: '理论思辨与文献互证' },
      { value: '文本细读与阐释', label: '文本细读与阐释' },
      { value: '史料考证与脉络梳理', label: '史料考证与脉络梳理' },
      { value: '田野调查与质性案例', label: '田野调查与质性案例' },
      { value: '跨文化 / 比较研究', label: '跨文化 / 比较研究' },
    ] },
    { key: '引注体例', label: '引注体例', kind: 'select', defaultValue: '页下注（脚注）', options: [
      { value: '页下注（脚注）', label: '页下注（脚注）' },
      { value: '尾注', label: '尾注' },
      { value: '文内夹注（APA / 著者-年份）', label: '文内夹注（APA / 著者-年份）' },
      { value: 'GB/T 7714', label: 'GB/T 7714' },
    ] },
    { key: '核心论点与史料范围', label: '核心论点、对话对象与原始史料/文本说明', kind: 'textarea', fullWidth: true, rows: 3, placeholder: '简述核心议题、拟回应的学术争议以及重点依托的典籍/档案/案例范围…' },
  ],
  thesis: [
    { key: '学历层次', label: '学历层次', kind: 'select', defaultValue: '硕士', options: [
      { value: '本科', label: '本科毕业论文' },
      { value: '硕士', label: '硕士学位论文' },
      { value: '博士', label: '博士学位论文' },
    ] },
    { key: '学位类型', label: '学位类型', kind: 'select', defaultValue: '学术学位', options: [
      { value: '学术学位', label: '学术学位' },
      { value: '专业学位', label: '专业学位' },
    ] },
    { key: '目标正文字数', label: '目标正文字数', kind: 'number', defaultValue: '30000', placeholder: '30000' },
    { key: '章节结构偏好', label: '章节结构', kind: 'select', defaultValue: '五章经典结构（绪论-综述-方法-实证-结论）', options: [
      { value: '五章经典结构（绪论-综述-方法-实证-结论）', label: '五章经典结构（绪论-综述-方法-实证-结论）' },
      { value: '六章扩展结构（含多组实证/讨论专章）', label: '六章扩展结构（含多组实证/讨论专章）' },
      { value: '按学校或导师既有目录编排', label: '按学校或导师既有目录编排' },
    ] },
    { key: '选题背景与学校格式要求', label: '选题背景、核心章节想法与学校格式补充说明', kind: 'textarea', fullWidth: true, rows: 3, placeholder: '说明学位论文核心研究问题、已有实验/调研进展及院系特殊盲审或字数要求…' },
  ],
  existing_materials: [
    { key: '目标成稿体裁', label: '目标成稿体裁', kind: 'select', defaultValue: '学术期刊论文', options: [
      { value: '学术期刊论文', label: '学术期刊论文' },
      { value: '项目研究 / 总结报告', label: '项目研究 / 总结报告' },
      { value: '学位论文章节', label: '学位论文章节' },
      { value: '技术白皮书 / 综述稿', label: '技术白皮书 / 综述稿' },
    ] },
    { key: '写作语言', label: '成稿语言', kind: 'select', defaultValue: '中文', options: [
      { value: '中文', label: '中文' },
      { value: '英文', label: '英文' },
    ] },
    { key: '整合重点与材料说明', label: '整合重点、待补缺口与结构偏好', kind: 'textarea', fullWidth: true, rows: 3, placeholder: '说明你已上传了哪些笔记/数据/草稿，哪些核心结论必须原样保留，以及希望成稿侧重什么视角…' },
  ],
  market_research: [
    { key: '目标调研人群', label: '目标调研人群 / 受众画像', kind: 'text', placeholder: '例如 一二线城市 20–35 岁高校学生或新能源车主' },
    { key: '抽样方式', label: '抽样方式', kind: 'select', defaultValue: '分层抽样', options: [
      { value: '分层抽样', label: '分层抽样' },
      { value: '配额抽样', label: '配额抽样' },
      { value: '简单随机抽样', label: '简单随机抽样' },
      { value: '便利 / 滚雪球抽样', label: '便利 / 滚雪球抽样' },
    ] },
    { key: '预期有效样本量', label: '预期有效样本量（Cochran 基准 385）', kind: 'number', defaultValue: '385', placeholder: '385' },
    { key: '调研背景与核心商业问题', label: '调研背景、核心假设与待决策问题', kind: 'textarea', fullWidth: true, rows: 3, placeholder: '描述想摸清的市场痛点、竞品对比维度、定价/满意度假设，以及最终交付给谁看…' },
  ],
  math_modeling: [
    { key: '赛题题干与数据说明', label: '赛题题干 / 问题摘要与附件数据说明', kind: 'textarea', fullWidth: true, rows: 3, placeholder: '粘贴或概述本题背景、小问列表（问题一/二/三）以及附件数据字段说明（也可先在「资料与文献」上传赛题 PDF）…' },
  ],
  big_data_contest: [
    { key: '赛题任务类型', label: '赛题任务类型', kind: 'select', defaultValue: '表格分类 / 回归预测', options: [
      { value: '表格分类 / 回归预测', label: '表格分类 / 回归预测' },
      { value: '时间序列预测', label: '时间序列预测' },
      { value: '推荐 / 排序（CTR / RecSys）', label: '推荐 / 排序（CTR / RecSys）' },
      { value: '自然语言处理 / 大模型评测', label: '自然语言处理 / 大模型评测' },
      { value: '图挖掘 / 异常检测', label: '图挖掘 / 异常检测' },
      { value: '多模态 / 计算机视觉', label: '多模态 / 计算机视觉' },
    ] },
    { key: '主评估指标', label: '官方主评估指标', kind: 'text', defaultValue: 'AUC / Macro-F1', placeholder: '例如 AUC / F1 / RMSE / MAE / NDCG@10' },
    { key: '数据规模与赛题说明', label: '赛题背景、数据字段与约束说明', kind: 'textarea', fullWidth: true, rows: 3, placeholder: '概述赛题目标、训练/测试集规模、时间切分要求、特征泄露风险及硬件约束…' },
  ],
}

export function initialTemplateParams(templateId: TemplateId): WorkflowTemplateParamsDraft {
  const defs = TEMPLATE_FIELD_DEFS[templateId]
  if (!defs) return {}
  const init: WorkflowTemplateParamsDraft = {}
  for (const def of defs) {
    if (def.defaultValue) init[def.key] = def.defaultValue
  }
  return init
}

export function normalizeTemplateParams(
  templateId: TemplateId,
  draft: WorkflowTemplateParamsDraft,
): Record<string, string> | undefined {
  const defs = TEMPLATE_FIELD_DEFS[templateId]
  if (!defs) return undefined
  const out: Record<string, string> = {}
  for (const def of defs) {
    const val = (draft[def.key] ?? '').trim()
    if (val) out[def.key] = val
  }
  return Object.keys(out).length > 0 ? out : undefined
}

export function WorkflowTemplateOptions({
  templateId,
  draft,
  disabled,
  onChange,
  onOpenMaterials,
  onOpenSurvey,
}: {
  templateId: TemplateId
  draft: WorkflowTemplateParamsDraft
  disabled: boolean
  onChange: (next: WorkflowTemplateParamsDraft) => void
  onOpenMaterials?: () => void
  onOpenSurvey?: () => void
}) {
  const id = useId()
  const defs = TEMPLATE_FIELD_DEFS[templateId]

  return (
    <>
      {templateId === 'market_research' && onOpenSurvey && (
        <div className="workflow-bridge-banner" role="region" aria-label="互动问卷直通入口">
          <div className="workflow-bridge-copy">
            <strong>已直接打通「互动问卷」实证闭环</strong>
            <span className="workflow-note">
              除下方自动化调研报告工作流外，你可随时在本项目内设计跳转问卷、发布工作台填答链接（默认回环监听下当前地址仅供本机访问）、回收答卷 CSV，并使用内置 Cochran 样本量计算器与统计清洗分析。
            </span>
          </div>
          <button type="button" className="button primary" onClick={onOpenSurvey}>
            前往设计并发布互动问卷 →
          </button>
        </div>
      )}

      {templateId === 'existing_materials' && onOpenMaterials && (
        <div className="workflow-bridge-banner" role="region" aria-label="已有材料上传引导">
          <div className="workflow-bridge-copy">
            <strong>建议先上传现有笔记、草稿或数据表</strong>
            <span className="workflow-note">
              第一步「材料清点与缺口识别」会自动读取项目资料库中的文件（零资料也可运行，但上传已有材料后成稿质量会显著提高）。
            </span>
          </div>
          <button type="button" className="button outline" onClick={onOpenMaterials}>
            去「资料与文献」上传材料 →
          </button>
        </div>
      )}

      {defs && defs.length > 0 && (
        <div className="template-params-grid">
          {defs.map((def) => {
            const fieldId = `${id}-${def.key}`
            const value = draft[def.key] ?? ''
            return (
              <div key={def.key} className={`field${def.fullWidth ? ' field-full' : ''}`}>
                <label htmlFor={fieldId}>{def.label}</label>
                {def.kind === 'select' && def.options ? (
                  <select
                    id={fieldId}
                    value={value}
                    disabled={disabled}
                    onChange={(e) => onChange({ ...draft, [def.key]: e.currentTarget.value })}
                  >
                    {def.options.map((opt) => (
                      <option key={opt.value} value={opt.value}>{opt.label}</option>
                    ))}
                  </select>
                ) : def.kind === 'textarea' ? (
                  <textarea
                    id={fieldId}
                    rows={def.rows ?? 3}
                    value={value}
                    placeholder={def.placeholder}
                    readOnly={disabled}
                    onChange={(e) => onChange({ ...draft, [def.key]: e.currentTarget.value })}
                  />
                ) : (
                  <input
                    id={fieldId}
                    type={def.kind}
                    value={value}
                    placeholder={def.placeholder}
                    disabled={disabled}
                    onChange={(e) => onChange({ ...draft, [def.key]: e.currentTarget.value })}
                  />
                )}
              </div>
            )
          })}
        </div>
      )}
    </>
  )
}

export function WorkflowTemplateParamsSummary({ params }: { params?: Record<string, string> }) {
  if (!params) return null
  const entries = Object.entries(params).filter(([, v]) => v.trim() !== '')
  if (entries.length === 0) return null
  return (
    <details className="workflow-artifact-history">
      <summary>本轮专属参数设置（{entries.length} 项）</summary>
      <dl className="project-properties" style={{ marginBlockStart: '0.5rem' }}>
        {entries.map(([k, v]) => (
          <div key={k}><dt>{k}</dt><dd dir="auto">{v}</dd></div>
        ))}
      </dl>
    </details>
  )
}
