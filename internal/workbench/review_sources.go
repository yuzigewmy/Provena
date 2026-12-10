package workbench

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

const defaultReviewTarget = 20

type reviewSource struct {
	Key       string `json:"key"`
	DOI       string `json:"doi"`
	Title     string `json:"title,omitempty"`
	Journal   string `json:"journal,omitempty"`
	Year      int    `json:"year,omitempty"`
	Language  string `json:"language,omitempty"`
	Excerpt   string `json:"abstractExcerpt,omitempty"`
	CheckedAt string `json:"metadataCheckedAt"`
}

func reviewTarget(key, action string, requested int) (int, error) {
	if key != reviewWorkflow || action != workflowStart {
		return 0, nil
	}
	if requested == 0 {
		return defaultReviewTarget, nil
	}
	if requested < 10 || requested > 80 {
		return 0, errReviewTarget
	}
	return requested, nil
}

func freezeLiteratureSources(ctx context.Context, tx *sql.Tx, projectID string, limit int) ([]reviewSource, error) {
	rows, err := tx.QueryContext(ctx, `SELECT `+citationColumns+` FROM literature_citations
		WHERE project_id = ? ORDER BY ordinal DESC LIMIT ?`, projectID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sources := make([]reviewSource, 0, limit)
	for rows.Next() {
		citation, err := scanCitation(rows)
		if err != nil {
			return nil, err
		}
		sources = append(sources, reviewSource{
			Key: citationKey(citation.DOI), DOI: citation.DOI, Title: excerptRunes(citation.Title, 240),
			Journal: excerptRunes(citation.Journal, 120), Year: citation.Year, Language: citation.Language,
			Excerpt: excerptRunes(citation.Abstract, 360), CheckedAt: citation.VerifiedAt,
		})
	}
	return sources, rows.Err()
}

func excerptRunes(value string, limit int) string {
	for offset := range value {
		if limit == 0 {
			return value[:offset] + "…"
		}
		limit--
	}
	return value
}

var tableText = strings.NewReplacer("\\", "\\\\", "|", "\\|", "\n", " ", "\r", " ")

func reviewSourcesMarkdown(sources []reviewSource) string {
	var out strings.Builder
	fmt.Fprintf(&out, "# 本轮文献来源\n\n共纳入 %d 条已核对登记元数据的来源。摘要仅保留节选。\n\n", len(sources))
	out.WriteString("| 文献键 | 题名 | DOI |\n| --- | --- | --- |\n")
	for _, source := range sources {
		fmt.Fprintf(&out, "| %s | %s | %s |\n", source.Key, tableText.Replace(source.Title), tableText.Replace(source.DOI))
	}
	return out.String()
}

var reviewCitation = regexp.MustCompile(`\[(@[^\]\r\n]+)\]`)

func extractReviewCitationKeys(text string) (keys []string, invalid bool) {
	for _, match := range reviewCitation.FindAllStringSubmatch(text, -1) {
		for _, part := range strings.Split(match[1], ";") {
			part = strings.TrimSpace(part)
			if !strings.HasPrefix(part, "@") {
				invalid = true
				continue
			}
			key := strings.TrimPrefix(part, "@")
			if key == "" || strings.ContainsAny(key, " \t\r\n") {
				invalid = true
				continue
			}
			keys = append(keys, key)
		}
	}
	return keys, invalid
}

// stripMarkdownCode removes fenced code blocks and inline code spans so that
// formatting hints such as `[@ref-…]` in outlines do not trigger false positives,
// while leaving unmatched backticks intact so prose citations cannot bypass checks.
func stripMarkdownCode(markdown string) string {
	var out strings.Builder
	out.Grow(len(markdown))
	lines := strings.SplitAfter(markdown, "\n")
	var fenceChar byte
	var fenceLen int
	var prose strings.Builder
	flushProse := func() {
		if prose.Len() == 0 {
			return
		}
		out.WriteString(stripInlineCodeSpans(prose.String()))
		prose.Reset()
	}
	for _, line := range lines {
		trimmed := strings.TrimLeft(line, " \t")
		leadingSpaces := len(line) - len(trimmed)
		if fenceLen == 0 {
			if leadingSpaces <= 3 && (strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~")) {
				ch := trimmed[0]
				n := countLeadingByte(trimmed, ch)
				if ch != '`' || !strings.ContainsRune(trimmed[n:], '`') {
					flushProse()
					fenceChar = ch
					fenceLen = n
					maskCode(&out, line)
					continue
				}
			}
			prose.WriteString(line)
			continue
		}
		if leadingSpaces <= 3 && len(trimmed) >= fenceLen && trimmed[0] == fenceChar {
			n := countLeadingByte(trimmed, fenceChar)
			if n >= fenceLen && strings.TrimSpace(trimmed[n:]) == "" {
				fenceChar = 0
				fenceLen = 0
			}
		}
		maskCode(&out, line)
	}
	flushProse()
	return out.String()
}

func countLeadingByte(s string, target byte) int {
	n := 0
	for n < len(s) && s[n] == target {
		n++
	}
	return n
}

// Preserve offsets so citation repairs can point into the original Markdown.
func maskCode(out *strings.Builder, code string) {
	for i := 0; i < len(code); i++ {
		if code[i] == '\n' {
			out.WriteByte('\n')
		} else {
			out.WriteByte(' ')
		}
	}
}

func stripInlineCodeSpans(s string) string {
	if !strings.ContainsRune(s, '`') {
		return s
	}
	var out strings.Builder
	out.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] != '`' {
			out.WriteByte(s[i])
			i++
			continue
		}
		tickLen := countLeadingByte(s[i:], '`')
		j := i + tickLen
		closed := -1
		for j < len(s) {
			if s[j] == '\n' {
				next := j + 1
				for next < len(s) && (s[next] == ' ' || s[next] == '\t' || s[next] == '\r') {
					next++
				}
				if next < len(s) && s[next] == '\n' {
					break
				}
			}
			if s[j] != '`' {
				j++
				continue
			}
			closeLen := countLeadingByte(s[j:], '`')
			if closeLen == tickLen {
				closed = j + closeLen
				break
			}
			j += closeLen
		}
		if closed >= 0 {
			maskCode(&out, s[i:closed])
			i = closed
		} else {
			out.WriteString(s[i : i+tickLen])
			i += tickLen
		}
	}
	return out.String()
}

func checkWorkflowCitations(markdown string, sources []reviewSource, requireCitation bool) error {
	allowed := make(map[string]bool, len(sources))
	for _, source := range sources {
		allowed[source.Key] = true
		if source.DOI != "" {
			allowed[strings.ToLower(source.DOI)] = true
		}
	}
	cleaned := stripMarkdownCode(markdown)
	keys, invalid := extractReviewCitationKeys(cleaned)
	if invalid {
		return errors.New("阶段内容引用了本轮来源清单之外的文献键。")
	}
	if requireCitation && len(keys) == 0 {
		refs, _ := manuscriptReferences(cleaned)
		if len(refs) == 0 {
			return errors.New("综述结果缺少文献引用。")
		}
		for _, ref := range refs {
			keys = append(keys, ref.key)
		}
	}
	for _, key := range keys {
		if !allowed[key] {
			return errors.New("阶段内容引用了本轮来源清单之外的文献键。")
		}
	}
	return nil
}
