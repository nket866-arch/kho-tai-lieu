package library

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type createFolderRequest struct {
	Name     string  `json:"name"`
	ParentID *string `json:"parent_id"`
}

type bulkDeleteDocumentsRequest struct {
	IDs []string `json:"ids"`
}

var workspaceIDRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

func extractWorkspaceID(r *http.Request) string {
	raw := strings.TrimSpace(r.Header.Get("X-Workspace-ID"))
	if raw == "" {
		raw = strings.TrimSpace(r.URL.Query().Get("kho"))
	}
	if workspaceIDRe.MatchString(raw) {
		return raw
	}
	return "default"
}

// NewRouter đăng ký các route API với LocalStore (SQLite + đĩa cục bộ).
func NewRouter(db *sql.DB, uploadsDir string, previewsDir string, frontendDistDir string) http.Handler {
	return NewRouterWithStore(NewLocalStore(db, uploadsDir, previewsDir), previewsDir, frontendDistDir)
}

// NewRouterWithStore đăng ký các route API dùng Store (LocalStore hoặc SupabaseStore).
func NewRouterWithStore(store Store, previewsDir string, frontendDistDir string) http.Handler {
	mux := http.NewServeMux()
	converter := NewOfficeConverter(previewsDir)

	mux.HandleFunc("HEAD /api/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
	})

	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		lite := strings.TrimSpace(r.URL.Query().Get("lite"))
		if lite == "1" || strings.EqualFold(lite, "true") {
			writeJSON(w, http.StatusOK, map[string]string{
				"status": "ok",
				"mode":   "lite",
			})
			return
		}
		pingCtx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		defer cancel()
		if err := store.Ping(pingCtx); err != nil {
			log.Printf("GET /api/health thất bại: %v", err)
			writeJSONError(w, http.StatusServiceUnavailable, "cơ sở dữ liệu chưa sẵn sàng")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{
			"status":   "ok",
			"database": "ok",
		})
	})

	mux.HandleFunc("GET /api/folders", func(w http.ResponseWriter, r *http.Request) {
		ws := extractWorkspaceID(r)
		folders, err := store.ListFolders(r.Context(), ws)
		if err != nil {
			log.Printf("GET /api/folders [%s] thất bại: %v", ws, err)
			writeJSONError(w, http.StatusInternalServerError, "không thể đọc danh sách thư mục")
			return
		}
		writeJSON(w, http.StatusOK, folders)
	})

	mux.HandleFunc("POST /api/folders", func(w http.ResponseWriter, r *http.Request) {
		ws := extractWorkspaceID(r)
		var req createFolderRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "dữ liệu yêu cầu không hợp lệ")
			return
		}

		folder, err := store.CreateFolder(r.Context(), ws, req.Name, req.ParentID)
		if err != nil {
			switch {
			case errors.Is(err, ErrInvalidFolderName):
				writeJSONError(w, http.StatusBadRequest, err.Error())
			case errors.Is(err, ErrParentFolderNotFound):
				writeJSONError(w, http.StatusBadRequest, err.Error())
			default:
				log.Printf("POST /api/folders [%s] thất bại: %v", ws, err)
				writeJSONError(w, http.StatusInternalServerError, "không thể tạo thư mục")
			}
			return
		}

		writeJSON(w, http.StatusCreated, folder)
	})

	mux.HandleFunc("PATCH /api/folders/{id}", func(w http.ResponseWriter, r *http.Request) {
		ws := extractWorkspaceID(r)
		id := strings.TrimSpace(r.PathValue("id"))
		var req struct {
			Name string `json:"name"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "dữ liệu yêu cầu không hợp lệ")
			return
		}

		folder, err := store.RenameFolder(r.Context(), ws, id, req.Name)
		if err != nil {
			switch {
			case errors.Is(err, ErrInvalidFolderName):
				writeJSONError(w, http.StatusBadRequest, err.Error())
			case errors.Is(err, ErrFolderNotFound):
				writeJSONError(w, http.StatusNotFound, err.Error())
			default:
				writeJSONError(w, http.StatusInternalServerError, "không thể đổi tên thư mục")
			}
			return
		}

		writeJSON(w, http.StatusOK, folder)
	})

	mux.HandleFunc("GET /api/documents", func(w http.ResponseWriter, r *http.Request) {
		ws := extractWorkspaceID(r)
		var folderID *string
		if raw := strings.TrimSpace(r.URL.Query().Get("folder_id")); raw != "" {
			folderID = &raw
		}
		docs, err := store.ListDocuments(r.Context(), ws, folderID)
		if err != nil {
			log.Printf("GET /api/documents [%s] thất bại: %v", ws, err)
			writeJSONError(w, http.StatusInternalServerError, "không thể đọc danh sách tài liệu")
			return
		}
		writeJSON(w, http.StatusOK, docs)
	})

	mux.HandleFunc("GET /api/documents/search", func(w http.ResponseWriter, r *http.Request) {
		ws := extractWorkspaceID(r)
		q := strings.TrimSpace(r.URL.Query().Get("q"))
		var folderID *string
		if raw := strings.TrimSpace(r.URL.Query().Get("folder_id")); raw != "" {
			folderID = &raw
		}
		results, err := store.SearchDocuments(r.Context(), ws, q, folderID)
		if err != nil {
			log.Printf("GET /api/documents/search [%s] thất bại: %v", ws, err)
			writeJSONError(w, http.StatusInternalServerError, "không thể tìm kiếm tài liệu")
			return
		}
		writeJSON(w, http.StatusOK, results)
	})

	mux.HandleFunc("POST /api/documents", func(w http.ResponseWriter, r *http.Request) {
		handleUploadDocument(w, r, store, extractWorkspaceID(r))
	})

	mux.HandleFunc("GET /api/documents/{id}/preview", func(w http.ResponseWriter, r *http.Request) {
		handlePreviewDocument(w, r, store, converter, extractWorkspaceID(r))
	})

	mux.HandleFunc("GET /api/documents/{id}/preview-pdf", func(w http.ResponseWriter, r *http.Request) {
		servePreviewPDF(w, r, store, converter, extractWorkspaceID(r))
	})

	mux.HandleFunc("GET /api/documents/{id}/content", func(w http.ResponseWriter, r *http.Request) {
		serveDocumentFile(w, r, store, extractWorkspaceID(r), false)
	})

	mux.HandleFunc("GET /api/documents/{id}/download", func(w http.ResponseWriter, r *http.Request) {
		serveDocumentFile(w, r, store, extractWorkspaceID(r), true)
	})

	mux.HandleFunc("GET /api/documents/{id}/edit", func(w http.ResponseWriter, r *http.Request) {
		handleGetEditableContent(w, r, store, extractWorkspaceID(r))
	})

	mux.HandleFunc("PUT /api/documents/{id}/content", func(w http.ResponseWriter, r *http.Request) {
		handleSaveDocumentContent(w, r, store, converter, extractWorkspaceID(r))
	})

	mux.HandleFunc("POST /api/convert", func(w http.ResponseWriter, r *http.Request) {
		handleConvertDocument(w, r, store, converter, extractWorkspaceID(r))
	})

	mux.HandleFunc("PATCH /api/documents/{id}", func(w http.ResponseWriter, r *http.Request) {
		ws := extractWorkspaceID(r)
		id := strings.TrimSpace(r.PathValue("id"))
		var req struct {
			DisplayName string `json:"display_name"`
			Name        string `json:"name"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "dữ liệu yêu cầu không hợp lệ")
			return
		}
		targetName := req.DisplayName
		if strings.TrimSpace(targetName) == "" {
			targetName = req.Name
		}

		doc, err := store.RenameDocument(r.Context(), ws, id, targetName)
		if err != nil {
			switch {
			case errors.Is(err, ErrInvalidDocumentName):
				writeJSONError(w, http.StatusBadRequest, err.Error())
			case errors.Is(err, sql.ErrNoRows):
				writeJSONError(w, http.StatusNotFound, "không tìm thấy tài liệu")
			default:
				writeJSONError(w, http.StatusInternalServerError, "không thể đổi tên tài liệu")
			}
			return
		}

		writeJSON(w, http.StatusOK, doc)
	})

	mux.HandleFunc("DELETE /api/documents/{id}", func(w http.ResponseWriter, r *http.Request) {
		ws := extractWorkspaceID(r)
		id := strings.TrimSpace(r.PathValue("id"))
		if id == "" {
			writeJSONError(w, http.StatusBadRequest, "thiếu mã tài liệu")
			return
		}
		err := store.DeleteDocument(r.Context(), ws, id)
		if errors.Is(err, sql.ErrNoRows) {
			writeJSONError(w, http.StatusNotFound, "không tìm thấy tài liệu")
			return
		}
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "không thể xóa tài liệu")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"deleted": true,
			"id":      id,
		})
	})

	mux.HandleFunc("POST /api/documents/bulk-delete", func(w http.ResponseWriter, r *http.Request) {
		ws := extractWorkspaceID(r)
		var req bulkDeleteDocumentsRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "dữ liệu yêu cầu không hợp lệ")
			return
		}

		seen := make(map[string]bool)
		deletedIDs := make([]string, 0, len(req.IDs))
		for _, rawID := range req.IDs {
			id := strings.TrimSpace(rawID)
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			err := store.DeleteDocument(r.Context(), ws, id)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				writeJSONError(w, http.StatusInternalServerError, "không thể xóa một số tài liệu")
				return
			}
			deletedIDs = append(deletedIDs, id)
		}

		if len(seen) == 0 {
			writeJSONError(w, http.StatusBadRequest, "vui lòng chọn ít nhất một tài liệu để xóa")
			return
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"deleted_ids":   deletedIDs,
			"deleted_count": len(deletedIDs),
		})
	})

	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeJSONError(w, http.StatusNotFound, "không tìm thấy endpoint API")
	})

	mux.Handle("/", newFrontendHandler(frontendDistDir))

	return withCORS(mux)
}

