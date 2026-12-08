package wordread

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
)

func buildTestDOCXZip(t *testing.T, entries []struct{ name, body string }, rawEntries map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		w, err := zw.Create(e.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(e.body)); err != nil {
			t.Fatal(err)
		}
	}
	for name, data := range rawEntries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func samplePNGBytes(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(0, 0, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestWordToMarkdownRejectsDTDAndDuplicateDocumentXML(t *testing.T) {
	dtdDoc := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE foo [ <!ENTITY xxe "bad"> ]>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:body><w:p><w:r><w:t>Hello</w:t></w:r></w:p></w:body>
</w:document>`
	rawDTD := buildTestDOCXZip(t, []struct{ name, body string }{
		{"word/document.xml", dtdDoc},
	}, nil)
	if _, err := ToMarkdown(context.Background(), bytes.NewReader(rawDTD), int64(len(rawDTD)), 4096, nil); !errors.Is(err, ErrDocument) {
		t.Fatalf("expected ErrDocument for DOCTYPE directive, got %v", err)
	}

	validDoc := `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>ok</w:t></w:r></w:p></w:body></w:document>`
	rawDup := buildTestDOCXZip(t, []struct{ name, body string }{
		{"word/document.xml", validDoc},
		{"word/document.xml", validDoc},
	}, nil)
	if _, err := ToMarkdown(context.Background(), bytes.NewReader(rawDup), int64(len(rawDup)), 4096, nil); !errors.Is(err, ErrDocument) {
		t.Fatalf("expected ErrDocument for duplicate word/document.xml, got %v", err)
	}
}

func TestWordToMarkdownTruncationStopsImagePersistence(t *testing.T) {
	imgBytes := samplePNGBytes(t)
	rels := `<?xml version="1.0" encoding="UTF-8"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="media/img1.png"/>
  <Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="media/img2.png"/>
</Relationships>`
	drawing := func(rID string) string {
		return `<w:p><w:r><w:drawing><a:blip xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" r:embed="` + rID + `"/></w:drawing></w:r></w:p>`
	}
	docXML := `<?xml version="1.0" encoding="UTF-8"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:body>
    ` + drawing("rId1") + `
    <w:p><w:r><w:t>` + strings.Repeat("A", 300) + `</w:t></w:r></w:p>
    ` + drawing("rId2") + `
  </w:body>
</w:document>`
	raw := buildTestDOCXZip(t, []struct{ name, body string }{
		{"word/document.xml", docXML},
		{"word/_rels/document.xml.rels", rels},
	}, map[string][]byte{
		"word/media/img1.png": imgBytes,
		"word/media/img2.png": imgBytes,
	})

	savedNames := []string{}
	res, err := ToMarkdown(context.Background(), bytes.NewReader(raw), int64(len(raw)), 120, func(filename string, data []byte) (string, string, error) {
		savedNames = append(savedNames, filename)
		return "material:" + filename, "", nil
	})
	if err != nil {
		t.Fatalf("ToMarkdown: %v", err)
	}
	if !res.Truncated {
		t.Fatalf("expected Truncated=true")
	}
	if len(savedNames) != 1 || savedNames[0] != "word-figure-01.png" {
		t.Fatalf("expected only 1 image (word-figure-01.png) to be persisted before truncation, got %v", savedNames)
	}
}
