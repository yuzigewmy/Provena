package literature

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	openAlexOrigin        = "https://api.openalex.org"
	semanticScholarOrigin = "https://api.semanticscholar.org"
	arxivOrigin           = "https://export.arxiv.org"
	quorumMinSimilarity   = 0.85

	AlignmentNoObviousMismatch = "no_obvious_mismatch"
	AlignmentNeedsManualReview = "needs_manual_review"
	AlignmentMismatch          = "mismatch"
)

var (
	ErrQuorumNotMet          = errors.New("citation failed 2-of-3 multi-source quorum verification")
	ErrCitationClaimMismatch = errors.New("citation_claim_mismatch: verified abstract does not match manuscript claim context")
	arxivIDPattern           = regexp.MustCompile(`(?i)^(?:arxiv:)?(\d{4}\.\d{4,5}(?:v\d+)?|[a-z-]+(?:\.[a-z-]+)?/\d{7}(?:v\d+)?)$`)
	alignmentCiteCleanupRe   = regexp.MustCompile(`(?i)\[@[^\]\r\n]+\]|\[cite:[^\]\r\n]+\]|\\cite[a-z]*\*?\{[^\}\r\n]+\}|(?:https?://(?:dx\.)?doi\.org/|doi:\s*)?10\.[0-9]{4,}(?:\.[0-9]+)*/[^\s\]\)"'<>，。；：！？]+`)
)

// Candidate represents a web-discovered bibliographic entry submitted for
// 2-of-3 quorum verification and abstract-to-claim alignment checking (§5.3).
type Candidate struct {
	DOI          string   `json:"doi,omitempty"`
	ArXivID      string   `json:"arxivId,omitempty"`
	Title        string   `json:"title,omitempty"`
	Authors      []string `json:"authors,omitempty"`
	Year         int      `json:"year,omitempty"`
	ClaimContext string   `json:"claimContext,omitempty"`
}

// QuorumResult captures the 3-source (Crossref + OpenAlex + Semantic Scholar / arXiv)
// verification outcome and abstract-claim semantic alignment check.
type QuorumResult struct {
	Verified        bool     `json:"verified"`
	Work            Work     `json:"work,omitempty"`
	HitSources      []string `json:"hitSources,omitempty"`
	MissedSources   []string `json:"missedSources,omitempty"`
	TitleSim        float64  `json:"titleSimilarity"`
	ClaimAligned    bool     `json:"claimAligned"`
	ClaimMismatch   bool     `json:"claimMismatch"`
	AlignmentStatus string   `json:"alignmentStatus,omitempty"`
	Reason          string   `json:"reason,omitempty"`
}

// QuorumVerifier concurrently verifies bibliographic candidates across Crossref,
// OpenAlex, Semantic Scholar, and arXiv (OpenDraft + PaperQA pattern, §5.3).
type QuorumVerifier struct {
	crossref        *Client
	openAlexOrigin  string
	s2Origin        string
	arxivOrigin     string
	httpClient      *http.Client
}

// NewQuorumVerifier creates a production 3-source verifier using official public endpoints.
func NewQuorumVerifier(crossref *Client) *QuorumVerifier {
	if crossref == nil {
		crossref = New()
	}
	return &QuorumVerifier{
		crossref:       crossref,
		openAlexOrigin: openAlexOrigin,
		s2Origin:       semanticScholarOrigin,
		arxivOrigin:    arxivOrigin,
		httpClient: &http.Client{
			Timeout: requestTimeout,
			Transport: &http.Transport{
				ForceAttemptHTTP2:      true,
				IdleConnTimeout:        30 * time.Second,
				MaxResponseHeaderBytes: 64 << 10,
			},
		},
	}
}

