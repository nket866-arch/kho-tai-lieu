package library

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestOpenDBAndEmptyEndpoints(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.sqlite3")
	uploadsDir := t.TempDir()
	previewsDir := t.TempDir()
	db, err := OpenDB(dbPath)
	if err != nil {
		t.Fatalf("OpenDB thất bại: %v", err)
	}
	defer db.Close()

	var fkEnabled int
	if err := db.QueryRow("PRAGMA foreign_keys;").Scan(&fkEnabled); err != nil {
		t.Fatalf("kiểm tra PRAGMA foreign_keys thất bại: %v", err)
	}
	if fkEnabled != 1 {
		t.Fatalf("kỳ vọng foreign_keys = 1, nhận được %d", fkEnabled)
	}

	router := NewRouter(db, uploadsDir, previewsDir, filepath.Join(t.TempDir(), "missing-dist"))

	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("/api/health trả mã %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/folders", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("/api/folders trả mã %d", rec.Code)
	}
	var folders []Folder
	if err := json.Unmarshal(rec.Body.Bytes(), &folders); err != nil {
		t.Fatalf("giải mã JSON /api/folders thất bại: %v", err)
	}
	if folders == nil || len(folders) != 0 {
		t.Fatalf("kỳ vọng mảng rỗng [], nhận được %v", rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/documents", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("/api/documents trả mã %d", rec.Code)
	}
	var docs []Document
	if err := json.Unmarshal(rec.Body.Bytes(), &docs); err != nil {
		t.Fatalf("giải mã JSON /api/documents thất bại: %v", err)
	}
	if docs == nil || len(docs) != 0 {
		t.Fatalf("kỳ vọng mảng rỗng [], nhận được %v", rec.Body.String())
	}
}

func TestFolderAndDocumentFlow(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.sqlite3")
	uploadsDir := t.TempDir()
	previewsDir := t.TempDir()
	db, err := OpenDB(dbPath)
	if err != nil {
		t.Fatalf("OpenDB thất bại: %v", err)
	}
	defer db.Close()

	router := NewRouter(db, uploadsDir, previewsDir, filepath.Join(t.TempDir(), "missing-dist"))

	// 1. Từ chối tên thư mục rỗng và parent_id không tồn tại
	rec := doJSONRequest(t, router, http.MethodPost, "/api/folders", `{"name":"   "}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("kỳ vọng 400 cho tên rỗng, nhận được %d", rec.Code)
	}
	rec = doJSONRequest(t, router, http.MethodPost, "/api/folders", `{"name":"Con","parent_id":"khong-ton-tai"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("kỳ vọng 400 cho parent_id không tồn tại, nhận được %d", rec.Code)
	}

	// 2. Tạo thư mục cha và thư mục con
	rec = doJSONRequest(t, router, http.MethodPost, "/api/folders", `{"name":"Tài liệu học"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("tạo thư mục cha thất bại: %d %s", rec.Code, rec.Body.String())
	}
	var parentFolder Folder
	_ = json.Unmarshal(rec.Body.Bytes(), &parentFolder)

	rec = doJSONRequest(t, router, http.MethodPost, "/api/folders", `{"name":"Môn Toán","parent_id":"`+parentFolder.ID+`"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("tạo thư mục con thất bại: %d %s", rec.Code, rec.Body.String())
	}
	var childFolder Folder
	_ = json.Unmarshal(rec.Body.Bytes(), &childFolder)

	// 3. Từ chối file không hỗ trợ (.exe) và file .docx giả (không phải OOXML)
	rec = doMultipartUpload(t, router, childFolder.ID, "tool.exe", []byte("MZ-fake"))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("kỳ vọng 400 cho .exe, nhận được %d", rec.Code)
	}
	rec = doMultipartUpload(t, router, childFolder.ID, "gia-mao.docx", []byte("not-a-zip-docx"))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("kỳ vọng 400 cho .docx giả mạo, nhận được %d", rec.Code)
	}

	// 4. Upload PDF hợp lệ
	pdfBytes := []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\ntrailer\n<<>>\n%%EOF\n")
	rec = doMultipartUpload(t, router, childFolder.ID, "de-cuong.pdf", pdfBytes)
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload PDF thất bại: %d %s", rec.Code, rec.Body.String())
	}
	var pdfDoc Document
	_ = json.Unmarshal(rec.Body.Bytes(), &pdfDoc)

	// 5. Upload DOCX hợp lệ mang tên tiếng Việt và kiểm tra tải xuống
	docxBytes := buildZipBytes(t, map[string]string{
		"[Content_Types].xml": `<Types></Types>`,
		"word/document.xml":   `<w:document><w:body><w:p><w:r><w:t>Xin chào</w:t></w:r></w:p></w:body></w:document>`,
	})
	rec = doMultipartUpload(t, router, childFolder.ID, "Nguyễn Văn Kết.docx", docxBytes)
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload DOCX hợp lệ thất bại: %d %s", rec.Code, rec.Body.String())
	}
	var docxDoc Document
	_ = json.Unmarshal(rec.Body.Bytes(), &docxDoc)

	req := httptest.NewRequest(http.MethodGet, "/api/documents/"+docxDoc.ID+"/download", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), docxBytes) {
		t.Fatalf("tải xuống DOCX không khớp nội dung gốc: code=%d", rec.Code)
	}

	// 6. Upload XLSX nhiều sheet và kiểm tra preview bảng tính
	xlsxBytes := buildZipBytes(t, map[string]string{
		"[Content_Types].xml": `<Types></Types>`,
		"xl/workbook.xml": `<?xml version="1.0" encoding="UTF-8"?>
<workbook xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">
  <sheets>
    <sheet name="Thu chi" sheetId="1" r:id="rId1"/>
    <sheet name="Tổng hợp" sheetId="2" r:id="rId2"/>
  </sheets>
</workbook>`,
		"xl/_rels/workbook.xml.rels": `<?xml version="1.0" encoding="UTF-8"?>
<Relationships>
  <Relationship Id="rId1" Target="worksheets/sheet1.xml"/>
  <Relationship Id="rId2" Target="worksheets/sheet2.xml"/>
</Relationships>`,
		"xl/sharedStrings.xml": `<?xml version="1.0" encoding="UTF-8"?>
<sst><si><t>Khoản mục</t></si><si><t>Số tiền</t></si><si><t>Tổng</t></si></sst>`,
		"xl/worksheets/sheet1.xml": `<?xml version="1.0" encoding="UTF-8"?>
<worksheet><sheetData>
  <row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" t="s"><v>1</v></c></row>
  <row r="2"><c r="A2" t="inlineStr"><is><t>Sách</t></is></c><c r="B2" t="n"><v>120000</v></c></row>
</sheetData></worksheet>`,
		"xl/worksheets/sheet2.xml": `<?xml version="1.0" encoding="UTF-8"?>
<worksheet><sheetData>
  <row r="1"><c r="A1" t="s"><v>2</v></c><c r="B1" t="n"><v>120000</v></c></row>
</sheetData></worksheet>`,
	})
	rec = doMultipartUpload(t, router, childFolder.ID, "bang-tinh.xlsx", xlsxBytes)
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload XLSX thất bại: %d %s", rec.Code, rec.Body.String())
	}
	var xlsxDoc Document
	_ = json.Unmarshal(rec.Body.Bytes(), &xlsxDoc)

	req = httptest.NewRequest(http.MethodGet, "/api/documents/"+xlsxDoc.ID+"/preview?sheet=Tổng+hợp", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview XLSX thất bại: %d %s", rec.Code, rec.Body.String())
	}
	var xlsxPreview PreviewResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &xlsxPreview)
	if xlsxPreview.Mode != "table" || len(xlsxPreview.Sheets) != 2 || xlsxPreview.ActiveSheet != "Tổng hợp" {
		t.Fatalf("preview XLSX sai cấu trúc: %+v", xlsxPreview)
	}
	if len(xlsxPreview.Rows) != 1 || xlsxPreview.Rows[0][0] != "Tổng" || xlsxPreview.Rows[0][1] != "120000" {
		t.Fatalf("dữ liệu sheet Tổng hợp sai: %+v", xlsxPreview.Rows)
	}

	// 7. Kiểm tra ZIP preview không bung file ra đĩa
	zipBytes := buildZipBytes(t, map[string]string{
		"readme.txt": "hello zip",
		"sub/a.csv":  "a,b\n1,2\n",
	})
	rec = doMultipartUpload(t, router, childFolder.ID, "goi-tai-lieu.zip", zipBytes)
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload ZIP thất bại: %d %s", rec.Code, rec.Body.String())
	}
	var zipDoc Document
	_ = json.Unmarshal(rec.Body.Bytes(), &zipDoc)

	req = httptest.NewRequest(http.MethodGet, "/api/documents/"+zipDoc.ID+"/preview", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview ZIP thất bại: %d %s", rec.Code, rec.Body.String())
	}
	var zipPreview PreviewResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &zipPreview)
	if zipPreview.Mode != "zip" || zipPreview.TotalEntries != 2 {
		t.Fatalf("preview ZIP sai: %+v", zipPreview)
	}

	// 8. Kiểm tra file hỏng đã lưu từ trước trả về 422 INVALID_FILE_CONTENT khi xem trước
	corruptKey := "corrupt-existing.docx"
	_ = os.WriteFile(filepath.Join(uploadsDir, corruptKey), []byte("PK-corrupt-42-bytes"), 0o644)
	_ = CreateDocument(t.Context(), db, Document{
		ID:          "corrupt-doc-1",
		WorkspaceID: "default",
		FolderID:    &childFolder.ID,
		DisplayName: "hong.docx",
		StorageKey:  corruptKey,
		FileType:    "DOCX",
		SizeBytes:   19,
		CreatedAt:   "2026-12-03T00:00:00Z",
	})

	req = httptest.NewRequest(http.MethodGet, "/api/documents/corrupt-doc-1/preview", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("kỳ vọng 422 cho file DOCX hỏng đã lưu, nhận được %d %s", rec.Code, rec.Body.String())
	}

	// 9. Kiểm tra cache preview PDF cho file Office hợp lệ
	converter := NewOfficeConverter(previewsDir)
	cachedPDFPath := converter.PreviewPDFPath(docxDoc)
	_ = os.WriteFile(cachedPDFPath, pdfBytes, 0o644)

	req = httptest.NewRequest(http.MethodGet, "/api/documents/"+docxDoc.ID+"/preview", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview DOCX có cache thất bại: %d %s", rec.Code, rec.Body.String())
	}
	var docxPreview PreviewResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &docxPreview)
	if !docxPreview.Cached || docxPreview.Mode != "pdf" {
		t.Fatalf("kỳ vọng dùng lại bản PDF đã cache, nhận được %+v", docxPreview)
	}

	// 10. Kiểm tra xóa từng tài liệu và xóa nhiều tài liệu
	req = httptest.NewRequest(http.MethodDelete, "/api/documents/"+docxDoc.ID, nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("xóa đơn lẻ thất bại: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(cachedPDFPath); !os.IsNotExist(err) {
		t.Fatalf("kỳ vọng bản PDF cache đã bị xóa sau khi xóa tài liệu")
	}

	rec = doJSONRequest(t, router, http.MethodPost, "/api/documents/bulk-delete", `{"ids":["`+pdfDoc.ID+`","`+zipDoc.ID+`"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("xóa nhiều tài liệu thất bại: %d %s", rec.Code, rec.Body.String())
	}
	var bulkResp struct {
		DeletedIDs   []string `json:"deleted_ids"`
		DeletedCount int      `json:"deleted_count"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &bulkResp)
	if bulkResp.DeletedCount != 2 {
		t.Fatalf("kỳ vọng xóa 2 tài liệu, nhận được %+v", bulkResp)
	}

	// 11. Kiểm tra đổi tên thư mục
	rec = doJSONRequest(t, router, http.MethodPatch, "/api/folders/"+childFolder.ID, `{"name":"Toán cao cấp"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("đổi tên thư mục thất bại: %d %s", rec.Code, rec.Body.String())
	}
	var renamedFolder Folder
	_ = json.Unmarshal(rec.Body.Bytes(), &renamedFolder)
	if renamedFolder.Name != "Toán cao cấp" {
		t.Fatalf("tên thư mục sau khi đổi không khớp: %+v", renamedFolder)
	}

	rec = doJSONRequest(t, router, http.MethodPatch, "/api/folders/"+childFolder.ID, `{"name":"  "}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("kỳ vọng 400 cho tên rỗng khi đổi tên, nhận được %d", rec.Code)
	}

	// 12. Kiểm tra đổi tên tài liệu
	rec = doJSONRequest(t, router, http.MethodPatch, "/api/documents/"+xlsxDoc.ID, `{"display_name":"Báo cáo quý 4.xlsx"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("đổi tên tài liệu thất bại: %d %s", rec.Code, rec.Body.String())
	}
	var renamedDoc Document
	_ = json.Unmarshal(rec.Body.Bytes(), &renamedDoc)
	if renamedDoc.DisplayName != "Báo cáo quý 4.xlsx" {
		t.Fatalf("tên tài liệu sau khi đổi không khớp: %+v", renamedDoc)
	}

	// 13. Kiểm tra tìm kiếm từ khóa bên trong nội dung tài liệu (có dấu và không dấu)
	docxContentBytes := buildZipBytes(t, map[string]string{
		"[Content_Types].xml": `<Types></Types>`,
		"word/document.xml":   `<w:document><w:body><w:p><w:r><w:t>Tìm hiểu Thuyết hành vi trong dạy học của John B. Watson</w:t></w:r></w:p></w:body></w:document>`,
	})
	rec = doMultipartUpload(t, router, childFolder.ID, "bai-tap.docx", docxContentBytes)
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload bai-tap.docx thất bại: %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/documents/search?q=thuyet+hanh+vi", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("tìm kiếm nội dung thất bại: %d %s", rec.Code, rec.Body.String())
	}
	var searchResults []SearchResult
	_ = json.Unmarshal(rec.Body.Bytes(), &searchResults)
	if len(searchResults) != 1 || searchResults[0].DisplayName != "bai-tap.docx" || searchResults[0].MatchType != "content" || searchResults[0].Snippet == "" {
		t.Fatalf("kết quả tìm kiếm nội dung không khớp: %+v", searchResults)
	}

	// 14. Kiểm tra tách biệt dữ liệu giữa các workspace (mã kho riêng)
	req = httptest.NewRequest(http.MethodGet, "/api/documents", nil)
	req.Header.Set("X-Workspace-ID", "kho-khac-123")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	var otherDocs []Document
	_ = json.Unmarshal(rec.Body.Bytes(), &otherDocs)
	if len(otherDocs) != 0 {
		t.Fatalf("kỳ vọng workspace khác không thấy tài liệu của default, nhận được %d", len(otherDocs))
	}
}

func buildZipBytes(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := io.WriteString(w, content); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func doJSONRequest(t *testing.T, handler http.Handler, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func doMultipartUpload(t *testing.T, handler http.Handler, folderID, filename string, content []byte) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if folderID != "" {
		if err := mw.WriteField("folder_id", folderID); err != nil {
			t.Fatalf("WriteField: %v", err)
		}
	}
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	if _, err := io.Copy(fw, bytes.NewReader(content)); err != nil {
		t.Fatalf("Copy: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("Close multipart: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/documents", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestExtractAndFindFlatePDF(t *testing.T) {
	pdfBytes := buildFlatePDF(t, []string{
		"BT /F1 12 Tf 72 720 Td (Introduction chapter) Tj ET",
		"BT /F1 12 Tf 72 720 Td (Target keyword alpha) Tj ET",
	})
	pdfPath := filepath.Join(t.TempDir(), "flate.pdf")
	if err := os.WriteFile(pdfPath, pdfBytes, 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	extracted := ExtractDocumentText(pdfPath, "PDF")
	if !strings.Contains(extracted, "Target keyword alpha") {
		t.Fatalf("expected FlateDecode PDF text to contain 'Target keyword alpha', got %q", extracted)
	}

	page, total := findPDFMatchPage(pdfPath, extracted, "keyword alpha")
	if total != 2 || page != 2 {
		t.Fatalf("expected match on page 2 of 2, got page=%d total=%d", page, total)
	}
}

func TestEditAndSaveDOCXContent(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "edit.sqlite3")
	uploadsDir := t.TempDir()
	previewsDir := t.TempDir()
	db, err := OpenDB(dbPath)
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	defer db.Close()

	router := NewRouter(db, uploadsDir, previewsDir, filepath.Join(t.TempDir(), "missing-dist"))

	docxBytes := buildZipBytes(t, map[string]string{
		"[Content_Types].xml": `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"></Types>`,
		"word/document.xml":   `<?xml version="1.0" encoding="UTF-8"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:pPr><w:jc w:val="center"/></w:pPr><w:r><w:rPr><w:rFonts w:ascii="Times New Roman"/><w:sz w:val="26"/></w:rPr><w:t>Noi dung ban dau</w:t></w:r></w:p></w:body></w:document>`,
	})
	rec := doMultipartUpload(t, router, "", "bai-tap.docx", docxBytes)
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload failed (%d): %s", rec.Code, rec.Body.String())
	}
	var doc Document
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("decode doc: %v", err)
	}

	// 1. GET /edit
	editReq := httptest.NewRequest(http.MethodGet, "/api/documents/"+doc.ID+"/edit", nil)
	editRec := httptest.NewRecorder()
	router.ServeHTTP(editRec, editReq)
	if editRec.Code != http.StatusOK {
		t.Fatalf("GET /edit failed (%d): %s", editRec.Code, editRec.Body.String())
	}
	var editResp editContentResponse
	if err := json.Unmarshal(editRec.Body.Bytes(), &editResp); err != nil {
		t.Fatalf("decode editResp: %v", err)
	}
	if !editResp.Editable || editResp.Mode != "html" || !strings.Contains(editResp.Content, "Noi dung ban dau") {
		t.Fatalf("unexpected editResp: %+v", editResp)
	}

	// 2. PUT /content (giữ data-p="0" như trình soạn thảo gửi lên)
	saveRec := doJSONRequest(t, router, http.MethodPut, "/api/documents/"+doc.ID+"/content", `{"content":"<p data-p=\"0\">Noi dung da cap nhat</p>"}`)
	if saveRec.Code != http.StatusOK {
		t.Fatalf("PUT /content failed (%d): %s", saveRec.Code, saveRec.Body.String())
	}

	// Kiểm tra font Times New Roman và sz=26 vẫn được giữ nguyên trong file DOCX đã lưu
	savedDOCX, err := os.ReadFile(filepath.Join(uploadsDir, filepath.Base(doc.StorageKey)))
	if err != nil {
		t.Fatalf("read saved docx: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(savedDOCX), int64(len(savedDOCX)))
	if err != nil {
		t.Fatalf("zip open saved docx: %v", err)
	}
	var savedDocXML string
	for _, f := range zr.File {
		if f.Name == "word/document.xml" {
			rc, _ := f.Open()
			b, _ := io.ReadAll(rc)
			_ = rc.Close()
			savedDocXML = string(b)
		}
	}
	if !strings.Contains(savedDocXML, "Times New Roman") || !strings.Contains(savedDocXML, `w:val="26"`) || !strings.Contains(savedDocXML, `w:val="center"`) {
		t.Fatalf("expected original font, size, and alignment preserved, got: %s", savedDocXML)
	}

	// 3. Search updated keyword
	searchReq := httptest.NewRequest(http.MethodGet, "/api/documents/search?q=da+cap+nhat", nil)
	searchRec := httptest.NewRecorder()
	router.ServeHTTP(searchRec, searchReq)
	if searchRec.Code != http.StatusOK {
		t.Fatalf("search failed (%d): %s", searchRec.Code, searchRec.Body.String())
	}
	var results []SearchResult
	if err := json.Unmarshal(searchRec.Body.Bytes(), &results); err != nil {
		t.Fatalf("decode search: %v", err)
	}
	if len(results) != 1 || results[0].Document.ID != doc.ID {
		t.Fatalf("expected updated document in search results, got %+v", results)
	}
}

func buildFlatePDF(t *testing.T, pageStreams []string) []byte {
	t.Helper()
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")

	offsets := make([]int, 0, 4+len(pageStreams)*2)
	addObj := func(id int, body string) {
		offsets = append(offsets, buf.Len())
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", id, body)
	}

	// 1: Catalog, 2: Pages, 3: Font
	kids := make([]string, 0, len(pageStreams))
	for i := range pageStreams {
		pageObjID := 4 + i*2
		kids = append(kids, fmt.Sprintf("%d 0 R", pageObjID))
	}
	addObj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	addObj(2, fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(pageStreams)))
	addObj(3, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")

	for i, streamContent := range pageStreams {
		pageObjID := 4 + i*2
		contentObjID := pageObjID + 1
		addObj(pageObjID, fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", contentObjID))

		var zbuf bytes.Buffer
		zw := zlib.NewWriter(&zbuf)
		if _, err := io.WriteString(zw, streamContent); err != nil {
			t.Fatalf("zlib write: %v", err)
		}
		if err := zw.Close(); err != nil {
			t.Fatalf("zlib close: %v", err)
		}
		compressed := zbuf.Bytes()

		offsets = append(offsets, buf.Len())
		fmt.Fprintf(&buf, "%d 0 obj\n<< /Length %d /Filter /FlateDecode >>\nstream\n", contentObjID, len(compressed))
		buf.Write(compressed)
		buf.WriteString("\nendstream\nendobj\n")
	}

	xrefOffset := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, off := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xrefOffset)
	return buf.Bytes()
}

func TestConvertPDFToDOCXEndpoint(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "convert.sqlite3")
	uploadsDir := t.TempDir()
	previewsDir := t.TempDir()
	db, err := OpenDB(dbPath)
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	defer db.Close()

	router := NewRouter(db, uploadsDir, previewsDir, filepath.Join(t.TempDir(), "missing-dist"))
	pdfBytes := buildFlatePDF(t, []string{
		"BT /F1 12 Tf 72 720 Td (Page one hello) Tj ET",
		"BT /F1 12 Tf 72 720 Td (Page two world) Tj ET",
	})

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("target", "docx")
	_ = mw.WriteField("save_to_library", "true")
	fw, err := mw.CreateFormFile("file", "sample.pdf")
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	_, _ = fw.Write(pdfBytes)
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/api/convert", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/convert failed (%d): %s", rec.Code, rec.Body.String())
	}

	var resp struct {
		Document Document `json:"document"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode convert resp: %v", err)
	}
	if resp.Document.FileType != "DOCX" || resp.Document.DisplayName != "sample.docx" {
		t.Fatalf("unexpected converted document: %+v", resp.Document)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestSupabaseStoreRetriesTransientErrors(t *testing.T) {
	var pingAttempts atomic.Int32
	var listAttempts atomic.Int32
	var uploadAttempts atomic.Int32
	var insertAttempts atomic.Int32

	store := NewSupabaseStore("https://mock.supabase.local", "test-service-key", "uploads", t.TempDir())
	store.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		switch {
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/rest/v1/folders"):
			if strings.Contains(r.URL.RawQuery, "limit=1") {
				n := pingAttempts.Add(1)
				if n < 3 {
					rec.WriteHeader(http.StatusServiceUnavailable)
					_, _ = rec.WriteString(`{"message":"database waking up"}`)
					return rec.Result(), nil
				}
				rec.Header().Set("Content-Type", "application/json")
				_, _ = rec.WriteString(`[]`)
				return rec.Result(), nil
			}
			n := listAttempts.Add(1)
			if n == 1 {
				rec.WriteHeader(http.StatusBadGateway)
				return rec.Result(), nil
			}
			rec.Header().Set("Content-Type", "application/json")
			_, _ = rec.WriteString(`[{"id":"f1","workspace_id":"ws1","name":"Docs","parent_id":null,"created_at":"2026-12-11T00:00:00Z"}]`)

		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/storage/v1/object/uploads/"):
			n := uploadAttempts.Add(1)
			bodyBytes, _ := io.ReadAll(r.Body)
			if string(bodyBytes) != "hello-retry" {
				t.Fatalf("upload body bị mất khi retry: %q", string(bodyBytes))
			}
			if n == 1 {
				rec.WriteHeader(http.StatusGatewayTimeout)
				return rec.Result(), nil
			}
			rec.WriteHeader(http.StatusOK)
			_, _ = rec.WriteString(`{"Key":"uploads/doc1.txt"}`)

		case r.Method == http.MethodPost && r.URL.Path == "/rest/v1/documents":
			n := insertAttempts.Add(1)
			if n == 1 {
				rec.WriteHeader(http.StatusServiceUnavailable)
				return rec.Result(), nil
			}
			rec.WriteHeader(http.StatusCreated)

		default:
			rec.WriteHeader(http.StatusNotFound)
		}
		return rec.Result(), nil
	})
	ctx := context.Background()

	if err := store.Ping(ctx); err != nil {
		t.Fatalf("Ping phải thành công sau retry: %v", err)
	}
	if pingAttempts.Load() != 3 {
		t.Fatalf("kỳ vọng Ping thử 3 lần, thực tế %d", pingAttempts.Load())
	}

	folders, err := store.ListFolders(ctx, "ws1")
	if err != nil {
		t.Fatalf("ListFolders phải thành công sau retry: %v", err)
	}
	if len(folders) != 1 || folders[0].ID != "f1" {
		t.Fatalf("kết quả ListFolders không khớp: %+v", folders)
	}

	tmpPath := filepath.Join(t.TempDir(), "doc1.txt")
	if err := os.WriteFile(tmpPath, []byte("hello-retry"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	err = store.CreateDocument(ctx, Document{
		ID:          "doc1",
		WorkspaceID: "ws1",
		DisplayName: "doc1.txt",
		StorageKey:  "doc1.txt",
		FileType:    "TXT",
		SizeBytes:   11,
		CreatedAt:   "2026-12-11T00:00:00Z",
	}, tmpPath)
	if err != nil {
		t.Fatalf("CreateDocument phải thành công sau retry: %v", err)
	}
	if uploadAttempts.Load() != 2 || insertAttempts.Load() != 2 {
		t.Fatalf("kỳ vọng upload=2 và insert=2, thực tế upload=%d insert=%d", uploadAttempts.Load(), insertAttempts.Load())
	}
}

func TestDOCXReadingTimesNewRomanAndEditOriginalFont(t *testing.T) {
	docxBytes := buildZipBytes(t, map[string]string{
		"[Content_Types].xml": `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"></Types>`,
		"word/styles.xml":     `<?xml version="1.0" encoding="UTF-8"?><w:styles xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:docDefaults><w:rPrDefault><w:rPr><w:rFonts w:ascii="Calibri" w:hAnsi="Calibri"/></w:rPr></w:rPrDefault></w:docDefaults></w:styles>`,
		"word/document.xml":   `<?xml version="1.0" encoding="UTF-8"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:rPr><w:rFonts w:ascii="Arial" w:hAnsi="Arial"/><w:sz w:val="24"/></w:rPr><w:t>Van ban goc Arial</w:t></w:r></w:p></w:body></w:document>`,
	})
	srcPath := filepath.Join(t.TempDir(), "orig.docx")
	if err := os.WriteFile(srcPath, docxBytes, 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	// 1. Khi chỉnh sửa: trích xuất đúng kiểu chữ gốc của văn bản (Calibri mặc định, Arial trên run)
	htmlOut, defaultFont, err := docxToEditableHTML(srcPath)
	if err != nil {
		t.Fatalf("docxToEditableHTML: %v", err)
	}
	if defaultFont != "Calibri" {
		t.Fatalf("kỳ vọng font mặc định gốc 'Calibri', nhận được %q", defaultFont)
	}
	if !strings.Contains(htmlOut, "font-family:'Arial'") || !strings.Contains(htmlOut, "font-size:12pt") {
		t.Fatalf("kỳ vọng HTML chỉnh sửa giữ font gốc Arial và 12pt, nhận được: %s", htmlOut)
	}

	// 2. Khi chuẩn bị bản đọc PDF: bản tạm chuẩn hóa về Times New Roman, còn file gốc giữ nguyên Arial/Calibri
	normPath, cleanup, err := prepareReadingDOCXWithTimesNewRoman(srcPath)
	if err != nil {
		t.Fatalf("prepareReadingDOCXWithTimesNewRoman: %v", err)
	}
	defer cleanup()

	normReader, err := zip.OpenReader(normPath)
	if err != nil {
		t.Fatalf("open normalized zip: %v", err)
	}
	defer normReader.Close()

	normDocXML, ok := readZipEntryBytes(&normReader.Reader, "word/document.xml", 4<<20)
	if !ok || !strings.Contains(string(normDocXML), `Times New Roman`) || strings.Contains(string(normDocXML), `w:ascii="Arial"`) {
		t.Fatalf("kỳ vọng bản đọc chuẩn hóa sang Times New Roman, nhận được: %s", string(normDocXML))
	}
	normStylesXML, ok := readZipEntryBytes(&normReader.Reader, "word/styles.xml", 4<<20)
	if !ok || !strings.Contains(string(normStylesXML), `Times New Roman`) || strings.Contains(string(normStylesXML), `Calibri`) {
		t.Fatalf("kỳ vọng styles.xml bản đọc chuẩn hóa sang Times New Roman, nhận được: %s", string(normStylesXML))
	}

	origAfter, _ := os.ReadFile(srcPath)
	if !bytes.Equal(origAfter, docxBytes) {
		t.Fatalf("file gốc không được phép bị thay đổi khi tạo bản đọc")
	}
}

