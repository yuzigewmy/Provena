const utf8Encoder = new TextEncoder()
const utf8Decoder = new TextDecoder()

export interface Utf8LineIndex {
  readonly content: string
  readonly totalBytes: number
  readonly lineCharStarts: Int32Array
  readonly lineByteStarts: Int32Array
}

export interface Utf8SelectionSpan {
  readonly startByte: number
  readonly endByte: number
  readonly text: string
}

export interface CharSelectionSpan {
  readonly charStart: number
  readonly charEnd: number
  readonly lineNumber: number
  readonly totalLines: number
  readonly text: string
}

function isLowSurrogateAt(text: string, offset: number): boolean {
  if (offset <= 0 || offset >= text.length) return false
  const code = text.charCodeAt(offset)
  return code >= 0xdc00 && code <= 0xdfff
}

/**
 * Builds a line-level UTF-16 <-> UTF-8 offset table once per saved document version.
 * Turns selection offset lookup on 100 KiB - 5 MiB manuscripts from O(N) full-prefix
 * allocation into O(log L) binary search + single-line encoding.
 */
export function buildUtf8LineIndex(content: string): Utf8LineIndex {
  const charStarts: number[] = [0]
  const byteStarts: number[] = [0]
  let runningBytes = 0
  let lineStart = 0

  for (let i = 0; i < content.length; i++) {
    if (content.charCodeAt(i) === 10 /* \n */) {
      runningBytes += utf8Encoder.encode(content.slice(lineStart, i)).length + 1
      lineStart = i + 1
      charStarts.push(lineStart)
      byteStarts.push(runningBytes)
    }
  }
  if (lineStart < content.length) {
    runningBytes += utf8Encoder.encode(content.slice(lineStart)).length
  }

  return {
    content,
    totalBytes: runningBytes,
    lineCharStarts: Int32Array.from(charStarts),
    lineByteStarts: Int32Array.from(byteStarts),
  }
}

function findLineByCharOffset(lineCharStarts: Int32Array, charOffset: number): number {
  let lo = 0
  let hi = lineCharStarts.length - 1
  while (lo < hi) {
    const mid = (lo + hi + 1) >>> 1
    if (lineCharStarts[mid] <= charOffset) lo = mid
    else hi = mid - 1
  }
  return lo
}

function findLineByByteOffset(lineByteStarts: Int32Array, byteOffset: number): number {
  let lo = 0
  let hi = lineByteStarts.length - 1
  while (lo < hi) {
    const mid = (lo + hi + 1) >>> 1
    if (lineByteStarts[mid] <= byteOffset) lo = mid
    else hi = mid - 1
  }
  return lo
}

export function charOffsetToUtf8Byte(index: Utf8LineIndex, charOffset: number): number {
  if (charOffset <= 0) return 0
  if (charOffset >= index.content.length) return index.totalBytes
  const lineIdx = findLineByCharOffset(index.lineCharStarts, charOffset)
  const lineCharStart = index.lineCharStarts[lineIdx]
  const intraLineSlice = index.content.slice(lineCharStart, charOffset)
  return index.lineByteStarts[lineIdx] + utf8Encoder.encode(intraLineSlice).length
}

/**
 * Maps browser textarea selectionStart/selectionEnd (after CRLF normalization) to UTF-8 byte offsets.
 * Fast-exits in O(1) with zero allocations when selection is collapsed (cursor move).
 */
export function charRangeToUtf8Selection(
  index: Utf8LineIndex,
  startChar: number,
  endChar: number,
): Utf8SelectionSpan | undefined {
  if (startChar >= endChar || startChar < 0 || endChar > index.content.length) {
    return undefined
  }
  if (isLowSurrogateAt(index.content, startChar) || isLowSurrogateAt(index.content, endChar)) {
    return undefined
  }
  const startByte = charOffsetToUtf8Byte(index, startChar)
  const endByte = charOffsetToUtf8Byte(index, endChar)
  if (endByte <= startByte) return undefined
  return {
    startByte,
    endByte,
    text: index.content.slice(startChar, endChar),
  }
}

export function utf8RangeToCharSelection(
  index: Utf8LineIndex,
  startByte: number,
  endByte: number,
): CharSelectionSpan | undefined {
  if (startByte < 0 || endByte <= startByte || endByte > index.totalBytes) {
    return undefined
  }
  const startLine = findLineByByteOffset(index.lineByteStarts, startByte)
  const endLine = findLineByByteOffset(index.lineByteStarts, endByte)
  const sliceCharStart = index.lineCharStarts[startLine]
  const sliceCharEnd = endLine + 1 < index.lineCharStarts.length
    ? index.lineCharStarts[endLine + 1]
    : index.content.length
  const baseByte = index.lineByteStarts[startLine]
  const windowBytes = utf8Encoder.encode(index.content.slice(sliceCharStart, sliceCharEnd))
  const relStart = startByte - baseByte
  const relEnd = endByte - baseByte
  if (relStart < 0 || relEnd > windowBytes.length) return undefined

  const prefix = utf8Decoder.decode(windowBytes.subarray(0, relStart))
  const selected = utf8Decoder.decode(windowBytes.subarray(relStart, relEnd))
  if (!index.content.slice(sliceCharStart).startsWith(prefix + selected)) {
    return undefined
  }
  const charStart = sliceCharStart + prefix.length
  const charEnd = charStart + selected.length
  return {
    charStart,
    charEnd,
    lineNumber: startLine + 1,
    totalLines: index.lineCharStarts.length,
    text: selected,
  }
}
