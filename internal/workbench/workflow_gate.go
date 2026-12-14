package workbench

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"unicode"

	"research-agent/internal/executor"
	"research-agent/internal/literature"
)

var errBlackboardConflict = errors.New("manuscript blackboard base version changed concurrently")

type workflowCandidate struct {
	works             []literature.Work
	baseBlackboardSHA string
	blackboard        *ManuscriptBlackboard
	blackboardPatch   []byte
	citationChecks    []citationCheckResult
}

func (c *workflowCandidate) isEmpty() bool {
	return c == nil || (len(c.works) == 0 && c.blackboard == nil && len(c.citationChecks) == 0)
}

type workflowGateOptions struct {
	allowPublish    bool
	workflowKey     string
	stepKey         string
	frozenSources   []reviewSource
	usesLiterature  bool
	requireCitation bool
	auditManuscript bool
}

type workflowCandidateCollectorKey struct{}

type workflowCandidateCollector struct {
	mu  sync.Mutex
	acc *workflowCandidate
}

func withWorkflowCandidateCollector(ctx context.Context) (context.Context, *workflowCandidateCollector) {
	col := &workflowCandidateCollector{}
	return context.WithValue(ctx, workflowCandidateCollectorKey{}, col), col
}

func workflowCandidateCollectorFrom(ctx context.Context) *workflowCandidateCollector {
	col, _ := ctx.Value(workflowCandidateCollectorKey{}).(*workflowCandidateCollector)
	return col
}

