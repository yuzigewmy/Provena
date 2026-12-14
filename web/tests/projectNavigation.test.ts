import assert from 'node:assert/strict'
import test from 'node:test'
import {
  classifyProjectEvent,
  initialProjectNavigationState,
  planResearchContextNavigation,
  reduceProjectNavigation,
} from '../src/projectNavigationState.ts'

test('classifyProjectEvent maps SSE events to targeted domain invalidations', () => {
  assert.deepEqual(classifyProjectEvent('workflow.step'), {
    workflow: true,
    task: false,
    evidence: false,
    memory: true,
  })
  assert.deepEqual(classifyProjectEvent('task.updated'), {
    workflow: false,
    task: true,
    evidence: true,
    memory: true,
  })
  assert.deepEqual(classifyProjectEvent('file.saved'), {
    workflow: false,
    task: false,
    evidence: true,
    memory: true,
  })
  assert.deepEqual(classifyProjectEvent('turn.updated'), {
    workflow: false,
    task: false,
    evidence: false,
    memory: false,
  })
})

test('reduceProjectNavigation increments only affected SSE ticks and resets cleanly', () => {
  let state = initialProjectNavigationState()
  state = reduceProjectNavigation(state, { type: 'sse_event', kind: 'workflow.checkpoint' })
  assert.equal(state.workflowEventTick, 1)
  assert.equal(state.taskEventTick, 0)
  assert.equal(state.evidenceEventTick, 0)
  assert.equal(state.memoryEventTick, 1)

  state = reduceProjectNavigation(state, { type: 'sse_event', kind: 'file.saved' })
  assert.equal(state.workflowEventTick, 1)
  assert.equal(state.evidenceEventTick, 1)
  assert.equal(state.memoryEventTick, 2)

  state = reduceProjectNavigation(state, { type: 'prefill_conversation', text: 'Check claim', contextScope: 'selected' })
  assert.equal(state.conversationPrefill?.seq, 1)

  state = reduceProjectNavigation(state, { type: 'reset' })
  assert.deepEqual(state, initialProjectNavigationState())
})

test('planResearchContextNavigation routes file, result, and revision tickets accurately', () => {
  // 1. File quote when docked copilot is closed -> jumps to conversation tab
  const fileClosed = planResearchContextNavigation(
    { kind: 'file', versionId: 'v1', path: 'paper/main.md', promptDraft: '核对边界' },
    false,
  )
  assert.deepEqual(fileClosed.navigation, { tab: 'conversation', hash: '#conversation-title' })
  assert.equal(fileClosed.actions.length, 1)

  // 2. File quote when docked copilot is already open -> stays on current tab
  const fileOpen = planResearchContextNavigation(
    { kind: 'file', versionId: 'v1', path: 'paper/main.md', promptDraft: '核对边界' },
    true,
  )
  assert.equal(fileOpen.navigation, undefined)

  // 3. Task result binding -> jumps to manuscript evidence anchor
  const resultPlan = planResearchContextNavigation({ kind: 'result', taskId: 't-1' }, false)
  assert.deepEqual(resultPlan.navigation, { tab: 'manuscript', hash: '#manuscript-evidence-anchor' })

  // 4. Rerun experiment ticket -> jumps to compute tab with task proposal prefill
  const rerunPlan = planResearchContextNavigation(
    { kind: 'ticket', category: 'rerun_experiment', promptDraft: '补充敏感性分析' },
    false,
  )
  assert.deepEqual(rerunPlan.navigation, { tab: 'compute' })
  assert.deepEqual(rerunPlan.actions, [{ type: 'prefill_task_proposal', instruction: '补充敏感性分析' }])

  // 5. Prose-only ticket with pinned version -> opens exact version/bytes with quantitative data safeguard
  const prosePlan = planResearchContextNavigation(
    {
      kind: 'ticket',
      category: 'prose_only',
      versionId: 'ver-42',
      path: 'paper/main.md',
      startByte: 12,
      endByte: 48,
      reviewKind: 'manuscript',
      reviewRunId: 'rev-9',
      findingNumber: 2,
      promptDraft: '收紧因果措辞',
    },
    false,
  )
  assert.deepEqual(prosePlan.navigation, { tab: 'manuscript' })
  let nextState = initialProjectNavigationState()
  for (const act of prosePlan.actions) {
    nextState = reduceProjectNavigation(nextState, act)
  }
  assert.equal(nextState.workspaceReviewTarget?.versionId, 'ver-42')
  assert.equal(nextState.workspaceReviewTarget?.startByte, 12)
  assert.equal(nextState.workspaceReviewTarget?.endByte, 48)
  assert.deepEqual(nextState.workspaceReviewTarget?.finding, { reviewId: 'rev-9', number: 2 })
  assert.equal(
    nextState.workspaceReviewTarget?.editInstruction,
    '[仅润色表述，严禁修改定量实验数据] 收紧因果措辞',
  )
})
