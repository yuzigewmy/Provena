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

// TrackComment represents an anchored reviewer or RevisionTicket comment bubble in Word / WPS.
type TrackComment struct {
	TicketID string `json:"ticketId,omitempty"`
	Category string `json:"category,omitempty"` // prose_only | rerun_experiment | update_contract_ledger
	Line     int    `json:"line,omitempty"`     // 1-based line number in beforeMD or afterMD
	Quote    string `json:"quote,omitempty"`
	Author   string `json:"author,omitempty"`
	Text     string `json:"text"`
}

// TrackChangesOptions configures native OOXML Track Changes (<w:ins>/<w:del>) and comment generation.
type TrackChangesOptions struct {
	Author    string
	Timestamp time.Time
	Comments  []TrackComment
}

// ExportTrackChangesDOCX generates a standards-compliant OpenXML (.docx) document purely in Go
// (zero Microsoft Word COM or Python dependency), encoding inline/paragraph insertions (<w:ins>),
// deletions (<w:del>), and reviewer ticket comment bubbles (<w:comment>) viewable in Word and WPS (§5.6 #4).
func ExportTrackChangesDOCX(beforeMD, afterMD string, opts TrackChangesOptions) ([]byte, error) {
	author := strings.TrimSpace(opts.Author)
	if author == "" {
		author = "Provena Revision"
	}
	ts := opts.Timestamp
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	dateISO := ts.UTC().Format("2006-01-02T15:04:05Z")

	beforeParas := parseMarkdownParagraphs(beforeMD)
	afterParas := parseMarkdownParagraphs(afterMD)
	paraOps := diffParagraphs(beforeParas, afterParas)

	// Match each TrackComment to the best paragraph index in paraOps.
	commentsByOpIdx := assignCommentsToDiffOps(paraOps, opts.Comments)
	hasComments := len(opts.Comments) > 0

	var docBody strings.Builder
	revID := 1
	nextID := func() int {
		id := revID
		revID++
		return id
	}

	for opIdx, op := range paraOps {
		attached := commentsByOpIdx[opIdx]
		styleAttr := ""
		if st := headingStyleForLevel(op.headingLevel); st != "" {
			styleAttr = fmt.Sprintf(`<w:pPr><w:pStyle w:val="%s"/></w:pPr>`, st)
		} else if op.isQuote {
			styleAttr = `<w:pPr><w:ind w:left="480"/></w:pPr>`
		}

		docBody.WriteString("<w:p>")
		docBody.WriteString(styleAttr)

		for _, cm := range attached {
			fmt.Fprintf(&docBody, `<w:commentRangeStart w:id="%d"/>`, cm.xmlID)
		}

		switch op.kind {
		case diffEqual:
			writeNormalRun(&docBody, op.after.text, op.isCode)

		case diffDelete:
			writeDeletedRun(&docBody, nextID(), author, dateISO, op.before.text)

		case diffInsert:
			writeInsertedRun(&docBody, nextID(), author, dateISO, op.after.text)

		case diffModify:
			tokOps := diffInlineTokens(tokenizeForTrackDiff(op.before.text), tokenizeForTrackDiff(op.after.text))
			for _, tok := range tokOps {
				switch tok.kind {
				case diffEqual:
					writeNormalRun(&docBody, tok.text, op.isCode)
				case diffDelete:
					writeDeletedRun(&docBody, nextID(), author, dateISO, tok.text)
				case diffInsert:
					writeInsertedRun(&docBody, nextID(), author, dateISO, tok.text)
				}
			}
		}

		for _, cm := range attached {
			fmt.Fprintf(&docBody, `<w:commentRangeEnd w:id="%d"/>`, cm.xmlID)
			fmt.Fprintf(&docBody, `<w:r><w:rPr><w:rStyle w:val="CommentReference"/></w:rPr><w:commentReference w:id="%d"/></w:r>`, cm.xmlID)
		}

		docBody.WriteString("</w:p>")
	}

	if len(paraOps) == 0 {
		docBody.WriteString("<w:p/>")
	}

	documentXML := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">` +
		`<w:body>` + docBody.String() +
		`<w:sectPr><w:pgSz w:w="11906" w:h="16838"/><w:pgMar w:top="1440" w:right="1440" w:bottom="1440" w:left="1440"/></w:sectPr>` +
		`</w:body></w:document>`

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	addZipXML := func(name, content string) error {
		f, err := zw.Create(name)
		if err != nil {
			return err
		}
		_, err = f.Write([]byte(content))
		return err
	}

	if err := addZipXML("[Content_Types].xml", buildContentTypesXML(hasComments)); err != nil {
		return nil, err
	}
	if err := addZipXML("_rels/.rels", rootRelsXML); err != nil {
		return nil, err
	}
	if err := addZipXML("word/_rels/document.xml.rels", buildDocumentRelsXML(hasComments)); err != nil {
		return nil, err
	}
	if err := addZipXML("word/styles.xml", stylesXML); err != nil {
		return nil, err
	}
	if err := addZipXML("word/settings.xml", settingsTrackRevisionsXML); err != nil {
		return nil, err
	}
	if hasComments {
		if err := addZipXML("word/comments.xml", buildCommentsXML(opts.Comments, author, dateISO)); err != nil {
			return nil, err
		}
	}
	if err := addZipXML("word/document.xml", documentXML); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

type mdParagraph struct {
	startLine    int
	endLine      int
	headingLevel int
	isQuote      bool
	isCode       bool
	text         string
}

func parseMarkdownParagraphs(md string) []mdParagraph {
	rawLines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	var out []mdParagraph
	inFence := false

	for idx, raw := range rawLines {
		lineNo := idx + 1
		trimmed := strings.TrimSpace(raw)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence {
			out = append(out, mdParagraph{
				startLine: lineNo,
				endLine:   lineNo,
				isCode:    true,
				text:      raw,
			})
			continue
		}
		if trimmed == "" {
			continue
		}
		lvl := 0
		text := trimmed
		for lvl < len(trimmed) && lvl < 6 && trimmed[lvl] == '#' {
			lvl++
		}
		if lvl > 0 && lvl < len(trimmed) && trimmed[lvl] == ' ' {
			text = strings.TrimSpace(trimmed[lvl+1:])
		} else {
			lvl = 0
		}
		isQuote := false
		if lvl == 0 && strings.HasPrefix(trimmed, ">") {
			isQuote = true
			text = strings.TrimSpace(strings.TrimPrefix(trimmed, ">"))
		}
		out = append(out, mdParagraph{
			startLine:    lineNo,
			endLine:      lineNo,
			headingLevel: lvl,
			isQuote:      isQuote,
			text:         sanitizeXMLChars(text),
		})
	}
	return out
}

type diffKind int

const (
	diffEqual diffKind = iota
	diffDelete
	diffInsert
	diffModify
)

type paragraphDiffOp struct {
	kind         diffKind
	headingLevel int
	isQuote      bool
	isCode       bool
	before       mdParagraph
	after        mdParagraph
}

func diffParagraphs(before, after []mdParagraph) []paragraphDiffOp {
	m, n := len(before), len(after)
	// Exact-match LCS DP matrix over paragraphs, then pair adjacent Delete+Insert of similar paragraphs into diffModify!
	dp := make([][]int, m+1)
	for i := range dp {
		dp[i] = make([]int, n+1)
	}
	for i := m - 1; i >= 0; i-- {
		for j := n - 1; j >= 0; j-- {
			if before[i].text == after[j].text && before[i].headingLevel == after[j].headingLevel {
				dp[i][j] = 1 + dp[i+1][j+1]
			} else {
				dp[i][j] = max(dp[i+1][j], dp[i][j+1])
			}
		}
	}

	var rawOps []paragraphDiffOp
	i, j := 0, 0
	for i < m && j < n {
		if before[i].text == after[j].text && before[i].headingLevel == after[j].headingLevel {
			rawOps = append(rawOps, paragraphDiffOp{
				kind:         diffEqual,
				headingLevel: after[j].headingLevel,
				isQuote:      after[j].isQuote,
				isCode:       after[j].isCode,
				before:       before[i],
				after:        after[j],
			})
			i++
			j++
		} else if dp[i+1][j] >= dp[i][j+1] {
			rawOps = append(rawOps, paragraphDiffOp{
				kind:         diffDelete,
				headingLevel: before[i].headingLevel,
				isQuote:      before[i].isQuote,
				isCode:       before[i].isCode,
				before:       before[i],
			})
			i++
		} else {
			rawOps = append(rawOps, paragraphDiffOp{
				kind:         diffInsert,
				headingLevel: after[j].headingLevel,
				isQuote:      after[j].isQuote,
				isCode:       after[j].isCode,
				after:        after[j],
			})
			j++
		}
	}
	for ; i < m; i++ {
		rawOps = append(rawOps, paragraphDiffOp{
			kind:         diffDelete,
			headingLevel: before[i].headingLevel,
			isQuote:      before[i].isQuote,
			isCode:       before[i].isCode,
			before:       before[i],
		})
	}
	for ; j < n; j++ {
		rawOps = append(rawOps, paragraphDiffOp{
			kind:         diffInsert,
			headingLevel: after[j].headingLevel,
			isQuote:      after[j].isQuote,
			isCode:       after[j].isCode,
			after:        after[j],
		})
	}

	// Coalesce contiguous [Delete..., Insert...] blocks pairwise into inline diffModify paragraphs
	// so Word displays fine-grained sentence/word strikethrough + underline inside the paragraph!
	var merged []paragraphDiffOp
	idx := 0
	for idx < len(rawOps) {
		if rawOps[idx].kind != diffDelete {
			merged = append(merged, rawOps[idx])
			idx++
			continue
		}
		delStart := idx
		for idx < len(rawOps) && rawOps[idx].kind == diffDelete {
			idx++
		}
		dels := rawOps[delStart:idx]
		insStart := idx
		for idx < len(rawOps) && rawOps[idx].kind == diffInsert {
			idx++
		}
		ins := rawOps[insStart:idx]

		pairCount := min(len(dels), len(ins))
		for k := 0; k < pairCount; k++ {
			if dels[k].headingLevel == ins[k].headingLevel {
				merged = append(merged, paragraphDiffOp{
					kind:         diffModify,
					headingLevel: ins[k].headingLevel,
					isQuote:      ins[k].isQuote,
					isCode:       ins[k].isCode,
					before:       dels[k].before,
					after:        ins[k].after,
				})
			} else {
				merged = append(merged, dels[k], ins[k])
			}
		}
		for k := pairCount; k < len(dels); k++ {
			merged = append(merged, dels[k])
		}
		for k := pairCount; k < len(ins); k++ {
			merged = append(merged, ins[k])
		}
	}
	return merged
}

type tokenDiffOp struct {
	kind diffKind
	text string
}

// tokenizeForTrackDiff splits English words+whitespace as units and individual CJK characters/punctuation
// so inline Track Changes cleanly highlight exact changed words and Chinese phrases.
func tokenizeForTrackDiff(s string) []string {
	var tokens []string
	var cur strings.Builder
	isCJK := func(r rune) bool {
		return (r >= '\u4e00' && r <= '\u9fff') || (r >= '\u3000' && r <= '\u303f') || (r >= '\uff00' && r <= '\uffef')
	}
	flush := func() {
		if cur.Len() > 0 {
			tokens = append(tokens, cur.String())
			cur.Reset()
		}
	}
	for _, r := range s {
		switch {
		case isCJK(r):
			flush()
			tokens = append(tokens, string(r))
		case unicode.IsSpace(r):
			flush()
			tokens = append(tokens, string(r))
		case unicode.IsPunct(r) && r != '_' && r != '-' && r != '.':
			flush()
			tokens = append(tokens, string(r))
		default:
			cur.WriteRune(r)
		}
	}
	flush()
	return tokens
}

func diffInlineTokens(a, b []string) []tokenDiffOp {
	// Cap token granularity on extremely long paragraphs to stay O(k^2) fast (< 2 ms).
	if len(a)*len(b) > 250_000 {
		return []tokenDiffOp{
			{kind: diffDelete, text: strings.Join(a, "")},
			{kind: diffInsert, text: strings.Join(b, "")},
		}
	}
	m, n := len(a), len(b)
	dp := make([][]int, m+1)
	for i := range dp {
		dp[i] = make([]int, n+1)
	}
	for i := m - 1; i >= 0; i-- {
		for j := n - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = 1 + dp[i+1][j+1]
			} else {
				dp[i][j] = max(dp[i+1][j], dp[i][j+1])
			}
		}
	}

	var ops []tokenDiffOp
	appendTok := func(k diffKind, t string) {
		if t == "" {
			return
		}
		if len(ops) > 0 && ops[len(ops)-1].kind == k {
			ops[len(ops)-1].text += t
			return
		}
		ops = append(ops, tokenDiffOp{kind: k, text: t})
	}

	i, j := 0, 0
	for i < m && j < n {
		if a[i] == b[j] {
			appendTok(diffEqual, a[i])
			i++
			j++
		} else if dp[i+1][j] >= dp[i][j+1] {
			appendTok(diffDelete, a[i])
			i++
		} else {
			appendTok(diffInsert, b[j])
			j++
		}
	}
	for ; i < m; i++ {
		appendTok(diffDelete, a[i])
	}
	for ; j < n; j++ {
		appendTok(diffInsert, b[j])
	}
	return ops
}