// NewQuorumVerifierWithEndpoints constructs a verifier with custom endpoints (for unit tests).
func NewQuorumVerifierWithEndpoints(crossrefBase, openAlexBase, s2Base, arxivBase string) *QuorumVerifier {
	cr := New()
	if strings.TrimSpace(crossrefBase) != "" {
		cr.baseURL = strings.TrimRight(crossrefBase, "/")
	}
	v := NewQuorumVerifier(cr)
	if strings.TrimSpace(openAlexBase) != "" {
		v.openAlexOrigin = strings.TrimRight(openAlexBase, "/")
	}
	if strings.TrimSpace(s2Base) != "" {
		v.s2Origin = strings.TrimRight(s2Base, "/")
	}
	if strings.TrimSpace(arxivBase) != "" {
		v.arxivOrigin = strings.TrimRight(arxivBase, "/")
	}
	return v
}

// NormalizeArXivID validates and normalizes an arXiv identifier (e.g. "2501.12345").
func NormalizeArXivID(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if strings.Contains(trimmed, "arxiv.org/abs/") {
		_, after, _ := strings.Cut(trimmed, "arxiv.org/abs/")
		trimmed = strings.TrimSpace(strings.TrimSuffix(after, "/"))
	} else if strings.Contains(trimmed, "arxiv.org/pdf/") {
		_, after, _ := strings.Cut(trimmed, "arxiv.org/pdf/")
		trimmed = strings.TrimSuffix(strings.TrimSpace(after), ".pdf")
	}
	m := arxivIDPattern.FindStringSubmatch(trimmed)
	if len(m) < 2 {
		return "", fmt.Errorf("invalid arXiv ID %q", raw)
	}
	return strings.ToLower(m[1]), nil
}

// VerifyMetadata runs concurrent multi-source bibliographic quorum verification
// without evaluating manuscript prose alignment. Only identifier lookups (DOI / arXiv ID)
// are sent to bibliographic services; manuscript sentences are never transmitted.
func (v *QuorumVerifier) VerifyMetadata(ctx context.Context, cand Candidate) (QuorumResult, error) {
	doi, doiErr := NormalizeDOI(cand.DOI)
	arxivID, arxivErr := NormalizeArXivID(cand.ArXivID)
	if doiErr != nil && arxivErr != nil {
		return QuorumResult{Reason: "缺少合法 DOI 或 arXiv ID"}, ErrInvalidDOI
	}
	if doiErr == nil {
		return v.verifyDOIMetadata(ctx, doi, cand)
	}
	return v.verifyArXivMetadata(ctx, arxivID, cand)
}

// VerifyCandidate runs concurrent multi-source quorum verification:
//   - Formal DOI: requires >= 2 of {Crossref, OpenAlex, Semantic Scholar} hits with
//     title/first-author similarity >= 0.85.
//   - Pure arXiv preprint: requires arXiv official API + >= 1 of {OpenAlex, Semantic Scholar}
//     and marks Work.IsPreprint = true with "[Preprint]" journal label.
//   - Abstract-to-Claim alignment: flags ClaimMismatch when ClaimContext has zero domain overlap
//     with verified Title + Abstract, and marks missing-abstract or cross-language cases as
//     AlignmentNeedsManualReview (never claiming confirmed alignment).
func (v *QuorumVerifier) VerifyCandidate(ctx context.Context, cand Candidate) (QuorumResult, error) {
	qr, err := v.VerifyMetadata(ctx, cand)
	if err != nil || !qr.Verified {
		return qr, err
	}
	status, alignReason := EvaluateSentenceClaimAlignment(qr.Work.Title, qr.Work.Abstract, cand.ClaimContext)
	qr.AlignmentStatus = status
	if status == AlignmentMismatch {
		qr.Verified = false
		qr.ClaimAligned = false
		qr.ClaimMismatch = true
		qr.Reason = alignReason
		return qr, ErrCitationClaimMismatch
	}
	qr.ClaimAligned = status == AlignmentNoObviousMismatch
	qr.Work.VerificationScope = status
	qr.Work.AuthorConfirmed = false
	if alignReason != "" {
		qr.Reason = alignReason
	}
	return qr, nil
}

