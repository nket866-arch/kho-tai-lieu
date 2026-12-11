package library

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type editContentResponse struct {
	Editable   bool   `json:"editable"`
	Mode       string `json:"mode"`
	Content    string `json:"content"`
	FontFamily string `json:"font_family,omitempty"`
}

func isPlainTextEditable(fileType string) bool {
	switch strings.ToUpper(strings.TrimSpace(fileType)) {
	case "TXT", "MD", "JSON", "XML", "CSV", "TSV", "LOG",
		"YAML", "YML", "INI", "CONF", "SQL", "GO", "JS", "TS",
		"VUE", "HTML", "HTM", "CSS", "PY", "SH", "BAT", "PS1":
		return true
	default:
		return false
	}
}

func isDocumentEditable(fileType string) bool {
	ft := strings.ToUpper(strings.TrimSpace(fileType))
	return ft == "DOCX" || isPlainTextEditable(ft)
}

func handleGetEditableContent(w http.ResponseWriter, r *http.Request, store Store, workspaceID string) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeJSONError(w, http.StatusBadRequest, "thiếu mã tài liệu")
		return
	}

	doc, err := store.GetDocumentByID(r.Context(), workspaceID, id)
	if err != nil {
		if errors.Is(err, ErrDocumentNotFound) {
			writeJSONError(w, http.StatusNotFound, "không tìm thấy tài liệu")
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "không thể đọc thông tin tài liệu")
		return
	}

	ft := strings.ToUpper(strings.TrimSpace(doc.FileType))
	if !isDocumentEditable(ft) {
		writeJSON(w, http.StatusOK, editContentResponse{Editable: false, Mode: "unsupported"})
		return
	}

	localPath, cleanup, err := store.OpenLocalFile(r.Context(), doc)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "không tìm thấy tệp tài liệu")
		return
	}
	defer cleanup()

	if isPlainTextEditable(ft) {
		raw, readErr := os.ReadFile(localPath)
		if readErr != nil {
			writeJSONError(w, http.StatusInternalServerError, "không thể đọc nội dung tệp")
			return
		}
		writeJSON(w, http.StatusOK, editContentResponse{
			Editable: true,
			Mode:     "text",
			Content:  string(raw),
		})
		return
	}

	// DOCX -> editable HTML
	htmlContent, fontFamily, convErr := docxToEditableHTML(localPath)
	if convErr != nil {
		writeJSONError(w, http.StatusInternalServerError, "không thể trích xuất nội dung DOCX để chỉnh sửa")
		return
	}
	writeJSON(w, http.StatusOK, editContentResponse{
		Editable:   true,
		Mode:       "html",
		Content:    htmlContent,
		FontFamily: fontFamily,
	})
}

