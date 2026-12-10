package literature

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	openAlexOrigin        = "https://api.openalex.org"
	semanticScholarOrigin = "https://api.semanticscholar.org"
	arXivOrigin           = "https://export.arxiv.org"

	SourceCrossref        = "crossref"
	SourceOpenAlex        = "openalex"
	SourceSemanticScholar = "semantic_scholar"
	SourceArXiv           = "arxiv"

	MinQuorumSimilarity = 0.85
)

var (
	ErrQuorumNotMet          = errors.New("citation failed 3-library 2/3 quorum verification")
	ErrMetadataMismatch      = errors.New("citation metadata inconsistent across scholarly databases")
	ErrCitationClaimMismatch = errors.New("citation_claim_mismatch: cited work abstract does not support manuscript claim")

	arXivIDPattern    = regexp.MustCompile(`(?i)^(?:arxiv:)?(\d{4}\.\d{4,5}|[a-z-]+/\d{7})(?:v\d+)?$`)
	arXivDOIPattern   = regexp.MustCompile(`(?i)^10\.48550/arxiv\.(\d{4}\.\d{4,5}|[a-z-]+/\d{7})(?:v\d+)?$`)
	latinTokenPattern = regexp.MustCompile(`[A-Za-z][A-Za-z0-9-]{1,32}`)
)

// CandidateCitation represents a newly discovered or referenced paper submitted for post-sandbox verification (§5.3).
type CandidateCitation struct {
	DOI          string   `json:"doi,omitempty"`
	ArXivID      string   `json:"arxivId,omitempty"`
	CiteKey      string   `json:"citeKey,omitempty"`
	Title        string   `json:"title,omitempty"`
	ClaimContext string   `json:"claimContext,omitempty"`
	ClaimLines   []string `json:"-"`
}

// VerifiedWork records a citation that passed 3-library 2/3 quorum verification and optional abstract-claim alignment.
type VerifiedWork struct {
	Work
	MatchedSources []string `json:"matchedSources"`
	Similarity     float64  `json:"similarity"`
	IsPreprint     bool     `json:"isPreprint,omitempty"`
}

type QuorumConfig struct {
	CrossrefBaseURL        string
	OpenAlexBaseURL        string
	SemanticScholarBaseURL string
	ArXivBaseURL           string
	HTTPClient             *http.Client
}

// QuorumVerifier concurrently queries Crossref, OpenAlex, and Semantic Scholar (plus official arXiv
// Atom metadata for preprints) to enforce §5.3 2/3 quorum verification and abstract-claim alignment.
type QuorumVerifier struct {
	crossref *Client
	openAlex string
	s2       string
	arxiv    string
	http     *http.Client
}

