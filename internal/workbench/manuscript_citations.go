package workbench

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"research-agent/internal/executor"
	"research-agent/internal/literature"
)

// citationAttempt belongs to one gate invocation, including its warm repair.
type citationAttempt struct {
	Markdown string
	Works    []literature.Work
	Sources  []reviewSource
}

func verifyManuscriptCitations(ctx context.Context, verifier *literature.QuorumVerifier, markdown string, existing []Citation, candidates []executor.DiscoveredCitation) (citationAttempt, []string) {
	attempt := citationAttempt{Markdown: markdown}
	allowed := make(map[string]literature.Work)
	register := func(work literature.Work) {
		key := citationKey(work.DOI)
		if _, ok := allowed[key]; !ok {
			attempt.Sources = append(attempt.Sources, reviewSource{Key: key, DOI: work.DOI, Title: work.Title})
		}
		allowed[key] = work
		allowed[strings.ToLower(work.DOI)] = work
	}
	verified := make(map[string]bool)
	for _, c := range existing {
		register(c.Work)
		verified[c.DOI] = true
	}

	var issues []string
	aliases := make(map[string]literature.Work)
	for _, c := range candidates {
		if verifier == nil {
			issues = append(issues, "缺少文献验真服务，无法核验本次新增文献。")
			break
		}
		// claimContext comes from the model. Verify metadata here and audit each
		// actual citing sentence below, once aliases and DOIs have been resolved.
		result, err := verifier.VerifyCandidate(ctx, literature.Candidate{
			DOI: c.DOI, ArXivID: c.ArXivID, Title: c.Title, Authors: c.Authors, Year: c.Year,
		})
		if err != nil || !result.Verified {
			issues = append(issues, fmt.Sprintf("新发现文献 %s %s 验真未通过：%s", c.DOI, c.ArXivID, result.Reason))
			continue
		}
		register(result.Work)
		for _, rawKey := range []string{c.Key, c.CiteKey} {
			alias := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(rawKey), "@"))
			if alias == "" {
				continue
			}
			if previous, used := aliases[alias]; used && previous.DOI != result.Work.DOI {
				issues = append(issues, fmt.Sprintf("引用键 %s 对应多个 DOI，请为每项文献使用唯一引用键。", alias))
				continue
			}
			aliases[alias] = result.Work
		}
		if !verified[result.Work.DOI] {
			verified[result.Work.DOI] = true
			attempt.Works = append(attempt.Works, result.Work)
		}
	}
	for alias, work := range aliases {
		if previous, used := allowed[alias]; used && previous.DOI != work.DOI {
			issues = append(issues, fmt.Sprintf("引用键 %s 与其他文献的正式标识冲突。", alias))
			continue
		}
		allowed[alias] = work
	}
	normalized, bodyIssues := verifyCitationSentences(markdown, allowed)
	attempt.Markdown = normalized
	return attempt, append(issues, bodyIssues...)
}

var (
	// Keep the repository's three manuscript citation syntaxes. A resolver URL
	// or plain DOI is also a reference, even outside a citation marker.
	manuscriptDOI       = regexp.MustCompile(`(?i)(?:(?:https?://(?:dx\.)?doi\.org/)|doi:[ \t]*)?10\.[0-9]{4,}(?:\.[0-9]+)*/[A-Za-z0-9._;(:)/%+-]+`)
	manuscriptReference = regexp.MustCompile(citeBracketAtPattern.String() + "|" + citeColonPattern.String() + "|" + citeLatexPattern.String() + "|" + manuscriptDOI.String())
	markerKey           = regexp.MustCompile(`[A-Za-z0-9._:/-]+`)
	claimBoundary       = regexp.MustCompile(`(?m)[。！？]+|[.!?]+(?:[ \t\r\n]|$)|\n[ \t\r]*\n|^#{1,6}[ \t]+[^\n]*$`)
)