func handleSaveDocumentContent(w http.ResponseWriter, r *http.Request, store Store, converter *OfficeConverter, workspaceID string) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeJSONError(w, http.StatusBadRequest, "thiếu mã tài liệu")
		return
	}

	doc, err := store.GetDocumentByID(r.Context(), workspaceID, id)
	if err != nil {
		if errors.Is(err, ErrDocumentNotFound) {
			writeJSONError(w, http.StatusNotFound, "không tìm thấy tài liệu")
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "không thể đọc thông tin tài liệu")
		return
	}

	ft := strings.ToUpper(strings.TrimSpace(doc.FileType))
	if !isDocumentEditable(ft) {
		writeJSONError(w, http.StatusBadRequest, "định dạng tệp này chưa hỗ trợ chỉnh sửa trực tiếp")
		return
	}

	var req struct {
		Content string `json:"content"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8<<20)).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "dữ liệu nội dung không hợp lệ")
		return
	}

	tempDir, err := os.MkdirTemp("", "kho-edit-*")
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "không thể tạo tệp tạm để lưu")
		return
	}
	defer os.RemoveAll(tempDir)

	var updatedPath string
	if isPlainTextEditable(ft) {
		updatedPath = filepath.Join(tempDir, "edited.txt")
		if err := os.WriteFile(updatedPath, []byte(req.Content), 0o600); err != nil {
			writeJSONError(w, http.StatusInternalServerError, "không thể ghi nội dung tệp")
			return
		}
	} else {
		updatedPath = filepath.Join(tempDir, "edited.docx")
		var saved bool
		if origPath, cleanup, openErr := store.OpenLocalFile(r.Context(), doc); openErr == nil {
			if patchErr := patchDOCXInPlace(origPath, req.Content, updatedPath); patchErr == nil {
				saved = true
			}
			cleanup()
		}
		if !saved {
			if err := htmlToDOCX(r.Context(), converter, req.Content, updatedPath); err != nil {
				writeJSONError(w, http.StatusInternalServerError, "không thể lưu thành tệp DOCX: "+err.Error())
				return
			}
		}
	}

	updatedDoc, err := store.UpdateDocumentContent(r.Context(), workspaceID, id, updatedPath)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "không thể cập nhật tài liệu: "+err.Error())
		return
	}

	// Xóa cache PDF xem trước cũ để lần xem lại render nội dung mới nhất.
	if converter != nil && converter.previewsDir != "" {
		if matches, globErr := filepath.Glob(filepath.Join(converter.previewsDir, id+"_*.pdf")); globErr == nil {
			for _, p := range matches {
				_ = os.Remove(p)
			}
		}
	}

	writeJSON(w, http.StatusOK, updatedDoc)
}

func readZipEntryBytes(zr *zip.Reader, name string, maxBytes int64) ([]byte, bool) {
	for _, f := range zr.File {
		if f.Name == name {
			rc, err := f.Open()
			if err != nil {
				return nil, false
			}
			data, readErr := io.ReadAll(io.LimitReader(rc, maxBytes))
			_ = rc.Close()
			if readErr != nil {
				return nil, false
			}
			return data, true
		}
	}
	return nil, false
}

func sanitizeCSSFontName(name string) string {
	var sb strings.Builder
	for _, r := range strings.TrimSpace(name) {
		if r == '\'' || r == '"' || r == ';' || r == '<' || r == '>' || r == '\\' {
			continue
		}
		sb.WriteRune(r)
	}
	return strings.TrimSpace(sb.String())
}

func resolveDOCXRFont(attrs []xml.Attr, themeMajor, themeMinor string) string {
	var ascii, hAnsi, cs, asciiTheme, hAnsiTheme string
	for _, a := range attrs {
		switch a.Name.Local {
		case "ascii":
			ascii = strings.TrimSpace(a.Value)
		case "hAnsi":
			hAnsi = strings.TrimSpace(a.Value)
		case "cs":
			cs = strings.TrimSpace(a.Value)
		case "asciiTheme":
			asciiTheme = strings.TrimSpace(a.Value)
		case "hAnsiTheme":
			hAnsiTheme = strings.TrimSpace(a.Value)
		}
	}
	for _, cand := range []string{hAnsi, ascii, cs} {
		if cand != "" {
			return sanitizeCSSFontName(cand)
		}
	}
	for _, themeAttr := range []string{hAnsiTheme, asciiTheme} {
		lower := strings.ToLower(themeAttr)
		if strings.HasPrefix(lower, "major") && themeMajor != "" {
			return themeMajor
		}
		if strings.HasPrefix(lower, "minor") && themeMinor != "" {
			return themeMinor
		}
	}
	return ""
}

func extractDOCXThemeFonts(zr *zip.Reader) (majorFont, minorFont string) {
	themeXML, ok := readZipEntryBytes(zr, "word/theme/theme1.xml", 2<<20)
	if !ok {
		return "", ""
	}
	dec := xml.NewDecoder(bytes.NewReader(themeXML))
	inMajor, inMinor := false, false
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "majorFont":
				inMajor = true
			case "minorFont":
				inMinor = true
			case "latin":
				for _, a := range t.Attr {
					if a.Name.Local == "typeface" {
						tf := sanitizeCSSFontName(a.Value)
						if inMajor && majorFont == "" {
							majorFont = tf
						} else if inMinor && minorFont == "" {
							minorFont = tf
						}
					}
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "majorFont":
				inMajor = false
			case "minorFont":
				inMinor = false
			}
		}
	}
	return majorFont, minorFont
}

func extractDOCXStylesFonts(zr *zip.Reader, themeMajor, themeMinor string) (defaultFont string, styleFonts map[string]string) {
	styleFonts = make(map[string]string)
	stylesXML, ok := readZipEntryBytes(zr, "word/styles.xml", 4<<20)
	if !ok {
		return themeMinor, styleFonts
	}

	dec := xml.NewDecoder(bytes.NewReader(stylesXML))
	inDocDefaults := false
	curStyleID := ""
	curStyleDefault := false
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "docDefaults":
				inDocDefaults = true
			case "style":
				curStyleID = ""
				curStyleDefault = false
				isPara := false
				for _, a := range t.Attr {
					switch a.Name.Local {
					case "type":
						isPara = strings.EqualFold(a.Value, "paragraph")
					case "styleId":
						curStyleID = a.Value
					case "default":
						curStyleDefault = a.Value == "1" || strings.EqualFold(a.Value, "true")
					}
				}
				if !isPara {
					curStyleID = ""
					curStyleDefault = false
				}
			case "rFonts":
				font := resolveDOCXRFont(t.Attr, themeMajor, themeMinor)
				if font != "" {
					if inDocDefaults && defaultFont == "" {
						defaultFont = font
					}
					if curStyleID != "" {
						styleFonts[curStyleID] = font
						if curStyleDefault || strings.EqualFold(curStyleID, "Normal") {
							defaultFont = font
						}
					}
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "docDefaults":
				inDocDefaults = false
			case "style":
				curStyleID = ""
				curStyleDefault = false
			}
		}
	}
	if defaultFont == "" {
		defaultFont = themeMinor
	}
	return defaultFont, styleFonts
}

// docxToEditableHTML đọc word/document.xml và chuyển thành HTML sạch để chỉnh sửa,
// đồng thời trích xuất kiểu chữ gốc của văn bản.
func docxToEditableHTML(docxPath string) (string, string, error) {
	zr, err := zip.OpenReader(docxPath)
	if err != nil {
		return "", "", err
	}
	defer zr.Close()

	docXML, ok := readZipEntryBytes(&zr.Reader, "word/document.xml", 8<<20)
	if !ok || len(docXML) == 0 {
		return "<p></p>", "", nil
	}

	themeMajor, themeMinor := extractDOCXThemeFonts(&zr.Reader)
	defaultFont, styleFonts := extractDOCXStylesFonts(&zr.Reader, themeMajor, themeMinor)

	type docxParagraph struct {
		tag       string
		styleID   string
		align     string
		isLi      bool
		runs      strings.Builder
		firstFont string
	}

	decoder := xml.NewDecoder(bytes.NewReader(docXML))
	var blocks []docxParagraph
	var cur *docxParagraph
	inRun := false
	inRunProps := false
	inParaProps := false
	inText := false
	runBold := false
	runItalic := false
	runUnderline := false
	runFont := ""
	runSizeHalfPt := 0
	firstDocFont := ""

	flushList := func(out *strings.Builder, inList *bool) {
		if *inList {
			out.WriteString("</ul>")
			*inList = false
		}
	}

	for {
		tok, err := decoder.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "p":
				cur = &docxParagraph{tag: "p"}
			case "pPr":
				if cur != nil {
					inParaProps = true
				}
			case "pStyle":
				if cur != nil && inParaProps {
					for _, a := range t.Attr {
						if a.Name.Local == "val" {
							cur.styleID = a.Value
							v := strings.ToLower(a.Value)
							switch {
							case strings.Contains(v, "heading1") || v == "title" || v == "1":
								cur.tag = "h1"
							case strings.Contains(v, "heading2") || v == "subtitle" || v == "2":
								cur.tag = "h2"
							case strings.Contains(v, "heading3") || v == "3":
								cur.tag = "h3"
							}
						}
					}
				}
			case "numPr":
				if cur != nil && inParaProps {
					cur.isLi = true
				}
			case "jc":
				if cur != nil && inParaProps {
					for _, a := range t.Attr {
						if a.Name.Local == "val" {
							switch strings.ToLower(a.Value) {
							case "center":
								cur.align = "center"
							case "right":
								cur.align = "right"
							case "both", "justify":
								cur.align = "justify"
							}
						}
					}
				}
			case "r":
				if cur != nil {
					inRun = true
					runBold = false
					runItalic = false
					runUnderline = false
					runFont = ""
					runSizeHalfPt = 0
				}
			case "rPr":
				if inRun {
					inRunProps = true
				}
			case "rFonts":
				if inRunProps {
					if font := resolveDOCXRFont(t.Attr, themeMajor, themeMinor); font != "" {
						runFont = font
						if firstDocFont == "" {
							firstDocFont = font
						}
					}
				}
			case "sz":
				if inRunProps {
					for _, a := range t.Attr {
						if a.Name.Local == "val" {
							if n, convErr := strconv.Atoi(strings.TrimSpace(a.Value)); convErr == nil && n > 0 {
								runSizeHalfPt = n
							}
						}
					}
				}
			case "b":
				if inRunProps {
					val := "true"
					for _, a := range t.Attr {
						if a.Name.Local == "val" {
							val = a.Value
						}
					}
					runBold = val != "0" && strings.ToLower(val) != "false"
				}
			case "i":
				if inRunProps {
					val := "true"
					for _, a := range t.Attr {
						if a.Name.Local == "val" {
							val = a.Value
						}
					}
					runItalic = val != "0" && strings.ToLower(val) != "false"
				}
			case "u":
				if inRunProps {
					val := "single"
					for _, a := range t.Attr {
						if a.Name.Local == "val" {
							val = a.Value
						}
					}
					runUnderline = strings.ToLower(val) != "none" && val != "0"
				}
			case "t":
				if inRun {
					inText = true
				}
			case "tab":
				if cur != nil && inRun {
					cur.runs.WriteString("&nbsp;&nbsp;&nbsp;&nbsp;")
				}
			case "br":
				if cur != nil && inRun {
					cur.runs.WriteString("<br>")
				}
			}
		case xml.CharData:
			if cur != nil && inText {
				escaped := html.EscapeString(string(t))
				effectiveFont := runFont
				if effectiveFont == "" && cur.styleID != "" {
					effectiveFont = styleFonts[cur.styleID]
				}
				if effectiveFont != "" && cur.firstFont == "" {
					cur.firstFont = effectiveFont
				}

				if runBold {
					escaped = "<strong>" + escaped + "</strong>"
				}
				if runItalic {
					escaped = "<em>" + escaped + "</em>"
				}
				if runUnderline {
					escaped = "<u>" + escaped + "</u>"
				}

				var spanStyles []string
				if effectiveFont != "" {
					spanStyles = append(spanStyles, fmt.Sprintf("font-family:'%s',sans-serif", effectiveFont))
				}
				if runSizeHalfPt > 0 {
					pt := float64(runSizeHalfPt) / 2.0
					if pt == float64(int(pt)) {
						spanStyles = append(spanStyles, fmt.Sprintf("font-size:%dpt", int(pt)))
					} else {
						spanStyles = append(spanStyles, fmt.Sprintf("font-size:%.1fpt", pt))
					}
				}
				if len(spanStyles) > 0 {
					escaped = `<span style="` + strings.Join(spanStyles, ";") + `">` + escaped + `</span>`
				}
				cur.runs.WriteString(escaped)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inText = false
			case "rPr":
				inRunProps = false
			case "r":
				inRun = false
			case "pPr":
				inParaProps = false
			case "p":
				if cur != nil {
					blocks = append(blocks, *cur)
					cur = nil
				}
			}
		}
	}

	if defaultFont == "" {
		defaultFont = firstDocFont
	}

	var out strings.Builder
	inList := false
	for idx, b := range blocks {
		inner := b.runs.String()
		pAttr := fmt.Sprintf(` data-p="%d"`, idx)
		if b.isLi {
			if !inList {
				out.WriteString("<ul>")
				inList = true
			}
			out.WriteString("<li" + pAttr + ">")
			out.WriteString(inner)
			out.WriteString("</li>")
			continue
		}
		flushList(&out, &inList)
		if inner == "" {
			out.WriteString("<p" + pAttr + "><br></p>")
			continue
		}
		styleAttr := ""
		if b.align != "" {
			styleAttr = fmt.Sprintf(` style="text-align:%s"`, b.align)
		}
		out.WriteString("<" + b.tag + pAttr + styleAttr + ">")
		out.WriteString(inner)
		out.WriteString("</" + b.tag + ">")
	}
	flushList(&out, &inList)

	res := out.String()
	if strings.TrimSpace(res) == "" {
		return "<p></p>", defaultFont, nil
	}
	return res, defaultFont, nil
}

// htmlToDOCX chuyển HTML đã chỉnh sửa thành file .docx (ưu tiên LibreOffice, fallback thuần Go).
func htmlToDOCX(parentCtx context.Context, converter *OfficeConverter, bodyHTML string, targetDOCXPath string) error {
	if sofficePath, err := ResolveSofficePath(); err == nil && sofficePath != "" {
		if convErr := htmlToDOCXViaLibreOffice(parentCtx, sofficePath, bodyHTML, targetDOCXPath); convErr == nil {
			return nil
		}
	}
	return htmlToDOCXPureGo(bodyHTML, targetDOCXPath)
}

func htmlToDOCXViaLibreOffice(parentCtx context.Context, sofficePath string, bodyHTML string, targetDOCXPath string) error {
	tempDir, err := os.MkdirTemp("", "kho-html2docx-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tempDir)

	profileDir := filepath.Join(tempDir, "profile")
	outDir := filepath.Join(tempDir, "out")
	if err := os.MkdirAll(profileDir, 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}

	htmlPath := filepath.Join(tempDir, "doc.html")
	fullHTML := `<!DOCTYPE html><html><head><meta charset="utf-8"><style>body{font-family:"Times New Roman",serif;font-size:13pt;line-height:1.45;}h1{font-size:18pt;}h2{font-size:15pt;}h3{font-size:13.5pt;}p{margin:0 0 8pt 0;}</style></head><body>` + bodyHTML + `</body></html>`
	if err := os.WriteFile(htmlPath, []byte(fullHTML), 0o600); err != nil {
		return err
	}

	profileURL := "file:///" + strings.TrimPrefix(filepath.ToSlash(profileDir), "/")
	if _, err := url.Parse(profileURL); err != nil {
		profileURL = "file:///" + filepath.ToSlash(profileDir)
	}

	ctx, cancel := context.WithTimeout(parentCtx, 30*time.Second)
	defer cancel()

	cmd := exec.CommandContext(
		ctx,
		sofficePath,
		"-env:UserInstallation="+profileURL,
		"--headless",
		"--norestore",
		"--invisible",
		"--convert-to",
		"docx",
		"--outdir",
		outDir,
		htmlPath,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("soffice html->docx failed (%v): %s", err, strings.TrimSpace(string(out)))
	}

	generated := filepath.Join(outDir, "doc.docx")
	if _, err := os.Stat(generated); err != nil {
		matches, _ := filepath.Glob(filepath.Join(outDir, "*.docx"))
		if len(matches) == 0 {
			return fmt.Errorf("không tìm thấy file docx sau khi chuyển đổi")
		}
		generated = matches[0]
	}
	return copyFile(generated, targetDOCXPath)
}

var htmlBlockTagRe = regexp.MustCompile(`(?is)<(h[1-3]|p|li|div)[^>]*>(.*?)</(?:h[1-3]|p|li|div)>|<br\s*/?>`)
var htmlStripTagRe = regexp.MustCompile(`<[^>]+>`)

func htmlToDOCXPureGo(bodyHTML string, targetDOCXPath string) error {
	var paragraphs []string
	matches := htmlBlockTagRe.FindAllStringSubmatch(bodyHTML, -1)
	if len(matches) == 0 {
		plain := strings.TrimSpace(html.UnescapeString(htmlStripTagRe.ReplaceAllString(bodyHTML, "")))
		paragraphs = strings.Split(plain, "\n")
	} else {
		for _, m := range matches {
			inner := m[2]
			if m[1] == "li" {
				inner = "• " + inner
			}
			inner = strings.ReplaceAll(inner, "<br>", "\n")
			inner = strings.ReplaceAll(inner, "<br/>", "\n")
			plain := html.UnescapeString(htmlStripTagRe.ReplaceAllString(inner, ""))
			for _, line := range strings.Split(plain, "\n") {
				paragraphs = append(paragraphs, line)
			}
		}
	}

	var docBody strings.Builder
	for _, p := range paragraphs {
		var escBuf bytes.Buffer
		_ = xml.EscapeText(&escBuf, []byte(p))
		docBody.WriteString(`<w:p><w:r><w:t xml:space="preserve">`)
		docBody.WriteString(escBuf.String())
		docBody.WriteString(`</w:t></w:r></w:p>`)
	}

	documentXML := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>` +
		docBody.String() +
		`<w:sectPr/></w:body></w:document>`

	contentTypesXML := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
		`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
		`<Default Extension="xml" ContentType="application/xml"/>` +
		`<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>` +
		`</Types>`

	relsXML := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>` +
		`</Relationships>`

	f, err := os.Create(targetDOCXPath)
	if err != nil {
		return err
	}
	defer f.Close()

	zw := zip.NewWriter(f)
	files := map[string]string{
		"[Content_Types].xml": contentTypesXML,
		"_rels/.rels":         relsXML,
		"word/document.xml":   documentXML,
	}
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			return err
		}
		if _, err := io.WriteString(w, content); err != nil {
			return err
		}
	}
	return zw.Close()
}