func NewQuorumVerifier(cfg QuorumConfig) *QuorumVerifier {
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{
			Timeout: requestTimeout,
			Transport: &http.Transport{
				ForceAttemptHTTP2:      true,
				IdleConnTimeout:        30 * time.Second,
				MaxResponseHeaderBytes: 64 << 10,
			},
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	cr := New()
	cr.httpClient = hc
	if strings.TrimSpace(cfg.CrossrefBaseURL) != "" {
		cr.baseURL = strings.TrimRight(strings.TrimSpace(cfg.CrossrefBaseURL), "/")
	}
	oa := strings.TrimRight(strings.TrimSpace(cfg.OpenAlexBaseURL), "/")
	if oa == "" {
		oa = openAlexOrigin
	}
	s2 := strings.TrimRight(strings.TrimSpace(cfg.SemanticScholarBaseURL), "/")
	if s2 == "" {
		s2 = semanticScholarOrigin
	}
	ax := strings.TrimRight(strings.TrimSpace(cfg.ArXivBaseURL), "/")
	if ax == "" {
		ax = arXivOrigin
	}
	return &QuorumVerifier{
		crossref: cr,
		openAlex: oa,
		s2:       s2,
		arxiv:    ax,
		http:     hc,
	}
}

// VerifyCandidate enforces 2/3 quorum across Crossref, OpenAlex, and Semantic Scholar (or arXiv + OpenAlex/S2
// for pure preprints), checks >= 0.85 title/first-author similarity, and verifies abstract-claim alignment.
func (v *QuorumVerifier) VerifyCandidate(ctx context.Context, cand CandidateCitation) (VerifiedWork, error) {
	normDOI, arxivID, isPreprintCandidate, err := normalizeCandidateIdentifiers(cand.DOI, cand.ArXivID)
	if err != nil {
		return VerifiedWork{}, err
	}

	type sourceHit struct {
		source string
		work   Work
		err    error
	}

	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		hits []sourceHit
	)
	record := func(src string, w Work, e error) {
		mu.Lock()
		hits = append(hits, sourceHit{source: src, work: w, err: e})
		mu.Unlock()
	}

	if normDOI != "" && !isPreprintCandidate {
		wg.Add(3)
		go func() {
			defer wg.Done()
			w, e := v.crossref.Verify(ctx, normDOI)
			record(SourceCrossref, w, e)
		}()
		go func() {
			defer wg.Done()
			w, e := v.fetchOpenAlexByDOI(ctx, normDOI)
			record(SourceOpenAlex, w, e)
		}()
		go func() {
			defer wg.Done()
			w, e := v.fetchSemanticScholar(ctx, "DOI:"+normDOI, normDOI)
			record(SourceSemanticScholar, w, e)
		}()
	} else {
		// Pure arXiv preprint candidate: query official arXiv + OpenAlex + Semantic Scholar.
		canonicalPreprintDOI := normDOI
		if canonicalPreprintDOI == "" && arxivID != "" {
			canonicalPreprintDOI = "10.48550/arxiv." + strings.ToLower(arxivID)
		}
		wg.Add(3)
		go func() {
			defer wg.Done()
			w, e := v.fetchArXivByID(ctx, arxivID, canonicalPreprintDOI)
			record(SourceArXiv, w, e)
		}()
		go func() {
			defer wg.Done()
			w, e := v.fetchOpenAlexByDOI(ctx, canonicalPreprintDOI)
			record(SourceOpenAlex, w, e)
		}()
		go func() {
			defer wg.Done()
			s2Query := "ARXIV:" + arxivID
			if arxivID == "" {
				s2Query = "DOI:" + canonicalPreprintDOI
			}
			w, e := v.fetchSemanticScholar(ctx, s2Query, canonicalPreprintDOI)
			record(SourceSemanticScholar, w, e)
		}()
	}
	wg.Wait()

	if err := ctx.Err(); err != nil {
		return VerifiedWork{}, err
	}

	foundBySource := make(map[string]Work, 4)
	orderedSources := make([]string, 0, 4)
	for _, h := range hits {
		if h.err == nil && strings.TrimSpace(h.work.Title) != "" {
			foundBySource[h.source] = h.work
			orderedSources = append(orderedSources, h.source)
		}
	}
	slices.Sort(orderedSources)

	if isPreprintCandidate {
		if _, hasArXiv := foundBySource[SourceArXiv]; !hasArXiv {
			return VerifiedWork{}, fmt.Errorf("%w: preprint %q missing from official arXiv registry", ErrQuorumNotMet, arxivID)
		}
		_, hasOA := foundBySource[SourceOpenAlex]
		_, hasS2 := foundBySource[SourceSemanticScholar]
		if !hasOA && !hasS2 {
			return VerifiedWork{}, fmt.Errorf("%w: preprint %q hit arXiv only (requires OpenAlex or Semantic Scholar corroboration)", ErrQuorumNotMet, arxivID)
		}
	} else if len(orderedSources) < 2 {
		return VerifiedWork{}, fmt.Errorf("%w: DOI %q matched %d/3 libraries (%v), need >= 2", ErrQuorumNotMet, normDOI, len(orderedSources), orderedSources)
	}

	// Verify pairwise title + first-author consistency (>= 0.85) across agreeing sources.
	bestPairSim := 0.0
	for i := 0; i < len(orderedSources); i++ {
		for j := i + 1; j < len(orderedSources); j++ {
			sim := WorkMetadataSimilarity(foundBySource[orderedSources[i]], foundBySource[orderedSources[j]])
			if sim > bestPairSim {
				bestPairSim = sim
			}
		}
	}
	if bestPairSim < MinQuorumSimilarity {
		return VerifiedWork{}, fmt.Errorf("%w: cross-database metadata similarity %.2f < %.2f for %q", ErrMetadataMismatch, bestPairSim, MinQuorumSimilarity, normDOI)
	}

	merged := mergeVerifiedWorks(orderedSources, foundBySource, isPreprintCandidate)

	// If the agent claimed a specific paper title in discovered-citations.json, ensure it matches the DOI's real title!
	if claimedTitle := strings.TrimSpace(cand.Title); claimedTitle != "" {
		titleSim := TitleSimilarity(claimedTitle, merged.Title)
		if titleSim < MinQuorumSimilarity {
			return VerifiedWork{}, fmt.Errorf("%w: claimed title %q does not match DOI %s real title %q (similarity %.2f)",
				ErrMetadataMismatch, claimedTitle, merged.DOI, merged.Title, titleSim)
		}
	}

	claims := make([]string, 0, 1+len(cand.ClaimLines))
	if trimmed := strings.TrimSpace(cand.ClaimContext); trimmed != "" {
		claims = append(claims, trimmed)
	}
	for _, cl := range cand.ClaimLines {
		if trimmed := strings.TrimSpace(cl); trimmed != "" {
			claims = append(claims, trimmed)
		}
	}
	if len(claims) > 0 {
		if alignErr := VerifyClaimAlignment(merged, claims...); alignErr != nil {
			return VerifiedWork{}, alignErr
		}
	}

	return VerifiedWork{
		Work:           merged,
		MatchedSources: orderedSources,
		Similarity:     bestPairSim,
		IsPreprint:     isPreprintCandidate,
	}, nil
}

