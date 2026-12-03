package library

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/ledongthuc/pdf"
)

func handleConvertDocument(w http.ResponseWriter, r *http.Request, store Store, converter *OfficeConverter, workspaceID string) {
	if err := r.ParseMultipartForm(maxUploadBytes); err != nil {
		writeJSONError(w, http.StatusBadRequest, "dữ liệu tải lên không hợp lệ hoặc vượt quá 25 MB")
		return
	}

	target := strings.ToLower(strings.TrimSpace(r.FormValue("target")))
	if target != "pdf" && target != "docx" {
		writeJSONError(w, http.StatusBadRequest, "định dạng đích phải là pdf hoặc docx")
		return
	}

	saveToLibrary := r.FormValue("save_to_library") == "true" || r.FormValue("save_to_library") == "1"
	rawFolderID := strings.TrimSpace(r.FormValue("folder_id"))
	var folderID *string
	if rawFolderID != "" && rawFolderID != "root" {
		folderID = &rawFolderID
	}

	tempDir, err := os.MkdirTemp("", "kho-convert-*")
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "không thể tạo thư mục tạm")
		return
	}
	defer os.RemoveAll(tempDir)

	var sourcePath string
	var sourceExt string
	var baseDisplayName string

	docID := strings.TrimSpace(r.FormValue("document_id"))
	if docID != "" {
		doc, err := store.GetDocumentByID(r.Context(), workspaceID, docID)
		if err != nil {
			if errors.Is(err, ErrDocumentNotFound) {
				writeJSONError(w, http.StatusNotFound, "không tìm thấy tài liệu nguồn")
				return
			}
			writeJSONError(w, http.StatusInternalServerError, "không thể đọc thông tin tài liệu")
			return
		}
		localPath, cleanup, err := store.OpenLocalFile(r.Context(), doc)
		if err != nil {
			writeJSONError(w, http.StatusNotFound, "không tìm thấy tệp gốc của tài liệu")
			return
		}
		defer cleanup()

		sourcePath = localPath
		sourceExt = strings.ToLower(filepath.Ext(doc.DisplayName))
		if sourceExt == "" {
			sourceExt = "." + strings.ToLower(doc.FileType)
		}
		baseDisplayName = strings.TrimSuffix(doc.DisplayName, filepath.Ext(doc.DisplayName))
		if baseDisplayName == "" {
			baseDisplayName = doc.DisplayName
		}
	} else {
		file, header, err := r.FormFile("file")
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "vui lòng chọn tệp hoặc tài liệu cần chuyển đổi")
			return
		}
		defer file.Close()

		origName := filepath.Base(strings.TrimSpace(header.Filename))
		sourceExt = strings.ToLower(filepath.Ext(origName))
		baseDisplayName = strings.TrimSuffix(origName, filepath.Ext(origName))
		if baseDisplayName == "" {
			baseDisplayName = "tai-lieu"
		}
		sourcePath = filepath.Join(tempDir, "source"+sourceExt)
		dst, err := os.Create(sourcePath)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "không thể lưu tệp tạm")
			return
		}
		_, copyErr := io.Copy(dst, io.LimitReader(file, maxUploadBytes+1))
		_ = dst.Close()
		if copyErr != nil {
			writeJSONError(w, http.StatusInternalServerError, "không thể đọc tệp tải lên")
			return
		}
	}

	// Kiểm tra chiều chuyển đổi hợp lệ
	if target == "pdf" && sourceExt != ".docx" && sourceExt != ".doc" && sourceExt != ".odt" && sourceExt != ".rtf" {
		writeJSONError(w, http.StatusBadRequest, "chỉ hỗ trợ chuyển đổi tệp Word (.docx, .doc, .odt, .rtf) sang PDF")
		return
	}
	if target == "docx" && sourceExt != ".pdf" {
		writeJSONError(w, http.StatusBadRequest, "chỉ hỗ trợ chuyển đổi tệp PDF (.pdf) sang DOCX")
		return
	}

	outFileName := baseDisplayName + "." + target
	outPath := filepath.Join(tempDir, "converted."+target)

	if target == "pdf" {
		sofficePath, findErr := ResolveSofficePath()
		if findErr != nil {
			writeJSONErrorCode(w, http.StatusServiceUnavailable, "LIBREOFFICE_NOT_FOUND", findErr.Error())
			return
		}
		if err := runLibreOfficeConvert(r.Context(), sofficePath, sourcePath, outPath); err != nil {
			writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("chuyển đổi sang PDF thất bại: %v", err))
			return
		}
	} else {
		if err := convertPDFToDOCX(r.Context(), sourcePath, outPath); err != nil {
			writeJSONError(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
	}

	if saveToLibrary {
		info, err := os.Stat(outPath)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "không thể đọc tệp sau khi chuyển đổi")
			return
		}
		newIDValue, idErr := newID()
		if idErr != nil {
			writeJSONError(w, http.StatusInternalServerError, "không thể tạo mã tài liệu")
			return
		}
		fileType := strings.ToUpper(target)
		storageKey := newIDValue + "." + target
		doc := Document{
			ID:          newIDValue,
			WorkspaceID: workspaceID,
			FolderID:    folderID,
			DisplayName: outFileName,
			StorageKey:  storageKey,
			FileType:    fileType,
			SizeBytes:   info.Size(),
			CreatedAt:   time.Now().UTC().Format(time.RFC3339),
		}
		if err := store.CreateDocument(r.Context(), doc, outPath); err != nil {
			if errors.Is(err, ErrParentFolderNotFound) {
				writeJSONError(w, http.StatusBadRequest, "thư mục đích không tồn tại")
				return
			}
			writeJSONError(w, http.StatusInternalServerError, "không thể lưu tệp đã chuyển đổi vào kho")
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{
			"document":     doc,
			"download_url": fmt.Sprintf("/api/documents/%s/download?kho=%s", url.PathEscape(doc.ID), url.QueryEscape(workspaceID)),
		})
		return
	}

	contentType := ContentTypeForFileType(strings.ToUpper(target))
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Converted-Filename", url.PathEscape(outFileName))
	w.Header().Set(
		"Content-Disposition",
		fmt.Sprintf("attachment; filename=%q; filename*=UTF-8''%s", outFileName, url.PathEscape(outFileName)),
	)
	http.ServeFile(w, r, outPath)
}