type anchoredComment struct {
	xmlID   int
	comment TrackComment
}

func assignCommentsToDiffOps(ops []paragraphDiffOp, comments []TrackComment) map[int][]anchoredComment {
	out := make(map[int][]anchoredComment)
	if len(ops) == 0 || len(comments) == 0 {
		return out
	}
	for idx, cm := range comments {
		targetOp := 0
		matched := false
		if quote := strings.TrimSpace(cm.Quote); quote != "" {
			for opIdx, op := range ops {
				if strings.Contains(op.before.text, quote) || strings.Contains(op.after.text, quote) {
					targetOp = opIdx
					matched = true
					break
				}
			}
		}
		if !matched && cm.Line > 0 {
			bestDist := 1 << 30
			for opIdx, op := range ops {
				ln := op.before.startLine
				if ln == 0 {
					ln = op.after.startLine
				}
				dist := ln - cm.Line
				if dist < 0 {
					dist = -dist
				}
				if dist < bestDist {
					bestDist = dist
					targetOp = opIdx
				}
			}
		}
		out[targetOp] = append(out[targetOp], anchoredComment{
			xmlID:   idx + 1,
			comment: cm,
		})
	}
	return out
}

func headingStyleForLevel(lvl int) string {
	switch lvl {
	case 1:
		return "Heading1"
	case 2:
		return "Heading2"
	case 3, 4, 5, 6:
		return "Heading3"
	default:
		return ""
	}
}