func normalizeCandidateIdentifiers(rawDOI, rawArXiv string) (normDOI, arxivID string, isPreprint bool, err error) {
	trimmedArXiv := strings.TrimSpace(rawArXiv)
	if trimmedArXiv != "" {
		m := arXivIDPattern.FindStringSubmatch(trimmedArXiv)
		if m == nil {
			return "", "", false, ErrInvalidDOI
		}
		arxivID = strings.ToLower(m[1])
	}

	trimmedDOI := strings.TrimSpace(rawDOI)
	if trimmedDOI != "" {
		// Allow "arXiv:2401.12345" passed inside the DOI field.
		if m := arXivIDPattern.FindStringSubmatch(trimmedDOI); m != nil {
			arxivID = strings.ToLower(m[1])
			normDOI = "10.48550/arxiv." + arxivID
			return normDOI, arxivID, true, nil
		}
		d, doiErr := NormalizeDOI(trimmedDOI)
		if doiErr != nil {
			return "", "", false, doiErr
		}
		normDOI = d
		if m := arXivDOIPattern.FindStringSubmatch(normDOI); m != nil {
			arxivID = strings.ToLower(m[1])
			return "10.48550/arxiv." + arxivID, arxivID, true, nil
		}
		return normDOI, arxivID, false, nil
	}

	if arxivID != "" {
		return "10.48550/arxiv." + arxivID, arxivID, true, nil
	}
	return "", "", false, ErrInvalidDOI
}

