import { useEffect, useId, useMemo, useRef, useState } from 'react'
import type { ChangeEvent, FormEvent } from 'react'
import { citationKeyForDoi, extractDoisFromText } from './citationKey'
import { SearchIcon } from './Icons'
import { t, useLocale } from './i18n'
import { errorMessage } from './projects'
import { bibliographyPath, doiUrl, listCitations, saveCitation, searchLiterature } from './literature'
import type { Citation, Work } from './literature'
import './literature.css'

const dateFormat = new Intl.DateTimeFormat('zh-CN', { dateStyle: 'medium' })

function citationScopeLabel(locale: ReturnType<typeof useLocale>, citation: Citation) {
  if (citation.verificationScope === 'no_obvious_mismatch') return t(locale, 'literature.scope.noObviousMismatch')
  if (citation.verificationScope === 'needs_manual_review') return t(locale, 'literature.scope.needsManualReview')
  return t(locale, 'literature.scope.metadataOnly')
}

function workTitle(work: Work) {
  return work.title?.trim() || work.doi
}

function WorkDetails({ work }: { work: Work }) {
  const publication = [work.journal, work.year, work.language].filter(Boolean).join(' · ')
  return (
    <div className="literature-details">
      {!!work.authors?.length && (
        <p className="literature-authors" dir="auto">
          {work.authors.slice(0, 6).join('、')}
          {work.authors.length > 6 ? ' 等' : ''}
        </p>
      )}
      <div className="literature-meta-links">
        {publication && <span className="literature-pub">{publication}</span>}
        <a
          className="literature-link"
          href={doiUrl(work.doi)}
          target="_blank"
          rel="noopener noreferrer"
          aria-label={`打开 DOI ${work.doi}（新窗口）`}
        >
          DOI: <bdi>{work.doi}</bdi> ↗
        </a>
        {work.openAccessUrl && /^https:\/\//i.test(work.openAccessUrl) && (
          <a
            className="literature-link oa-pill"
            href={work.openAccessUrl}
            target="_blank"
            rel="noopener noreferrer"
            aria-label={`打开开放获取原文 ${work.doi}（新窗口）`}
          >
            OA 原文 PDF ↗
          </a>
        )}
      </div>
      {work.abstract && (
        <details className="literature-abstract">
          <summary>查看摘要</summary>
          <p dir="auto">{work.abstract}</p>
        </details>
      )}
    </div>
  )
}

export function LiteraturePanel({
  projectId,
  incomingDois,
}: {
  projectId: string
  incomingDois?: { dois: string[]; seq: number }
}) {
  return <ProjectLiterature key={projectId} projectId={projectId} incomingDois={incomingDois} />
}

type DiscoveryTab = 'search' | 'batch'