func resolveAllowedOrigin(requestOrigin string) string {
	raw := strings.TrimSpace(os.Getenv("CORS_ALLOW_ORIGINS"))
	if raw == "" || raw == "*" {
		return "*"
	}
	if requestOrigin == "" {
		return ""
	}
	for _, part := range strings.Split(raw, ",") {
		allowed := strings.TrimSpace(part)
		if allowed == "*" {
			return "*"
		}
		if strings.EqualFold(allowed, requestOrigin) {
			return requestOrigin
		}
	}
	return ""
}

func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			if origin := resolveAllowedOrigin(strings.TrimSpace(r.Header.Get("Origin"))); origin != "" {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				if origin != "*" {
					w.Header().Add("Vary", "Origin")
				}
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS, HEAD")
				w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Accept, X-Workspace-ID")
				w.Header().Set("Access-Control-Expose-Headers", "X-Converted-Filename, Content-Disposition")
				w.Header().Set("Access-Control-Max-Age", "86400")
			}
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

const maxUploadBytes = 100 << 20 // 100 MB

func handleUploadDocument(w http.ResponseWriter, r *http.Request, store Store, workspaceID string) {
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadBytes+1<<20)
	reader, err := r.MultipartReader()
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "yêu cầu phải ở định dạng multipart/form-data")
		return
	}

	var folderID *string
	var doc Document
	var tempPath string
	hasFile := false

	cleanupTemp := func() {
		if tempPath != "" {
			_ = os.Remove(tempPath)
		}
	}

	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			cleanupTemp()
			writeJSONError(w, http.StatusBadRequest, "không thể đọc dữ liệu tải lên")
			return
		}

		formName := part.FormName()
		if formName == "folder_id" {
			rawBytes, readErr := io.ReadAll(io.LimitReader(part, 256))
			_ = part.Close()
			if readErr != nil {
				cleanupTemp()
				writeJSONError(w, http.StatusBadRequest, "không thể đọc mã thư mục")
				return
			}
			val := strings.TrimSpace(string(rawBytes))
			if val != "" && val != "root" {
				folderID = &val
			}
			continue
		}

		if formName == "file" && !hasFile {
			hasFile = true
			displayName := filepath.Base(strings.TrimSpace(part.FileName()))
			fileType, ext, ok := AllowedFileType(displayName)
			if !ok {
				_ = part.Close()
				writeJSONError(w, http.StatusBadRequest, "định dạng file không được hỗ trợ")
				return
			}

			docID, idErr := newID()
			if idErr != nil {
				_ = part.Close()
				writeJSONError(w, http.StatusInternalServerError, "không thể sinh mã lưu trữ")
				return
			}

			storageKey := docID + ext
			outFile, createErr := os.CreateTemp("", "kho-up-*"+ext)
			if createErr != nil {
				_ = part.Close()
				writeJSONError(w, http.StatusInternalServerError, "không thể tạo file tạm lưu trữ")
				return
			}
			tempPath = outFile.Name()

			written, copyErr := io.Copy(outFile, io.LimitReader(part, maxUploadBytes+1))
			closeErr := outFile.Close()
			_ = part.Close()

			if copyErr != nil || closeErr != nil {
				cleanupTemp()
				var maxErr *http.MaxBytesError
				if errors.As(copyErr, &maxErr) {
					writeJSONError(w, http.StatusRequestEntityTooLarge, "file vượt quá dung lượng tối đa cho phép (100 MB)")
					return
				}
				writeJSONError(w, http.StatusInternalServerError, "lỗi khi ghi file vào kho lưu trữ")
				return
			}
			if written > maxUploadBytes {
				cleanupTemp()
				writeJSONError(w, http.StatusRequestEntityTooLarge, "file vượt quá dung lượng tối đa cho phép (100 MB)")
				return
			}
			if written == 0 {
				cleanupTemp()
				writeJSONError(w, http.StatusBadRequest, "file rỗng không thể tải lên")
				return
			}

			if err := ValidateFileContent(tempPath, fileType); err != nil {
				cleanupTemp()
				writeJSONErrorCode(w, http.StatusBadRequest, "INVALID_FILE_CONTENT", "File bị hỏng hoặc nội dung không đúng định dạng")
				return
			}

			doc = Document{
				ID:          docID,
				WorkspaceID: workspaceID,
				DisplayName: displayName,
				StorageKey:  storageKey,
				FileType:    fileType,
				SizeBytes:   written,
				CreatedAt:   time.Now().UTC().Format(time.RFC3339),
			}
			continue
		}

		_ = part.Close()
	}

	if !hasFile {
		writeJSONError(w, http.StatusBadRequest, "không tìm thấy file tải lên")
		return
	}

	doc.FolderID = folderID
	if err := store.CreateDocument(r.Context(), doc, tempPath); err != nil {
		cleanupTemp()
		if errors.Is(err, ErrParentFolderNotFound) {
			writeJSONError(w, http.StatusBadRequest, "thư mục đích không tồn tại")
			return
		}
		log.Printf("POST /api/documents [%s] lưu thất bại: %v", workspaceID, err)
		writeJSONError(w, http.StatusInternalServerError, "không thể lưu thông tin tài liệu")
		return
	}

	writeJSON(w, http.StatusCreated, doc)
}