func (v *QuorumVerifier) fetchOpenAlexByDOI(ctx context.Context, doi string) (Work, error) {
	target := v.openAlex + "/works/" + url.PathEscape("https://doi.org/"+doi)
	body, err := v.getJSON(ctx, target)
	if err != nil {
		return Work{}, err
	}
	var payload struct {
		DOI             string           `json:"doi"`
		Title           string           `json:"title"`
		DisplayName     string           `json:"display_name"`
		PublicationYear int              `json:"publication_year"`
		Language        string           `json:"language"`
		InvertedIndex   map[string][]int `json:"abstract_inverted_index"`
		PrimaryLocation struct {
			Source struct {
				DisplayName string `json:"display_name"`
			} `json:"source"`
		} `json:"primary_location"`
		OpenAccess struct {
			OAURL string `json:"oa_url"`
		} `json:"open_access"`
		Authorships []struct {
			Author struct {
				DisplayName string `json:"display_name"`
			} `json:"author"`
		} `json:"authorships"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return Work{}, ErrUnavailable
	}
	title := plainText(payload.Title, maxTitleRunes)
	if title == "" {
		title = plainText(payload.DisplayName, maxTitleRunes)
	}
	if title == "" {
		return Work{}, ErrNotFound
	}
	authors := make([]string, 0, min(maxAuthors, len(payload.Authorships)))
	for _, a := range payload.Authorships {
		if name := plainText(a.Author.DisplayName, maxAuthorRunes); name != "" {
			authors = append(authors, name)
			if len(authors) == maxAuthors {
				break
			}
		}
	}
	abstract := reconstructOpenAlexAbstract(payload.InvertedIndex)
	return Work{
		DOI:           doi,
		Title:         title,
		Journal:       plainText(payload.PrimaryLocation.Source.DisplayName, maxTitleRunes),
		Year:          payload.PublicationYear,
		Language:      plainText(payload.Language, maxLanguageRunes),
		Authors:       authors,
		Abstract:      plainText(abstract, maxAbstractRunes),
		URL:           "https://doi.org/" + doi,
		OpenAccessURL: safeExternalHTTPSURL(payload.OpenAccess.OAURL),
	}, nil
}

func reconstructOpenAlexAbstract(inv map[string][]int) string {
	if len(inv) == 0 {
		return ""
	}
	maxPos := -1
	for _, positions := range inv {
		for _, p := range positions {
			if p > maxPos && p < 20000 {
				maxPos = p
			}
		}
	}
	if maxPos < 0 {
		return ""
	}
	words := make([]string, maxPos+1)
	for token, positions := range inv {
		for _, p := range positions {
			if p >= 0 && p < len(words) {
				words[p] = token
			}
		}
	}
	out := make([]string, 0, len(words))
	for _, w := range words {
		if w != "" {
			out = append(out, w)
		}
	}
	return strings.Join(out, " ")
}

func (v *QuorumVerifier) fetchSemanticScholar(ctx context.Context, paperIdentifier, canonicalDOI string) (Work, error) {
	target := v.s2 + "/graph/v1/paper/" + url.PathEscape(paperIdentifier) + "?fields=title,abstract,year,venue,authors,externalIds,openAccessPdf"
	body, err := v.getJSON(ctx, target)
	if err != nil {
		return Work{}, err
	}
	var payload struct {
		Title         string `json:"title"`
		Abstract      string `json:"abstract"`
		Year          int    `json:"year"`
		Venue         string `json:"venue"`
		OpenAccessPDF struct {
			URL string `json:"url"`
		} `json:"openAccessPdf"`
		Authors []struct {
			Name string `json:"name"`
		} `json:"authors"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return Work{}, ErrUnavailable
	}
	title := plainText(payload.Title, maxTitleRunes)
	if title == "" {
		return Work{}, ErrNotFound
	}
	authors := make([]string, 0, min(maxAuthors, len(payload.Authors)))
	for _, a := range payload.Authors {
		if name := plainText(a.Name, maxAuthorRunes); name != "" {
			authors = append(authors, name)
			if len(authors) == maxAuthors {
				break
			}
		}
	}
	return Work{
		DOI:           canonicalDOI,
		Title:         title,
		Journal:       plainText(payload.Venue, maxTitleRunes),
		Year:          payload.Year,
		Authors:       authors,
		Abstract:      plainText(payload.Abstract, maxAbstractRunes),
		URL:           "https://doi.org/" + canonicalDOI,
		OpenAccessURL: safeExternalHTTPSURL(payload.OpenAccessPDF.URL),
	}, nil
}

func (v *QuorumVerifier) fetchArXivByID(ctx context.Context, arxivID, canonicalDOI string) (Work, error) {
	if arxivID == "" {
		return Work{}, ErrNotFound
	}
	target := v.arxiv + "/api/query?id_list=" + url.QueryEscape(arxivID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return Work{}, ErrUnavailable
	}
	req.Header.Set("User-Agent", "Provena/1.2")
	resp, err := v.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return Work{}, ctx.Err()
		}
		return Work{}, ErrUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return Work{}, ErrNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return Work{}, fmt.Errorf("%w: arXiv HTTP %d", ErrUnavailable, resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize))
	if err != nil {
		return Work{}, ErrUnavailable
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
	entry := feed.Entries[0]
	title := plainText(entry.Title, maxTitleRunes)
	if title == "" || strings.EqualFold(title, "Error") {
		return Work{}, ErrNotFound
	}
	year := 0
	if len(entry.Published) >= 4 {
		fmt.Sscanf(entry.Published[:4], "%d", &year)
	}
	authors := make([]string, 0, min(maxAuthors, len(entry.Authors)))
	for _, a := range entry.Authors {
		if name := plainText(a.Name, maxAuthorRunes); name != "" {
			authors = append(authors, name)
			if len(authors) == maxAuthors {
				break
			}
		}
	}
	return Work{
		DOI:           canonicalDOI,
		Title:         title,
		Journal:       "arXiv [Preprint]",
		Year:          year,
		Authors:       authors,
		Abstract:      plainText(entry.Summary, maxAbstractRunes),
		URL:           "https://arxiv.org/abs/" + arxivID,
		OpenAccessURL: "https://arxiv.org/pdf/" + arxivID + ".pdf",
	}, nil
}