func (c *workflowCandidateCollector) add(cand *workflowCandidate) error {
	if c == nil || cand.isEmpty() {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.acc == nil {
		cp := *cand
		cp.works = append([]literature.Work(nil), cand.works...)
		cp.citationChecks = append([]citationCheckResult(nil), cand.citationChecks...)
		if cand.blackboard != nil {
			bb := *cand.blackboard
			cp.blackboard = &bb
		}
		c.acc = &cp
		return nil
	}
	seenDOI := make(map[string]bool, len(c.acc.works))
	for _, w := range c.acc.works {
		seenDOI[w.DOI] = true
	}
	for _, w := range cand.works {
		if !seenDOI[w.DOI] {
			seenDOI[w.DOI] = true
			c.acc.works = append(c.acc.works, w)
		}
	}
	c.acc.citationChecks = append(c.acc.citationChecks, cand.citationChecks...)
	if cand.blackboard != nil {
		if c.acc.blackboard == nil {
			c.acc.baseBlackboardSHA = cand.baseBlackboardSHA
			bb := *cand.blackboard
			c.acc.blackboard = &bb
		} else if len(cand.blackboardPatch) > 0 {
			merged, err := mergeBlackboardPatch(*c.acc.blackboard, cand.blackboardPatch)
			if err != nil {
				return err
			}
			c.acc.blackboard = &merged
		}
	}
	return nil
}

func (c *workflowCandidateCollector) works() []literature.Work {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.acc == nil {
		return nil
	}
	return append([]literature.Work(nil), c.acc.works...)
}

func (c *workflowCandidateCollector) result() *workflowCandidate {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.acc.isEmpty() {
		return nil
	}
	return c.acc
}

type citationOccurrence struct {
	Key      string `json:"key"`
	Sentence string `json:"sentence"`
	Line     int    `json:"line"`
}

type citationCheckResult struct {
	Key             string `json:"key"`
	DOI             string `json:"doi,omitempty"`
	ArXivID         string `json:"arxivId,omitempty"`
	Line            int    `json:"line,omitempty"`
	Sentence        string `json:"sentence,omitempty"`
	AlignmentStatus string `json:"alignmentStatus"`
	Reason          string `json:"reason,omitempty"`
}

var (
	gateHeadingRe     = regexp.MustCompile(`^\s{0,3}(#{1,6})\s+(.+?)\s*$`)
	gateListRe        = regexp.MustCompile(`^\s{0,3}(?:[-*+]\s+|\d+[.)、]\s+)`)
	gateBibEntryRe    = regexp.MustCompile(`^\s*@[A-Za-z]+\s*\{`)
	gateSectionNumRe  = regexp.MustCompile(`^(?:[0-9]+(?:\.[0-9]+)*[.)、:\s-]*|[一二三四五六七八九十]+[、.\s-]*|\([0-9]+\)\s*|\[[0-9]+\]\s*)`)
	gateCiteAtRe      = regexp.MustCompile(`\[(@[^\]\r\n]+)\]`)
	gateCiteColonRe   = regexp.MustCompile(`\[cite:([^\]\r\n]+)\]`)
	gateCiteLatexRe   = regexp.MustCompile(`\\cite[a-zA-Z]*\*?\{([^\}\r\n]+)\}`)
	gateInlineDOIRe   = regexp.MustCompile(`(?i)(?:https?://(?:dx\.)?doi\.org/|doi:\s*)?(10\.[0-9]{4,}(?:\.[0-9]+)*/[^\s\]\)"'<>，。；：！？]+)`)
	gateEnAbbrevWords = map[string]bool{
		"e.g": true, "i.e": true, "al": true, "fig": true, "figs": true,
		"tab": true, "tabs": true, "eq": true, "eqs": true, "vs": true,
		"cf": true, "dr": true, "prof": true, "no": true, "vol": true,
		"sec": true, "ch": true, "pp": true, "ref": true, "refs": true,
	}
)

func isBibliographyHeading(title string) bool {
	cleaned := strings.TrimSpace(strings.TrimRight(strings.TrimSpace(title), "#"))
	cleaned = gateSectionNumRe.ReplaceAllString(cleaned, "")
	cleaned = strings.Trim(cleaned, " \t:：-—")
	switch strings.ToLower(cleaned) {
	case "参考文献", "参考书目", "引用文献", "书目", "文献目录",
		"references", "bibliography", "works cited", "literature cited":
		return true
	default:
		return false
	}
}

func blankInlineCodeLine(line string) string {
	if !strings.ContainsRune(line, '`') {
		return line
	}
	var out strings.Builder
	out.Grow(len(line))
	for i := 0; i < len(line); {
		if line[i] != '`' {
			out.WriteByte(line[i])
			i++
			continue
		}
		tickLen := countLeadingByte(line[i:], '`')
		j := i + tickLen
		closed := -1
		for j < len(line) {
			if line[j] != '`' {
				j++
				continue
			}
			closeLen := countLeadingByte(line[j:], '`')
			if closeLen == tickLen {
				closed = j + closeLen
				break
			}
			j += closeLen
		}
		if closed >= 0 {
			for k := i; k < closed; k++ {
				out.WriteByte(' ')
			}
			i = closed
		} else {
			out.WriteString(line[i : i+tickLen])
			i += tickLen
		}
	}
	return out.String()
}

func normalizeCitationToken(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "@")
	s = strings.TrimSpace(s)
	s = strings.TrimRight(s, ".,;:)]}。，；：）")
	if s == "" {
		return ""
	}
	if doi, err := literature.NormalizeDOI(s); err == nil {
		return doi
	}
	if arxivID, err := literature.NormalizeArXivID(s); err == nil {
		return "arxiv:" + arxivID
	}
	return strings.ToLower(s)
}

func isCJKRune(r rune) bool {
	return r >= 0x4e00 && r <= 0x9fff
}

