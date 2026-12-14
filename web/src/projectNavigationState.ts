import type { ResearchContext } from './executorApi'
import type { ComparisonReviewTarget } from './EvidenceReview'
import type { ProjectDomainTab } from './ProjectDetails'
import type { WorkspaceReviewTarget } from './WorkspacePanel'

export interface ConversationPrefill {
  readonly text: string
  readonly contextScope?: 'project' | 'selected'
  readonly seq: number
}

export interface TaskProposalPrefill {
  readonly instruction: string
  readonly seq: number
}

export interface ProjectNavigationState {
  readonly workspaceReviewTarget?: WorkspaceReviewTarget
  readonly focusSourceLinkId?: string
  readonly comparisonReviewTarget?: ComparisonReviewTarget
  readonly conversationPrefill?: ConversationPrefill
  readonly taskProposalPrefill?: TaskProposalPrefill
  readonly workflowEventTick: number
  readonly taskEventTick: number
  readonly evidenceEventTick: number
  readonly memoryEventTick: number
}

export interface ProjectEventInvalidations {
  readonly workflow: boolean
  readonly task: boolean
  readonly evidence: boolean
  readonly memory: boolean
}

export interface TabNavigationIntent {
  readonly tab: ProjectDomainTab
  readonly hash?: string
}

export type ProjectNavigationAction =
  | { readonly type: 'reset' }
  | { readonly type: 'sse_event'; readonly kind: string }
  | { readonly type: 'bump_workflow' }
  | { readonly type: 'bump_evidence' }
  | { readonly type: 'prefill_conversation'; readonly text: string; readonly contextScope?: 'project' | 'selected' }
  | { readonly type: 'prefill_task_proposal'; readonly instruction: string }
  | {
      readonly type: 'focus_workspace_review'
      readonly target: Omit<WorkspaceReviewTarget, 'seq'>
      readonly focusSourceLinkId?: string | null
    }
  | { readonly type: 'request_comparison_rerun'; readonly target: ComparisonReviewTarget }
  | { readonly type: 'dismiss_comparison_target' }
  | { readonly type: 'return_to_evidence_review'; readonly sourceLinkId?: string }

export function initialProjectNavigationState(): ProjectNavigationState {
  return {
    workflowEventTick: 0,
    taskEventTick: 0,
    evidenceEventTick: 0,
    memoryEventTick: 0,
  }
}

export function classifyProjectEvent(kind: string): ProjectEventInvalidations {
  switch (kind) {
    case 'workflow.step':
    case 'workflow.checkpoint':
      return { workflow: true, task: false, evidence: false, memory: true }
    case 'task.updated':
      return { workflow: false, task: true, evidence: true, memory: true }
    case 'script.updated':
      return { workflow: false, task: true, evidence: false, memory: true }
    case 'review.updated':
      return { workflow: false, task: true, evidence: true, memory: true }
    case 'file.saved':
    case 'workspace.batch_restore':
    case 'archive.imported':
      return { workflow: false, task: false, evidence: true, memory: true }
    default:
      return { workflow: false, task: false, evidence: false, memory: false }
  }
}