func handlePreviewDocument(w http.ResponseWriter, r *http.Request, store Store, converter *OfficeConverter, workspaceID string) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeJSONError(w, http.StatusBadRequest, "thiếu mã tài liệu")
		return
	}

	doc, err := store.GetDocumentByID(r.Context(), workspaceID, id)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSONError(w, http.StatusNotFound, "không tìm thấy tài liệu")
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "không thể tra cứu tài liệu")
		return
	}

	fullPath, cleanup, err := store.OpenLocalFile(r.Context(), doc)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "file gốc không tồn tại")
		return
	}
	defer cleanup()

	sheet := strings.TrimSpace(r.URL.Query().Get("sheet"))
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	preview, err := BuildPreview(r.Context(), converter, doc, fullPath, sheet, query)
	if err != nil {
		switch {
		case errors.Is(err, ErrInvalidFileContent):
			writeJSONErrorCode(w, http.StatusUnprocessableEntity, "INVALID_FILE_CONTENT", "File bị hỏng hoặc nội dung không đúng định dạng")
		case errors.Is(err, ErrLibreOfficeNotFound):
			writeJSONErrorCode(w, http.StatusServiceUnavailable, "LIBREOFFICE_NOT_FOUND", "Chưa tìm thấy LibreOffice (soffice.exe) trên máy để chuyển đổi bản xem trước")
		case errors.Is(err, ErrConversionTimeout):
			writeJSONErrorCode(w, http.StatusGatewayTimeout, "CONVERSION_TIMEOUT", err.Error())
		default:
			writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("không thể tạo bản xem trước: %v", err))
		}
		return
	}

	if preview.ContentURL != "" {
		sep := "?"
		if strings.Contains(preview.ContentURL, "?") {
			sep = "&"
		}
		preview.ContentURL = preview.ContentURL + sep + "kho=" + url.QueryEscape(workspaceID)
	}

	writeJSON(w, http.StatusOK, preview)
}