// citationOccurrences extracts normalized citation keys or DOIs, the full
// manuscript sentence containing each citation, and the 1-based starting line
// number of that sentence, ignoring code blocks/spans and bibliography sections.
func citationOccurrences(markdown string) []citationOccurrence {
	rawLines := strings.Split(strings.ReplaceAll(markdown, "\r\n", "\n"), "\n")
	var (
		fenceChar  byte
		fenceLen   int
		bibLevel   int
		inBibEntry bool
		blockRunes []rune
		blockLines []int
		out        []citationOccurrence
	)

	flushBlock := func() {
		if len(blockRunes) == 0 {
			return
		}
		out = append(out, extractBlockCitations(blockRunes, blockLines)...)
		blockRunes = blockRunes[:0]
		blockLines = blockLines[:0]
	}

	for idx, rawLine := range rawLines {
		lineNo := idx + 1
		trimmedLeft := strings.TrimLeft(rawLine, " \t")
		leadingSpaces := len(rawLine) - len(trimmedLeft)

		if fenceLen == 0 {
			if leadingSpaces <= 3 && (strings.HasPrefix(trimmedLeft, "```") || strings.HasPrefix(trimmedLeft, "~~~")) {
				ch := trimmedLeft[0]
				n := countLeadingByte(trimmedLeft, ch)
				if ch != '`' || !strings.ContainsRune(trimmedLeft[n:], '`') {
					flushBlock()
					fenceChar = ch
					fenceLen = n
					continue
				}
			}
		} else {
			if leadingSpaces <= 3 && len(trimmedLeft) >= fenceLen && trimmedLeft[0] == fenceChar {
				n := countLeadingByte(trimmedLeft, fenceChar)
				if n >= fenceLen && strings.TrimSpace(trimmedLeft[n:]) == "" {
					fenceChar = 0
					fenceLen = 0
				}
			}
			continue
		}

		trimmed := strings.TrimSpace(rawLine)
		if hm := gateHeadingRe.FindStringSubmatch(rawLine); len(hm) == 3 {
			flushBlock()
			inBibEntry = false
			lvl := len(hm[1])
			if isBibliographyHeading(hm[2]) {
				bibLevel = lvl
				continue
			}
			if bibLevel > 0 {
				if lvl <= bibLevel {
					bibLevel = 0
				} else {
					continue
				}
			}
			// Headings themselves may contain citations; treat each heading as its own block.
			cleanHeading := strings.TrimSpace(blankInlineCodeLine(hm[2]))
			if cleanHeading != "" {
				rs := []rune(cleanHeading)
				ls := make([]int, len(rs))
				for i := range ls {
					ls[i] = lineNo
				}
				out = append(out, extractBlockCitations(rs, ls)...)
			}
			continue
		}

		if bibLevel > 0 {
			continue
		}
		if trimmed == "" {
			flushBlock()
			inBibEntry = false
			continue
		}
		if gateBibEntryRe.MatchString(trimmed) {
			flushBlock()
			inBibEntry = true
			continue
		}
		if inBibEntry {
			if trimmed == "}" {
				inBibEntry = false
			}
			continue
		}
		if (strings.HasPrefix(trimmed, "|") && strings.HasSuffix(trimmed, "|")) || gateListRe.MatchString(rawLine) {
			flushBlock()
		}

		cleanLine := strings.TrimSpace(blankInlineCodeLine(rawLine))
		if cleanLine == "" {
			continue
		}
		lineRunes := []rune(cleanLine)
		if len(blockRunes) > 0 {
			prev := blockRunes[len(blockRunes)-1]
			next := lineRunes[0]
			if !(isCJKRune(prev) && isCJKRune(next)) {
				blockRunes = append(blockRunes, ' ')
				blockLines = append(blockLines, lineNo)
			}
		}
		for _, r := range lineRunes {
			blockRunes = append(blockRunes, r)
			blockLines = append(blockLines, lineNo)
		}

		if strings.HasPrefix(trimmed, "|") && strings.HasSuffix(trimmed, "|") {
			flushBlock()
		}
	}
	flushBlock()
	return out
}

func isEnglishAbbrevBeforeDot(runes []rune, dotIdx int) bool {
	end := dotIdx
	start := end - 1
	for start >= 0 && (unicode.IsLetter(runes[start]) || runes[start] == '.') {
		start--
	}
	word := strings.ToLower(strings.Trim(string(runes[start+1:end]), "."))
	if word == "" {
		return false
	}
	if len(word) == 1 && runes[end-1] >= 'A' && runes[end-1] <= 'Z' {
		return true
	}
	return gateEnAbbrevWords[word]
}

func isClosingQuoteRune(r rune) bool {
	switch r {
	case '"', '\'', '”', '’', '」', '』':
		return true
	default:
		return false
	}
}