func TestCORSAndLiteHealthEndpoint(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "cors.sqlite3")
	db, err := OpenDB(dbPath)
	if err != nil {
		t.Fatalf("OpenDB thất bại: %v", err)
	}
	defer db.Close()

	router := NewRouter(db, t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "missing-dist"))

	// 1. Preflight OPTIONS trả về 204 cùng các header CORS cần thiết
	optReq := httptest.NewRequest(http.MethodOptions, "/api/documents", nil)
	optReq.Header.Set("Origin", "https://kho-tai-lieu-two.vercel.app")
	optRec := httptest.NewRecorder()
	router.ServeHTTP(optRec, optReq)
	if optRec.Code != http.StatusNoContent {
		t.Fatalf("kỳ vọng 204 cho OPTIONS preflight, nhận được %d", optRec.Code)
	}
	if got := optRec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Fatalf("kỳ vọng Access-Control-Allow-Origin=*, nhận được %q", got)
	}
	if !strings.Contains(optRec.Header().Get("Access-Control-Allow-Headers"), "X-Workspace-ID") {
		t.Fatalf("thiếu X-Workspace-ID trong Access-Control-Allow-Headers: %q", optRec.Header().Get("Access-Control-Allow-Headers"))
	}
	if !strings.Contains(optRec.Header().Get("Access-Control-Expose-Headers"), "X-Converted-Filename") {
		t.Fatalf("thiếu X-Converted-Filename trong Access-Control-Expose-Headers: %q", optRec.Header().Get("Access-Control-Expose-Headers"))
	}

	// 2. GET /api/health?lite=1 và HEAD /api/health trả 200 kể cả khi DB chưa sẵn sàng
	_ = db.Close()

	liteReq := httptest.NewRequest(http.MethodGet, "/api/health?lite=1", nil)
	liteRec := httptest.NewRecorder()
	router.ServeHTTP(liteRec, liteReq)
	if liteRec.Code != http.StatusOK {
		t.Fatalf("kỳ vọng 200 cho /api/health?lite=1, nhận được %d %s", liteRec.Code, liteRec.Body.String())
	}

	headReq := httptest.NewRequest(http.MethodHead, "/api/health", nil)
	headRec := httptest.NewRecorder()
	router.ServeHTTP(headRec, headReq)
	if headRec.Code != http.StatusOK {
		t.Fatalf("kỳ vọng 200 cho HEAD /api/health, nhận được %d", headRec.Code)
	}
}
