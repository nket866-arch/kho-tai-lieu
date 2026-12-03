package library

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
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

func convertPDFToDOCX(ctx context.Context, pdfPath string, targetDOCXPath string) error {
	var pages []string

	// 1. Ưu tiên pdftotext nếu có để tách chuẩn từng trang theo \f.
	if pdftotextPath, err := exec.LookPath("pdftotext"); err == nil {
		if out, runErr := exec.CommandContext(ctx, pdftotextPath, "-enc", "UTF-8", "-layout", "-q", pdfPath, "-").Output(); runErr == nil && len(out) > 0 {
			rawPages := strings.Split(string(out), "\f")
			if len(rawPages) > 1 && strings.TrimSpace(rawPages[len(rawPages)-1]) == "" {
				rawPages = rawPages[:len(rawPages)-1]
			}
			pages = rawPages
		}
	}

	// 2. Fallback: dùng trình đọc PDF thuần Go (ledongthuc/pdf).
	if len(pages) == 0 {
		pages, _ = extractPDFPagesWithGo(pdfPath)
	}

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
		lines := strings.Split(strings.ReplaceAll(pageText, "\r\n", "\n"), "\n")
		for _, rawLine := range lines {
			line := strings.TrimRight(rawLine, " \t")
			if strings.TrimSpace(line) == "" {
				continue
			}
			var esc bytes.Buffer
			_ = xml.EscapeText(&esc, []byte(line))
			docBody.WriteString(`<w:p><w:pPr><w:spacing w:after="120" w:line="276" w:lineRule="auto"/></w:pPr><w:r>`)
			docBody.WriteString(rPr)
			docBody.WriteString(`<w:t xml:space="preserve">`)
			docBody.WriteString(esc.String())
			docBody.WriteString(`</w:t></w:r></w:p>`)
		}
	}

	documentXML := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>` +
		docBody.String() +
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