func extractBlockCitations(runes []rune, lines []int) []citationOccurrence {
	var (
		out          []citationOccurrence
		sentStart    = 0
		bracketDepth = 0
		braceDepth   = 0
		parenDepth   = 0
	)

	emitSentence := func(start, end int) {
		for start < end && unicode.IsSpace(runes[start]) {
			start++
		}
		for end > start && unicode.IsSpace(runes[end-1]) {
			end--
		}
		if start >= end {
			return
		}
		sent := string(runes[start:end])
		startLine := lines[start]
		out = append(out, extractSentenceCitations(sent, startLine)...)
	}

	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch r {
		case '[':
			bracketDepth++
			continue
		case ']':
			if bracketDepth > 0 {
				bracketDepth--
			}
			continue
		case '{':
			braceDepth++
			continue
		case '}':
			if braceDepth > 0 {
				braceDepth--
			}
			continue
		case '(':
			parenDepth++
			continue
		case ')':
			if parenDepth > 0 {
				parenDepth--
			}
			continue
		}
		if bracketDepth != 0 || braceDepth != 0 || parenDepth != 0 {
			continue
		}

		isBoundary := false
		switch r {
		case '。', '！', '？', '；':
			isBoundary = true
		case '!', '?', ';':
			if i+1 >= len(runes) || unicode.IsSpace(runes[i+1]) || isClosingQuoteRune(runes[i+1]) || isCJKRune(runes[i+1]) {
				isBoundary = true
			}
		case '.':
			prevDigit := i > 0 && unicode.IsDigit(runes[i-1])
			nextDigit := i+1 < len(runes) && unicode.IsDigit(runes[i+1])
			nextEndOrSpace := i+1 >= len(runes) || unicode.IsSpace(runes[i+1]) || isClosingQuoteRune(runes[i+1]) || isCJKRune(runes[i+1])
			if !(prevDigit && nextDigit) && nextEndOrSpace && !isEnglishAbbrevBeforeDot(runes, i) {
				isBoundary = true
			}
		}

		if isBoundary {
			endIdx := i + 1
			for endIdx < len(runes) && isClosingQuoteRune(runes[endIdx]) {
				endIdx++
			}
			emitSentence(sentStart, endIdx)
			sentStart = endIdx
			i = endIdx - 1
		}
	}
	if sentStart < len(runes) {
		emitSentence(sentStart, len(runes))
	}
	return out
}

type spanMatch struct {
	start int
	end   int
	keys  []string
}

func extractSentenceCitations(sentence string, startLine int) []citationOccurrence {
	var spans []spanMatch

	for _, loc := range gateCiteAtRe.FindAllStringSubmatchIndex(sentence, -1) {
		inner := sentence[loc[2]:loc[3]]
		var keys []string
		for _, part := range strings.FieldsFunc(inner, func(r rune) bool { return r == ';' || r == ',' }) {
			trimmed := strings.TrimSpace(part)
			if !strings.HasPrefix(trimmed, "@") {
				continue
			}
			if k := normalizeCitationToken(trimmed); k != "" {
				keys = append(keys, k)
			}
		}
		if len(keys) > 0 {
			spans = append(spans, spanMatch{start: loc[0], end: loc[1], keys: keys})
		}
	}

	for _, loc := range gateCiteColonRe.FindAllStringSubmatchIndex(sentence, -1) {
		inner := sentence[loc[2]:loc[3]]
		var keys []string
		for _, part := range strings.FieldsFunc(inner, func(r rune) bool { return r == ',' || r == ';' }) {
			if k := normalizeCitationToken(part); k != "" {
				keys = append(keys, k)
			}
		}
		if len(keys) > 0 {
			spans = append(spans, spanMatch{start: loc[0], end: loc[1], keys: keys})
		}
	}

	for _, loc := range gateCiteLatexRe.FindAllStringSubmatchIndex(sentence, -1) {
		inner := sentence[loc[2]:loc[3]]
		var keys []string
		for _, part := range strings.FieldsFunc(inner, func(r rune) bool { return r == ',' || r == ';' }) {
			if k := normalizeCitationToken(part); k != "" {
				keys = append(keys, k)
			}
		}
		if len(keys) > 0 {
			spans = append(spans, spanMatch{start: loc[0], end: loc[1], keys: keys})
		}
	}

	overlapsExisting := func(s, e int) bool {
		for _, sp := range spans {
			if s < sp.end && e > sp.start {
				return true
			}
		}
		return false
	}

	for _, loc := range gateInlineDOIRe.FindAllStringSubmatchIndex(sentence, -1) {
		if overlapsExisting(loc[0], loc[1]) {
			continue
		}
		rawDOI := strings.TrimRight(sentence[loc[2]:loc[3]], ".,;:)]}。，；：）")
		if doi, err := literature.NormalizeDOI(rawDOI); err == nil {
			spans = append(spans, spanMatch{start: loc[0], end: loc[1], keys: []string{doi}})
		}
	}

	if len(spans) == 0 {
		return nil
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i].start < spans[j].start })

	var out []citationOccurrence
	for _, sp := range spans {
		for _, k := range sp.keys {
			out = append(out, citationOccurrence{
				Key:      k,
				Sentence: sentence,
				Line:     startLine,
			})
		}
	}
	return out
}