type sourceHit struct {
	source string
	work   Work
	err    error
}

func (v *QuorumVerifier) verifyDOIMetadata(ctx context.Context, doi string, cand Candidate) (QuorumResult, error) {
	results := make([]sourceHit, 3)
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		w, err := v.crossref.Verify(ctx, doi)
		results[0] = sourceHit{source: "crossref", work: w, err: err}
	}()
	go func() {
		defer wg.Done()
		w, err := v.fetchOpenAlexByDOI(ctx, doi)
		results[1] = sourceHit{source: "openalex", work: w, err: err}
	}()
	go func() {
		defer wg.Done()
		w, err := v.fetchSemanticScholarByDOI(ctx, doi)
		results[2] = sourceHit{source: "semantic_scholar", work: w, err: err}
	}()
	wg.Wait()

	var (
		hits   []sourceHit
		missed []string
	)
	for _, r := range results {
		if r.err == nil && strings.TrimSpace(r.work.Title) != "" {
			hits = append(hits, r)
		} else {
			missed = append(missed, r.source)
		}
	}

	hitNames := make([]string, 0, len(hits))
	for _, h := range hits {
		hitNames = append(hitNames, h.source)
	}
	if len(hits) < 2 {
		return QuorumResult{
			Verified:      false,
			HitSources:    hitNames,
			MissedSources: missed,
			Reason:        fmt.Sprintf("DOI %s 仅命中 %d/3 个文献库（%v），未达到 2/3 交叉验真门槛", doi, len(hits), hitNames),
		}, ErrQuorumNotMet
	}

	// Merge richest verified metadata across agreeing sources.
	merged := mergeVerifiedWorks(doi, hits[0].work, hits[1:]...)
	merged.VerifiedSources = hitNames

	// Cross-check agreement between sources and against candidate title/first-author if provided.
	maxSim := pairwiseTitleSimilarity(hits[0].work.Title, hits[1].work.Title)
	if len(hits) == 3 {
		maxSim = math.Max(maxSim, pairwiseTitleSimilarity(hits[0].work.Title, hits[2].work.Title))
		maxSim = math.Max(maxSim, pairwiseTitleSimilarity(hits[1].work.Title, hits[2].work.Title))
	}
	if maxSim < quorumMinSimilarity {
		return QuorumResult{
			Verified:      false,
			HitSources:    hitNames,
			MissedSources: missed,
			TitleSim:      maxSim,
			Reason:        fmt.Sprintf("三库返回标题不一致（相似度 %.2f < %.2f），疑似 DOI 碰撞或异常", maxSim, quorumMinSimilarity),
		}, ErrQuorumNotMet
	}

	candSim := maxSim
	if strings.TrimSpace(cand.Title) != "" {
		candSim = titleOrAuthorMatchScore(cand.Title, cand.Authors, merged.Title, merged.Authors)
		if candSim < quorumMinSimilarity {
			return QuorumResult{
				Verified:      false,
				Work:          merged,
				HitSources:    hitNames,
				MissedSources: missed,
				TitleSim:      candSim,
				Reason:        fmt.Sprintf("候选文献题名/作者与三库真实元数据不匹配（相似度 %.2f < %.2f），拦截张冠李戴", candSim, quorumMinSimilarity),
			}, ErrQuorumNotMet
		}
	}

	return QuorumResult{
		Verified:      true,
		Work:          merged,
		HitSources:    hitNames,
		MissedSources: missed,
		TitleSim:      candSim,
	}, nil
}

