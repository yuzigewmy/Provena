import assert from 'node:assert/strict'
import { performance } from 'node:perf_hooks'
import test from 'node:test'
import {
  buildUtf8LineIndex,
  charOffsetToUtf8Byte,
  charRangeToUtf8Selection,
  utf8RangeToCharSelection,
} from '../src/utf8Selection.ts'

const encoder = new TextEncoder()

test('charRangeToUtf8Selection fast-exits on collapsed or out-of-bounds ranges', () => {
  const content = '# 校园口袋绿地\n实验组日均停留 15 分钟。\n'
  const index = buildUtf8LineIndex(content)

  assert.equal(charRangeToUtf8Selection(index, 0, 0), undefined)
  assert.equal(charRangeToUtf8Selection(index, 5, 5), undefined)
  assert.equal(charRangeToUtf8Selection(index, 8, 4), undefined)
  assert.equal(charRangeToUtf8Selection(index, -1, 4), undefined)
  assert.equal(charRangeToUtf8Selection(index, 0, content.length + 1), undefined)
})

test('UTF-8 <-> UTF-16 round-trip matches exact byte slices across ASCII, CJK, and math symbols', () => {
  const lines = [
    '# 校园口袋绿地改造对停留时长的影响',
    '',
    '## 1. 数据与样本 (n = 3, Δt ≤ 0.05)',
    '本研究采集了改造前后的日均停留时长配对样本。',
    '实验组日均停留 15 分钟。',
    'Control mean = 10.00 min, variant mean = 12.00 min.',
  ]
  const content = lines.join('\n')
  const rawBytes = encoder.encode(content)
  const index = buildUtf8LineIndex(content)

  assert.equal(index.totalBytes, rawBytes.length)
  assert.equal(index.lineCharStarts.length, lines.length)

  const targetSentence = '实验组日均停留 15 分钟。'
  const charStart = content.indexOf(targetSentence)
  const charEnd = charStart + targetSentence.length

  const utf8Span = charRangeToUtf8Selection(index, charStart, charEnd)
  assert.ok(utf8Span)
  assert.equal(utf8Span.text, targetSentence)
  assert.deepEqual(rawBytes.slice(utf8Span.startByte, utf8Span.endByte), encoder.encode(targetSentence))

  const roundTrip = utf8RangeToCharSelection(index, utf8Span.startByte, utf8Span.endByte)
  assert.deepEqual(roundTrip, {
    charStart,
    charEnd,
    lineNumber: 5,
    totalLines: 6,
    text: targetSentence,
  })
})

test('CRLF multi-line documents preserve exact byte and line numbers', () => {
  const content = 'baseline,variant\r\n10,12\r\n备注：第 3 行含中文与公式 α + β = γ\r\n'
  const rawBytes = encoder.encode(content)
  const index = buildUtf8LineIndex(content)

  assert.equal(index.totalBytes, rawBytes.length)

  const target = '第 3 行含中文与公式 α + β = γ'
  const start = content.indexOf(target)
  const end = start + target.length

  const span = charRangeToUtf8Selection(index, start, end)
  assert.ok(span)
  assert.deepEqual(rawBytes.slice(span.startByte, span.endByte), encoder.encode(target))

  const charSpan = utf8RangeToCharSelection(index, span.startByte, span.endByte)
  assert.ok(charSpan)
  assert.equal(charSpan.charStart, start)
  assert.equal(charSpan.charEnd, end)
  assert.equal(charSpan.lineNumber, 3)
  assert.equal(charSpan.text, target)
})

test('surrogate pairs reject split UTF-16 code units and round-trip full astral symbols', () => {
  const content = '实验标记 🧪 样本 A\n对照组 🧬 样本 B\n'
  const index = buildUtf8LineIndex(content)
  const emojiStart = content.indexOf('🧪')

  // Emoji '🧪' occupies 2 UTF-16 code units (emojiStart, emojiStart + 1) and 4 UTF-8 bytes.
  assert.equal('🧪'.length, 2)
  assert.equal(charRangeToUtf8Selection(index, emojiStart, emojiStart + 1), undefined)
  assert.equal(charRangeToUtf8Selection(index, emojiStart + 1, emojiStart + 4), undefined)

  const fullEmoji = charRangeToUtf8Selection(index, emojiStart, emojiStart + 2)
  assert.ok(fullEmoji)
  assert.equal(fullEmoji.endByte - fullEmoji.startByte, 4)
  assert.equal(fullEmoji.text, '🧪')

  const decoded = utf8RangeToCharSelection(index, fullEmoji.startByte, fullEmoji.endByte)
  assert.ok(decoded)
  assert.equal(decoded.charStart, emojiStart)
  assert.equal(decoded.charEnd, emojiStart + 2)
  assert.equal(decoded.text, '🧪')
})

test('100 KiB multi-line manuscript index resolves 1,000 selections accurately and quickly', () => {
  const paragraph = '第 %d 节：多层复杂网络耦合传播阈值 β_c = 0.142 ± 0.008 (p < 0.001)，零模型 z-score = 6.41。'
  const lines: string[] = []
  let byteCount = 0
  let i = 1
  while (byteCount < 105_000) {
    const line = paragraph.replace('%d', String(i))
    lines.push(line)
    byteCount += encoder.encode(line).length + 1
    i++
  }
  const manuscript = lines.join('\n')
  const fullBytes = encoder.encode(manuscript)

  const t0 = performance.now()
  const index = buildUtf8LineIndex(manuscript)
  assert.equal(index.totalBytes, fullBytes.length)

  for (let step = 0; step < 1_000; step++) {
    const lineNo = (step * 7) % lines.length
    const charStart = index.lineCharStarts[lineNo] + 4
    const charEnd = charStart + 18
    const span = charRangeToUtf8Selection(index, charStart, charEnd)
    assert.ok(span)
    assert.equal(span.startByte, charOffsetToUtf8Byte(index, charStart))
    const back = utf8RangeToCharSelection(index, span.startByte, span.endByte)
    assert.ok(back)
    assert.equal(back.charStart, charStart)
    assert.equal(back.charEnd, charEnd)
    assert.equal(back.lineNumber, lineNo + 1)
  }
  const elapsedMs = performance.now() - t0

  // Even on slower CI runners, 1 index build + 1,000 O(log L) round-trips stays well below 200 ms.
  assert.ok(elapsedMs < 250, `expected < 250ms, got ${elapsedMs.toFixed(2)}ms`)
})