type pdfStyledRun struct {
	text   string
	bold   bool
	italic bool
	halfPt int
}

type pdfVisualLine struct {
	y         float64
	leftX     float64
	rightX    float64
	fontSize  float64
	runs      []pdfStyledRun
	plainText string
}

var pdfListStartRe = regexp.MustCompile(`^(\d+[\.\)]|[a-zA-Z][\.\)]|[-+•▪◦●\*])\s+`)

func convertPDFToDOCX(ctx context.Context, pdfPath string, targetDOCXPath string) error {
	_ = ctx

	f, reader, err := pdf.Open(pdfPath)
	if err == nil && reader != nil {
		defer f.Close()
		numPages := reader.NumPage()
		if numPages > 0 {
			if docxErr := buildLayoutDOCXFromPDFReader(reader, numPages, targetDOCXPath); docxErr == nil {
				return nil
			}
		}
	}

	// Fallback nếu PDF không đọc được bằng Content().Text
	pages, _ := extractPDFPagesWithGo(pdfPath)
	hasText := false
	for _, p := range pages {
		if strings.TrimSpace(p) != "" {
			hasText = true
			break
		}
	}
	if !hasText {
		return fmt.Errorf("file PDF này là bản scan ảnh chưa có lớp văn bản nên chưa thể chuyển sang DOCX")
	}

	var docBody strings.Builder
	rPr := `<w:rPr><w:rFonts w:ascii="Times New Roman" w:hAnsi="Times New Roman" w:cs="Times New Roman"/><w:sz w:val="26"/><w:szCs w:val="26"/></w:rPr>`
	for pageIdx, pageText := range pages {
		if pageIdx > 0 {
			docBody.WriteString(`<w:p><w:r><w:br w:type="page"/></w:r></w:p>`)
		}
		for _, rawLine := range strings.Split(strings.ReplaceAll(pageText, "\r\n", "\n"), "\n") {
			line := strings.TrimRight(rawLine, " \t")
			if strings.TrimSpace(line) == "" {
				continue
			}
			var esc bytes.Buffer
			_ = xml.EscapeText(&esc, []byte(line))
			docBody.WriteString(`<w:p><w:pPr><w:spacing w:after="100" w:line="276" w:lineRule="auto"/></w:pPr><w:r>`)
			docBody.WriteString(rPr)
			docBody.WriteString(`<w:t xml:space="preserve">`)
			docBody.WriteString(esc.String())
			docBody.WriteString(`</w:t></w:r></w:p>`)
		}
	}
	return writeDOCXFromBodyXML(docBody.String(), targetDOCXPath)
}

