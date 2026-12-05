package wordread

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestExcerptReadsWordBodyInOrder(t *testing.T) {
	for _, ns := range []string{
		"http://schemas.openxmlformats.org/wordprocessingml/2006/main",
		"http://purl.oclc.org/ooxml/wordprocessingml/main",
	} {
		t.Run(ns, func(t *testing.T) {
			xml := `<w:document xmlns:w="` + ns + `" xmlns:r="urn:relationship"><w:body>
<w:p><w:r><w:t xml:space="preserve"> 中文 </w:t><w:tab/><w:t>正文</w:t><w:br/><w:t>续行</w:t><w:cr/><w:t>末行</w:t></w:r>
<w:del><w:r><w:delText>已删除</w:delText><w:t>删除的文字</w:t></w:r></w:del>
<w:r><w:drawing><w:p><w:r><w:t>图片内文字</w:t></w:r></w:p></w:drawing></w:r>
<w:hyperlink r:id="external"><w:r><w:t>链接</w:t></w:r></w:hyperlink></w:p>
<w:tbl><w:tr><w:tc><w:p><w:r><w:t>左列</w:t></w:r></w:p></w:tc>
<w:tc><w:tcPr><w:cellDel w:id="1"/></w:tcPr><w:p><w:r><w:t>已删除单元格</w:t></w:r></w:p></w:tc>
<w:tc><w:p><w:r><w:t>右列</w:t></w:r></w:p></w:tc></w:tr>
<w:tr><w:trPr><w:del w:id="2"/></w:trPr><w:tc><w:p><w:r><w:t>已删除行</w:t></w:r></w:p></w:tc></w:tr></w:tbl>
<w:p><w:ins><w:r><w:t>结语</w:t></w:r></w:ins></w:p></w:body></w:document>`
			source := wordZIP(t, xml)
			const want = " 中文 \t正文\n续行\n末行链接\n左列\n右列\n结语"
			for _, tc := range []struct {
				limit     int
				want      string
				truncated bool
			}{
				{len(want) + 10, want, false},
				{len(want), want, false},
				{6, " 中", true}, // The byte limit falls within the second Chinese rune.
			} {
				text, truncated, err := Excerpt(context.Background(), source, source.Size(), tc.limit)
				if err != nil || text != tc.want || truncated != tc.truncated || !utf8.ValidString(text) {
					t.Errorf("limit %d: got %q, %t, %v, want %q, %t, nil", tc.limit, text, truncated, err, tc.want, tc.truncated)
				}
			}
		})
	}
}

func TestPreviewRecordsExplicitPageBreaks(t *testing.T) {
	source := wordZIP(t, `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>
<w:p><w:r><w:t>甲</w:t><w:br w:type="page"/><w:t>乙</w:t><w:lastRenderedPageBreak/><w:t>丙</w:t></w:r></w:p>
<w:p><w:pPr><w:pageBreakBefore/></w:pPr><w:r><w:t>丁</w:t></w:r></w:p>
<w:p><w:pPr><w:pageBreakBefore w:val="false"/></w:pPr><w:r><w:t>戊</w:t><w:br w:type="page"/></w:r></w:p>
</w:body></w:document>`)
	text, truncated, breaks, err := Preview(t.Context(), source, source.Size(), 100)
	if err != nil || truncated || text != "甲\n乙丙\n丁\n戊\n" || len(breaks) != 2 || breaks[0] != len("甲\n") || breaks[1] != len("甲\n乙丙\n") {
		t.Fatalf("unexpected preview: %q %t %v (%v)", text, truncated, breaks, err)
	}
	text, truncated, breaks, err = Preview(t.Context(), source, source.Size(), len("甲\n"))
	if err != nil || !truncated || text != "甲\n" || len(breaks) != 0 {
		t.Fatalf("truncated preview retained an empty section: %q %t %v (%v)", text, truncated, breaks, err)
	}
}

func TestExcerptReportsUnsupportedDamagedAndOversizeDocuments(t *testing.T) {
	const prefix = `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>`
	const suffix = `</w:t></w:r></w:p></w:body></w:document>`
	for _, tc := range []struct {
		name   string
		source *bytes.Reader
	}{
		{"not a ZIP", bytes.NewReader([]byte("ordinary text"))},
		{"wrong XML root", wordZIP(t, `<body>text</body>`)},
		{"malformed tail past the excerpt limit", wordZIP(t, prefix+"valid prefix"+`</broken>`)},
		{"oversize XML", wordZIP(t, prefix+strings.Repeat("a", 16<<20)+suffix)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text, truncated, err := Excerpt(context.Background(), tc.source, tc.source.Size(), 4)
			if !errors.Is(err, ErrDocument) || text != "" || truncated {
				t.Errorf("got %q, %t, %v, want ErrDocument without partial text", text, truncated, err)
			}
		})
	}
}

func TestExcerptHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := Excerpt(ctx, bytes.NewReader(nil), 0, 4); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v, want context.Canceled", err)
	}
}

func wordZIP(t *testing.T, document string) *bytes.Reader {
	t.Helper()
	var buf bytes.Buffer
	archive := zip.NewWriter(&buf)
	add := func(name, content string) {
		member, err := archive.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := member.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	add("word/document.xml", document)
	add("word/header1.xml", "unrelated header")
	add("word/footer1.xml", "unrelated footer")
	add("word/_rels/document.xml.rels", `<Relationship Id="external" TargetMode="External" Target="https://example.invalid/"/>`)
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	return bytes.NewReader(buf.Bytes())
}

func TestToMarkdownImageHandlingAndFallback(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var pngBuf, gifBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatal(err)
	}
	if err := gif.Encode(&gifBuf, img, nil); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	add := func(name string, data []byte) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	add("word/_rels/document.xml.rels", []byte(`<?xml version="1.0" encoding="UTF-8"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Target="/word/media/img1.png"/>
  <Relationship Id="rId2" Target="media/img2.gif"/>
  <Relationship Id="rId3" Target="media/img3.webp"/>
  <Relationship Id="rId4" Target="media/img4.png"/>
</Relationships>`))
	add("word/media/img1.png", pngBuf.Bytes())
	add("word/media/img2.gif", gifBuf.Bytes())
	add("word/media/img3.webp", []byte("RIFFxxxxWEBPVP8 "))
	add("word/media/img4.png", pngBuf.Bytes())
	add("word/document.xml", []byte(`<?xml version="1.0" encoding="UTF-8"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"
  xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"
  xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"
  xmlns:mc="http://schemas.openxmlformats.org/markup-compatibility/2006"
  xmlns:v="urn:schemas-microsoft-com:vml">
  <w:body>
    <w:p><w:r><w:drawing><a:blip r:embed="rId1"/></w:drawing></w:r></w:p>
    <w:p><w:r>
      <mc:AlternateContent>
        <mc:Choice Requires="wps"><w:t></w:t></mc:Choice>
        <mc:Fallback><w:pict><v:shape><v:imagedata id="_x0000_i1" r:id="rId2"/></v:shape></w:pict></mc:Fallback>
      </mc:AlternateContent>
    </w:r></w:p>
    <w:p><w:r><w:drawing><a:blip r:embed="rId3"/></w:drawing></w:r></w:p>
    <w:p><w:r><w:drawing><a:blip r:embed="rId4"/></w:drawing></w:r></w:p>
  </w:body>
</w:document>`))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	var savedNames []string
	res, err := ToMarkdown(context.Background(), bytes.NewReader(buf.Bytes()), int64(buf.Len()), 64<<10, func(filename string, data []byte) (string, string, error) {
		savedNames = append(savedNames, filename)
		if len(savedNames) == 3 {
			return "", "", errors.New("save rejected")
		}
		if _, err := png.Decode(bytes.NewReader(data)); err != nil {
			t.Errorf("saved image %s is not valid PNG: %v", filename, err)
		}
		return "material:mat-" + filename, "", nil
	})
	if err != nil {
		t.Fatalf("ToMarkdown failed: %v", err)
	}
	if res.ImageCount != 2 {
		t.Fatalf("ImageCount = %d, want 2 (only succeeded saves); markdown:\n%s", res.ImageCount, res.Markdown)
	}
	if strings.Join(savedNames, ",") != "word-figure-01.png,word-figure-02.png,word-figure-03.png" {
		t.Fatalf("unexpected saveImage calls: %v", savedNames)
	}
	for _, want := range []string{
		"![图 1](material:mat-word-figure-01.png)",
		"![图 2](material:mat-word-figure-02.png)",
		"［嵌入图形（webp 格式，建议转为 PNG/JPG 后上传）］",
		"［嵌入图形（未通过图片预览校验，建议转为 8 MiB 且 400 万像素以内的静态 PNG/JPG 后上传）］",
	} {
		if !strings.Contains(res.Markdown, want) {
			t.Fatalf("markdown missing %q:\n%s", want, res.Markdown)
		}
	}
}