func (v *QuorumVerifier) verifyArXivMetadata(ctx context.Context, arxivID string, cand Candidate) (QuorumResult, error) {
	results := make([]sourceHit, 3)
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		w, err := v.fetchArXiv(ctx, arxivID)
		results[0] = sourceHit{source: "arxiv", work: w, err: err}
	}()
	go func() {
		defer wg.Done()
		w, err := v.fetchSemanticScholarByArXiv(ctx, arxivID)
		results[1] = sourceHit{source: "semantic_scholar", work: w, err: err}
	}()
	go func() {
		defer wg.Done()
		w, err := v.fetchOpenAlexByArXiv(ctx, arxivID)
		results[2] = sourceHit{source: "openalex", work: w, err: err}
	}()
	wg.Wait()

	arxivHit := results[0].err == nil && strings.TrimSpace(results[0].work.Title) != ""
	var hits []sourceHit
	var missed []string
	for _, r := range results {
		if r.err == nil && strings.TrimSpace(r.work.Title) != "" {
			hits = append(hits, r)
		} else {
			missed = append(missed, r.source)
		}
	}
	hitNames := make([]string, 0, len(hits))
	for _, h := range hits {
		hitNames = append(hitNames, h.source)
	}
	if !arxivHit || len(hits) < 2 {
		return QuorumResult{
			Verified:      false,
			HitSources:    hitNames,
			MissedSources: missed,
			Reason:        fmt.Sprintf("arXiv:%s 未同时命中 arXiv 官方源及 OpenAlex/Semantic Scholar（命中 %v）", arxivID, hitNames),
		}, ErrQuorumNotMet
	}

	syntheticDOI := "10.48550/arxiv." + stripArXivVersion(arxivID)
	merged := mergeVerifiedWorks(syntheticDOI, hits[0].work, hits[1:]...)
	merged.ArXivID = arxivID
	merged.IsPreprint = true
	if merged.Journal == "" {
		merged.Journal = "[Preprint] arXiv:" + arxivID
	} else if !strings.Contains(merged.Journal, "[Preprint]") {
		merged.Journal = "[Preprint] " + merged.Journal
	}
	merged.VerifiedSources = hitNames

	sim := pairwiseTitleSimilarity(hits[0].work.Title, hits[1].work.Title)
	if strings.TrimSpace(cand.Title) != "" {
		sim = titleOrAuthorMatchScore(cand.Title, cand.Authors, merged.Title, merged.Authors)
	}
	if sim < quorumMinSimilarity {
		return QuorumResult{
			Verified:      false,
			Work:          merged,
			HitSources:    hitNames,
			MissedSources: missed,
			TitleSim:      sim,
			Reason:        fmt.Sprintf("arXiv:%s 标题校验不通过（相似度 %.2f < %.2f）", arxivID, sim, quorumMinSimilarity),
		}, ErrQuorumNotMet
	}

	return QuorumResult{
		Verified:      true,
		Work:          merged,
		HitSources:    hitNames,
		MissedSources: missed,
		TitleSim:      sim,
	}, nil
}

// EvaluateSentenceClaimAlignment compares a citing manuscript sentence against
// verified title+abstract locally and classifies the result into:
//   - AlignmentNoObviousMismatch: shared domain terms found (never overstated as author-confirmed)
//   - AlignmentNeedsManualReview: missing sentence, missing/short abstract, or cross-language without shared terms
//   - AlignmentMismatch: comparable script/tokens with zero domain overlap
func EvaluateSentenceClaimAlignment(title, abstract, sentence string) (string, string) {
	rawClaim := strings.TrimSpace(sentence)
	if rawClaim == "" {
		return AlignmentNeedsManualReview, "未定位到正文引用原句，待人工复核"
	}
	claim := strings.TrimSpace(alignmentCiteCleanupRe.ReplaceAllString(rawClaim, " "))
	if claim == "" {
		return AlignmentNeedsManualReview, "未定位到正文引用原句，待人工复核"
	}
	if len(strings.TrimSpace(abstract)) < 30 {
		return AlignmentNeedsManualReview, "书目源缺少有效摘要，待人工复核"
	}
	source := strings.TrimSpace(title + " " + abstract)
	claimTokens := extractDomainTokens(claim)
	sourceTokens := extractDomainTokens(source)
	if len(claimTokens) < 2 || len(sourceTokens) < 3 {
		return AlignmentNeedsManualReview, "可比对术语不足，待人工复核"
	}
	claimLatin, claimCJK := splitScriptTokens(claimTokens)
	srcLatin, srcCJK := splitScriptTokens(sourceTokens)
	if len(claimLatin) == 0 && len(srcCJK) == 0 {
		return AlignmentNeedsManualReview, "跨语种引用缺少共享术语，待人工复核"
	}
	if len(claimCJK) == 0 && len(srcLatin) == 0 {
		return AlignmentNeedsManualReview, "跨语种引用缺少共享术语，待人工复核"
	}

	overlap := 0
	for tok := range claimTokens {
		if sourceTokens[tok] {
			overlap++
		}
	}
	if overlap == 0 {
		return AlignmentMismatch, fmt.Sprintf("citation_claim_mismatch：文献「%s」的真实摘要与正文引用主张无核心术语交集，疑似张冠李戴", excerptTitle(title, 80))
	}
	return AlignmentNoObviousMismatch, ""
}