func servePreviewPDF(w http.ResponseWriter, r *http.Request, store Store, converter *OfficeConverter, workspaceID string) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeJSONError(w, http.StatusBadRequest, "thiếu mã tài liệu")
		return
	}

	doc, err := store.GetDocumentByID(r.Context(), workspaceID, id)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSONError(w, http.StatusNotFound, "không tìm thấy tài liệu")
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "không thể tra cứu tài liệu")
		return
	}

	fullPath, cleanup, err := store.OpenLocalFile(r.Context(), doc)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "file gốc không tồn tại")
		return
	}
	defer cleanup()

	if err := ValidateFileContent(fullPath, doc.FileType); err != nil {
		writeJSONErrorCode(w, http.StatusUnprocessableEntity, "INVALID_FILE_CONTENT", "File bị hỏng hoặc nội dung không đúng định dạng")
		return
	}

	pdfPath, _, err := converter.EnsurePDF(r.Context(), doc, fullPath)
	if err != nil {
		if errors.Is(err, ErrLibreOfficeNotFound) {
			writeJSONErrorCode(w, http.StatusServiceUnavailable, "LIBREOFFICE_NOT_FOUND", err.Error())
			return
		}
		writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("không thể tạo bản PDF xem trước: %v", err))
		return
	}

	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Cache-Control", "no-store, must-revalidate")
	w.Header().Set(
		"Content-Disposition",
		fmt.Sprintf("inline; filename=%q; filename*=UTF-8''%s.pdf", doc.DisplayName+".pdf", url.PathEscape(doc.DisplayName)),
	)
	http.ServeFile(w, r, pdfPath)
}