func (v *QuorumVerifier) getJSON(ctx context.Context, targetURL string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, ErrUnavailable
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Provena/1.2")
	resp, err := v.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, ErrUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: HTTP %d", ErrUnavailable, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize+1))
	if err != nil || len(body) > maxResponseSize {
		return nil, ErrUnavailable
	}
	return body, nil
}

func mergeVerifiedWorks(sources []string, bySource map[string]Work, isPreprint bool) Work {
	priority := []string{SourceCrossref, SourceArXiv, SourceOpenAlex, SourceSemanticScholar}
	var merged Work
	for _, src := range priority {
		w, ok := bySource[src]
		if !ok {
			continue
		}
		if merged.DOI == "" {
			merged.DOI = w.DOI
		}
		if merged.Title == "" {
			merged.Title = w.Title
		}
		if merged.Journal == "" && w.Journal != "" {
			merged.Journal = w.Journal
		}
		if merged.Year == 0 && w.Year > 0 {
			merged.Year = w.Year
		}
		if merged.Language == "" && w.Language != "" {
			merged.Language = w.Language
		}
		if len(merged.Authors) == 0 && len(w.Authors) > 0 {
			merged.Authors = w.Authors
		}
		if len(w.Abstract) > len(merged.Abstract) {
			merged.Abstract = w.Abstract
		}
		if merged.URL == "" && w.URL != "" {
			merged.URL = w.URL
		}
		if merged.OpenAccessURL == "" && w.OpenAccessURL != "" {
			merged.OpenAccessURL = w.OpenAccessURL
		}
	}
	if isPreprint {
		if merged.Journal == "" || strings.EqualFold(merged.Journal, "arxiv") {
			merged.Journal = "arXiv [Preprint]"
		} else if !strings.Contains(strings.ToLower(merged.Journal), "preprint") {
			merged.Journal = merged.Journal + " [Preprint]"
		}
	}
	return merged
}

// WorkMetadataSimilarity computes normalized [0, 1] similarity combining title similarity
// and first-author surname consistency across two independent bibliographic records.
func WorkMetadataSimilarity(a, b Work) float64 {
	tSim := TitleSimilarity(a.Title, b.Title)
	if len(a.Authors) == 0 || len(b.Authors) == 0 {
		return tSim
	}
	aFam := extractAuthorSurname(a.Authors[0])
	bFam := extractAuthorSurname(b.Authors[0])
	if aFam == "" || bFam == "" {
		return tSim
	}
	authorSim := 0.0
	if aFam == bFam || strings.Contains(aFam, bFam) || strings.Contains(bFam, aFam) {
		authorSim = 1.0
	}
	return 0.82*tSim + 0.18*authorSim
}

// TitleSimilarity computes Dice similarity over normalized alphanumeric/CJK tokens and character trigrams.
func TitleSimilarity(a, b string) float64 {
	na := normalizeTitleText(a)
	nb := normalizeTitleText(b)
	if na == "" || nb == "" {
		return 0
	}
	if na == nb {
		return 1.0
	}
	tokA := strings.Fields(na)
	tokB := strings.Fields(nb)
	tokenDice := setDice(tokA, tokB)
	triDice := setDice(charNGrams(na, 3), charNGrams(nb, 3))
	return max(tokenDice, triDice)
}