func candidateIdentity(dc executor.DiscoveredCitation) string {
	if doi, err := literature.NormalizeDOI(dc.DOI); err == nil {
		return "doi:" + doi
	}
	if arxivID, err := literature.NormalizeArXivID(dc.ArXivID); err == nil {
		return "arxiv:" + arxivID
	}
	return ""
}

func candidateMatchKeys(dc executor.DiscoveredCitation, work literature.Work) map[string]bool {
	keys := map[string]bool{}
	addKey := func(raw string) {
		if k := normalizeCitationToken(raw); k != "" {
			keys[k] = true
		}
	}
	if doi, err := literature.NormalizeDOI(dc.DOI); err == nil {
		keys[doi] = true
		keys[strings.ToLower(citationKey(doi))] = true
	}
	if doi, err := literature.NormalizeDOI(work.DOI); err == nil {
		keys[doi] = true
		keys[strings.ToLower(citationKey(doi))] = true
	}
	for _, rawArxiv := range []string{dc.ArXivID, work.ArXivID} {
		if arxivID, err := literature.NormalizeArXivID(rawArxiv); err == nil {
			keys["arxiv:"+arxivID] = true
			keys[arxivID] = true
			synDOI := "10.48550/arxiv." + strings.Split(arxivID, "v")[0]
			keys[synDOI] = true
			keys[strings.ToLower(citationKey(synDOI))] = true
		}
	}
	addKey(dc.Key)
	return keys
}

func formatOccurrenceLocations(occs []citationOccurrence) string {
	if len(occs) == 0 {
		return ""
	}
	parts := make([]string, 0, len(occs))
	seen := map[string]bool{}
	for _, occ := range occs {
		tag := fmt.Sprintf("键 %s 第 %d 行", occ.Key, occ.Line)
		if !seen[tag] {
			seen[tag] = true
			parts = append(parts, tag)
		}
	}
	return "（正文位置：" + strings.Join(parts, "、") + "）"
}

