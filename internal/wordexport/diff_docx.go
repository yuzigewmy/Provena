package wordexport

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"strings"
	"time"
	"unicode"
)

// DiffComment attaches a compiled review finding / RevisionTicket bubble (<w:comment>)
// to a specific 1-based line in the revised manuscript.
type DiffComment struct {
	Line       int    `json:"line"`
	Category   string `json:"category,omitempty"`
	Author     string `json:"author,omitempty"`
	Text       string `json:"text"`
}

// DiffDocxOptions configures native OOXML Track Changes (.docx) export.
type DiffDocxOptions struct {
	Title     string
	Author    string
	Timestamp time.Time
	OldLabel  string
	NewLabel  string
	Comments  []DiffComment
}

type diffOpKind int

const (
	diffEqual diffOpKind = iota
	diffDelete
	diffInsert
)

type diffChunk struct {
	kind diffOpKind
	text string
}

// ExportTrackChangesDOCX generates a valid cross-platform OOXML .docx archive
// in pure Go (no Microsoft Word COM or Python required) containing native
// Word Track Changes (<w:ins>, <w:del>) and review comment bubbles (<w:comment>).
func ExportTrackChangesDOCX(oldMarkdown, newMarkdown string, opts DiffDocxOptions) ([]byte, error) {
	author := strings.TrimSpace(opts.Author)
	if author == "" {
		author = "Provena Agent"
	}
	ts := opts.Timestamp
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	isoTime := ts.UTC().Format("2006-01-02T15:04:05Z")

	oldLines := splitNormalizedLines(oldMarkdown)
	newLines := splitNormalizedLines(newMarkdown)
	lineOps := diffStringSlices(oldLines, newLines)

	// Index comments by 1-based new line number.
	commentsByLine := map[int][]int{}
	type builtComment struct {
		id     int
		author string
		text   string
	}
	var allComments []builtComment
	for _, c := range opts.Comments {
		txt := strings.TrimSpace(c.Text)
		if txt == "" {
			continue
		}
		cid := len(allComments)
		ca := strings.TrimSpace(c.Author)
		if ca == "" {
			ca = author
		}
		label := txt
		if c.Category != "" {
			label = fmt.Sprintf("[%s] %s", c.Category, txt)
		}
		allComments = append(allComments, builtComment{id: cid, author: ca, text: label})
		lineKey := c.Line
		if lineKey < 1 {
			lineKey = 1
		}
		commentsByLine[lineKey] = append(commentsByLine[lineKey], cid)
	}

	var docBody strings.Builder
	revID := 1
	nextRevID := func() int {
		id := revID
		revID++
		return id
	}

	if title := strings.TrimSpace(opts.Title); title != "" {
		writeParagraphXML(&docBody, "Heading1", func(b *strings.Builder) {
			writeRunXML(b, title)
		})
	}
	if opts.OldLabel != "" || opts.NewLabel != "" {
		banner := fmt.Sprintf("版本对比修订留痕（%s → %s）", opts.OldLabel, opts.NewLabel)
		writeParagraphXML(&docBody, "Subtitle", func(b *strings.Builder) {
			writeRunXML(b, banner)
		})
	}

	// Walk line diff ops; pair adjacent delete+insert blocks for fine-grained inline word/rune diff.
	newLineNum := 0
	emittedComments := map[int]bool{}
	for i := 0; i < len(lineOps); {
		op := lineOps[i]
		if op.kind == diffEqual {
			newLineNum++
			lineText := op.text
			style := markdownParagraphStyle(lineText)
			cids := commentsByLine[newLineNum]
			writeParagraphXML(&docBody, style, func(b *strings.Builder) {
				writeCommentStarts(b, cids)
				writeRunXML(b, stripHeadingPrefix(lineText))
				writeCommentEnds(b, cids, emittedComments)
			})
			i++
			continue
		}

		// Collect contiguous delete/insert hunk.
		var dels, ins []string
		for i < len(lineOps) && lineOps[i].kind != diffEqual {
			if lineOps[i].kind == diffDelete {
				dels = append(dels, lineOps[i].text)
			} else {
				ins = append(ins, lineOps[i].text)
			}
			i++
		}
		pairCount := min(len(dels), len(ins))
		for p := 0; p < pairCount; p++ {
			newLineNum++
			oldStr := stripHeadingPrefix(dels[p])
			newStr := stripHeadingPrefix(ins[p])
			style := markdownParagraphStyle(ins[p])
			wordOps := diffTokens(tokenizeForDiff(oldStr), tokenizeForDiff(newStr))
			cids := commentsByLine[newLineNum]
			writeParagraphXML(&docBody, style, func(b *strings.Builder) {
				writeCommentStarts(b, cids)
				for _, wop := range wordOps {
					switch wop.kind {
					case diffEqual:
						writeRunXML(b, wop.text)
					case diffDelete:
						writeDelXML(b, nextRevID(), author, isoTime, wop.text)
					case diffInsert:
						writeInsXML(b, nextRevID(), author, isoTime, wop.text)
					}
				}
				writeCommentEnds(b, cids, emittedComments)
			})
		}
		for p := pairCount; p < len(dels); p++ {
			style := markdownParagraphStyle(dels[p])
			text := stripHeadingPrefix(dels[p])
			writeParagraphXML(&docBody, style, func(b *strings.Builder) {
				writeDelXML(b, nextRevID(), author, isoTime, text)
			})
		}
		for p := pairCount; p < len(ins); p++ {
			newLineNum++
			style := markdownParagraphStyle(ins[p])
			text := stripHeadingPrefix(ins[p])
			cids := commentsByLine[newLineNum]
			writeParagraphXML(&docBody, style, func(b *strings.Builder) {
				writeCommentStarts(b, cids)
				writeInsXML(b, nextRevID(), author, isoTime, text)
				writeCommentEnds(b, cids, emittedComments)
			})
		}
	}

	// Attach any out-of-range comments to a trailing note paragraph so no review ticket is dropped.
	var orphanIDs []int
	for _, c := range allComments {
		if !emittedComments[c.id] {
			orphanIDs = append(orphanIDs, c.id)
		}
	}
	if len(orphanIDs) > 0 {
		writeParagraphXML(&docBody, "Normal", func(b *strings.Builder) {
			writeCommentStarts(b, orphanIDs)
			writeRunXML(b, "【附：审稿修订工单批注】")
			writeCommentEnds(b, orphanIDs, emittedComments)
		})
	}

	hasComments := len(allComments) > 0
	documentXML := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n" +
		`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">` +
		`<w:body>` + docBody.String() +
		`<w:sectPr><w:pgSz w:w="11906" w:h="16838"/><w:pgMar w:top="1440" w:right="1440" w:bottom="1440" w:left="1440"/></w:sectPr>` +
		`</w:body></w:document>`

	var commentsXML string
	if hasComments {
		var cb strings.Builder
		cb.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n")
		cb.WriteString(`<w:comments xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">`)
		for _, c := range allComments {
			fmt.Fprintf(&cb, `<w:comment w:id="%d" w:author="%s" w:date="%s"><w:p><w:r><w:t xml:space="preserve">%s</w:t></w:r></w:p></w:comment>`,
				c.id, escapeXMLAttr(c.author), isoTime, escapeXMLText(c.text))
		}
		cb.WriteString(`</w:comments>`)
		commentsXML = cb.String()
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	addEntry := func(name, content string) error {
		w, err := zw.Create(name)
		if err != nil {
			return err
		}
		_, err = w.Write([]byte(content))
		return err
	}

	contentTypes := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
		`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
		`<Default Extension="xml" ContentType="application/xml"/>` +
		`<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>` +
		`<Override PartName="/word/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/>`
	if hasComments {
		contentTypes += `<Override PartName="/word/comments.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.comments+xml"/>`
	}
	contentTypes += `</Types>`

	rootRels := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>` +
		`</Relationships>`

	docRels := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>`
	if hasComments {
		docRels += `<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/comments" Target="comments.xml"/>`
	}
	docRels += `</Relationships>`

	stylesXML := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<w:styles xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">` +
		`<w:style w:type="paragraph" w:default="1" w:styleId="Normal"><w:name w:val="Normal"/><w:rPr><w:rFonts w:ascii="Times New Roman" w:hAnsi="Times New Roman" w:eastAsia="宋体"/><w:sz w:val="21"/></w:rPr></w:style>` +
		`<w:style w:type="paragraph" w:styleId="Heading1"><w:name w:val="heading 1"/><w:pPr><w:spacing w:before="240" w:after="120"/></w:pPr><w:rPr><w:b/><w:sz w:val="32"/></w:rPr></w:style>` +
		`<w:style w:type="paragraph" w:styleId="Heading2"><w:name w:val="heading 2"/><w:pPr><w:spacing w:before="200" w:after="80"/></w:pPr><w:rPr><w:b/><w:sz w:val="28"/></w:rPr></w:style>` +
		`<w:style w:type="paragraph" w:styleId="Heading3"><w:name w:val="heading 3"/><w:pPr><w:spacing w:before="160" w:after="60"/></w:pPr><w:rPr><w:b/><w:sz w:val="24"/></w:rPr></w:style>` +
		`<w:style w:type="paragraph" w:styleId="Subtitle"><w:name w:val="Subtitle"/><w:rPr><w:color w:val="556677"/><w:sz w:val="19"/></w:rPr></w:style>` +
		`</w:styles>`

	for _, f := range []struct{ name, body string }{
		{"[Content_Types].xml", contentTypes},
		{"_rels/.rels", rootRels},
		{"word/_rels/document.xml.rels", docRels},
		{"word/styles.xml", stylesXML},
		{"word/document.xml", documentXML},
	} {
		if err := addEntry(f.name, f.body); err != nil {
			return nil, err
		}
	}
	if hasComments {
		if err := addEntry("word/comments.xml", commentsXML); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func splitNormalizedLines(text string) []string {
	norm := strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	return strings.Split(norm, "\n")
}

func markdownParagraphStyle(line string) string {
	trimmed := strings.TrimSpace(line)
	switch {
	case strings.HasPrefix(trimmed, "### "):
		return "Heading3"
	case strings.HasPrefix(trimmed, "## "):
		return "Heading2"
	case strings.HasPrefix(trimmed, "# "):
		return "Heading1"
	default:
		return "Normal"
	}
}

func stripHeadingPrefix(line string) string {
	trimmed := strings.TrimSpace(line)
	for _, prefix := range []string{"###### ", "##### ", "#### ", "### ", "## ", "# "} {
		if strings.HasPrefix(trimmed, prefix) {
			return strings.TrimPrefix(trimmed, prefix)
		}
	}
	return line
}

func writeParagraphXML(b *strings.Builder, style string, inner func(*strings.Builder)) {
	b.WriteString(`<w:p>`)
	if style != "" && style != "Normal" {
		fmt.Fprintf(b, `<w:pPr><w:pStyle w:val="%s"/></w:pPr>`, style)
	}
	inner(b)
	b.WriteString(`</w:p>`)
}

func writeRunXML(b *strings.Builder, text string) {
	if text == "" {
		return
	}
	fmt.Fprintf(b, `<w:r><w:t xml:space="preserve">%s</w:t></w:r>`, escapeXMLText(text))
}

func writeInsXML(b *strings.Builder, id int, author, isoTime, text string) {
	if text == "" {
		return
	}
	fmt.Fprintf(b, `<w:ins w:id="%d" w:author="%s" w:date="%s"><w:r><w:t xml:space="preserve">%s</w:t></w:r></w:ins>`,
		id, escapeXMLAttr(author), isoTime, escapeXMLText(text))
}

func writeDelXML(b *strings.Builder, id int, author, isoTime, text string) {
	if text == "" {
		return
	}
	fmt.Fprintf(b, `<w:del w:id="%d" w:author="%s" w:date="%s"><w:r><w:delText xml:space="preserve">%s</w:delText></w:r></w:del>`,
		id, escapeXMLAttr(author), isoTime, escapeXMLText(text))
}

func writeCommentStarts(b *strings.Builder, ids []int) {
	for _, id := range ids {
		fmt.Fprintf(b, `<w:commentRangeStart w:id="%d"/>`, id)
	}
}

func writeCommentEnds(b *strings.Builder, ids []int, emitted map[int]bool) {
	for _, id := range ids {
		fmt.Fprintf(b, `<w:commentRangeEnd w:id="%d"/><w:r><w:commentReference w:id="%d"/></w:r>`, id, id)
		emitted[id] = true
	}
}

func escapeXMLText(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(sanitizeXMLRunes(s)))
	return b.String()
}

func escapeXMLAttr(s string) string {
	return strings.ReplaceAll(escapeXMLText(s), `"`, "&quot;")
}

func sanitizeXMLRunes(s string) string {
	return strings.Map(func(r rune) rune {
		if r == 0x09 || r == 0x0A || r == 0x0D || (r >= 0x20 && r <= 0xD7FF) || (r >= 0xE000 && r <= 0xFFFD) {
			return r
		}
		return -1
	}, s)
}

// tokenizeForDiff splits text into words, whitespace, punctuation, and individual CJK runes
// so Track Changes highlights concise inline insertions and deletions in both Chinese and English.
func tokenizeForDiff(s string) []string {
	var out []string
	var buf strings.Builder
	flush := func() {
		if buf.Len() > 0 {
			out = append(out, buf.String())
			buf.Reset()
		}
	}
	for _, r := range s {
		switch {
		case r >= 0x4e00 && r <= 0x9fff:
			flush()
			out = append(out, string(r))
		case unicode.IsSpace(r):
			flush()
			out = append(out, string(r))
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' || r == '.':
			buf.WriteRune(r)
		default:
			flush()
			out = append(out, string(r))
		}
	}
	flush()
	return out
}

func diffStringSlices(a, b []string) []diffChunk {
	// Cap LCS DP matrix size for huge files by falling back to clean replace on giant blocks.
	if len(a)*len(b) > 2_000_000 {
		out := make([]diffChunk, 0, len(a)+len(b))
		for _, s := range a {
			out = append(out, diffChunk{kind: diffDelete, text: s})
		}
		for _, s := range b {
			out = append(out, diffChunk{kind: diffInsert, text: s})
		}
		return out
	}
	return lcsDiff(a, b)
}

func diffTokens(a, b []string) []diffChunk {
	raw := diffStringSlices(a, b)
	// Merge adjacent chunks of the same kind for cleaner OOXML runs.
	var merged []diffChunk
	for _, ch := range raw {
		if len(merged) > 0 && merged[len(merged)-1].kind == ch.kind {
			merged[len(merged)-1].text += ch.text
		} else {
			merged = append(merged, ch)
		}
	}
	return merged
}

func lcsDiff(a, b []string) []diffChunk {
	n, m := len(a), len(b)
	dp := make([][]int, n+1)
	for i := range dp {
		dp[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}
	var out []diffChunk
	i, j := 0, 0
	for i < n && j < m {
		if a[i] == b[j] {
			out = append(out, diffChunk{kind: diffEqual, text: a[i]})
			i++
			j++
		} else if dp[i+1][j] >= dp[i][j+1] {
			out = append(out, diffChunk{kind: diffDelete, text: a[i]})
			i++
		} else {
			out = append(out, diffChunk{kind: diffInsert, text: b[j]})
			j++
		}
	}
	for ; i < n; i++ {
		out = append(out, diffChunk{kind: diffDelete, text: a[i]})
	}
	for ; j < m; j++ {
		out = append(out, diffChunk{kind: diffInsert, text: b[j]})
	}
	return out
}
