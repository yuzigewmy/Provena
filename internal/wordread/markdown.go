package wordread

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"image/gif"
	"image/png"
	"io"
	"path"
	"regexp"
	"strconv"
	"strings"
)

const (
	maxMediaFileBytes = 8 << 20
	maxTotalImages    = 80
)

// ImageSaver persists an embedded Word image and returns the Markdown image target
// (e.g. "material:<id>") and optional alt text.
type ImageSaver func(filename string, data []byte) (target string, alt string, err error)

// MarkdownResult holds the converted Markdown text and extraction statistics.
type MarkdownResult struct {
	Markdown     string
	Truncated    bool
	ImageCount   int
	FormulaCount int
}

type xmlNode struct {
	Name     string
	Attrs    map[string]string
	Text     strings.Builder
	Children []*xmlNode
}

func (n *xmlNode) attr(local string) string {
	if n == nil {
		return ""
	}
	return n.Attrs[local]
}

func (n *xmlNode) child(local string) *xmlNode {
	if n == nil {
		return nil
	}
	for _, c := range n.Children {
		if c.Name == local {
			return c
		}
	}
	return nil
}

func (n *xmlNode) children(local string) []*xmlNode {
	if n == nil {
		return nil
	}
	var out []*xmlNode
	for _, c := range n.Children {
		if c.Name == local {
			out = append(out, c)
		}
	}
	return out
}

func (n *xmlNode) findFirst(local string) *xmlNode {
	if n == nil {
		return nil
	}
	if n.Name == local {
		return n
	}
	for _, c := range n.Children {
		if found := c.findFirst(local); found != nil {
			return found
		}
	}
	return nil
}

func parseXMLTree(ctx context.Context, r io.Reader) (*xmlNode, error) {
	dec := xml.NewDecoder(r)
	var stack []*xmlNode
	var root *xmlNode
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrDocument, err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if len(stack) >= maxXMLDepth {
				return nil, fmt.Errorf("%w: XML nesting exceeds %d", ErrDocument, maxXMLDepth)
			}
			node := &xmlNode{Name: t.Name.Local}
			if len(t.Attr) > 0 {
				node.Attrs = make(map[string]string, len(t.Attr))
				for _, a := range t.Attr {
					// Relationship-namespaced attributes (e.g. r:id on v:imagedata) must not be
					// overwritten by unnamespaced attributes with the same local name.
					if _, exists := node.Attrs[a.Name.Local]; !exists || strings.Contains(a.Name.Space, "relationships") {
						node.Attrs[a.Name.Local] = a.Value
					}
				}
			}
			if len(stack) > 0 {
				parent := stack[len(stack)-1]
				parent.Children = append(parent.Children, node)
			} else {
				root = node
			}
			stack = append(stack, node)
		case xml.EndElement:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case xml.CharData:
			if len(stack) > 0 {
				stack[len(stack)-1].Text.Write(t)
			}
		case xml.Directive:
			return nil, fmt.Errorf("%w: XML directives are not allowed", ErrDocument)
		}
	}
	if root == nil {
		return nil, fmt.Errorf("%w: empty XML document", ErrDocument)
	}
	return root, nil
}