// CheckAbstractClaimAlignment verifies that a paper's verified title+abstract
// does not contradict the citing sentence's domain vocabulary.
func CheckAbstractClaimAlignment(title, abstract, claimContext string) (bool, string) {
	status, reason := EvaluateSentenceClaimAlignment(title, abstract, claimContext)
	if status == AlignmentMismatch {
		return false, reason
	}
	return true, ""
}

func excerptTitle(s string, maxLen int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxLen {
		return string(r)
	}
	return string(r[:maxLen]) + "…"
}

func mergeVerifiedWorks(doi string, primary Work, others ...sourceHit) Work {
	merged := primary
	if merged.DOI == "" {
		merged.DOI = doi
	}
	if merged.URL == "" && doi != "" {
		merged.URL = "https://doi.org/" + doi
	}
	for _, o := range others {
		w := o.work
		if merged.Title == "" && w.Title != "" {
			merged.Title = w.Title
		}
		if merged.Journal == "" && w.Journal != "" {
			merged.Journal = w.Journal
		}
		if merged.Year == 0 && w.Year != 0 {
			merged.Year = w.Year
		}
		if len(merged.Authors) == 0 && len(w.Authors) > 0 {
			merged.Authors = w.Authors
		}
		if len(w.Abstract) > len(merged.Abstract) {
			merged.Abstract = w.Abstract
		}
		if merged.OpenAccessURL == "" && w.OpenAccessURL != "" {
			merged.OpenAccessURL = w.OpenAccessURL
		}
	}
	return merged
}

func (v *QuorumVerifier) fetchOpenAlexByDOI(ctx context.Context, doi string) (Work, error) {
	endpoint := v.openAlexOrigin + "/works/" + url.PathEscape("https://doi.org/"+doi)
	return v.parseOpenAlex(ctx, endpoint, doi)
}

func (v *QuorumVerifier) fetchOpenAlexByArXiv(ctx context.Context, arxivID string) (Work, error) {
	doi := "10.48550/arxiv." + stripArXivVersion(arxivID)
	endpoint := v.openAlexOrigin + "/works/" + url.PathEscape("https://doi.org/"+doi)
	return v.parseOpenAlex(ctx, endpoint, doi)
}