func buildLayoutDOCXFromPDFReader(reader *pdf.Reader, numPages int, targetDOCXPath string) error {
	var docBody strings.Builder
	anyText := false

	for pageNum := 1; pageNum <= numPages; pageNum++ {
		if pageNum > 1 {
			docBody.WriteString(`<w:p><w:r><w:br w:type="page"/></w:r></w:p>`)
		}
		p := reader.Page(pageNum)
		if p.V.IsNull() {
			continue
		}
		content := p.Content()
		if len(content.Text) == 0 {
			continue
		}

		lines := groupPDFTextIntoLines(content.Text)
		if len(lines) == 0 {
			continue
		}
		anyText = true

		baseLeftX := lines[0].leftX
		for _, l := range lines {
			if l.leftX > 18 && l.leftX < baseLeftX {
				baseLeftX = l.leftX
			}
		}

		paragraphs := mergeLinesIntoParagraphs(lines)
		for _, para := range paragraphs {
			if strings.TrimSpace(para.plainText) == "" {
				continue
			}
			docBody.WriteString(renderPDFParagraphXML(para, baseLeftX))
		}
	}

	if !anyText {
		return fmt.Errorf("không có lớp văn bản")
	}
	return writeDOCXFromBodyXML(docBody.String(), targetDOCXPath)
}