func escapeXMLText(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(sanitizeXMLChars(s)))
	return b.String()
}

func sanitizeXMLChars(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' || r == '\r' ||
			(r >= 0x20 && r <= 0xD7FF) ||
			(r >= 0xE000 && r <= 0xFFFD) ||
			(r >= 0x10000 && r <= 0x10FFFF) {
			return r
		}
		return -1
	}, s)
}

func writeNormalRun(b *strings.Builder, text string, isCode bool) {
	if text == "" {
		return
	}
	rPr := ""
	if isCode {
		rPr = `<w:rPr><w:rFonts w:ascii="Consolas" w:hAnsi="Consolas"/></w:rPr>`
	}
	fmt.Fprintf(b, `<w:r>%s<w:t xml:space="preserve">%s</w:t></w:r>`, rPr, escapeXMLText(text))
}

func writeInsertedRun(b *strings.Builder, id int, author, dateISO, text string) {
	if text == "" {
		return
	}
	fmt.Fprintf(b, `<w:ins w:id="%d" w:author="%s" w:date="%s"><w:r><w:t xml:space="preserve">%s</w:t></w:r></w:ins>`,
		id, escapeXMLText(author), dateISO, escapeXMLText(text))
}

func writeDeletedRun(b *strings.Builder, id int, author, dateISO, text string) {
	if text == "" {
		return
	}
	fmt.Fprintf(b, `<w:del w:id="%d" w:author="%s" w:date="%s"><w:r><w:delText xml:space="preserve">%s</w:delText></w:r></w:del>`,
		id, escapeXMLText(author), dateISO, escapeXMLText(text))
}