// ToMarkdown converts a DOCX or DOTX archive into Markdown, preserving headings,
// tables, OMML math formulas (as LaTeX $...$ / $$...$$), and embedded images.
func ToMarkdown(ctx context.Context, source io.ReaderAt, size int64, limit int, saveImage ImageSaver) (MarkdownResult, error) {
	if err := ctx.Err(); err != nil {
		return MarkdownResult{}, err
	}
	if limit <= 0 {
		return MarkdownResult{}, errors.New("markdown limit must be positive")
	}
	if source == nil || size <= 0 {
		return MarkdownResult{}, ErrDocument
	}
	archive, err := zip.NewReader(contextReaderAt{ctx, source}, size)
	if ctx.Err() != nil {
		return MarkdownResult{}, ctx.Err()
	}
	if err != nil && !errors.Is(err, zip.ErrInsecurePath) {
		return MarkdownResult{}, fmt.Errorf("%w: open archive: %w", ErrDocument, err)
	}

	files := make(map[string]*zip.File, len(archive.File))
	docCount := 0
	for _, entry := range archive.File {
		if entry.Mode().IsRegular() && entry.Flags&1 == 0 {
			if entry.Name == "word/document.xml" {
				docCount++
				if docCount > 1 {
					return MarkdownResult{}, fmt.Errorf("%w: duplicate word/document.xml", ErrDocument)
				}
			}
			files[entry.Name] = entry
		}
	}
	docPart := files["word/document.xml"]
	if docPart == nil {
		return MarkdownResult{}, fmt.Errorf("%w: missing word/document.xml", ErrDocument)
	}
	if docPart.UncompressedSize64 > maxDocumentXML {
		return MarkdownResult{}, fmt.Errorf("%w: main XML part exceeds 16 MiB", ErrDocument)
	}

	rels := readDocumentRels(ctx, files["word/_rels/document.xml.rels"])

	rawDoc, err := docPart.Open()
	if err != nil {
		return MarkdownResult{}, fmt.Errorf("%w: open main XML part: %w", ErrDocument, err)
	}
	defer rawDoc.Close()

	limited := &io.LimitedReader{R: contextReader{ctx, rawDoc}, N: maxDocumentXML + 1}
	reader := bufio.NewReader(limited)
	if prefix, _ := reader.Peek(3); string(prefix) == "\ufeff" {
		_, _ = reader.Discard(3)
	}
	root, err := parseXMLTree(ctx, reader)
	if err != nil {
		return MarkdownResult{}, err
	}
	if limited.N == 0 {
		return MarkdownResult{}, fmt.Errorf("%w: main XML part exceeds 16 MiB", ErrDocument)
	}

	body := root.child("body")
	if body == nil {
		return MarkdownResult{}, fmt.Errorf("%w: missing document body", ErrDocument)
	}

	conv := &wordMarkdownConverter{
		ctx:       ctx,
		files:     files,
		rels:      rels,
		saveImage: saveImage,
		savedRefs: make(map[string]string),
	}

	var blocks []string
	approxBytes := 0
	truncated := false
	appendBlock := func(block string) bool {
		if block == "" {
			return false
		}
		if len(blocks) > 0 {
			approxBytes += 2
		}
		blocks = append(blocks, block)
		approxBytes += len(block)
		if approxBytes > limit {
			truncated = true
			return true
		}
		return false
	}
	for _, child := range body.Children {
		if err := ctx.Err(); err != nil {
			return MarkdownResult{}, err
		}
		if approxBytes > limit {
			truncated = true
			break
		}
		switch child.Name {
		case "p":
			if appendBlock(conv.convertParagraph(child)) {
				break
			}
		case "tbl":
			if appendBlock(conv.convertTable(child)) {
				break
			}
		case "sdt":
			if content := child.findFirst("sdtContent"); content != nil {
				for _, sub := range content.Children {
					if approxBytes > limit {
						truncated = true
						break
					}
					if sub.Name == "p" {
						if appendBlock(conv.convertParagraph(sub)) {
							break
						}
					} else if sub.Name == "tbl" {
						if appendBlock(conv.convertTable(sub)) {
							break
						}
					}
				}
			}
		}
	}

	md := strings.TrimSpace(strings.Join(blocks, "\n\n"))
	if len(md) > limit {
		md = truncateUTF8Bytes(md, limit)
		truncated = true
	}
	return MarkdownResult{
		Markdown:     md,
		Truncated:    truncated,
		ImageCount:   conv.imageCount,
		FormulaCount: conv.formulaCount,
	}, nil
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && (s[cut]&0xC0) == 0x80 {
		cut--
	}
	return s[:cut]
}