type htmlEditedBlock struct {
	origIdx int
	plain   string
}

var htmlEditedBlockRe = regexp.MustCompile(`(?is)<(h[1-3]|p|li|div)([^>]*)>(.*?)</(?:h[1-3]|p|li|div)>`)
var htmlDataPRe = regexp.MustCompile(`data-p=["'](\d+)["']`)

func parseEditedHTMLBlocks(bodyHTML string) []htmlEditedBlock {
	matches := htmlEditedBlockRe.FindAllStringSubmatch(bodyHTML, -1)
	if len(matches) == 0 {
		plain := html.UnescapeString(htmlStripTagRe.ReplaceAllString(bodyHTML, ""))
		if strings.TrimSpace(plain) == "" {
			return nil
		}
		lines := strings.Split(plain, "\n")
		out := make([]htmlEditedBlock, 0, len(lines))
		for _, line := range lines {
			out = append(out, htmlEditedBlock{origIdx: -1, plain: line})
		}
		return out
	}

	out := make([]htmlEditedBlock, 0, len(matches))
	for _, m := range matches {
		attrs := m[2]
		inner := m[3]
		origIdx := -1
		if dp := htmlDataPRe.FindStringSubmatch(attrs); len(dp) > 1 {
			if n, err := strconv.Atoi(dp[1]); err == nil {
				origIdx = n
			}
		}
		inner = strings.ReplaceAll(inner, "<br>", "\n")
		inner = strings.ReplaceAll(inner, "<br/>", "\n")
		inner = strings.ReplaceAll(inner, "&nbsp;", " ")
		plain := html.UnescapeString(htmlStripTagRe.ReplaceAllString(inner, ""))
		subLines := strings.Split(plain, "\n")
		for i, line := range subLines {
			idx := -1
			if i == 0 {
				idx = origIdx
			}
			out = append(out, htmlEditedBlock{origIdx: idx, plain: line})
		}
	}
	return out
}

