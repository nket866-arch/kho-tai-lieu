package library

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

const maxIndexedTextBytes = 1 << 20 // 1 MB văn bản trích xuất tối đa mỗi tài liệu

// ExtractDocumentText trích xuất văn bản thuần túy từ tài liệu để phục vụ tìm kiếm từ khóa.
func ExtractDocumentText(filePath string, fileType string) string {
	ft := strings.ToUpper(strings.TrimSpace(fileType))
	var text string

	switch ft {
	case "DOCX":
		text = extractDOCXText(filePath)
	case "PPTX":
		text = extractPPTXText(filePath)
	case "XLSX":
		text = extractXLSXText(filePath)
	case "ODT", "ODS", "ODP":
		text = extractOpenDocumentText(filePath)
	case "PDF":
		text = extractPDFText(filePath)
	case "TXT", "MD", "JSON", "XML", "CSV", "TSV", "LOG",
		"YAML", "YML", "INI", "CONF", "SQL", "GO", "JS", "TS",
		"VUE", "HTML", "HTM", "CSS", "PY", "SH", "BAT", "PS1":
		text = extractPlainText(filePath)
	default:
		return ""
	}

	text = normalizeWhitespace(text)
	if len(text) > maxIndexedTextBytes {
		text = text[:maxIndexedTextBytes]
		for len(text) > 0 && !utf8.ValidString(text) {
			text = text[:len(text)-1]
		}
	}
	return text
}

func extractPlainText(filePath string) string {
	f, err := os.Open(filePath)
	if err != nil {
		return ""
	}
	defer f.Close()

	buf := make([]byte, maxIndexedTextBytes)
	n, err := io.ReadFull(f, buf)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return ""
	}
	raw := buf[:n]
	if bytes.IndexByte(raw, 0) >= 0 {
		return ""
	}
	for len(raw) > 0 && !utf8.Valid(raw) {
		raw = raw[:len(raw)-1]
	}
	return string(raw)
}

func extractDOCXText(filePath string) string {
	zr, err := zip.OpenReader(filePath)
	if err != nil {
		return ""
	}
	defer zr.Close()

	var sb strings.Builder
	for _, f := range zr.File {
		if f.Name == "word/document.xml" ||
			(strings.HasPrefix(f.Name, "word/header") && strings.HasSuffix(f.Name, ".xml")) ||
			(strings.HasPrefix(f.Name, "word/footer") && strings.HasSuffix(f.Name, ".xml")) {
			if extracted := extractXMLCharData(f); extracted != "" {
				sb.WriteString(extracted)
				sb.WriteByte('\n')
			}
		}
	}
	return sb.String()
}

func extractPPTXText(filePath string) string {
	zr, err := zip.OpenReader(filePath)
	if err != nil {
		return ""
	}
	defer zr.Close()

	var sb strings.Builder
	for _, f := range zr.File {
		if strings.HasPrefix(f.Name, "ppt/slides/slide") && strings.HasSuffix(f.Name, ".xml") {
			if extracted := extractXMLCharData(f); extracted != "" {
				sb.WriteString(extracted)
				sb.WriteByte('\n')
			}
		}
	}
	return sb.String()
}

func extractOpenDocumentText(filePath string) string {
	zr, err := zip.OpenReader(filePath)
	if err != nil {
		return ""
	}
	defer zr.Close()

	for _, f := range zr.File {
		if f.Name == "content.xml" {
			return extractXMLCharData(f)
		}
	}
	return ""
}

func extractXLSXText(filePath string) string {
	zr, err := zip.OpenReader(filePath)
	if err != nil {
		return ""
	}
	defer zr.Close()

	var sb strings.Builder
	for _, f := range zr.File {
		if f.Name == "xl/sharedStrings.xml" ||
			(strings.HasPrefix(f.Name, "xl/worksheets/") && strings.HasSuffix(f.Name, ".xml")) {
			if extracted := extractXMLCharData(f); extracted != "" {
				sb.WriteString(extracted)
				sb.WriteByte('\n')
			}
		}
	}
	return sb.String()
}

func extractXMLCharData(zf *zip.File) string {
	rc, err := zf.Open()
	if err != nil {
		return ""
	}
	defer rc.Close()

	dec := xml.NewDecoder(io.LimitReader(rc, 20<<20))
	var sb strings.Builder
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.CharData:
			s := strings.TrimSpace(string(t))
			if s != "" {
				sb.WriteString(s)
				sb.WriteByte(' ')
			}
		case xml.EndElement:
			if t.Name.Local == "p" || t.Name.Local == "row" || t.Name.Local == "si" {
				sb.WriteByte('\n')
			}
		}
	}
	return sb.String()
}

var pdfTextLiteralRe = regexp.MustCompile(`\(([^()\\]*(?:\\.[^()\\]*)*)\)\s*(?:Tj|TJ|'|")`)

func extractPDFText(filePath string) string {
	// Ưu tiên pdftotext (poppler-utils trên Linux/Render hoặc nếu có trên PATH).
	if pdftotextPath, err := exec.LookPath("pdftotext"); err == nil {
		cmd := exec.Command(pdftotextPath, "-enc", "UTF-8", "-q", filePath, "-")
		if out, runErr := cmd.Output(); runErr == nil && len(out) > 0 {
			return string(out)
		}
	}

	// Thử chuyển tạm qua LibreOffice nếu có, hoặc tách chuỗi văn bản cơ bản trong PDF.
	data, err := os.ReadFile(filePath)
	if err != nil {
		return ""
	}
	if len(data) > 8<<20 {
		data = data[:8<<20]
	}

	matches := pdfTextLiteralRe.FindAllSubmatch(data, -1)
	if len(matches) == 0 {
		return ""
	}
	var sb strings.Builder
	for _, m := range matches {
		if len(m) > 1 {
			cleaned := strings.ReplaceAll(string(m[1]), `\(`, "(")
			cleaned = strings.ReplaceAll(cleaned, `\)`, ")")
			cleaned = strings.ReplaceAll(cleaned, `\\`, `\`)
			sb.WriteString(cleaned)
			sb.WriteByte(' ')
		}
	}
	return sb.String()
}

func normalizeWhitespace(s string) string {
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) > 0 {
			out = append(out, strings.Join(fields, " "))
		}
	}
	return strings.Join(out, "\n")
}

// Unused import guard for filepath in case future extractors use extension checks.
var _ = filepath.Ext