type manuscriptRef struct {
	start, end int
	key        string
	marked     bool
}

// Record byte ranges for exact replacements, including keys in grouped markers.
// Ignore punctuation surrounding a DOI while retaining balanced parentheses in its suffix.
func manuscriptReferences(prose string) ([]manuscriptRef, string) {
	var refs []manuscriptRef
	claims := []byte(prose)
	for _, loc := range manuscriptReference.FindAllStringSubmatchIndex(prose, -1) {
		start, end := loc[0], loc[1]
		marked := false
		for i := 2; i < len(loc); i += 2 {
			if loc[i] < 0 {
				continue
			}
			for _, pos := range markerKey.FindAllStringIndex(prose[loc[i]:loc[i+1]], -1) {
				a, b := loc[i]+pos[0], loc[i]+pos[1]
				refs = append(refs, manuscriptRef{a, b, strings.ToLower(prose[a:b]), true})
			}
			marked = true
			break
		}
		if !marked {
			raw := strings.TrimRight(prose[start:end], ".,;:")
			for strings.HasSuffix(raw, ")") && strings.Count(raw, ")") > strings.Count(raw, "(") {
				raw = strings.TrimSuffix(raw, ")")
			}
			doi, err := literature.NormalizeDOI(raw)
			if err != nil {
				continue
			}
			end = start + len(raw)
			refs = append(refs, manuscriptRef{start, end, doi, false})
		}
		for i := start; i < end; i++ {
			if claims[i] != '\n' {
				claims[i] = ' '
			}
		}
	}
	return refs, string(claims)
}

func verifyCitationSentences(markdown string, allowed map[string]literature.Work) (string, []string) {
	refs, claims := manuscriptReferences(stripMarkdownCode(markdown))
	if len(refs) == 0 {
		return markdown, nil
	}
	boundaries := claimBoundary.FindAllStringIndex(claims, -1)
	var issues []string
	var normalized strings.Builder
	start, boundary, copied, lineStart, line := 0, 0, 0, 0, 1
	for _, ref := range refs {
		for boundary < len(boundaries) && boundaries[boundary][1] <= ref.start {
			start = boundaries[boundary][1]
			boundary++
		}
		end := len(claims)
		if boundary < len(boundaries) {
			end = max(start, boundaries[boundary][0])
		}
		line += strings.Count(markdown[lineStart:ref.start], "\n")
		lineStart = ref.start
		work, found := allowed[ref.key]
		if !found {
			issues = append(issues, fmt.Sprintf("out/deliverable.md 第 %d 行的引用 %s 未通过文献核验。", line, ref.key))
			continue
		}
		claim := strings.TrimSpace(claims[start:end])
		// A citation immediately after a sentence-ending period refers back
		// to that sentence. Never borrow text from a different paragraph.
		if boundary > 0 && strings.TrimSpace(claims[start:ref.start]) == "" {
			prev := boundaries[boundary-1]
			separator := claims[prev[0]:prev[1]]
			if strings.ContainsAny(separator, ".!?。！？") && !strings.Contains(claims[prev[0]:ref.start], "\n") {
				previousStart := 0
				if boundary > 1 {
					previousStart = boundaries[boundary-2][1]
				}
				claim = strings.TrimSpace(claims[previousStart:prev[0]])
			}
		}
		if aligned, reason := literature.CheckAbstractClaimAlignment(work.Title, work.Abstract, claim); !aligned {
			issues = append(issues, fmt.Sprintf("out/deliverable.md 第 %d 行，引用 %s（%s），正文「%s」：%s", line, ref.key, work.DOI, excerptRunes(claim, 160), reason))
		}
		if ref.marked {
			normalized.WriteString(markdown[copied:ref.start])
			normalized.WriteString(citationKey(work.DOI))
			copied = ref.end
		}
	}
	normalized.WriteString(markdown[copied:])
	return normalized.String(), issues
}
