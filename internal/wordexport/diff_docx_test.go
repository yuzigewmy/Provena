package wordexport

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"strings"
	"testing"
	"time"
)

func TestExportTrackChangesDOCXProducesValidOOXMLRevisionsAndComments(t *testing.T) {
	oldMD := "# 复杂网络同步研究\n\n我们的实验首次证明了模块度 Q 较高。\n"
	newMD := "# 复杂网络同步研究\n\n实证分析表明模块度 Q 显著高于度保持零模型（z = 18.7）。\n"

	data, err := ExportTrackChangesDOCX(oldMD, newMD, DiffDocxOptions{
		Title:     "修订留痕对比稿",
		Author:    "Provena Reviewer",
		Timestamp: time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC),
		OldLabel:  "v1",
		NewLabel:  "v2",
		Comments: []DiffComment{
			{Line: 3, Category: "prose_only", Author: "Blind Reviewer", Text: "去除绝对化动词并补充零模型 z-score。"},
		},
	})
	if err != nil {
		t.Fatalf("ExportTrackChangesDOCX failed: %v", err)
	}

	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("output is not a valid zip: %v", err)
	}
	entries := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(rc)
		_ = rc.Close()
		entries[f.Name] = string(raw)
		// Every XML part must parse cleanly.
		if strings.HasSuffix(f.Name, ".xml") || strings.HasSuffix(f.Name, ".rels") {
			dec := xml.NewDecoder(bytes.NewReader(raw))
			for {
				if _, err := dec.Token(); err != nil {
					if err == io.EOF {
						break
					}
					t.Fatalf("invalid XML in %s: %v", f.Name, err)
				}
			}
		}
	}

	docXML := entries["word/document.xml"]
	if !strings.Contains(docXML, "<w:ins ") || !strings.Contains(docXML, "<w:del ") {
		t.Fatalf("expected <w:ins> and <w:del> track changes in document.xml:\n%s", docXML)
	}
	if !strings.Contains(docXML, "<w:commentRangeStart ") || !strings.Contains(docXML, "<w:commentReference ") {
		t.Fatalf("expected comment range markers in document.xml:\n%s", docXML)
	}
	commentsXML := entries["word/comments.xml"]
	if !strings.Contains(commentsXML, "[prose_only]") || !strings.Contains(commentsXML, "z-score") {
		t.Fatalf("expected review ticket comment in word/comments.xml:\n%s", commentsXML)
	}
}
