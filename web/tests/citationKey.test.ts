import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import test from 'node:test'
import { citationKeyForDoi, extractDoisFromText } from '../src/citationKey.ts'

test('citationKeyForDoi matches Go crypto/sha256 first-8-byte ref-<hex> format identically', () => {
  const sampleDois = [
    '10.1038/s41586-023-06221-2',
    '10.1126/science.abq1158',
    '10.1103/RevModPhys.74.47',
    '10.48550/arXiv.2401.12345',
    '10.1000/中文-utf8-test',
  ]
  for (const doi of sampleDois) {
    const expectedHex = createHash('sha256').update(doi, 'utf8').digest('hex').slice(0, 16)
    assert.equal(citationKeyForDoi(doi), `ref-${expectedHex}`)
  }
})

test('extractDoisFromText parses BibTeX, doi.org URLs, and CJK punctuation cleanly with deduplication', () => {
  const raw = `
    @article{barabasi1999,
      title = {Emergence of Scaling in Random Networks},
      doi = {10.1126/science.286.5439.509},
    }
    参考链接 https://doi.org/10.1038/30918，以及重复项 DOI: 10.1126/SCIENCE.286.5439.509。
    括号包裹 (https://dx.doi.org/10.1103/PhysRevE.69.026113);
  `
  const extracted = extractDoisFromText(raw)
  assert.deepEqual(extracted, [
    '10.1126/science.286.5439.509',
    '10.1038/30918',
    '10.1103/PhysRevE.69.026113',
  ])
})