func readDocumentRels(ctx context.Context, relsFile *zip.File) map[string]string {
	out := make(map[string]string)
	if relsFile == nil || relsFile.UncompressedSize64 > 2<<20 {
		return out
	}
	rc, err := relsFile.Open()
	if err != nil {
		return out
	}
	defer rc.Close()
	tree, err := parseXMLTree(ctx, io.LimitReader(rc, 2<<20))
	if err != nil {
		return out
	}
	for _, rel := range tree.children("Relationship") {
		id := rel.attr("Id")
		target := rel.attr("Target")
		if id == "" || target == "" || strings.EqualFold(rel.attr("TargetMode"), "External") {
			continue
		}
		normTarget := strings.ReplaceAll(target, `\`, "/")
		var resolved string
		if strings.HasPrefix(normTarget, "/") {
			resolved = path.Clean(strings.TrimPrefix(normTarget, "/"))
		} else {
			resolved = path.Clean(path.Join("word", normTarget))
		}
		if !strings.HasPrefix(resolved, "word/") {
			continue
		}
		out[id] = resolved
	}
	return out
}

type wordMarkdownConverter struct {
	ctx          context.Context
	files        map[string]*zip.File
	rels         map[string]string
	saveImage    ImageSaver
	savedRefs    map[string]string
	imageCount   int
	formulaCount int
}

var headingStylePattern = regexp.MustCompile(`(?i)^(?:heading|标题|title)\s*([1-6])?$`)

func paragraphHeadingLevel(p *xmlNode) int {
	pPr := p.child("pPr")
	if pPr == nil {
		return 0
	}
	if pStyle := pPr.child("pStyle"); pStyle != nil {
		val := strings.TrimSpace(pStyle.attr("val"))
		if m := headingStylePattern.FindStringSubmatch(val); m != nil {
			if m[1] == "" {
				return 1
			}
			if lvl, err := strconv.Atoi(m[1]); err == nil && lvl >= 1 && lvl <= 6 {
				return lvl
			}
		}
		if lvl, err := strconv.Atoi(val); err == nil && lvl >= 1 && lvl <= 6 {
			return lvl
		}
	}
	if outline := pPr.child("outlineLvl"); outline != nil {
		if lvl, err := strconv.Atoi(strings.TrimSpace(outline.attr("val"))); err == nil && lvl >= 0 && lvl <= 5 {
			return lvl + 1
		}
	}
	return 0
}

func (c *wordMarkdownConverter) convertParagraph(p *xmlNode) string {
	var buf strings.Builder
	c.appendInlineChildren(&buf, p)
	text := strings.TrimSpace(buf.String())
	if text == "" {
		return ""
	}
	if lvl := paragraphHeadingLevel(p); lvl > 0 && !strings.Contains(text, "\n") && !strings.HasPrefix(text, "![") {
		return strings.Repeat("#", lvl) + " " + text
	}
	return text
}

func (c *wordMarkdownConverter) appendInlineChildren(buf *strings.Builder, node *xmlNode) {
	for _, child := range node.Children {
		switch child.Name {
		case "r":
			c.appendRun(buf, child)
		case "oMathPara":
			if latex := c.convertOMathPara(child); latex != "" {
				c.formulaCount++
				if buf.Len() > 0 && !strings.HasSuffix(buf.String(), "\n") {
					buf.WriteString("\n\n")
				}
				buf.WriteString("$$\n")
				buf.WriteString(latex)
				buf.WriteString("\n$$\n\n")
			}
		case "oMath":
			if latex := strings.TrimSpace(convertOMML(child)); latex != "" {
				c.formulaCount++
				buf.WriteString("$")
				buf.WriteString(latex)
				buf.WriteString("$")
			}
		case "hyperlink", "ins", "smartTag", "sdt", "sdtContent":
			c.appendInlineChildren(buf, child)
		case "del":
			// Ignore deleted tracked changes.
		}
	}
}

func (c *wordMarkdownConverter) appendRun(buf *strings.Builder, run *xmlNode) {
	for _, child := range run.Children {
		switch child.Name {
		case "t":
			buf.WriteString(child.Text.String())
		case "tab":
			buf.WriteByte('\t')
		case "br", "cr":
			buf.WriteByte('\n')
		case "noBreakHyphen":
			buf.WriteByte('-')
		case "drawing", "pict":
			c.appendEmbeddedImage(buf, child)
		case "object":
			c.appendEmbeddedImage(buf, child)
		case "AlternateContent":
			// Prefer Choice when it produces output; otherwise fall back to Fallback.
			before := buf.Len()
			if choice := child.child("Choice"); choice != nil {
				c.appendRun(buf, choice)
			}
			if buf.Len() == before {
				if fb := child.child("Fallback"); fb != nil {
					c.appendRun(buf, fb)
				}
			}
		}
	}
}

func (c *wordMarkdownConverter) appendEmbeddedImage(buf *strings.Builder, node *xmlNode) {
	if c.saveImage == nil || c.imageCount >= maxTotalImages {
		return
	}
	var relID string
	if blip := node.findFirst("blip"); blip != nil {
		relID = blip.attr("embed")
		if relID == "" {
			relID = blip.attr("link")
		}
	}
	if relID == "" {
		if imgData := node.findFirst("imagedata"); imgData != nil {
			relID = imgData.attr("id")
		}
	}
	if relID == "" {
		return
	}
	mediaPath, ok := c.rels[relID]
	if !ok {
		return
	}
	ext := strings.ToLower(path.Ext(mediaPath))
	switch ext {
	case ".png", ".jpg", ".jpeg", ".gif":
	default:
		// Formats unsupported by workbench image preview (e.g. EMF/WMF/SVG/WEBP/BMP).
		buf.WriteString("［嵌入图形（" + strings.TrimPrefix(ext, ".") + " 格式，建议转为 PNG/JPG 后上传）］")
		return
	}

	if cached, exists := c.savedRefs[mediaPath]; exists {
		if buf.Len() > 0 && !strings.HasSuffix(buf.String(), "\n") {
			buf.WriteString("\n\n")
		}
		buf.WriteString(cached)
		buf.WriteString("\n\n")
		return
	}

	entry := c.files[mediaPath]
	if entry == nil || entry.UncompressedSize64 == 0 || entry.UncompressedSize64 > maxMediaFileBytes {
		buf.WriteString("［嵌入图形（超过 8 MiB 限制或原件缺失，建议压缩后上传）］")
		return
	}
	rc, err := entry.Open()
	if err != nil {
		return
	}
	data, readErr := io.ReadAll(io.LimitReader(rc, maxMediaFileBytes+1))
	_ = rc.Close()
	if readErr != nil || len(data) == 0 || len(data) > maxMediaFileBytes {
		buf.WriteString("［嵌入图形（超过 8 MiB 限制或读取失败，建议压缩后上传）］")
		return
	}
	saveExt := ext
	if ext == ".gif" {
		cfg, cfgErr := gif.DecodeConfig(bytes.NewReader(data))
		if cfgErr != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 4096 || cfg.Height > 4096 || cfg.Width*cfg.Height > 4_000_000 {
			buf.WriteString("［嵌入图形（gif 格式超出尺寸限制或无效，建议转为 PNG/JPG 后上传）］")
			return
		}
		img, decErr := gif.Decode(bytes.NewReader(data))
		if decErr != nil {
			buf.WriteString("［嵌入图形（gif 格式无法解码，建议转为 PNG/JPG 后上传）］")
			return
		}
		var converted bytes.Buffer
		if encErr := png.Encode(&converted, img); encErr != nil || converted.Len() > maxMediaFileBytes {
			buf.WriteString("［嵌入图形（gif 转换 PNG 失败，建议转为 PNG/JPG 后上传）］")
			return
		}
		data = converted.Bytes()
		saveExt = ".png"
	}

	nextIdx := c.imageCount + 1
	filename := fmt.Sprintf("word-figure-%02d%s", nextIdx, saveExt)
	altText := fmt.Sprintf("图 %d", nextIdx)
	if docPr := node.findFirst("docPr"); docPr != nil {
		if descr := strings.TrimSpace(docPr.attr("descr")); descr != "" && !strings.ContainsAny(descr, "\r\n[]()") {
			altText = descr
		}
	}
	target, customAlt, err := c.saveImage(filename, data)
	if err != nil || target == "" {
		buf.WriteString("［嵌入图形（未通过图片预览校验，建议转为 8 MiB 且 400 万像素以内的静态 PNG/JPG 后上传）］")
		return
	}
	c.imageCount = nextIdx
	if customAlt != "" {
		altText = customAlt
	}
	mdImg := fmt.Sprintf("![%s](%s)", altText, target)
	c.savedRefs[mediaPath] = mdImg
	if buf.Len() > 0 && !strings.HasSuffix(buf.String(), "\n") {
		buf.WriteString("\n\n")
	}
	buf.WriteString(mdImg)
	buf.WriteString("\n\n")
}

func (c *wordMarkdownConverter) convertTable(tbl *xmlNode) string {
	var rows [][]string
	maxCols := 0
	for _, tr := range tbl.children("tr") {
		var cells []string
		for _, tc := range tr.children("tc") {
			var parts []string
			for _, p := range tc.children("p") {
				if txt := c.convertParagraph(p); txt != "" {
					parts = append(parts, strings.ReplaceAll(txt, "\n", " "))
				}
			}
			cell := strings.TrimSpace(strings.Join(parts, " "))
			cell = strings.ReplaceAll(cell, "|", `\|`)
			cells = append(cells, cell)
		}
		if len(cells) > maxCols {
			maxCols = len(cells)
		}
		if len(cells) > 0 {
			rows = append(rows, cells)
		}
	}
	if len(rows) == 0 || maxCols == 0 {
		return ""
	}
	var out strings.Builder
	for rIdx, row := range rows {
		for len(row) < maxCols {
			row = append(row, "")
		}
		out.WriteString("| ")
		out.WriteString(strings.Join(row, " | "))
		out.WriteString(" |\n")
		if rIdx == 0 {
			out.WriteString("|")
			for i := 0; i < maxCols; i++ {
				out.WriteString(" --- |")
			}
			out.WriteByte('\n')
		}
	}
	return strings.TrimRight(out.String(), "\n")
}

func (c *wordMarkdownConverter) convertOMathPara(para *xmlNode) string {
	var parts []string
	for _, child := range para.Children {
		if child.Name == "oMath" {
			if expr := strings.TrimSpace(convertOMML(child)); expr != "" {
				parts = append(parts, expr)
			}
		}
	}
	return strings.Join(parts, ` \\ `)
}

// convertOMML recursively translates Word OMML (Office Math Markup Language) nodes to LaTeX.
func convertOMML(node *xmlNode) string {
	if node == nil {
		return ""
	}
	switch node.Name {
	case "oMath", "e", "num", "den", "sup", "sub", "deg", "lim", "fName", "box", "borderBox", "phant":
		return convertOMMLChildren(node)
	case "r":
		var sb strings.Builder
		for _, ch := range node.Children {
			if ch.Name == "t" {
				sb.WriteString(mapMathUnicode(ch.Text.String()))
			}
		}
		return sb.String()
	case "t":
		return mapMathUnicode(node.Text.String())
	case "f":
		num := strings.TrimSpace(convertOMML(node.child("num")))
		den := strings.TrimSpace(convertOMML(node.child("den")))
		return fmt.Sprintf(`\frac{%s}{%s}`, num, den)
	case "sSup":
		base := strings.TrimSpace(convertOMML(node.child("e")))
		sup := strings.TrimSpace(convertOMML(node.child("sup")))
		return fmt.Sprintf(`%s^{%s}`, wrapBase(base), sup)
	case "sSub":
		base := strings.TrimSpace(convertOMML(node.child("e")))
		sub := strings.TrimSpace(convertOMML(node.child("sub")))
		return fmt.Sprintf(`%s_{%s}`, wrapBase(base), sub)
	case "sSubSup":
		base := strings.TrimSpace(convertOMML(node.child("e")))
		sub := strings.TrimSpace(convertOMML(node.child("sub")))
		sup := strings.TrimSpace(convertOMML(node.child("sup")))
		return fmt.Sprintf(`%s_{%s}^{%s}`, wrapBase(base), sub, sup)
	case "sPre":
		base := strings.TrimSpace(convertOMML(node.child("e")))
		sub := strings.TrimSpace(convertOMML(node.child("sub")))
		sup := strings.TrimSpace(convertOMML(node.child("sup")))
		return fmt.Sprintf(`{}_{%s}^{%s}{%s}`, sub, sup, base)
	case "rad":
		body := strings.TrimSpace(convertOMML(node.child("e")))
		deg := strings.TrimSpace(convertOMML(node.child("deg")))
		if deg != "" {
			return fmt.Sprintf(`\sqrt[%s]{%s}`, deg, body)
		}
		return fmt.Sprintf(`\sqrt{%s}`, body)
	case "nary":
		op := `\int`
		if pr := node.child("naryPr"); pr != nil {
			if chr := pr.child("chr"); chr != nil && chr.attr("val") != "" {
				op = mapNaryOperator(chr.attr("val"))
			}
		}
		sub := strings.TrimSpace(convertOMML(node.child("sub")))
		sup := strings.TrimSpace(convertOMML(node.child("sup")))
		body := strings.TrimSpace(convertOMML(node.child("e")))
		var sb strings.Builder
		sb.WriteString(op)
		if sub != "" {
			fmt.Fprintf(&sb, `_{%s}`, sub)
		}
		if sup != "" {
			fmt.Fprintf(&sb, `^{%s}`, sup)
		}
		if body != "" {
			sb.WriteByte(' ')
			sb.WriteString(body)
		}
		return sb.String()
	case "d":
		beg, end, sep := "(", ")", ","
		if pr := node.child("dPr"); pr != nil {
			if b := pr.child("begChr"); b != nil {
				beg = b.attr("val")
			}
			if e := pr.child("endChr"); e != nil {
				end = e.attr("val")
			}
			if s := pr.child("sepChr"); s != nil && s.attr("val") != "" {
				sep = s.attr("val")
			}
		}
		var elems []string
		for _, e := range node.children("e") {
			elems = append(elems, strings.TrimSpace(convertOMML(e)))
		}
		return fmt.Sprintf(`\left%s %s \right%s`, mapDelimiter(beg), strings.Join(elems, sep+" "), mapDelimiter(end))
	case "m":
		var rows []string
		for _, mr := range node.children("mr") {
			var cols []string
			for _, e := range mr.children("e") {
				cols = append(cols, strings.TrimSpace(convertOMML(e)))
			}
			rows = append(rows, strings.Join(cols, " & "))
		}
		return fmt.Sprintf(`\begin{matrix} %s \end{matrix}`, strings.Join(rows, ` \\ `))
	case "eqArr":
		var eqs []string
		for _, e := range node.children("e") {
			if expr := strings.TrimSpace(convertOMML(e)); expr != "" {
				eqs = append(eqs, expr)
			}
		}
		return fmt.Sprintf(`\begin{aligned} %s \end{aligned}`, strings.Join(eqs, ` \\ `))
	case "func":
		name := strings.TrimSpace(convertOMML(node.child("fName")))
		arg := strings.TrimSpace(convertOMML(node.child("e")))
		return fmt.Sprintf(`%s %s`, mapMathFunc(name), arg)
	case "limLow":
		base := strings.TrimSpace(convertOMML(node.child("e")))
		lim := strings.TrimSpace(convertOMML(node.child("lim")))
		if base == "lim" || base == `\lim` || base == "min" || base == `\min` || base == "max" || base == `\max` || base == "inf" || base == "sup" {
			return fmt.Sprintf(`%s_{%s}`, mapMathFunc(base), lim)
		}
		return fmt.Sprintf(`\underset{%s}{%s}`, lim, base)
	case "limUpp":
		base := strings.TrimSpace(convertOMML(node.child("e")))
		lim := strings.TrimSpace(convertOMML(node.child("lim")))
		return fmt.Sprintf(`\overset{%s}{%s}`, lim, base)
	case "acc":
		cmd := `\hat`
		if pr := node.child("accPr"); pr != nil {
			if chr := pr.child("chr"); chr != nil {
				cmd = mapAccent(chr.attr("val"))
			}
		}
		return fmt.Sprintf(`%s{%s}`, cmd, strings.TrimSpace(convertOMML(node.child("e"))))
	case "bar":
		pos := "top"
		if pr := node.child("barPr"); pr != nil {
			if p := pr.child("pos"); p != nil && p.attr("val") != "" {
				pos = p.attr("val")
			}
		}
		body := strings.TrimSpace(convertOMML(node.child("e")))
		if pos == "bot" {
			return fmt.Sprintf(`\underline{%s}`, body)
		}
		return fmt.Sprintf(`\overline{%s}`, body)
	case "groupChr":
		pos := "bot"
		if pr := node.child("groupChrPr"); pr != nil {
			if p := pr.child("pos"); p != nil && p.attr("val") != "" {
				pos = p.attr("val")
			}
		}
		body := strings.TrimSpace(convertOMML(node.child("e")))
		if pos == "top" {
			return fmt.Sprintf(`\overbrace{%s}`, body)
		}
		return fmt.Sprintf(`\underbrace{%s}`, body)
	default:
		if strings.HasSuffix(node.Name, "Pr") {
			return ""
		}
		return convertOMMLChildren(node)
	}
}

func convertOMMLChildren(node *xmlNode) string {
	var sb strings.Builder
	for _, ch := range node.Children {
		sb.WriteString(convertOMML(ch))
	}
	return sb.String()
}

func wrapBase(base string) string {
	if len(base) <= 1 {
		return base
	}
	if strings.HasPrefix(base, "{") && strings.HasSuffix(base, "}") {
		return base
	}
	return "{" + base + "}"
}

func mapNaryOperator(ch string) string {
	switch ch {
	case "∑":
		return `\sum`
	case "∏":
		return `\prod`
	case "∐":
		return `\coprod`
	case "∫":
		return `\int`
	case "∬":
		return `\iint`
	case "∭":
		return `\iiint`
	case "∮":
		return `\oint`
	case "⋃":
		return `\bigcup`
	case "⋂":
		return `\bigcap`
	default:
		return mapMathUnicode(ch)
	}
}

func mapDelimiter(d string) string {
	switch d {
	case "":
		return "."
	case "{":
		return `\{`
	case "}":
		return `\}`
	case "⟨", "〈":
		return `\langle`
	case "⟩", "〉":
		return `\rangle`
	case "‖":
		return `\|`
	default:
		return d
	}
}

func mapAccent(ch string) string {
	switch ch {
	case "^", "\u0302", "ˆ":
		return `\hat`
	case "~", "\u0303", "˜":
		return `\tilde`
	case "¯", "\u0304", "\u0305":
		return `\bar`
	case "→", "\u20d7":
		return `\vec`
	case "˙", "\u0307":
		return `\dot`
	case "¨", "\u0308":
		return `\ddot`
	default:
		return `\hat`
	}
}

func mapMathFunc(name string) string {
	switch name {
	case "sin", "cos", "tan", "cot", "sec", "csc", "arcsin", "arccos", "arctan",
		"sinh", "cosh", "tanh", "log", "ln", "exp", "lim", "min", "max", "sup", "inf", "det", "arg":
		return `\` + name
	default:
		return name
	}
}

var mathSymbolReplacer = strings.NewReplacer(
	"α", `\alpha `, "β", `\beta `, "γ", `\gamma `, "δ", `\delta `, "ε", `\varepsilon `, "ϵ", `\epsilon `,
	"ζ", `\zeta `, "η", `\eta `, "θ", `\theta `, "ϑ", `\vartheta `, "ι", `\iota `, "κ", `\kappa `,
	"λ", `\lambda `, "μ", `\mu `, "ν", `\nu `, "ξ", `\xi `, "π", `\pi `, "ρ", `\rho `,
	"σ", `\sigma `, "τ", `\tau `, "υ", `\upsilon `, "φ", `\varphi `, "ϕ", `\phi `, "χ", `\chi `,
	"ψ", `\psi `, "ω", `\omega `,
	"Γ", `\Gamma `, "Δ", `\Delta `, "Θ", `\Theta `, "Λ", `\Lambda `, "Ξ", `\Xi `, "Π", `\Pi `,
	"Σ", `\Sigma `, "Υ", `\Upsilon `, "Φ", `\Phi `, "Ψ", `\Psi `, "Ω", `\Omega `,
	"≤", `\le `, "≥", `\ge `, "≠", `\ne `, "≈", `\approx `, "≡", `\equiv `, "∼", `\sim `,
	"±", `\pm `, "∓", `\mp `, "×", `\times `, "÷", `\div `, "·", `\cdot `, "⋅", `\cdot `,
	"∞", `\infty `, "∂", `\partial `, "∇", `\nabla `, "∈", `\in `, "∉", `\notin `,
	"⊂", `\subset `, "⊆", `\subseteq `, "⊃", `\supset `, "⊇", `\supseteq `, "∪", `\cup `, "∩", `\cap `,
	"∅", `\emptyset `, "∀", `\forall `, "∃", `\exists `, "¬", `\neg `, "∧", `\wedge `, "∨", `\vee `,
	"→", `\to `, "←", `\leftarrow `, "↔", `\leftrightarrow `, "⇒", `\Rightarrow `, "⇐", `\Leftarrow `, "⇔", `\Leftrightarrow `,
	"∑", `\sum `, "∏", `\prod `, "∫", `\int `, "√", `\sqrt `, "∝", `\propto `, "⊥", `\perp `, "∥", `\parallel `,
	"…", `\dots `, "⋯", `\cdots `, "⋮", `\vdots `, "⋱", `\ddots `, "°", `^\circ `, "−", "-",
)

func mapMathUnicode(text string) string {
	return mathSymbolReplacer.Replace(text)
}
