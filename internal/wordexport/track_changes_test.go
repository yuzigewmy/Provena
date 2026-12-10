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

func TestExportTrackChangesDOCXProducesValidOOXMLInsDelAndComments(t *testing.T) {
	before := "# 高阶网络同步\n\n## 引言\n\n近年来随着复杂网络飞速发展，实验证明了模块度 Q=0.41。\n\n## 结论\n\n该方法全面有效。\n"
	after := "# 高阶网络同步\n\n## 引言\n\n针对高阶单纯复形耦合瓶颈，实验表明模块度 Q=0.41（z=18.7）。\n\n## 结论\n\n该方法在稀疏度区间内保持鲁棒同步。\n"

	docxBytes, err := ExportTrackChangesDOCX(before, after, TrackChangesOptions{
		Author:    "Provena Reviewer",
		Timestamp: time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC),
		Comments: []TrackComment{
			{
				TicketID: "T1",
				Category: "prose_only",
				Line:     5,
				Quote:    "实验表明模块度",
				Author:   "Codex Blind Reviewer",
				Text:     "已移除防御性空洞开头并将『证明了』校准为『实验表明』。",
			},
		},
	})
	if err != nil {
		t.Fatalf("ExportTrackChangesDOCX failed: %v", err)
	}
	if len(docxBytes) < 512 {
		t.Fatalf("unexpectedly small docx archive: %d bytes", len(docxBytes))
	}

	zr, err := zip.NewReader(bytes.NewReader(docxBytes), int64(len(docxBytes)))
	if err != nil {
		t.Fatalf("open docx zip: %v", err)
	}

	files := make(map[string]string, len(zr.File))
	for _, zf := range zr.File {
		rc, openErr := zf.Open()
		if openErr != nil {
			t.Fatalf("open %s: %v", zf.Name, openErr)
		}
		raw, readErr := io.ReadAll(rc)
		_ = rc.Close()
		if readErr != nil {
			t.Fatalf("read %s: %v", zf.Name, readErr)
		}
		// Verify every XML entry inside the .docx is strictly well-formed XML!
		dec := xml.NewDecoder(bytes.NewReader(raw))
		for {
			_, tokErr := dec.Token()
			if tokErr == io.EOF {
				break
			}
			if tokErr != nil {
				t.Fatalf("malformed XML in %s: %v\n%s", zf.Name, tokErr, string(raw))
			}
		}
		files[zf.Name] = string(raw)
	}

	docXML := files["word/document.xml"]
	if !strings.Contains(docXML, "<w:ins ") || !strings.Contains(docXML, "<w:del ") || !strings.Contains(docXML, "<w:delText") {
		t.Fatalf("expected <w:ins> and <w:del>/<w:delText> in word/document.xml:\n%s", docXML)
	}
	if !strings.Contains(docXML, `<w:commentRangeStart w:id="1"/>`) || !strings.Contains(docXML, `<w:commentReference w:id="1"/>`) {
		t.Fatalf("expected comment range anchors in word/document.xml:\n%s", docXML)
	}
	if !strings.Contains(files["word/settings.xml"], "<w:trackRevisions/>") {
		t.Fatalf("expected <w:trackRevisions/> in word/settings.xml")
	}
	if !strings.Contains(files["word/comments.xml"], "[T1 · prose_only]") {
		t.Fatalf("expected ticket metadata in word/comments.xml:\n%s", files["word/comments.xml"])
	}
}
