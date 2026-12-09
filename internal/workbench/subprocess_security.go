package workbench

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"path"
	"strings"
)

const (
	ooxmlHyperlinkRelType = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink"
	maxOOXMLPartBytes     = 32 << 20
	maxOOXMLRelsBytes     = 4 << 20
)

var baseSubprocessEnvAllowlist = map[string]struct{}{
	"PATH":                  {},
	"PATHEXT":               {},
	"SYSTEMROOT":            {},
	"SYSTEMDRIVE":           {},
	"WINDIR":                {},
	"COMSPEC":               {},
	"TEMP":                  {},
	"TMP":                   {},
	"TMPDIR":                {},
	"HOME":                  {},
	"USERPROFILE":           {},
	"HOMEDRIVE":             {},
	"HOMEPATH":              {},
	"APPDATA":               {},
	"LOCALAPPDATA":          {},
	"PROGRAMDATA":           {},
	"PROGRAMFILES":          {},
	"PROGRAMFILES(X86)":     {},
	"COMMONPROGRAMFILES":    {},
	"COMMONPROGRAMFILES(X86)": {},
	"LANG":                  {},
	"LANGUAGE":              {},
	"LC_ALL":                {},
	"LC_CTYPE":              {},
	"OS":                    {},
	"PROCESSOR_ARCHITECTURE": {},
	"USERNAME":              {},
	"USERDOMAIN":            {},
	"COMPUTERNAME":          {},
	"PUBLIC":                {},
}

var latexSubprocessExtraEnv = []string{
	"TEXMFHOME",
	"TEXMFVAR",
	"TEXMFCONFIG",
	"TEXMFCNF",
	"TEXMFDIST",
	"TEXMFLOCAL",
	"MIKTEX_USERDATA",
	"MIKTEX_USERCONFIG",
	"MIKTEX_USERINSTALL",
	"FONTCONFIG_FILE",
	"FONTCONFIG_PATH",
}

// safeSubprocessEnv constructs a strict allowlist environment for external tools
// (LaTeX, LibreOffice, WPS/Word COM, custom renderers) so provider API keys,
// compute tokens, and push private keys in RESEARCH_* are never inherited.
func safeSubprocessEnv(parent []string, extraAllowed ...string) []string {
	var extra map[string]struct{}
	if len(extraAllowed) > 0 {
		extra = make(map[string]struct{}, len(extraAllowed))
		for _, k := range extraAllowed {
			extra[strings.ToUpper(k)] = struct{}{}
		}
	}
	env := make([]string, 0, len(baseSubprocessEnvAllowlist)+len(extraAllowed))
	for _, entry := range parent {
		name, _, ok := strings.Cut(entry, "=")
		if !ok || name == "" {
			continue
		}
		upper := strings.ToUpper(name)
		if strings.HasPrefix(upper, "RESEARCH_") {
			continue
		}
		if _, ok := baseSubprocessEnvAllowlist[upper]; ok {
			env = append(env, entry)
			continue
		}
		if extra != nil {
			if _, ok := extra[upper]; ok {
				env = append(env, entry)
			}
		}
	}
	return env
}

func validateOOXMLFile(filePath string, maxEntries int, maxUncompressed int64, requireDocumentXML bool) error {
	f, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	return validateOOXMLReaderAt(f, info.Size(), maxEntries, maxUncompressed, requireDocumentXML)
}

func validateOOXMLArchive(data []byte, maxEntries int, maxUncompressed int64, requireDocumentXML bool) error {
	return validateOOXMLReaderAt(bytes.NewReader(data), int64(len(data)), maxEntries, maxUncompressed, requireDocumentXML)
}

func validateOOXMLReaderAt(r io.ReaderAt, size int64, maxEntries int, maxUncompressed int64, requireDocumentXML bool) error {
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return errors.New("DOCX 文件不是有效的压缩归档。")
	}
	if len(zr.File) == 0 || len(zr.File) > maxEntries {
		return errors.New("DOCX 归档条目数量超出安全限制。")
	}
	var totalUncompressed int64
	hasDocumentXML := false
	for _, f := range zr.File {
		normalized := strings.ToLower(strings.TrimPrefix(path.Clean("/"+strings.ReplaceAll(f.Name, "\\", "/")), "/"))
		base := path.Base(normalized)
		if base == "vbaproject.bin" || base == "vbadata.xml" || strings.Contains(normalized, "/vbaproject.bin") {
			return errors.New("为保障安全，禁止处理包含 VBA 宏的 DOCX 文件。")
		}
		if normalized == "word/document.xml" {
			hasDocumentXML = true
		}
		uncompressed := int64(f.UncompressedSize64)
		if uncompressed < 0 || uncompressed > maxUncompressed {
			return errors.New("DOCX 内部文件解压体积超出安全限制。")
		}
		if strings.HasSuffix(normalized, ".xml") || strings.HasSuffix(normalized, ".rels") {
			if uncompressed > maxOOXMLPartBytes {
				return errors.New("DOCX 内部 XML 体积超出安全限制。")
			}
		}
		totalUncompressed += uncompressed
		if totalUncompressed > maxUncompressed {
			return errors.New("DOCX 解压总体积超出安全限制。")
		}
		if strings.HasSuffix(normalized, ".rels") {
			if err := inspectOOXMLRels(f); err != nil {
				return err
			}
		}
	}
	if requireDocumentXML && !hasDocumentXML {
		return errors.New("DOCX 缺少主正文结构（word/document.xml）。")
	}
	return nil
}

func inspectOOXMLRels(f *zip.File) error {
	rc, err := f.Open()
	if err != nil {
		return errors.New("无法读取 DOCX 关系清单。")
	}
	defer rc.Close()
	raw, err := io.ReadAll(io.LimitReader(rc, maxOOXMLRelsBytes+1))
	if err != nil {
		return errors.New("无法读取 DOCX 关系清单。")
	}
	if len(raw) > maxOOXMLRelsBytes {
		return errors.New("DOCX 关系清单超出安全大小限制。")
	}
	dec := xml.NewDecoder(bytes.NewReader(raw))
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return errors.New("DOCX 关系清单 XML 格式无效。")
		}
		switch t := tok.(type) {
		case xml.Directive:
			return errors.New("DOCX 关系清单不允许包含 DTD/外部实体声明。")
		case xml.StartElement:
			if !strings.EqualFold(t.Name.Local, "Relationship") {
				continue
			}
			var relType, targetMode string
			for _, attr := range t.Attr {
				switch strings.ToLower(attr.Name.Local) {
				case "type":
					relType = strings.TrimSpace(attr.Value)
				case "targetmode":
					targetMode = strings.TrimSpace(attr.Value)
				}
			}
			if strings.EqualFold(targetMode, "external") && !strings.EqualFold(relType, ooxmlHyperlinkRelType) {
				return errors.New("为保障安全，禁止处理包含外部模板或外部资源引用的 DOCX 文件。")
			}
		}
	}
}