// evaluateAttemptCitations verifies discovered citations once per unique candidate
// using identifier-only metadata lookups and screens every actual citing sentence
// in deliverable against verified abstracts.
func (b *ExecutorBridge) evaluateAttemptCitations(
	ctx context.Context,
	deliverable string,
	discovered []executor.DiscoveredCitation,
	existing []Citation,
) ([]literature.Work, []citationCheckResult, []string) {
	occs := citationOccurrences(deliverable)
	var (
		verifiedWorks []literature.Work
		checks        []citationCheckResult
		issues        []string
		seenCand      = map[string]bool{}
		coveredKeys   = map[string]bool{}
	)

	if b.Quorum != nil && len(discovered) > 0 {
		for idx, dc := range discovered {
			ident := candidateIdentity(dc)
			if ident == "" {
				ident = fmt.Sprintf("invalid:%d", idx)
			}
			if seenCand[ident] {
				continue
			}
			seenCand[ident] = true

			qr, qErr := b.Quorum.VerifyMetadata(ctx, literature.Candidate{
				DOI:     dc.DOI,
				ArXivID: dc.ArXivID,
				Title:   dc.Title,
				Authors: dc.Authors,
				Year:    dc.Year,
			})
			matchKeys := candidateMatchKeys(dc, qr.Work)
			var matchedOccs []citationOccurrence
			for _, occ := range occs {
				if matchKeys[occ.Key] {
					matchedOccs = append(matchedOccs, occ)
					coveredKeys[occ.Key] = true
				}
			}

			if qErr != nil || !qr.Verified {
				reason := qr.Reason
				if reason == "" && qErr != nil {
					reason = qErr.Error()
				}
				label := strings.TrimSpace(dc.DOI)
				if label == "" {
					label = strings.TrimSpace(dc.ArXivID)
				}
				if label == "" {
					label = strings.TrimSpace(dc.Key)
				}
				issues = append(issues, fmt.Sprintf("新发现文献验真未通过 [%s]%s：%s。请重新检索至少两源一致的真实文献，或删除未核实引用并改标「待补」/ TODO。", label, formatOccurrenceLocations(matchedOccs), reason))
				continue
			}

			work := qr.Work
			work.AuthorConfirmed = false
			canonKey := citationKey(work.DOI)

			if len(matchedOccs) == 0 {
				work.VerificationScope = literature.AlignmentNeedsManualReview
				checks = append(checks, citationCheckResult{
					Key:             canonKey,
					DOI:             work.DOI,
					ArXivID:         work.ArXivID,
					AlignmentStatus: literature.AlignmentNeedsManualReview,
					Reason:          "正文未检出对应引用位置，待人工复核",
				})
				verifiedWorks = append(verifiedWorks, work)
				continue
			}

			hasMismatch := false
			needsManual := false
			for _, occ := range matchedOccs {
				status, reason := literature.EvaluateSentenceClaimAlignment(work.Title, work.Abstract, occ.Sentence)
				checks = append(checks, citationCheckResult{
					Key:             occ.Key,
					DOI:             work.DOI,
					ArXivID:         work.ArXivID,
					Line:            occ.Line,
					Sentence:        occ.Sentence,
					AlignmentStatus: status,
					Reason:          reason,
				})
				if status == literature.AlignmentMismatch {
					hasMismatch = true
					issues = append(issues, fmt.Sprintf("第 %d 行引文 [%s] 与文献（%s）真实摘要错配：%s。请按原句核对摘要语义，更换匹配文献或改标「待补」/ TODO。", occ.Line, occ.Key, work.DOI, reason))
				} else if status == literature.AlignmentNeedsManualReview {
					needsManual = true
				}
			}
			if hasMismatch {
				continue
			}
			if needsManual {
				work.VerificationScope = literature.AlignmentNeedsManualReview
			} else {
				work.VerificationScope = literature.AlignmentNoObviousMismatch
			}
			verifiedWorks = append(verifiedWorks, work)
		}
	}

	// Also screen prose sentences citing existing project citations when an abstract is available.
	if len(existing) > 0 && len(occs) > 0 {
		byKey := make(map[string]Citation, len(existing)*2)
		for _, c := range existing {
			byKey[strings.ToLower(citationKey(c.DOI))] = c
			byKey[strings.ToLower(c.DOI)] = c
		}
		for _, occ := range occs {
			if coveredKeys[occ.Key] {
				continue
			}
			c, ok := byKey[occ.Key]
			if !ok {
				continue
			}
			status, reason := literature.EvaluateSentenceClaimAlignment(c.Title, c.Abstract, occ.Sentence)
			checks = append(checks, citationCheckResult{
				Key:             occ.Key,
				DOI:             c.DOI,
				ArXivID:         c.ArXivID,
				Line:            occ.Line,
				Sentence:        occ.Sentence,
				AlignmentStatus: status,
				Reason:          reason,
			})
			if status == literature.AlignmentMismatch {
				issues = append(issues, fmt.Sprintf("第 %d 行引文 [%s] 与已登记文献（%s）真实摘要错配：%s。请修正正文表述、更换匹配文献或改标「待补」/ TODO。", occ.Line, occ.Key, c.DOI, reason))
			}
		}
	}

	return verifiedWorks, checks, issues
}

func shouldAuditWorkflowManuscript(workflowKey, stepKey string, skills []string) bool {
	if !slices.Contains(skills, "manuscript-audit") {
		return false
	}
	if isPatentWorkflow(workflowKey) || isSoftwareRegistrationWorkflow(workflowKey) {
		return false
	}
	switch stepKey {
	case "manuscript", "draft", "compile":
		return true
	default:
		return false
	}
}

func expandAllowedCitationSources(frozen []reviewSource, existing []Citation, candidateWorks []literature.Work) []reviewSource {
	seen := make(map[string]bool, len(frozen)+len(existing)*2+len(candidateWorks)*2)
	expanded := make([]reviewSource, 0, len(frozen)+len(existing)+len(candidateWorks))
	addKey := func(k, doi, title string) {
		k = strings.TrimSpace(k)
		if k == "" || seen[k] {
			return
		}
		seen[k] = true
		expanded = append(expanded, reviewSource{Key: k, DOI: doi, Title: title})
	}
	for _, src := range frozen {
		addKey(src.Key, src.DOI, src.Title)
		if doi, err := literature.NormalizeDOI(src.DOI); err == nil {
			addKey(doi, doi, src.Title)
		}
	}
	for _, c := range existing {
		addKey(citationKey(c.DOI), c.DOI, c.Title)
		if doi, err := literature.NormalizeDOI(c.DOI); err == nil {
			addKey(doi, doi, c.Title)
		}
		if arxivID, err := literature.NormalizeArXivID(c.ArXivID); err == nil {
			addKey("arxiv:"+arxivID, c.DOI, c.Title)
			addKey(arxivID, c.DOI, c.Title)
		}
	}
	for _, w := range candidateWorks {
		addKey(citationKey(w.DOI), w.DOI, w.Title)
		if doi, err := literature.NormalizeDOI(w.DOI); err == nil {
			addKey(doi, doi, w.Title)
		}
		if arxivID, err := literature.NormalizeArXivID(w.ArXivID); err == nil {
			addKey("arxiv:"+arxivID, w.DOI, w.Title)
			addKey(arxivID, w.DOI, w.Title)
		}
	}
	return expanded
}