func buildCommentsXML(comments []TrackComment, defaultAuthor, dateISO string) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
	b.WriteString(`<w:comments xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">`)
	for idx, cm := range comments {
		auth := strings.TrimSpace(cm.Author)
		if auth == "" {
			auth = defaultAuthor
		}
		labelPrefix := ""
		if cm.TicketID != "" || cm.Category != "" {
			labelPrefix = fmt.Sprintf("[%s · %s] ", strings.TrimSpace(cm.TicketID), strings.TrimSpace(cm.Category))
		}
		fmt.Fprintf(&b, `<w:comment w:id="%d" w:author="%s" w:date="%s"><w:p><w:r><w:t xml:space="preserve">%s</w:t></w:r></w:p></w:comment>`,
			idx+1, escapeXMLText(auth), dateISO, escapeXMLText(labelPrefix+strings.TrimSpace(cm.Text)))
	}
	b.WriteString(`</w:comments>`)
	return b.String()
}

func buildContentTypesXML(hasComments bool) string {
	commentsOverride := ""
	if hasComments {
		commentsOverride = `<Override PartName="/word/comments.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.comments+xml"/>`
	}
	return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
		`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
		`<Default Extension="xml" ContentType="application/xml"/>` +
		`<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>` +
		`<Override PartName="/word/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/>` +
		`<Override PartName="/word/settings.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.settings+xml"/>` +
		commentsOverride +
		`</Types>`
}