type xmlParaSpan struct {
	start int
	end   int
	raw   string
	plain string
	open  string
	pPr   string
	rPr   string
}

var xmlPPrRe = regexp.MustCompile(`(?s)<w:pPr\b[^>]*>.*?</w:pPr>|<w:pPr\s*/>`)
var xmlRPrRe = regexp.MustCompile(`(?s)<w:rPr\b[^>]*>.*?</w:rPr>`)
var xmlWTRe = regexp.MustCompile(`(?s)<w:t\b[^>]*>(.*?)</w:t>`)

func findDOCXParagraphSpans(docXML string) []xmlParaSpan {
	var spans []xmlParaSpan
	pos := 0
	for pos < len(docXML) {
		rel := strings.Index(docXML[pos:], "<w:p")
		if rel < 0 {
			break
		}
		start := pos + rel
		after := start + len("<w:p")
		if after >= len(docXML) {
			break
		}
		ch := docXML[after]
		if ch != '>' && ch != ' ' && ch != '\t' && ch != '\r' && ch != '\n' && ch != '/' {
			pos = after
			continue
		}

		// Kiểm tra self-closing <w:p .../>
		gt := strings.IndexByte(docXML[after:], '>')
		if gt < 0 {
			break
		}
		tagEnd := after + gt + 1
		if docXML[tagEnd-2] == '/' {
			spans = append(spans, xmlParaSpan{
				start: start,
				end:   tagEnd,
				raw:   docXML[start:tagEnd],
				open:  "<w:p>",
			})
			pos = tagEnd
			continue
		}

		// Tìm thẻ đóng </w:p> tương ứng (xử lý lồng nhau nếu có)
		depth := 1
		scan := tagEnd
		endPos := -1
		for scan < len(docXML) && depth > 0 {
			nextOpen := strings.Index(docXML[scan:], "<w:p")
			nextClose := strings.Index(docXML[scan:], "</w:p>")
			if nextClose < 0 {
				break
			}
			if nextOpen >= 0 && nextOpen < nextClose {
				cand := scan + nextOpen
				candAfter := cand + len("<w:p")
				if candAfter < len(docXML) {
					c := docXML[candAfter]
					if c == '>' || c == ' ' || c == '\t' || c == '\r' || c == '\n' {
						cGt := strings.IndexByte(docXML[candAfter:], '>')
						if cGt >= 0 && docXML[candAfter+cGt-1] != '/' {
							depth++
						}
					}
				}
				scan = candAfter
				continue
			}
			depth--
			if depth == 0 {
				endPos = scan + nextClose + len("</w:p>")
				break
			}
			scan = scan + nextClose + len("</w:p>")
		}
		if endPos < 0 {
			break
		}

		raw := docXML[start:endPos]
		open := docXML[start:tagEnd]
		pPr := xmlPPrRe.FindString(raw)
		rPr := xmlRPrRe.FindString(raw)
		var plainBuf strings.Builder
		for _, tm := range xmlWTRe.FindAllStringSubmatch(raw, -1) {
			if len(tm) > 1 {
				plainBuf.WriteString(html.UnescapeString(tm[1]))
			}
		}

		spans = append(spans, xmlParaSpan{
			start: start,
			end:   endPos,
			raw:   raw,
			plain: plainBuf.String(),
			open:  open,
			pPr:   pPr,
			rPr:   rPr,
		})
		pos = endPos
	}
	return spans
}