export function reduceProjectNavigation(
  state: ProjectNavigationState,
  action: ProjectNavigationAction,
): ProjectNavigationState {
  switch (action.type) {
    case 'reset':
      return initialProjectNavigationState()
    case 'sse_event': {
      const inv = classifyProjectEvent(action.kind)
      if (!inv.workflow && !inv.task && !inv.evidence && !inv.memory) return state
      return {
        ...state,
        workflowEventTick: state.workflowEventTick + (inv.workflow ? 1 : 0),
        taskEventTick: state.taskEventTick + (inv.task ? 1 : 0),
        evidenceEventTick: state.evidenceEventTick + (inv.evidence ? 1 : 0),
        memoryEventTick: state.memoryEventTick + (inv.memory ? 1 : 0),
      }
    }
    case 'bump_workflow':
      return {
        ...state,
        workflowEventTick: state.workflowEventTick + 1,
        memoryEventTick: state.memoryEventTick + 1,
      }
    case 'bump_evidence':
      return {
        ...state,
        evidenceEventTick: state.evidenceEventTick + 1,
        memoryEventTick: state.memoryEventTick + 1,
      }
    case 'prefill_conversation':
      return {
        ...state,
        conversationPrefill: {
          text: action.text,
          contextScope: action.contextScope,
          seq: (state.conversationPrefill?.seq ?? 0) + 1,
        },
      }
    case 'prefill_task_proposal':
      return {
        ...state,
        taskProposalPrefill: {
          instruction: action.instruction,
          seq: (state.taskProposalPrefill?.seq ?? 0) + 1,
        },
      }
    case 'focus_workspace_review':
      return {
        ...state,
        ...(action.focusSourceLinkId !== undefined
          ? { focusSourceLinkId: action.focusSourceLinkId ?? undefined }
          : {}),
        workspaceReviewTarget: {
          ...action.target,
          seq: (state.workspaceReviewTarget?.seq ?? 0) + 1,
        },
      }
    case 'request_comparison_rerun':
      return {
        ...state,
        comparisonReviewTarget: action.target,
      }
    case 'dismiss_comparison_target':
      return {
        ...state,
        comparisonReviewTarget: undefined,
      }
    case 'return_to_evidence_review':
      return {
        ...state,
        focusSourceLinkId: action.sourceLinkId,
        evidenceEventTick: state.evidenceEventTick + 1,
      }
  }
}

export function planResearchContextNavigation(
  ctx: ResearchContext,
  copilotOpen: boolean,
): {
  readonly actions: readonly ProjectNavigationAction[]
  readonly navigation?: TabNavigationIntent
} {
  if (ctx.kind === 'file' || ctx.kind === 'pdf') {
    const actions: ProjectNavigationAction[] = ctx.promptDraft
      ? [{ type: 'prefill_conversation', text: ctx.promptDraft, contextScope: 'selected' }]
      : []
    return {
      actions,
      navigation: copilotOpen ? undefined : { tab: 'conversation', hash: '#conversation-title' },
    }
  }

  if (ctx.kind === 'result') {
    return {
      actions: [
        {
          type: 'focus_workspace_review',
          target: { versionId: '', fallbackToFirstMarkdown: true },
        },
      ],
      navigation: { tab: 'manuscript', hash: '#manuscript-evidence-anchor' },
    }
  }

  // ctx.kind === 'ticket'
  if (ctx.category === 'rerun_experiment') {
    const actions: ProjectNavigationAction[] = ctx.promptDraft
      ? [{ type: 'prefill_task_proposal', instruction: ctx.promptDraft }]
      : []
    return {
      actions,
      navigation: { tab: 'compute' },
    }
  }

  if (ctx.category === 'update_contract_ledger') {
    const actions: ProjectNavigationAction[] = [
      {
        type: 'focus_workspace_review',
        target: {
          versionId: '',
          path: ctx.path || 'research/claim-ledger.md',
        },
      },
    ]
    if (ctx.promptDraft) {
      actions.push({
        type: 'prefill_conversation',
        text: ctx.promptDraft,
        contextScope: 'project',
      })
    }
    return {
      actions,
      navigation: { tab: 'manuscript' },
    }
  }

  if (ctx.category === 'open_review' || !ctx.versionId) {
    return {
      actions: [
        {
          type: 'focus_workspace_review',
          target: {
            versionId: '',
            openReviewOnly: true,
            fallbackToFirstMarkdown: true,
          },
        },
      ],
      navigation: { tab: 'manuscript' },
    }
  }

  return {
    actions: [
      {
        type: 'focus_workspace_review',
        target: {
          versionId: ctx.versionId,
          path: ctx.path,
          line: ctx.line,
          startByte: ctx.startByte,
          endByte: ctx.endByte,
          finding: ctx.reviewKind === 'manuscript' && ctx.reviewRunId && ctx.findingNumber
            ? { reviewId: ctx.reviewRunId, number: ctx.findingNumber }
            : undefined,
          editInstruction: ctx.promptDraft
            ? `[仅润色表述，严禁修改定量实验数据] ${ctx.promptDraft}`
            : undefined,
        },
      },
    ],
    navigation: { tab: 'manuscript' },
  }
}