func (b *ExecutorBridge) resolveAuditPython() (string, bool) {
	if b != nil && b.AuditPython != nil {
		p, ok := b.AuditPython()
		return strings.TrimSpace(p), ok && strings.TrimSpace(p) != ""
	}
	for _, name := range []string{"python3", "python"} {
		if resolved, err := exec.LookPath(name); err == nil && strings.TrimSpace(resolved) != "" {
			return resolved, true
		}
	}
	return "", false
}

func (b *ExecutorBridge) resolveHostManuscriptScript(staged *executor.StagedSandbox) (string, bool) {
	var candidates []string
	if staged != nil {
		if p := strings.TrimSpace(staged.HostScripts["check_manuscript.py"]); p != "" {
			candidates = append(candidates, p)
		}
	}
	if b != nil && strings.TrimSpace(b.RepoAgentsDir) != "" {
		candidates = append(candidates, filepath.Join(b.RepoAgentsDir, "skills", "manuscript-audit", "scripts", "check_manuscript.py"))
	}
	if b != nil && b.Coordinator != nil && strings.TrimSpace(b.Coordinator.RepoAgentsDir) != "" {
		candidates = append(candidates, filepath.Join(b.Coordinator.RepoAgentsDir, "skills", "manuscript-audit", "scripts", "check_manuscript.py"))
	}
	for _, p := range candidates {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p, true
		}
	}
	return "", false
}

type hostManuscriptAuditReport struct {
	Citations struct {
		Missing []string `json:"missing"`
	} `json:"citations"`
	Diagnostics []struct {
		Line     int    `json:"line"`
		Severity string `json:"severity"`
		Rule     string `json:"rule"`
		Message  string `json:"message"`
	} `json:"diagnostics"`
}

func isBlockingHostAuditDiagnostic(severity, rule string) bool {
	if severity == "error" {
		return true
	}
	switch rule {
	case "citation_missing", "duplicate_caption", "heading_level_jump",
		"claim_ledger_unverified", "blackboard_notation_drift", "blackboard_metric_drift":
		return true
	default:
		return false
	}
}

