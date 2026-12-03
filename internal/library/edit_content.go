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
	"strings"
	"time"
)

type editContentResponse struct {
	Editable bool   `json:"editable"`
	Mode     string `json:"mode"`
	Content  string `json:"content"`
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
	htmlContent, convErr := docxToEditableHTML(localPath)
	if convErr != nil {
		writeJSONError(w, http.StatusInternalServerError, "không thể trích xuất nội dung DOCX để chỉnh sửa")
		return
	}
	writeJSON(w, http.StatusOK, editContentResponse{
		Editable: true,
		Mode:     "html",
		Content:  htmlContent,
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
		if err := htmlToDOCX(r.Context(), converter, req.Content, updatedPath); err != nil {
			writeJSONError(w, http.StatusInternalServerError, "không thể lưu thành tệp DOCX: "+err.Error())
			return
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

// docxToEditableHTML đọc word/document.xml và chuyển thành HTML sạch để chỉnh sửa.
func docxToEditableHTML(docxPath string) (string, error) {
	zr, err := zip.OpenReader(docxPath)
	if err != nil {
		return "", err
	}
	defer zr.Close()

	var docXML []byte
	for _, f := range zr.File {
		if f.Name == "word/document.xml" {
			rc, openErr := f.Open()
			if openErr != nil {
				return "", openErr
			}
			docXML, err = io.ReadAll(io.LimitReader(rc, 8<<20))
			_ = rc.Close()
			if err != nil {
				return "", err
			}
			break
		}
	}
	if len(docXML) == 0 {
		return "<p></p>", nil
	}

	type docxParagraph struct {
		tag   string
		align string
		isLi  bool
		runs  strings.Builder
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
				}
			case "rPr":
				if inRun {
					inRunProps = true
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
				if runBold {
					escaped = "<strong>" + escaped + "</strong>"
				}
				if runItalic {
					escaped = "<em>" + escaped + "</em>"
				}
				if runUnderline {
					escaped = "<u>" + escaped + "</u>"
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

	var out strings.Builder
	inList := false
	for _, b := range blocks {
		inner := b.runs.String()
		if b.isLi {
			if !inList {
				out.WriteString("<ul>")
				inList = true
			}
			out.WriteString("<li>")
			out.WriteString(inner)
			out.WriteString("</li>")
			continue
		}
		flushList(&out, &inList)
		if inner == "" {
			out.WriteString("<p><br></p>")
			continue
		}
		styleAttr := ""
		if b.align != "" {
			styleAttr = fmt.Sprintf(` style="text-align:%s"`, b.align)
		}
		out.WriteString("<" + b.tag + styleAttr + ">")
		out.WriteString(inner)
		out.WriteString("</" + b.tag + ">")
	}
	flushList(&out, &inList)

	res := out.String()
	if strings.TrimSpace(res) == "" {
		return "<p></p>", nil
	}
	return res, nil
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