func serveDocumentFile(w http.ResponseWriter, r *http.Request, store Store, workspaceID string, asAttachment bool) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeJSONError(w, http.StatusBadRequest, "thiếu mã tài liệu")
		return
	}

	doc, err := store.GetDocumentByID(r.Context(), workspaceID, id)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSONError(w, http.StatusNotFound, "không tìm thấy tài liệu")
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "không thể tra cứu tài liệu")
		return
	}

	fullPath, cleanup, err := store.OpenLocalFile(r.Context(), doc)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "file gốc không tồn tại")
		return
	}
	defer cleanup()

	disposition := "inline"
	if asAttachment {
		disposition = "attachment"
	}
	w.Header().Set("Content-Type", ContentTypeForFileType(doc.FileType))
	w.Header().Set(
		"Content-Disposition",
		fmt.Sprintf("%s; filename=%q; filename*=UTF-8''%s", disposition, doc.DisplayName, url.PathEscape(doc.DisplayName)),
	)
	http.ServeFile(w, r, fullPath)
}

func newFrontendHandler(distDir string) http.Handler {
	indexPath := filepath.Join(distDir, "index.html")
	fileServer := http.FileServer(http.Dir(distDir))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := os.Stat(indexPath); err != nil {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("Backend Kho Tài Liệu đang chạy. Chưa tìm thấy frontend/dist/; hãy chạy Vite dev server hoặc npm run build."))
			return
		}

		cleanPath := filepath.Clean(strings.TrimPrefix(r.URL.Path, "/"))
		if cleanPath == "." || cleanPath == "" {
			http.ServeFile(w, r, indexPath)
			return
		}

		targetPath := filepath.Join(distDir, cleanPath)
		if info, err := os.Stat(targetPath); err == nil && !info.IsDir() {
			fileServer.ServeHTTP(w, r)
			return
		}

		http.ServeFile(w, r, indexPath)
	})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeJSONError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func writeJSONErrorCode(w http.ResponseWriter, status int, code string, message string) {
	writeJSON(w, status, map[string]string{
		"error": message,
		"code":  code,
	})
}