func (b *ExecutorBridge) runHostManuscriptAudit(
	ctx context.Context,
	projectID string,
	staged *executor.StagedSandbox,
	res *executor.ExecResult,
	allowedSources []reviewSource,
	activeBB ManuscriptBlackboard,
) []string {
	scriptPath, hasScript := b.resolveHostManuscriptScript(staged)
	if !hasScript {
		return []string{"宿主稿件复验未完成：未找到安装目录中的原版 .agents/skills/manuscript-audit/scripts/check_manuscript.py 脚本，禁止跳过复验放行。"}
	}
	pyBin, hasPy := b.resolveAuditPython()
	if !hasPy {
		return []string{"宿主稿件复验未完成：缺少 Python 3 解释器组件，无法运行原版 check_manuscript.py，禁止仅凭模型输出放行。"}
	}

	tmpDir, err := os.MkdirTemp("", "provena-host-audit-*")
	if err != nil {
		return []string{fmt.Sprintf("宿主稿件复验未完成：无法创建临时校验目录（%v）。", err)}
	}
	defer os.RemoveAll(tmpDir)

	manuscriptPath := filepath.Join(tmpDir, "manuscript.md")
	if err := os.WriteFile(manuscriptPath, []byte(res.Deliverable), 0o600); err != nil {
		return []string{fmt.Sprintf("宿主稿件复验未完成：写入待检稿件失败（%v）。", err)}
	}

	refsPath := filepath.Join(tmpDir, "refs.txt")
	refKeys := make([]string, 0, len(allowedSources))
	for _, src := range allowedSources {
		if strings.TrimSpace(src.Key) != "" {
			refKeys = append(refKeys, strings.TrimSpace(src.Key))
		}
	}
	if err := os.WriteFile(refsPath, []byte(strings.Join(refKeys, "\n")+"\n"), 0o600); err != nil {
		return []string{fmt.Sprintf("宿主稿件复验未完成：写入文献白名单失败（%v）。", err)}
	}

	args := []string{"-I", "-B", "-X", "utf8", scriptPath, manuscriptPath, "--stage", "draft", "--refs", refsPath, "--json"}

	var ledgerContent string
	for _, wf := range res.UpdatedWorkspace {
		if wf.Path == claimLedgerPath && strings.TrimSpace(wf.Content) != "" {
			ledgerContent = wf.Content
			break
		}
	}
	if ledgerContent == "" && b.Store != nil && projectID != "" {
		if f, fErr := b.Store.workspaceFile(ctx, projectID, claimLedgerPath); fErr == nil {
			if doc, rErr := b.Store.readWorkspaceDocument(f); rErr == nil {
				ledgerContent = doc.Content
			}
		}
	}
	if strings.TrimSpace(ledgerContent) != "" {
		ledgerPath := filepath.Join(tmpDir, "claim-ledger.md")
		if err := os.WriteFile(ledgerPath, []byte(ledgerContent), 0o600); err == nil {
			args = append(args, "--ledger", ledgerPath)
		}
	}

	if len(activeBB.NotationTable) > 0 || len(activeBB.LockedTerms) > 0 || len(activeBB.CanonicalMetrics) > 0 {
		if rawBB, mErr := json.Marshal(activeBB); mErr == nil {
			bbPath := filepath.Join(tmpDir, "blackboard.json")
			if err := os.WriteFile(bbPath, rawBB, 0o600); err == nil {
				args = append(args, "--blackboard", bbPath)
			}
		}
	}

	cmd := exec.CommandContext(ctx, pyBin, args...)
	out, runErr := cmd.CombinedOutput()
	var report hostManuscriptAuditReport
	if uErr := json.Unmarshal(out, &report); uErr != nil {
		detail := strings.TrimSpace(string(out))
		if detail == "" && runErr != nil {
			detail = runErr.Error()
		}
		return []string{fmt.Sprintf("宿主稿件复验未完成：check_manuscript.py 未返回有效 JSON 报告（%s），禁止跳过复验放行。", excerptRunes(detail, 120))}
	}

	var issues []string
	for _, d := range report.Diagnostics {
		if isBlockingHostAuditDiagnostic(d.Severity, d.Rule) {
			issues = append(issues, fmt.Sprintf("宿主脚本复验（%s 第 %d 行）：%s", d.Rule, d.Line, d.Message))
		}
	}
	return issues
}

func (s *Store) commitWorkflowCandidate(ctx context.Context, tx *sql.Tx, projectID string, candidate workflowCandidate) error {
	if candidate.blackboard != nil {
		latest, err := currentWorkspaceFile(ctx, tx, projectID, manuscriptBlackboardPath)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if latest.SHA256 != candidate.baseBlackboardSHA {
			return errBlackboardConflict
		}
		bb := *candidate.blackboard
		if bb.NotationTable == nil {
			bb.NotationTable = []NotationEntry{}
		}
		if bb.LockedTerms == nil {
			bb.LockedTerms = []LockedTermEntry{}
		}
		if bb.CanonicalMetrics == nil {
			bb.CanonicalMetrics = []CanonicalMetricEntry{}
		}
		raw, err := json.MarshalIndent(bb, "", "  ")
		if err != nil {
			return err
		}
		content := string(raw) + "\n"
		file := workspaceTextFile(manuscriptBlackboardPath, content)
		if latest.SHA256 != file.SHA256 {
			saved, err := s.insertWorkspaceVersion(ctx, tx, projectID, file, &content)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE projects SET blackboard_sha256 = ? WHERE project_id = ?`, saved.SHA256, projectID); err != nil {
				return err
			}
		}
	}
	for _, w := range candidate.works {
		if _, _, err := s.saveCitationTx(ctx, tx, projectID, w); err != nil {
			return err
		}
	}
	return nil
}