func groupPDFTextIntoLines(items []pdf.Text) []pdfVisualLine {
	filtered := make([]pdf.Text, 0, len(items))
	for _, it := range items {
		if it.S == "" {
			continue
		}
		filtered = append(filtered, it)
	}
	if len(filtered) == 0 {
		return nil
	}

	// Sắp xếp từ trên xuống dưới (Y giảm dần) rồi từ trái sang phải (X tăng dần).
	sort.SliceStable(filtered, func(i, j int) bool {
		tol := math.Max(2.5, math.Min(filtered[i].FontSize, filtered[j].FontSize)*0.45)
		if math.Abs(filtered[i].Y-filtered[j].Y) > tol {
			return filtered[i].Y > filtered[j].Y
		}
		return filtered[i].X < filtered[j].X
	})

	var rawGroups [][]pdf.Text
	for _, it := range filtered {
		if len(rawGroups) == 0 {
			rawGroups = append(rawGroups, []pdf.Text{it})
			continue
		}
		lastGroup := rawGroups[len(rawGroups)-1]
		ref := lastGroup[0]
		tol := math.Max(2.5, math.Max(ref.FontSize, it.FontSize)*0.45)
		if math.Abs(it.Y-ref.Y) <= tol {
			rawGroups[len(rawGroups)-1] = append(lastGroup, it)
		} else {
			rawGroups = append(rawGroups, []pdf.Text{it})
		}
	}

	lines := make([]pdfVisualLine, 0, len(rawGroups))
	for _, grp := range rawGroups {
		sort.SliceStable(grp, func(i, j int) bool {
			return grp[i].X < grp[j].X
		})

		line := pdfVisualLine{
			y:      grp[0].Y,
			leftX:  grp[0].X,
			rightX: grp[len(grp)-1].X + grp[len(grp)-1].W,
		}

		var sizeSum float64
		var sizeCount int
		var plainBuf strings.Builder
		var runs []pdfStyledRun

		for idx, it := range grp {
			fs := it.FontSize
			if fs <= 0 {
				fs = 12
			}
			sizeSum += fs
			sizeCount++

			bold, italic := detectPDFFontStyle(it.Font)
			halfPt := int(math.Round(fs * 2))
			if halfPt < 16 {
				halfPt = 16
			} else if halfPt > 72 {
				halfPt = 72
			}

			text := it.S
			if idx > 0 {
				prev := grp[idx-1]
				prevText := prev.S
				gap := it.X - (prev.X + prev.W)
				needsSpace := gap > math.Max(1.2, fs*0.16) &&
					!strings.HasSuffix(prevText, " ") &&
					!strings.HasPrefix(text, " ") &&
					!isLeadingPunctuation(text)
				if needsSpace {
					text = " " + text
				}
			}

			plainBuf.WriteString(text)
			if len(runs) > 0 &&
				runs[len(runs)-1].bold == bold &&
				runs[len(runs)-1].italic == italic &&
				runs[len(runs)-1].halfPt == halfPt {
				runs[len(runs)-1].text += text
			} else {
				runs = append(runs, pdfStyledRun{
					text:   text,
					bold:   bold,
					italic: italic,
					halfPt: halfPt,
				})
			}
		}

		line.fontSize = 12
		if sizeCount > 0 {
			line.fontSize = sizeSum / float64(sizeCount)
		}
		line.runs = runs
		line.plainText = strings.TrimSpace(plainBuf.String())
		if line.plainText != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

func isLeadingPunctuation(s string) bool {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return false
	}
	switch trimmed[0] {
	case ',', '.', ';', ':', '!', '?', ')', ']', '%':
		return true
	default:
		return false
	}
}

func detectPDFFontStyle(fontName string) (bold bool, italic bool) {
	lower := strings.ToLower(fontName)
	bold = strings.Contains(lower, "bold") ||
		strings.Contains(lower, "black") ||
		strings.Contains(lower, "heavy") ||
		strings.Contains(lower, "semibold") ||
		strings.Contains(lower, "-bd")
	italic = strings.Contains(lower, "italic") ||
		strings.Contains(lower, "oblique") ||
		strings.Contains(lower, "-it")
	return bold, italic
}

func mergeLinesIntoParagraphs(lines []pdfVisualLine) []pdfVisualLine {
	if len(lines) == 0 {
		return nil
	}
	out := make([]pdfVisualLine, 0, len(lines))
	cur := lines[0]

	for i := 1; i < len(lines); i++ {
		next := lines[i]
		dy := cur.y - next.y
		lineH := math.Max(cur.fontSize, next.fontSize)
		if lineH <= 0 {
			lineH = 12
		}

		isNewPara := dy > lineH*1.65 ||
			pdfListStartRe.MatchString(next.plainText) ||
			pdfListStartRe.MatchString(cur.plainText) && math.Abs(next.leftX-cur.leftX) > 8 ||
			len(cur.plainText) < 55 && (strings.HasSuffix(cur.plainText, ":") || isAllBoldLine(cur)) ||
			strings.HasSuffix(cur.plainText, ".") ||
			strings.HasSuffix(cur.plainText, "!") ||
			strings.HasSuffix(cur.plainText, "?") ||
			math.Abs(next.leftX-cur.leftX) > 14

		if isNewPara {
			out = append(out, cur)
			cur = next
			continue
		}

		// Ghép dòng bị xuống dòng tự động trong cùng một đoạn văn
		if !strings.HasSuffix(cur.plainText, " ") && !strings.HasPrefix(next.plainText, " ") && !isLeadingPunctuation(next.plainText) {
			cur.runs = append(cur.runs, pdfStyledRun{
				text:   " ",
				bold:   next.runs[0].bold,
				italic: next.runs[0].italic,
				halfPt: next.runs[0].halfPt,
			})
			cur.plainText += " "
		}
		cur.runs = append(cur.runs, next.runs...)
		cur.plainText += next.plainText
		cur.y = next.y
	}
	out = append(out, cur)
	return out
}

func isAllBoldLine(line pdfVisualLine) bool {
	if len(line.runs) == 0 {
		return false
	}
	for _, r := range line.runs {
		if strings.TrimSpace(r.text) != "" && !r.bold {
			return false
		}
	}
	return true
}

func renderPDFParagraphXML(para pdfVisualLine, baseLeftX float64) string {
	var sb strings.Builder
	sb.WriteString("<w:p><w:pPr><w:spacing w:after=\"100\" w:line=\"276\" w:lineRule=\"auto\"/>")
	if para.leftX > baseLeftX+8 && para.leftX < 260 {
		indentTwips := int(math.Round((para.leftX - baseLeftX) * 20))
		if indentTwips > 0 && indentTwips < 4000 {
			fmt.Fprintf(&sb, `<w:ind w:left="%d"/>`, indentTwips)
		}
	}
	sb.WriteString("</w:pPr>")

	for _, run := range para.runs {
		if run.text == "" {
			continue
		}
		var esc bytes.Buffer
		_ = xml.EscapeText(&esc, []byte(run.text))
		sb.WriteString("<w:r><w:rPr><w:rFonts w:ascii=\"Times New Roman\" w:hAnsi=\"Times New Roman\" w:cs=\"Times New Roman\"/>")
		if run.bold {
			sb.WriteString("<w:b/>")
		}
		if run.italic {
			sb.WriteString("<w:i/>")
		}
		fmt.Fprintf(&sb, `<w:sz w:val="%d"/><w:szCs w:val="%d"/>`, run.halfPt, run.halfPt)
		sb.WriteString(`</w:rPr><w:t xml:space="preserve">`)
		sb.WriteString(esc.String())
		sb.WriteString(`</w:t></w:r>`)
	}
	sb.WriteString("</w:p>")
	return sb.String()
}

func writeDOCXFromBodyXML(bodyXML string, targetDOCXPath string) error {
	documentXML := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>` +
		bodyXML +
		`<w:sectPr><w:pgSz w:w="11906" w:h="16838"/><w:pgMar w:top="1134" w:right="1134" w:bottom="1134" w:left="1417"/></w:sectPr></w:body></w:document>`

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
	for name, content := range map[string]string{
		"[Content_Types].xml": contentTypesXML,
		"_rels/.rels":         relsXML,
		"word/document.xml":   documentXML,
	} {
		w, createErr := zw.Create(name)
		if createErr != nil {
			return createErr
		}
		if _, writeErr := io.WriteString(w, content); writeErr != nil {
			return writeErr
		}
	}
	return zw.Close()
}