func buildDOCXParagraphXML(openTag, pPr, rPr, plainText string) string {
	if openTag == "" {
		openTag = "<w:p>"
	}
	var esc bytes.Buffer
	_ = xml.EscapeText(&esc, []byte(plainText))
	var sb strings.Builder
	sb.WriteString(openTag)
	sb.WriteString(pPr)
	if plainText != "" {
		sb.WriteString("<w:r>")
		sb.WriteString(rPr)
		sb.WriteString(`<w:t xml:space="preserve">`)
		sb.WriteString(esc.String())
		sb.WriteString("</w:t></w:r>")
	}
	sb.WriteString("</w:p>")
	return sb.String()
}

// patchDOCXInPlace cập nhật nội dung chữ trong word/document.xml nhưng giữ nguyên
// toàn bộ font chữ, cỡ chữ, căn lề, đánh số và các file style/theme gốc của file DOCX.
func patchDOCXInPlace(originalDOCXPath string, bodyHTML string, targetDOCXPath string) error {
	zr, err := zip.OpenReader(originalDOCXPath)
	if err != nil {
		return err
	}
	defer zr.Close()

	var docXMLBytes []byte
	for _, f := range zr.File {
		if f.Name == "word/document.xml" {
			rc, openErr := f.Open()
			if openErr != nil {
				return openErr
			}
			docXMLBytes, err = io.ReadAll(io.LimitReader(rc, 16<<20))
			_ = rc.Close()
			if err != nil {
				return err
			}
			break
		}
	}
	if len(docXMLBytes) == 0 {
		return fmt.Errorf("không tìm thấy word/document.xml")
	}

	docXML := string(docXMLBytes)
	spans := findDOCXParagraphSpans(docXML)
	if len(spans) == 0 {
		return fmt.Errorf("không tìm thấy đoạn văn trong word/document.xml")
	}

	blocks := parseEditedHTMLBlocks(bodyHTML)
	if len(blocks) == 0 {
		return fmt.Errorf("nội dung chỉnh sửa rỗng")
	}

	var newDocXML string
	if strings.Contains(docXML, "<w:tbl") {
		// Nếu tài liệu có bảng, chỉ cập nhật tại chỗ các đoạn có data-p khớp để giữ nguyên cấu trúc bảng.
		blockByIdx := make(map[int]string, len(blocks))
		for _, b := range blocks {
			if b.origIdx >= 0 {
				blockByIdx[b.origIdx] = b.plain
			}
		}
		var out strings.Builder
		cursor := 0
		for idx, sp := range spans {
			out.WriteString(docXML[cursor:sp.start])
			if newPlain, ok := blockByIdx[idx]; ok && newPlain != sp.plain {
				out.WriteString(buildDOCXParagraphXML(sp.open, sp.pPr, sp.rPr, newPlain))
			} else {
				out.WriteString(sp.raw)
			}
			cursor = sp.end
		}
		out.WriteString(docXML[cursor:])
		newDocXML = out.String()
	} else {
		// Thay thế danh sách đoạn văn giữa đoạn đầu và đoạn cuối, giữ nguyên toàn bộ sectPr/header/footer/style.
		defaultRPr := ""
		for _, sp := range spans {
			if sp.rPr != "" {
				defaultRPr = sp.rPr
			}
		}

		var bodyOut strings.Builder
		bodyOut.WriteString(docXML[:spans[0].start])
		lastRPr := defaultRPr
		for _, b := range blocks {
			if b.origIdx >= 0 && b.origIdx < len(spans) {
				sp := spans[b.origIdx]
				if sp.rPr != "" {
					lastRPr = sp.rPr
				}
				if b.plain == sp.plain {
					bodyOut.WriteString(sp.raw)
				} else {
					bodyOut.WriteString(buildDOCXParagraphXML(sp.open, sp.pPr, sp.rPr, b.plain))
				}
			} else {
				bodyOut.WriteString(buildDOCXParagraphXML("<w:p>", "", lastRPr, b.plain))
			}
		}
		bodyOut.WriteString(docXML[spans[len(spans)-1].end:])
		newDocXML = bodyOut.String()
	}

	outFile, err := os.Create(targetDOCXPath)
	if err != nil {
		return err
	}
	defer outFile.Close()

	zw := zip.NewWriter(outFile)
	for _, f := range zr.File {
		w, createErr := zw.Create(f.Name)
		if createErr != nil {
			return createErr
		}
		if f.Name == "word/document.xml" {
			if _, writeErr := io.WriteString(w, newDocXML); writeErr != nil {
				return writeErr
			}
			continue
		}
		rc, openErr := f.Open()
		if openErr != nil {
			return openErr
		}
		_, copyErr := io.Copy(w, rc)
		_ = rc.Close()
		if copyErr != nil {
			return copyErr
		}
	}
	return zw.Close()
}
