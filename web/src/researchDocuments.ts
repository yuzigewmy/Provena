import brief from './research-templates/brief.md?raw'
import candidates from './research-templates/candidates.md?raw'
import contract from './research-templates/contract.md?raw'
import claimLedger from './research-templates/claim-ledger.md?raw'
import redTeamPremortem from './research-templates/red-team-premortem.md?raw'
import networkDatasetCard from './research-templates/network-dataset-card.md?raw'
import networkSimulationProtocol from './research-templates/network-simulation-protocol.md?raw'
import experimentPlan from './research-templates/experiment-plan.md?raw'
import experimentLog from './research-templates/experiment-log.md?raw'
import findings from './research-templates/findings.md?raw'
import negativeResults from './research-templates/negative-results.md?raw'
import paperNarrative from './research-templates/paper-narrative.md?raw'
import chapterTablePlan from './research-templates/chapter-table-plan.md?raw'
import rebuttalFaq from './research-templates/rebuttal-faq.md?raw'

export const researchBriefPath = 'research/brief.md'
export const claimLedgerPath = 'research/claim-ledger.md'

export const researchDocumentTemplates = [
  { id: 'brief', label: '研究简报', path: researchBriefPath, content: brief },
  { id: 'candidates', label: '候选清单', path: 'research/candidates.md', content: candidates },
  { id: 'contract', label: '研究契约', path: 'research/contract.md', content: contract },
  { id: 'claim-ledger', label: '主张-证据账本', path: claimLedgerPath, content: claimLedger },
  { id: 'red-team-premortem', label: '红队预演与证伪清单', path: 'research/red-team-premortem.md', content: redTeamPremortem },
  { id: 'network-dataset-card', label: '复杂网络数据集卡片', path: 'research/network-dataset-card.md', content: networkDatasetCard },
  { id: 'network-simulation-protocol', label: '网络动力学与鲁棒性仿真协议', path: 'research/network-simulation-protocol.md', content: networkSimulationProtocol },
  { id: 'experiment-plan', label: '实验计划', path: 'research/experiment-plan.md', content: experimentPlan },
  { id: 'experiment-log', label: '实验日志', path: 'research/experiment-log.md', content: experimentLog },
  { id: 'findings', label: '发现记录', path: 'research/findings.md', content: findings },
  { id: 'negative-results', label: '负结果与排坑档案', path: 'research/negative-results.md', content: negativeResults },
  { id: 'paper-narrative', label: '论文叙事', path: 'paper/narrative.md', content: paperNarrative },
  { id: 'chapter-table-plan', label: '章表计划', path: 'paper/chapter-table-plan.md', content: chapterTablePlan },
  { id: 'rebuttal-faq', label: '审稿质疑与回复台账', path: 'paper/rebuttal-faq.md', content: rebuttalFaq },
] as const

export type ResearchDocumentTemplate = (typeof researchDocumentTemplates)[number]