func (v *QuorumVerifier) parseOpenAlex(ctx context.Context, endpoint, fallbackDOI string) (Work, error) {
	body, err := v.httpGetJSON(ctx, endpoint)
	if err != nil {
		return Work{}, err
	}
	var rec struct {
		DOI             string `json:"doi"`
		Title           string `json:"title"`
		PublicationYear int    `json:"publication_year"`
		PrimaryLocation struct {
			Source struct {
				DisplayName string `json:"display_name"`
			} `json:"source"`
			PDFURL string `json:"pdf_url"`
		} `json:"primary_location"`
		Authorships []struct {
			Author struct {
				DisplayName string `json:"display_name"`
			} `json:"author"`
		} `json:"authorships"`
		AbstractInvertedIndex map[string][]int `json:"abstract_inverted_index"`
	}
	if err := json.Unmarshal(body, &rec); err != nil || strings.TrimSpace(rec.Title) == "" {
		return Work{}, ErrNotFound
	}
	authors := make([]string, 0, min(len(rec.Authorships), maxAuthors))
	for _, a := range rec.Authorships {
		if name := strings.TrimSpace(a.Author.DisplayName); name != "" {
			authors = append(authors, name)
			if len(authors) >= maxAuthors {
				break
			}
		}
	}
	doi := fallbackDOI
	if norm, err := NormalizeDOI(rec.DOI); err == nil {
		doi = norm
	}
	return Work{
		DOI:           doi,
		Title:         plainText(rec.Title, maxTitleRunes),
		Journal:       plainText(rec.PrimaryLocation.Source.DisplayName, maxTitleRunes),
		Year:          rec.PublicationYear,
		Authors:       authors,
		Abstract:      reconstructOpenAlexAbstract(rec.AbstractInvertedIndex),
		URL:           "https://doi.org/" + doi,
		OpenAccessURL: safeExternalHTTPSURL(rec.PrimaryLocation.PDFURL),
	}, nil
}

func reconstructOpenAlexAbstract(inv map[string][]int) string {
	if len(inv) == 0 {
		return ""
	}
	type posWord struct {
		pos  int
		word string
	}
	var items []posWord
	for word, positions := range inv {
		for _, pos := range positions {
			if pos >= 0 && pos < 2000 {
				items = append(items, posWord{pos: pos, word: word})
			}
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].pos < items[j].pos })
	parts := make([]string, len(items))
	for i, it := range items {
		parts[i] = it.word
	}
	return plainText(strings.Join(parts, " "), maxAbstractRunes)
}

func (v *QuorumVerifier) fetchSemanticScholarByDOI(ctx context.Context, doi string) (Work, error) {
	endpoint := v.s2Origin + "/graph/v1/paper/DOI:" + url.PathEscape(doi) + "?fields=title,year,authors,venue,abstract,openAccessPdf,externalIds"
	return v.parseSemanticScholar(ctx, endpoint, doi)
}

func (v *QuorumVerifier) fetchSemanticScholarByArXiv(ctx context.Context, arxivID string) (Work, error) {
	endpoint := v.s2Origin + "/graph/v1/paper/ARXIV:" + url.PathEscape(stripArXivVersion(arxivID)) + "?fields=title,year,authors,venue,abstract,openAccessPdf,externalIds"
	return v.parseSemanticScholar(ctx, endpoint, "10.48550/arxiv."+stripArXivVersion(arxivID))
}

func (v *QuorumVerifier) parseSemanticScholar(ctx context.Context, endpoint, fallbackDOI string) (Work, error) {
	body, err := v.httpGetJSON(ctx, endpoint)
	if err != nil {
		return Work{}, err
	}
	var rec struct {
		Title    string `json:"title"`
		Year     int    `json:"year"`
		Venue    string `json:"venue"`
		Abstract string `json:"abstract"`
		Authors  []struct {
			Name string `json:"name"`
		} `json:"authors"`
		OpenAccessPDF struct {
			URL string `json:"url"`
		} `json:"openAccessPdf"`
		ExternalIDs struct {
			DOI   string `json:"DOI"`
			ArXiv string `json:"ArXiv"`
		} `json:"externalIds"`
	}
	if err := json.Unmarshal(body, &rec); err != nil || strings.TrimSpace(rec.Title) == "" {
		return Work{}, ErrNotFound
	}
	authors := make([]string, 0, min(len(rec.Authors), maxAuthors))
	for _, a := range rec.Authors {
		if name := strings.TrimSpace(a.Name); name != "" {
			authors = append(authors, name)
			if len(authors) >= maxAuthors {
				break
			}
		}
	}
	doi := fallbackDOI
	if norm, err := NormalizeDOI(rec.ExternalIDs.DOI); err == nil {
		doi = norm
	}
	return Work{
		DOI:           doi,
		ArXivID:       strings.TrimSpace(rec.ExternalIDs.ArXiv),
		Title:         plainText(rec.Title, maxTitleRunes),
		Journal:       plainText(rec.Venue, maxTitleRunes),
		Year:          rec.Year,
		Authors:       authors,
		Abstract:      plainText(rec.Abstract, maxAbstractRunes),
		URL:           "https://doi.org/" + doi,
		OpenAccessURL: safeExternalHTTPSURL(rec.OpenAccessPDF.URL),
	}, nil
}

