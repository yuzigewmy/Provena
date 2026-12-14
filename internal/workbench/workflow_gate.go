package workbench

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"research-agent/internal/executor"
	"research-agent/internal/literature"
)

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