function ProjectLiterature({
  projectId,
  incomingDois,
}: {
  projectId: string
  incomingDois?: { dois: string[]; seq: number }
}) {
  const locale = useLocale()
  const en = locale === 'en'
  const id = useId()
  const [discoveryTab, setDiscoveryTab] = useState<DiscoveryTab>('search')
  const [query, setQuery] = useState('')
  const [batchText, setBatchText] = useState('')
  const [results, setResults] = useState<Work[]>()
  const [selectedDois, setSelectedDois] = useState<ReadonlySet<string>>(() => new Set())
  const [searching, setSearching] = useState(false)
  const [searchError, setSearchError] = useState('')

  const [batchBusy, setBatchBusy] = useState(false)
  const [batchProgress, setBatchProgress] = useState('')
  const [batchSummary, setBatchSummary] = useState<{ ok: number; skipped: number; failed: string[] }>()

  const [citations, setCitations] = useState<Citation[]>([])
  const [libraryFilter, setLibraryFilter] = useState('')
  const [copiedKey, setCopiedKey] = useState('')
  const [nextCursor, setNextCursor] = useState<string>()
  const [listQuery, setListQuery] = useState<{ cursor?: string }>({})
  const [loadingList, setLoadingList] = useState(true)
  const [listError, setListError] = useState('')

  const searchRequest = useRef<AbortController | null>(null)
  const verifyRequest = useRef<AbortController | null>(null)
  const bibFileInput = useRef<HTMLInputElement>(null)
  const handledIncomingSeq = useRef(0)

  const storedLower = useMemo(
    () => new Set(citations.map((c) => c.doi.toLowerCase())),
    [citations],
  )

  useEffect(() => {
    const controller = new AbortController()
    void listCitations(projectId, controller.signal, listQuery.cursor).then((page) => {
      if (controller.signal.aborted) return
      setCitations((previous) => {
        const byDoi = new Map(previous.map((citation) => [citation.doi.toLowerCase(), citation]))
        for (const citation of page.items) byDoi.set(citation.doi.toLowerCase(), citation)
        return [...byDoi.values()]
      })
      setNextCursor(page.nextCursor)
    }).catch((error: unknown) => {
      if (!controller.signal.aborted) setListError(errorMessage(error))
    }).finally(() => {
      if (!controller.signal.aborted) setLoadingList(false)
    })
    return () => controller.abort()
  }, [projectId, listQuery])

  useEffect(() => () => {
    searchRequest.current?.abort()
    verifyRequest.current?.abort()
  }, [])

  // Handle DOIs bridged from PDF uploads in MaterialPanel
  useEffect(() => {
    if (!incomingDois || incomingDois.seq === handledIncomingSeq.current) return
    handledIncomingSeq.current = incomingDois.seq
    if (incomingDois.dois.length > 0) {
      setDiscoveryTab('batch')
      setBatchText(incomingDois.dois.join('\n'))
      void verifyBatch(incomingDois.dois)
    }
  }, [incomingDois])

  function loadCitations(cursor?: string) {
    setListError('')
    setLoadingList(true)
    setListQuery({ cursor })
  }

  async function search(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const text = query.trim()
    if (!text || searchRequest.current || batchBusy) return
    const controller = new AbortController()
    searchRequest.current = controller
    setSearchError('')
    setBatchSummary(undefined)
    setResults(undefined)
    setSelectedDois(new Set())
    setSearching(true)
    try {
      const page = await searchLiterature(projectId, text, controller.signal, 15)
      if (!controller.signal.aborted) {
        setResults(page.items)
      }
    } catch (error) {
      if (!controller.signal.aborted) setSearchError(errorMessage(error))
    } finally {
      searchRequest.current = null
      if (!controller.signal.aborted) setSearching(false)
    }
  }

  async function verifyBatch(dois: readonly string[]) {
    const targets = dois.filter((d) => !storedLower.has(d.toLowerCase()))
    const skipped = dois.length - targets.length
    if (targets.length === 0) {
      setBatchSummary({ ok: 0, skipped, failed: [] })
      return
    }
    if (verifyRequest.current) return
    const controller = new AbortController()
    verifyRequest.current = controller
    setBatchBusy(true)
    setBatchSummary(undefined)

    let okCount = 0
    const failed: string[] = []
    try {
      for (let i = 0; i < targets.length; i++) {
        if (controller.signal.aborted) return
        const doi = targets[i]
        setBatchProgress(
          en ? `Verifying ${i + 1} / ${targets.length}: ${doi}…` : `正在核验入库 (${i + 1}/${targets.length})：${doi}…`,
        )
        try {
          const saved = await saveCitation(projectId, doi, controller.signal)
          if (controller.signal.aborted) return
          okCount++
          setCitations((prev) =>
            prev.some((item) => item.doi.toLowerCase() === saved.doi.toLowerCase()) ? prev : [saved, ...prev],
          )
          setSelectedDois((prev) => {
            if (!prev.has(doi)) return prev
            const next = new Set(prev)
            next.delete(doi)
            return next
          })
        } catch (err) {
          if (controller.signal.aborted) return
          failed.push(`${doi}（${errorMessage(err)}）`)
        }
      }
      setBatchSummary({ ok: okCount, skipped, failed })
    } finally {
      verifyRequest.current = null
      setBatchProgress('')
      setBatchBusy(false)
    }
  }

  async function handleImportBibFile(event: ChangeEvent<HTMLInputElement>) {
    const file = event.currentTarget.files?.[0]
    event.currentTarget.value = ''
    if (!file) return
    try {
      const content = await file.text()
      const extracted = extractDoisFromText(content)
      if (extracted.length === 0) {
        setBatchSummary({ ok: 0, skipped: 0, failed: [`${file.name} 中未检测到有效 DOI（10.xxxx/...）。`] })
        return
      }
      setBatchText(extracted.join('\n'))
    } catch (cause) {
      setBatchSummary({ ok: 0, skipped: 0, failed: [errorMessage(cause)] })
    }
  }

  function toggleSelectDoi(doi: string) {
    setSelectedDois((prev) => {
      const next = new Set(prev)
      if (next.has(doi)) next.delete(doi)
      else next.add(doi)
      return next
    })
  }

  function toggleSelectAllResults() {
    if (!results) return
    const unsaved = results.map((w) => w.doi).filter((d) => !storedLower.has(d.toLowerCase()))
    const allSelected = unsaved.length > 0 && unsaved.every((d) => selectedDois.has(d))
    setSelectedDois(allSelected ? new Set() : new Set(unsaved))
  }

  async function copyCiteKey(key: string) {
    const token = `[@${key}]`
    try {
      await navigator.clipboard?.writeText(token)
      setCopiedKey(key)
      window.setTimeout(() => setCopiedKey((cur) => (cur === key ? '' : cur)), 1800)
    } catch { /* ignore */ }
  }

  const parsedBatchDois = useMemo(() => extractDoisFromText(batchText), [batchText])
  const newBatchDois = useMemo(
    () => parsedBatchDois.filter((d) => !storedLower.has(d.toLowerCase())),
    [parsedBatchDois, storedLower],
  )

  const filteredLibrary = useMemo(() => {
    const q = libraryFilter.trim().toLowerCase()
    if (!q) return citations
    return citations.filter((c) => {
      const key = citationKeyForDoi(c.doi)
      return key.includes(q)
        || c.doi.toLowerCase().includes(q)
        || (c.title?.toLowerCase().includes(q) ?? false)
        || (c.journal?.toLowerCase().includes(q) ?? false)
        || (c.authors?.some((a) => a.toLowerCase().includes(q)) ?? false)
        || String(c.year ?? '').includes(q)
    })
  }, [citations, libraryFilter])

  const unsavedResultsCount = results
    ? results.filter((w) => !storedLower.has(w.doi.toLowerCase())).length
    : 0

  return (
    <section className="lit-studio" aria-labelledby={id}>
      {/* Left Column: Literature Discovery & Batch BibTeX/DOI Import */}
      <div className="lit-discovery-card">
        <div className="lit-card-head">
          <h4 id={id}>{en ? 'Discover & Batch Import' : '文献检索与批量导入'}</h4>
          <div className="lit-mode-switch" role="tablist" aria-label="检索或批量导入">
            <button
              type="button"
              role="tab"
              className="lit-mode-btn"
              aria-selected={discoveryTab === 'search'}
              onClick={() => setDiscoveryTab('search')}
            >
              {en ? 'Crossref Search' : '关键词检索'}
            </button>
            <button
              type="button"
              role="tab"
              className="lit-mode-btn"
              aria-selected={discoveryTab === 'batch'}
              onClick={() => setDiscoveryTab('batch')}
            >
              {en ? 'Batch .bib / DOI' : '批量导入 .bib / DOI'}
            </button>
          </div>
        </div>

        {discoveryTab === 'search' ? (
          <div className="lit-pane-body">
            <form className="lit-search-bar" onSubmit={(event) => void search(event)}>
              <input
                id={`${id}-query`}
                type="search"
                value={query}
                placeholder={en ? 'Search papers by title, topic, or author…' : '输入论文标题、主题关键词或作者检索 Crossref…'}
                onChange={(event) => setQuery(event.target.value)}
                required
                readOnly={searching}
              />
              <button className="button primary" type="submit" disabled={!query.trim() || searching || batchBusy}>
                {searching ? (en ? 'Searching…' : '检索中…') : (en ? 'Search' : '检索')}
              </button>
            </form>
            {searchError && <p className="form-error" role="alert">{searchError}</p>}

            {results && (
              results.length > 0 ? (
                <div className="lit-results-wrap">
                  <div className="lit-results-toolbar">
                    <label className="lit-select-all">
                      <input
                        type="checkbox"
                        checked={unsavedResultsCount > 0 && selectedDois.size === unsavedResultsCount}
                        disabled={unsavedResultsCount === 0 || batchBusy}
                        onChange={toggleSelectAllResults}
                      />
                      <span>
                        {en
                          ? `Select all unsaved (${results.length} found)`
                          : `全选未入库（共检索到 ${results.length} 篇）`}
                      </span>
                    </label>
                    <button
                      type="button"
                      className="button primary project-info-btn"
                      disabled={selectedDois.size === 0 || batchBusy}
                      onClick={() => void verifyBatch([...selectedDois])}
                    >
                      {en ? `Verify & Save (${selectedDois.size})` : `批量核验入库 (${selectedDois.size})`}
                    </button>
                  </div>

                  <ul className="literature-list" role="list">
                    {results.map((work) => {
                      const isSaved = storedLower.has(work.doi.toLowerCase())
                      const checked = selectedDois.has(work.doi)
                      return (
                        <li key={work.doi} className={checked ? 'selected' : isSaved ? 'saved' : undefined}>
                          <div className="lit-result-top">
                            <label className="literature-choice">
                              <input
                                type="checkbox"
                                checked={isSaved || checked}
                                disabled={isSaved || batchBusy}
                                onChange={() => toggleSelectDoi(work.doi)}
                              />
                              <strong dir="auto">{workTitle(work)}</strong>
                            </label>
                            {isSaved ? (
                              <span className="badge badge-success">{en ? 'Saved' : '已入库'}</span>
                            ) : (
                              <button
                                type="button"
                                className="button outline project-info-btn"
                                disabled={batchBusy}
                                onClick={() => void verifyBatch([work.doi])}
                              >
                                + {en ? 'Save' : '入库'}
                              </button>
                            )}
                          </div>
                          <WorkDetails work={work} />
                        </li>
                      )
                    })}
                  </ul>
                </div>
              ) : (
                <p className="literature-note" role="status">
                  {en ? 'No matching works found. Try broader keywords.' : '未找到匹配文献，请尝试更换英文或核心关键词。'}
                </p>
              )
            )}
          </div>
        ) : (
          <div className="lit-pane-body">
            <div className="lit-bib-upload-row">
              <input
                ref={bibFileInput}
                type="file"
                accept=".bib,.bibtex,.ris,.txt"
                hidden
                onChange={(e) => void handleImportBibFile(e)}
              />
              <button
                type="button"
                className="button outline"
                disabled={batchBusy}
                onClick={() => bibFileInput.current?.click()}
              >
                ↑ {en ? 'Import Zotero / BibTeX (.bib / .ris)' : '上传 Zotero / EndNote (.bib / .ris) 文件'}
              </button>
              <span className="literature-note">
                {en ? 'Auto-extracts & verifies all DOIs' : '自动解析全部 DOI 并经 Crossref 核验入库'}
              </span>
            </div>
            <textarea
              className="lit-batch-textarea"
              rows={5}
              value={batchText}
              readOnly={batchBusy}
              placeholder={
                en
                  ? 'Paste one or more DOIs, https://doi.org/... links, or raw BibTeX entries here…'
                  : '在此粘贴单个或多个 DOI（如 10.1038/...）、doi.org 链接或整段 BibTeX 条目…'
              }
              onChange={(e) => setBatchText(e.currentTarget.value)}
            />
            <div className="lit-batch-footer">
              <span className="literature-note">
                {parsedBatchDois.length > 0
                  ? (en
                      ? `Detected ${parsedBatchDois.length} DOI(s) (${newBatchDois.length} new)`
                      : `已识别 ${parsedBatchDois.length} 个有效 DOI（其中 ${newBatchDois.length} 篇尚未入库）`)
                  : (en ? 'Supports single DOI or bulk BibTeX paste' : '支持单条 DOI 核验或多篇批量粘贴')}
              </span>
              <div className="workspace-actions">
                {batchText && (
                  <button type="button" className="button outline project-info-btn" disabled={batchBusy} onClick={() => setBatchText('')}>
                    {en ? 'Clear' : '清空'}
                  </button>
                )}
                <button
                  type="button"
                  className="button primary"
                  disabled={newBatchDois.length === 0 || batchBusy}
                  onClick={() => void verifyBatch(parsedBatchDois)}
                >
                  {en ? `Verify & Save (${newBatchDois.length})` : `一键核验入库 (${newBatchDois.length})`}
                </button>
              </div>
            </div>
          </div>
        )}

        {batchProgress && <p className="literature-note lit-progress-banner" role="status">{batchProgress}</p>}
        {batchSummary && (
          <div className={`lit-summary-banner${batchSummary.failed.length ? ' warn' : ' ok'}`} role="status">
            <p>
              {en
                ? `Saved ${batchSummary.ok} reference(s)${batchSummary.skipped ? ` · ${batchSummary.skipped} already in library` : ''}.`
                : `成功核验入库 ${batchSummary.ok} 篇文献${batchSummary.skipped ? `（跳过已存在 ${batchSummary.skipped} 篇）` : ''}。`}
            </p>
            {batchSummary.failed.length > 0 && (
              <ul className="lit-fail-list">
                {batchSummary.failed.map((msg, idx) => <li key={idx}>{msg}</li>)}
              </ul>
            )}
          </div>
        )}
      </div>

      {/* Right Column: Verified Project Bibliography Library */}
      <div className="lit-library-card" aria-labelledby={`${id}-saved`}>
        <div className="lit-card-head">
          <div className="workspace-actions">
            <h4 id={`${id}-saved`}>{t(locale, 'panel.literature')}</h4>
            <span className="badge badge-primary">{citations.length}</span>
          </div>
          <a className="button outline project-info-btn" href={bibliographyPath(projectId)} download>
            ↓ {en ? 'Export BibTeX (.bib)' : '导出 BibTeX (.bib)'}
          </a>
        </div>

        <div className="lit-library-filter">
          <SearchIcon size={14} />
          <input
            type="search"
            aria-label={en ? 'Filter saved citations' : '筛选已入库文献'}
            value={libraryFilter}
            placeholder={en ? 'Filter by title, author, year, DOI, or [@ref-…]…' : '筛选标题、作者、年份、DOI 或引用键 [@ref-…]…'}
            onChange={(e) => setLibraryFilter(e.currentTarget.value)}
          />
        </div>

        {filteredLibrary.length > 0 && (
          <ul className="literature-list lit-saved-list" role="list">
            {filteredLibrary.map((citation) => {
              const citeKey = citationKeyForDoi(citation.doi)
              const isCopied = copiedKey === citeKey
              return (
                <li key={citation.doi}>
                  <div className="lit-saved-top">
                    <button
                      type="button"
                      className={`lit-citekey-pill${isCopied ? ' copied' : ''}`}
                      title={en ? 'Click to copy Markdown citation key' : '点击复制正文引用键（在论文画布输入 [@ 也可直接补全）'}
                      onClick={() => void copyCiteKey(citeKey)}
                    >
                      <code>[@{citeKey}]</code>
                      <span>{isCopied ? '✓' : (en ? 'Copy' : '复制')}</span>
                    </button>
                    <span className="lit-verified-date">
                      {citation.authorConfirmed ? '✓ ' : ''}
                      <time dateTime={citation.verifiedAt}>{dateFormat.format(new Date(citation.verifiedAt))}</time>
                    </span>
                  </div>
                  <strong className="lit-saved-title" dir="auto">{workTitle(citation)}</strong>
                  <WorkDetails work={citation} />
                  <p className="lit-scope-tag">{citationScopeLabel(locale, citation)}</p>
                </li>
              )
            })}
          </ul>
        )}

        {loadingList && <p className="literature-note" role="status">{en ? 'Loading bibliography…' : '正在加载书目库…'}</p>}
        {listError && (
          <div className="workspace-actions">
            <p className="form-error" role="alert">{listError}</p>
            <button className="button outline project-info-btn" type="button" onClick={() => loadCitations(listQuery.cursor)}>
              {en ? 'Retry' : '重试'}
            </button>
          </div>
        )}
        {!loadingList && !listError && citations.length === 0 && (
          <div className="lit-empty-box">
            <p>{en ? 'No verified references in this project yet.' : '当前项目尚未登记书目文献。'}</p>
            <p className="literature-note">
              {en
                ? 'Search Crossref on the left, paste DOIs, upload a Zotero .bib file, or extract DOIs directly from uploaded PDFs.'
                : '可在左侧批量勾选 Crossref 检索结果、上传 Zotero .bib 文件，或在「项目资料」上传 PDF 后一键提取 DOI 入库。'}
            </p>
          </div>
        )}
        {!loadingList && !listError && nextCursor && (
          <button className="button outline project-info-btn" type="button" onClick={() => loadCitations(nextCursor)}>
            {en ? 'Load More References' : '加载更多文献'}
          </button>
        )}
      </div>
    </section>
  )
}
