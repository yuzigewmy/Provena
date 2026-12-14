import { createContext, useCallback, useContext, useEffect, useMemo, useReducer } from 'react'
import type { ComparisonReviewTarget } from './EvidenceReview'
import type { ResearchContext } from './executorApi'
import type { ProjectDomainTab } from './ProjectDetails'
import {
  initialProjectNavigationState,
  planResearchContextNavigation,
  reduceProjectNavigation,
} from './projectNavigationState'
import type { ProjectNavigationState } from './projectNavigationState'
import { subscribeProjectEvents } from './projects'
import type { WorkspaceReviewTarget } from './WorkspacePanel'

export interface ProjectNavigationController {
  readonly state: ProjectNavigationState
  readonly selectTab: (tab: ProjectDomainTab, options?: { pushHistory?: boolean; hash?: string }) => void
  readonly bumpWorkflowRefresh: () => void
  readonly bumpEvidenceRevision: () => void
  readonly prefillConversation: (text: string, contextScope?: 'project' | 'selected') => void
  readonly focusWorkspaceReview: (
    target: Omit<WorkspaceReviewTarget, 'seq'>,
    focusSourceLinkId?: string | null,
  ) => void
  readonly requestComparisonRerun: (target: ComparisonReviewTarget) => void
  readonly dismissComparisonTarget: () => void
  readonly returnToEvidenceReview: (target: ComparisonReviewTarget) => void
  readonly openResearchContext: (ctx: ResearchContext) => void
}

export const ProjectNavigationContext = createContext<ProjectNavigationController | null>(null)

export function useProjectNavigation(): ProjectNavigationController {
  const ctx = useContext(ProjectNavigationContext)
  if (!ctx) {
    throw new Error('useProjectNavigation must be used inside ProjectNavigationContext.Provider')
  }
  return ctx
}

export function useProjectNavigationController({
  projectId,
  copilotOpen,
  selectTab,
}: {
  projectId: string
  copilotOpen: boolean
  selectTab: (tab: ProjectDomainTab, options?: { pushHistory?: boolean; hash?: string }) => void
}): ProjectNavigationController {
  const [state, dispatch] = useReducer(reduceProjectNavigation, undefined, initialProjectNavigationState)

  useEffect(() => {
    dispatch({ type: 'reset' })
  }, [projectId])

  // Single shared SSE subscription per mounted projectId: drives live invalidation ticks
  // for workflow, task queue, evidence checks, and project memory without redundant polling.
  useEffect(() => {
    if (!projectId) return
    const controller = new AbortController()
    subscribeProjectEvents({
      projectId,
      afterSeq: 0,
      limit: 20,
      signal: controller.signal,
      onSnapshot: () => {
        // Initial history snapshot establishes the monotonic sequence cursor; panels fetch initial state directly.
      },
      onEvent: (event) => {
        if (!controller.signal.aborted) {
          dispatch({ type: 'sse_event', kind: event.kind })
        }
      },
    })
    return () => controller.abort()
  }, [projectId])

  const bumpWorkflowRefresh = useCallback(() => {
    dispatch({ type: 'bump_workflow' })
  }, [])

  const bumpEvidenceRevision = useCallback(() => {
    dispatch({ type: 'bump_evidence' })
  }, [])

  const prefillConversation = useCallback((text: string, contextScope?: 'project' | 'selected') => {
    dispatch({ type: 'prefill_conversation', text, contextScope })
  }, [])

  const focusWorkspaceReview = useCallback(
    (target: Omit<WorkspaceReviewTarget, 'seq'>, focusSourceLinkId?: string | null) => {
      dispatch({ type: 'focus_workspace_review', target, focusSourceLinkId })
    },
    [],
  )

  const requestComparisonRerun = useCallback(
    (target: ComparisonReviewTarget) => {
      dispatch({ type: 'request_comparison_rerun', target })
      selectTab('compute', { pushHistory: true })
    },
    [selectTab],
  )

  const dismissComparisonTarget = useCallback(() => {
    dispatch({ type: 'dismiss_comparison_target' })
  }, [])

  const returnToEvidenceReview = useCallback(
    (target: ComparisonReviewTarget) => {
      dispatch({ type: 'return_to_evidence_review', sourceLinkId: target.sourceLinkId })
      selectTab('manuscript', { pushHistory: true })
    },
    [selectTab],
  )

  const openResearchContext = useCallback(
    (ctx: ResearchContext) => {
      const plan = planResearchContextNavigation(ctx, copilotOpen)
      for (const action of plan.actions) {
        dispatch(action)
      }
      if (plan.navigation) {
        selectTab(plan.navigation.tab, { pushHistory: true, hash: plan.navigation.hash })
      }
    },
    [copilotOpen, selectTab],
  )

  return useMemo(
    () => ({
      state,
      selectTab,
      bumpWorkflowRefresh,
      bumpEvidenceRevision,
      prefillConversation,
      focusWorkspaceReview,
      requestComparisonRerun,
      dismissComparisonTarget,
      returnToEvidenceReview,
      openResearchContext,
    }),
    [
      state,
      selectTab,
      bumpWorkflowRefresh,
      bumpEvidenceRevision,
      prefillConversation,
      focusWorkspaceReview,
      requestComparisonRerun,
      dismissComparisonTarget,
      returnToEvidenceReview,
      openResearchContext,
    ],
  )
}
