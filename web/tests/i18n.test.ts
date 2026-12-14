import assert from 'node:assert/strict'
import test from 'node:test'
import {
  enMessages,
  enTemplateDeliverables,
  enTemplateLabels,
  enTemplateScenarioHints,
  enTemplateSummaries,
  zhMessages,
  zhTemplateScenarioHints,
} from '../src/i18nMessages.ts'

const cjkPattern = /[\u4e00-\u9fff]/

const expectedTemplateIds = [
  'freeform',
  'topic',
  'proposal',
  'literature_review',
  'paper',
  'course_paper',
  'course_report',
  'software_registration',
  'patent_disclosure',
  'interactive_survey',
  'engineering_project',
  'experiment',
  'automatic_review',
  'full_research',
  'chinese_paper',
  'humanities_paper',
  'thesis',
  'existing_materials',
  'market_research',
  'math_modeling',
  'big_data_contest',
] as const

test('zhMessages and enMessages maintain 100% key parity and non-empty translations', () => {
  const zhKeys = Object.keys(zhMessages).sort()
  const enKeys = Object.keys(enMessages).sort()
  assert.deepEqual(enKeys, zhKeys)

  for (const key of zhKeys) {
    const zhVal = zhMessages[key as keyof typeof zhMessages]
    const enVal = enMessages[key as keyof typeof enMessages]
    assert.ok(zhVal.trim().length > 0, `zhMessages[${key}] must not be empty`)
    assert.ok(enVal.trim().length > 0, `enMessages[${key}] must not be empty`)
    assert.equal(
      cjkPattern.test(enVal),
      false,
      `enMessages[${key}] must not contain untranslated Chinese characters: ${enVal}`,
    )
  }
})

test('all 21 templates have English labels, summaries, and localized scenario hints without CJK leakage', () => {
  assert.equal(Object.keys(enTemplateLabels).length, expectedTemplateIds.length)
  assert.equal(Object.keys(enTemplateSummaries).length, expectedTemplateIds.length)

  for (const id of expectedTemplateIds) {
    const label = enTemplateLabels[id]
    const summary = enTemplateSummaries[id]
    assert.ok(label && label.trim().length > 0, `missing enTemplateLabels[${id}]`)
    assert.ok(summary && summary.trim().length > 0, `missing enTemplateSummaries[${id}]`)
    assert.equal(cjkPattern.test(label), false, `CJK found in enTemplateLabels[${id}]: ${label}`)
    assert.equal(cjkPattern.test(summary), false, `CJK found in enTemplateSummaries[${id}]: ${summary}`)
    const deliverables = enTemplateDeliverables[id]
    assert.ok(Array.isArray(deliverables) && deliverables.length > 0, `missing enTemplateDeliverables[${id}]`)
    for (const item of deliverables) {
      assert.ok(item.trim().length > 0)
      assert.equal(cjkPattern.test(item), false, `CJK found in enTemplateDeliverables[${id}]: ${item}`)
    }
  }

  const zhHintKeys = Object.keys(zhTemplateScenarioHints).sort()
  const enHintKeys = Object.keys(enTemplateScenarioHints).sort()
  assert.deepEqual(enHintKeys, zhHintKeys)
  for (const key of enHintKeys) {
    const hint = enTemplateScenarioHints[key as keyof typeof enTemplateScenarioHints] ?? ''
    assert.ok(hint.trim().length > 0)
    assert.equal(cjkPattern.test(hint), false, `CJK found in enTemplateScenarioHints[${key}]: ${hint}`)
  }
})