func (v *QuorumVerifier) fetchArXiv(ctx context.Context, arxivID string) (Work, error) {
	endpoint := v.arxivOrigin + "/api/query?id_list=" + url.QueryEscape(arxivID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return Work{}, err
	}
	req.Header.Set("User-Agent", "ProvenaResearchAgent/1.2")
	resp, err := v.httpClient.Do(req)
	if err != nil {
		return Work{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Work{}, ErrNotFound
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize))
	if err != nil {
		return Work{}, err
	}
	var feed struct {
		Entries []struct {
			ID        string `xml:"id"`
			Title     string `xml:"title"`
			Summary   string `xml:"summary"`
			Published string `xml:"published"`
			Authors   []struct {
				Name string `xml:"name"`
			} `xml:"author"`
		} `xml:"entry"`
	}
	if err := xml.Unmarshal(raw, &feed); err != nil || len(feed.Entries) == 0 {
		return Work{}, ErrNotFound
	}
	e := feed.Entries[0]
	title := plainText(e.Title, maxTitleRunes)
	if title == "" {
		return Work{}, ErrNotFound
	}
	year := 0
	if len(e.Published) >= 4 {
		year, _ = strconv.Atoi(e.Published[:4])
	}
	authors := make([]string, 0, min(len(e.Authors), maxAuthors))
	for _, a := range e.Authors {
		if name := strings.TrimSpace(a.Name); name != "" {
			authors = append(authors, name)
		}
	}
	return Work{
		DOI:        "10.48550/arxiv." + stripArXivVersion(arxivID),
		ArXivID:    arxivID,
		Title:      title,
		Journal:    "[Preprint] arXiv:" + arxivID,
		Year:       year,
		Authors:    authors,
		Abstract:   plainText(e.Summary, maxAbstractRunes),
		URL:        "https://arxiv.org/abs/" + arxivID,
		IsPreprint: true,
	}, nil
}

func (v *QuorumVerifier) httpGetJSON(ctx context.Context, endpoint string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "ProvenaResearchAgent/1.2")
	resp, err := v.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: HTTP %d", ErrUnavailable, resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxResponseSize))
}

func stripArXivVersion(id string) string {
	if idx := strings.LastIndex(id, "v"); idx > 0 {
		allDigits := true
		for _, r := range id[idx+1:] {
			if r < '0' || r > '9' {
				allDigits = false
				break
			}
		}
		if allDigits && idx+1 < len(id) {
			return id[:idx]
		}
	}
	return id
}

func titleOrAuthorMatchScore(candTitle string, candAuthors []string, refTitle string, refAuthors []string) float64 {
	sim := pairwiseTitleSimilarity(candTitle, refTitle)
	if sim >= quorumMinSimilarity {
		return sim
	}
	// If first author matches cleanly and title similarity is strong (>= 0.80), boost slightly.
	if len(candAuthors) > 0 && len(refAuthors) > 0 && firstAuthorLastName(candAuthors[0]) == firstAuthorLastName(refAuthors[0]) && sim >= 0.80 {
		return 0.86
	}
	return sim
}

func firstAuthorLastName(author string) string {
	fields := strings.Fields(strings.ToLower(strings.TrimSpace(author)))
	if len(fields) == 0 {
		return ""
	}
	last := fields[len(fields)-1]
	return strings.Trim(last, ",.")
}