func normalizeTitleText(s string) string {
	var b strings.Builder
	prevSpace := true
	for _, r := range strings.ToLower(s) {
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

func extractAuthorSurname(full string) string {
	norm := normalizeTitleText(full)
	if norm == "" {
		return ""
	}
	parts := strings.Fields(norm)
	if strings.Contains(full, ",") && len(parts) > 0 {
		return parts[0]
	}
	return parts[len(parts)-1]
}

func charNGrams(s string, n int) []string {
	runes := []rune(strings.ReplaceAll(s, " ", ""))
	if len(runes) <= n {
		return []string{string(runes)}
	}
	out := make([]string, 0, len(runes)-n+1)
	for i := 0; i <= len(runes)-n; i++ {
		out = append(out, string(runes[i:i+n]))
	}
	return out
}

func setDice(a, b []string) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	setA := make(map[string]bool, len(a))
	for _, x := range a {
		setA[x] = true
	}
	setB := make(map[string]bool, len(b))
	for _, x := range b {
		setB[x] = true
	}
	inter := 0
	for k := range setA {
		if setB[k] {
			inter++
		}
	}
	return float64(2*inter) / float64(len(setA)+len(setB))
}

var academicStopwords = map[string]bool{
	"this": true, "that": true, "with": true, "from": true, "have": true, "were": true,
	"been": true, "their": true, "which": true, "these": true, "those": true, "into": true,
	"over": true, "under": true, "between": true, "through": true, "during": true, "where": true,
	"when": true, "while": true, "also": true, "more": true, "most": true, "such": true,
	"than": true, "then": true, "both": true, "each": true, "only": true, "other": true,
	"some": true, "many": true, "very": true, "well": true, "however": true, "therefore": true,
	"moreover": true, "furthermore": true, "paper": true, "study": true, "studies": true,
	"work": true, "works": true, "method": true, "methods": true, "approach": true,
	"model": true, "models": true, "result": true, "results": true, "show": true, "shows": true,
	"shown": true, "demonstrate": true, "demonstrates": true, "demonstrated": true,
	"propose": true, "proposed": true, "using": true, "used": true, "based": true,
	"analysis": true, "experimental": true, "empirical": true, "novel": true, "framework": true,
	"system": true, "systems": true, "performance": true, "significant": true, "significantly": true,
	"recent": true, "recently": true, "existing": true, "prior": true, "previous": true,
	"provide": true, "provides": true, "investigate": true, "present": true, "al": true, "et": true,
}

var zhFillerBigrams = map[string]bool{
	"研究": true, "方法": true, "本文": true, "提出": true, "表明": true, "结果": true,
	"通过": true, "基于": true, "分析": true, "模型": true, "问题": true, "进行": true,
	"具有": true, "可以": true, "我们": true, "以及": true, "一种": true, "其中": true,
	"文献": true, "发现": true, "显示": true, "证明": true, "显著": true, "对比": true,
	"实验": true, "学者": true, "指出": true, "探讨": true, "针对": true, "系统": true,
}

// bilingualConceptBridges maps core Chinese scientific terms to canonical English stems
// so Chinese manuscripts citing English DOI papers pass abstract-claim entailment accurately.
var bilingualConceptBridges = []struct {
	zh    string
	stems []string
}{
	{"同步", []string{"synchron", "kuramoto", "phase"}},
	{"渗流", []string{"percolat", "giant", "cascad"}},
	{"无标度", []string{"scalefre", "scale", "powerlaw", "degree"}},
	{"幂律", []string{"powerlaw", "power", "pareto", "heavy", "tail"}},
	{"模块度", []string{"modular", "communit", "partition"}},
	{"社团", []string{"communit", "modular", "cluster"}},
	{"聚类", []string{"cluster", "transitiv", "triang"}},
	{"高阶", []string{"higherord", "higher", "simplici", "hypergraph"}},
	{"超图", []string{"hypergraph", "simplici", "higher"}},
	{"传播", []string{"epidem", "spread", "contag", "infect", "diffus"}},
	{"图神经", []string{"graph", "neural", "gnn", "messag"}},
	{"网络", []string{"network", "graph", "topolog"}},
	{"相变", []string{"phase", "transit", "critic", "threshold"}},
	{"临界", []string{"critic", "threshold", "bifurcat"}},
	{"零模型", []string{"null", "configur", "rewir", "random"}},
	{"特征值", []string{"eigen", "spectr", "laplac"}},
	{"拉普拉斯", []string{"laplac", "spectr", "eigen"}},
	{"博弈", []string{"game", "cooper", "prison", "payoff"}},
	{"优化", []string{"optim", "convex", "gradient", "converg"}},
	{"注意力", []string{"attent", "transform"}},
	{"临床", []string{"clinic", "patient", "trial", "therap"}},
	{"肿瘤", []string{"tumor", "cancer", "oncolog", "carcinoma"}},
	{"基因", []string{"gene", "genom", "transcrip", "protein"}},
}

// VerifyClaimAlignment checks that manuscript sentences citing a verified work share domain-concept
// grounding with the work's real title + abstract, catching "real DOI paired with fabricated/unrelated claim" (§5.3).
func VerifyClaimAlignment(work Work, claimSentences ...string) error {
	refText := strings.TrimSpace(work.Title + " " + work.Abstract + " " + work.Journal)
	if len(work.Abstract) < 60 {
		// When upstream registries do not deposit an abstract for older books/articles, skip abstract entailment.
		return nil
	}
	refConcepts := extractDomainConcepts(refText)
	if len(refConcepts) < 6 {
		return nil
	}

	for _, rawClaim := range claimSentences {
		cleaned := stripCitationTags(rawClaim)
		claimConcepts := extractDomainConcepts(cleaned)
		if len(claimConcepts) < 3 {
			continue
		}
		overlap := 0
		for tok := range claimConcepts {
			if refConcepts[tok] {
				overlap++
				continue
			}
			// Prefix stem match (>= 5 chars) handles inflectional variants like 'oscillator' vs 'oscillations'.
			if len(tok) >= 5 {
				prefix := tok[:5]
				for refTok := range refConcepts {
					if len(refTok) >= 5 && strings.HasPrefix(refTok, prefix) {
						overlap++
						break
					}
				}
			}
		}
		if overlap == 0 {
			return fmt.Errorf("%w: DOI %s (%q) abstract has zero concept overlap with citing claim %q",
				ErrCitationClaimMismatch, work.DOI, work.Title, truncateClaimPreview(cleaned, 120))
		}
	}
	return nil
}

func stripCitationTags(s string) string {
	s = regexp.MustCompile(`\[@[A-Za-z0-9._:/;\s@-]+\]`).ReplaceAllString(s, " ")
	s = regexp.MustCompile(`\[cite:[A-Za-z0-9._:/,\s-]+\]`).ReplaceAllString(s, " ")
	s = regexp.MustCompile(`\\cite[pt]?\{[^}]+\}`).ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

func extractDomainConcepts(text string) map[string]bool {
	concepts := make(map[string]bool)
	for _, rawTok := range latinTokenPattern.FindAllString(text, -1) {
		lower := strings.ToLower(rawTok)
		if academicStopwords[lower] {
			continue
		}
		isAcronym := len(rawTok) >= 2 && rawTok == strings.ToUpper(rawTok)
		if len(lower) < 4 && !isAcronym {
			continue
		}
		stem := lightEnglishStem(lower)
		if len(stem) >= 3 || isAcronym {
			concepts[stem] = true
		}
	}

	// Extract CJK 2-gram concepts and bridge known scientific concepts to canonical English stems.
	var cjkRunes []rune
	flushCJK := func() {
		if len(cjkRunes) >= 2 {
			for i := 0; i < len(cjkRunes)-1; i++ {
				bg := string(cjkRunes[i : i+2])
				if !zhFillerBigrams[bg] {
					concepts["zh:"+bg] = true
				}
			}
		}
		cjkRunes = cjkRunes[:0]
	}
	for _, r := range text {
		if r >= '\u4e00' && r <= '\u9fff' {
			cjkRunes = append(cjkRunes, r)
		} else {
			flushCJK()
		}
	}
	flushCJK()

	for _, br := range bilingualConceptBridges {
		if strings.Contains(text, br.zh) {
			for _, st := range br.stems {
				concepts[st] = true
			}
		}
	}
	return concepts
}

func lightEnglishStem(word string) string {
	word = strings.ReplaceAll(word, "-", "")
	for _, suffix := range []string{"izations", "ization", "ations", "ation", "ments", "ment", "ities", "ity", "ingly", "edly", "ness", "ings", "ing", "ions", "ion", "ies", "ers", "ors", "ed", "es", "s"} {
		if len(word) > len(suffix)+3 && strings.HasSuffix(word, suffix) {
			return word[:len(word)-len(suffix)]
		}
	}
	return word
}

func truncateClaimPreview(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}