func buildDocumentRelsXML(hasComments bool) string {
	commentsRel := ""
	if hasComments {
		commentsRel = `<Relationship Id="rId3" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/comments" Target="comments.xml"/>`
	}
	return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>` +
		`<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/settings" Target="settings.xml"/>` +
		commentsRel +
		`</Relationships>`
}

const rootRelsXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
	`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
	`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>` +
	`</Relationships>`

const settingsTrackRevisionsXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
	`<w:settings xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">` +
	`<w:trackRevisions/>` +
	`</w:settings>`

const stylesXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
	`<w:styles xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">` +
	`<w:docDefaults><w:rPrDefault><w:rPr>` +
	`<w:rFonts w:ascii="Times New Roman" w:hAnsi="Times New Roman" w:eastAsia="SimSun"/>` +
	`<w:sz w:val="24"/><w:szCs w:val="24"/>` +
	`</w:rPr></w:rPrDefault></w:docDefaults>` +
	`<w:style w:type="paragraph" w:default="1" w:styleId="Normal"><w:name w:val="Normal"/><w:pPr><w:spacing w:after="120" w:line="300" w:lineRule="auto"/></w:pPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="Heading1"><w:name w:val="heading 1"/><w:basedOn w:val="Normal"/><w:pPr><w:keepNext/><w:spacing w:before="240" w:after="120"/></w:pPr><w:rPr><w:b/><w:sz w:val="36"/></w:rPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="Heading2"><w:name w:val="heading 2"/><w:basedOn w:val="Normal"/><w:pPr><w:keepNext/><w:spacing w:before="200" w:after="100"/></w:pPr><w:rPr><w:b/><w:sz w:val="30"/></w:rPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="Heading3"><w:name w:val="heading 3"/><w:basedOn w:val="Normal"/><w:pPr><w:keepNext/><w:spacing w:before="160" w:after="80"/></w:pPr><w:rPr><w:b/><w:sz w:val="26"/></w:rPr></w:style>` +
	`<w:style w:type="character" w:styleId="CommentReference"><w:name w:val="annotation reference"/><w:rPr><w:sz w:val="16"/></w:rPr></w:style>` +
	`</w:styles>`