// pairwiseTitleSimilarity combines normalized word Jaccard and character-bigram Dice
// for robust title matching across minor punctuation/subtitle differences.
func pairwiseTitleSimilarity(a, b string) float64 {
	na := normalizeTitleForSim(a)
	nb := normalizeTitleForSim(b)
	if na == "" || nb == "" {
		return 0
	}
	if na == nb {
		return 1.0
	}
	wa := toSet(strings.Fields(na))
	wb := toSet(strings.Fields(nb))
	jacc := jaccardSet(wa, wb)
	dice := diceBigrams(na, nb)
	return 0.5*jacc + 0.5*dice
}

func normalizeTitleForSim(s string) string {
	var b strings.Builder
	prevSpace := true
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			prevSpace = false
		} else if !prevSpace {
			b.WriteByte(' ')
			prevSpace = true
		}
	}
	return strings.TrimSpace(b.String())
}

func toSet(items []string) map[string]bool {
	m := make(map[string]bool, len(items))
	for _, s := range items {
		if s != "" {
			m[s] = true
		}
	}
	return m
}

func jaccardSet(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter := 0
	for k := range a {
		if b[k] {
			inter++
		}
	}
	union := len(a) + len(b) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}

func diceBigrams(a, b string) float64 {
	ra, rb := []rune(a), []rune(b)
	if len(ra) < 2 || len(rb) < 2 {
		return 0
	}
	ba := map[string]int{}
	for i := 0; i < len(ra)-1; i++ {
		ba[string(ra[i:i+2])]++
	}
	inter := 0
	for i := 0; i < len(rb)-1; i++ {
		k := string(rb[i : i+2])
		if ba[k] > 0 {
			ba[k]--
			inter++
		}
	}
	return float64(2*inter) / float64((len(ra)-1)+(len(rb)-1))
}

var domainStopwords = map[string]bool{
	"the": true, "and": true, "for": true, "with": true, "that": true, "this": true,
	"from": true, "have": true, "were": true, "been": true, "into": true, "their": true,
	"using": true, "based": true, "study": true, "paper": true, "method": true, "results": true,
	"model": true, "models": true, "analysis": true, "approach": true, "proposed": true,
	"show": true, "shows": true, "found": true, "also": true, "which": true, "such": true,
	"研究": true, "方法": true, "模型": true, "分析": true, "结果": true, "表明": true, "提出": true,
	"文献": true, "发现": true, "通过": true, "进行": true, "我们": true, "以及": true, "一种": true,
}

func extractDomainTokens(text string) map[string]bool {
	tokens := map[string]bool{}
	var latinBuf strings.Builder
	var cjkRunes []rune

	flushLatin := func() {
		if latinBuf.Len() >= 3 {
			tok := latinBuf.String()
			if !domainStopwords[tok] {
				tokens[tok] = true
			}
		}
		latinBuf.Reset()
	}
	flushCJK := func() {
		for i := 0; i < len(cjkRunes)-1; i++ {
			bg := string(cjkRunes[i : i+2])
			if !domainStopwords[bg] {
				tokens[bg] = true
			}
		}
		cjkRunes = cjkRunes[:0]
	}

	for _, r := range strings.ToLower(text) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			flushCJK()
			latinBuf.WriteRune(r)
		case r >= 0x4e00 && r <= 0x9fff:
			flushLatin()
			cjkRunes = append(cjkRunes, r)
		default:
			flushLatin()
			flushCJK()
		}
	}
	flushLatin()
	flushCJK()
	return tokens
}

func splitScriptTokens(tokens map[string]bool) (latin []string, cjk []string) {
	for tok := range tokens {
		r := []rune(tok)[0]
		if r >= 0x4e00 && r <= 0x9fff {
			cjk = append(cjk, tok)
		} else {
			latin = append(latin, tok)
		}
	}
	return latin, cjk
}
