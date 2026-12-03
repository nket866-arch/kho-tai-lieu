package library

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

var (
	ErrInvalidFileContent  = errors.New("file bị hỏng hoặc nội dung không đúng định dạng")
	ErrInvalidDocumentName = errors.New("tên tài liệu không được để trống")
)

// Document đại diện cho một tài liệu được lưu metadata trong SQLite.
type Document struct {
	ID          string  `json:"id"`
	WorkspaceID string  `json:"workspace_id,omitempty"`
	FolderID    *string `json:"folder_id"`
	DisplayName string  `json:"display_name"`
	StorageKey  string  `json:"storage_key"`
	FileType    string  `json:"file_type"`
	SizeBytes   int64   `json:"size_bytes"`
	ContentText string  `json:"content_text,omitempty"`
	CreatedAt   string  `json:"created_at"`
}

// ListDocuments đọc danh sách tài liệu từ SQLite theo workspace.
func ListDocuments(ctx context.Context, db *sql.DB, workspaceID string, folderID *string) ([]Document, error) {
	query := `
		SELECT id, workspace_id, folder_id, display_name, storage_key, file_type, size_bytes, created_at
		FROM documents
		WHERE workspace_id = ?
	`
	args := []any{workspaceID}
	if folderID != nil {
		if *folderID == "root" {
			query += ` AND folder_id IS NULL`
		} else {
			query += ` AND folder_id = ?`
			args = append(args, *folderID)
		}
	}
	query += ` ORDER BY created_at DESC, display_name ASC`

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	docs := make([]Document, 0)
	for rows.Next() {
		var d Document
		if err := rows.Scan(
			&d.ID,
			&d.WorkspaceID,
			&d.FolderID,
			&d.DisplayName,
			&d.StorageKey,
			&d.FileType,
			&d.SizeBytes,
			&d.CreatedAt,
		); err != nil {
			return nil, err
		}
		docs = append(docs, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	return docs, nil
}

// GetDocumentByID tra cứu một tài liệu theo ID và workspace từ SQLite.
func GetDocumentByID(ctx context.Context, db *sql.DB, workspaceID string, id string) (Document, error) {
	var d Document
	err := db.QueryRowContext(ctx, `
		SELECT id, workspace_id, folder_id, display_name, storage_key, file_type, size_bytes, created_at
		FROM documents
		WHERE id = ? AND workspace_id = ?
	`, id, workspaceID).Scan(
		&d.ID,
		&d.WorkspaceID,
		&d.FolderID,
		&d.DisplayName,
		&d.StorageKey,
		&d.FileType,
		&d.SizeBytes,
		&d.CreatedAt,
	)
	if err != nil {
		return Document{}, err
	}
	return d, nil
}

// CreateDocument lưu metadata tài liệu vào SQLite, kiểm tra thư mục đích nếu có.
func CreateDocument(ctx context.Context, db *sql.DB, doc Document) error {
	if doc.FolderID != nil {
		var exists int
		err := db.QueryRowContext(ctx, `SELECT 1 FROM folders WHERE id = ? AND workspace_id = ?`, *doc.FolderID, doc.WorkspaceID).Scan(&exists)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrParentFolderNotFound
		}
		if err != nil {
			return err
		}
	}

	_, err := db.ExecContext(ctx, `
		INSERT INTO documents (id, workspace_id, folder_id, display_name, storage_key, file_type, size_bytes, content_text, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, doc.ID, doc.WorkspaceID, doc.FolderID, doc.DisplayName, doc.StorageKey, doc.FileType, doc.SizeBytes, doc.ContentText, doc.CreatedAt)
	return err
}

// DeleteDocument xóa metadata tài liệu trong SQLite cùng file gốc và bản PDF xem trước (nếu có).
func DeleteDocument(ctx context.Context, db *sql.DB, uploadsDir string, previewsDir string, workspaceID string, id string) error {
	doc, err := GetDocumentByID(ctx, db, workspaceID, id)
	if err != nil {
		return err
	}

	if _, err := db.ExecContext(ctx, `DELETE FROM documents WHERE id = ? AND workspace_id = ?`, doc.ID, workspaceID); err != nil {
		return err
	}

	if uploadsDir != "" && doc.StorageKey != "" {
		uploadPath := filepath.Join(uploadsDir, filepath.Base(doc.StorageKey))
		if remErr := os.Remove(uploadPath); remErr != nil && !errors.Is(remErr, os.ErrNotExist) {
			return remErr
		}
	}

	if previewsDir != "" {
		pattern := filepath.Join(previewsDir, doc.ID+"_*")
		if matches, globErr := filepath.Glob(pattern); globErr == nil {
			for _, match := range matches {
				_ = os.Remove(match)
			}
		}
	}

	return nil
}

// RenameDocument đổi tên hiển thị của tài liệu trong SQLite (giữ nguyên file gốc và storage_key).
func RenameDocument(ctx context.Context, db *sql.DB, workspaceID string, id string, newName string) (Document, error) {
	trimmedID := strings.TrimSpace(id)
	if trimmedID == "" {
		return Document{}, sql.ErrNoRows
	}
	trimmedName := strings.TrimSpace(newName)
	if trimmedName == "" {
		return Document{}, ErrInvalidDocumentName
	}

	res, err := db.ExecContext(ctx, `UPDATE documents SET display_name = ? WHERE id = ? AND workspace_id = ?`, trimmedName, trimmedID, workspaceID)
	if err != nil {
		return Document{}, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return Document{}, err
	}
	if affected == 0 {
		return Document{}, sql.ErrNoRows
	}

	return GetDocumentByID(ctx, db, workspaceID, trimmedID)
}

var allowedExtensions = map[string]string{
	// PDF
	".pdf": "PDF",
	// Office tài liệu
	".docx": "DOCX",
	".doc":  "DOC",
	".odt":  "ODT",
	".rtf":  "RTF",
	// Trình chiếu
	".pptx": "PPTX",
	".ppt":  "PPT",
	".odp":  "ODP",
	// Bảng tính
	".xlsx": "XLSX",
	".xls":  "XLS",
	".ods":  "ODS",
	".csv":  "CSV",
	".tsv":  "TSV",
	// Văn bản & mã nguồn
	".txt":  "TXT",
	".md":   "MD",
	".json": "JSON",
	".xml":  "XML",
	".log":  "LOG",
	".yaml": "YAML",
	".yml":  "YML",
	".ini":  "INI",
	".conf": "CONF",
	".sql":  "SQL",
	".go":   "GO",
	".js":   "JS",
	".ts":   "TS",
	".vue":  "VUE",
	".html": "HTML",
	".htm":  "HTM",
	".css":  "CSS",
	".py":   "PY",
	".sh":   "SH",
	".bat":  "BAT",
	".ps1":  "PS1",
	// Ảnh
	".jpg":  "JPG",
	".jpeg": "JPEG",
	".png":  "PNG",
	".webp": "WEBP",
	".gif":  "GIF",
	".bmp":  "BMP",
	// Âm thanh / Video
	".mp3":  "MP3",
	".wav":  "WAV",
	".ogg":  "OGG",
	".mp4":  "MP4",
	".webm": "WEBM",
	// Nén
	".zip": "ZIP",
}

// AllowedFileType kiểm tra phần mở rộng được phép tải lên.
func AllowedFileType(filename string) (fileType string, ext string, ok bool) {
	ext = strings.ToLower(filepath.Ext(filename))
	ft, exists := allowedExtensions[ext]
	if !exists {
		return "", "", false
	}
	return ft, ext, true
}

// ContentTypeForFileType trả về MIME type tương ứng khi phục vụ file.
func ContentTypeForFileType(fileType string) string {
	switch strings.ToUpper(fileType) {
	case "PDF":
		return "application/pdf"
	case "DOCX":
		return "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	case "DOC":
		return "application/msword"
	case "ODT":
		return "application/vnd.oasis.opendocument.text"
	case "RTF":
		return "application/rtf"
	case "PPTX":
		return "application/vnd.openxmlformats-officedocument.presentationml.presentation"
	case "PPT":
		return "application/vnd.ms-powerpoint"
	case "ODP":
		return "application/vnd.oasis.opendocument.presentation"
	case "XLSX":
		return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	case "XLS":
		return "application/vnd.ms-excel"
	case "ODS":
		return "application/vnd.oasis.opendocument.spreadsheet"
	case "CSV":
		return "text/csv; charset=utf-8"
	case "TSV":
		return "text/tab-separated-values; charset=utf-8"
	case "JSON":
		return "application/json; charset=utf-8"
	case "XML":
		return "application/xml; charset=utf-8"
	case "TXT", "MD", "LOG", "YAML", "YML", "INI", "CONF", "SQL", "GO", "JS", "TS", "VUE", "HTML", "HTM", "CSS", "PY", "SH", "BAT", "PS1":
		return "text/plain; charset=utf-8"
	case "JPG", "JPEG":
		return "image/jpeg"
	case "PNG":
		return "image/png"
	case "WEBP":
		return "image/webp"
	case "GIF":
		return "image/gif"
	case "BMP":
		return "image/bmp"
	case "MP3":
		return "audio/mpeg"
	case "WAV":
		return "audio/wav"
	case "OGG":
		return "audio/ogg"
	case "MP4":
		return "video/mp4"
	case "WEBM":
		return "video/webm"
	case "ZIP":
		return "application/zip"
	default:
		return "application/octet-stream"
	}
}

// ValidateFileContent kiểm tra cấu trúc / chữ ký nội dung phù hợp với loại file.
func ValidateFileContent(filePath string, fileType string) error {
	ft := strings.ToUpper(strings.TrimSpace(fileType))
	switch ft {
	case "PDF":
		head, err := readHead(filePath, 1024)
		if err != nil || !bytes.Contains(head, []byte("%PDF-")) {
			return ErrInvalidFileContent
		}
		return nil
	case "DOCX":
		return validateZipContains(filePath, "[Content_Types].xml", "word/document.xml")
	case "XLSX":
		return validateZipContains(filePath, "[Content_Types].xml", "xl/workbook.xml")
	case "PPTX":
		return validateZipContains(filePath, "[Content_Types].xml", "ppt/presentation.xml")
	case "ODT", "ODS", "ODP":
		return validateZipContains(filePath, "content.xml")
	case "ZIP":
		r, err := zip.OpenReader(filePath)
		if err != nil {
			return ErrInvalidFileContent
		}
		_ = r.Close()
		return nil
	case "DOC", "PPT", "XLS":
		head, err := readHead(filePath, 16)
		if err != nil {
			return ErrInvalidFileContent
		}
		ole2 := []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}
		if bytes.HasPrefix(head, ole2) || (ft == "DOC" && bytes.HasPrefix(bytes.TrimSpace(head), []byte(`{\rtf`))) {
			return nil
		}
		return ErrInvalidFileContent
	case "RTF":
		head, err := readHead(filePath, 16)
		if err != nil || !bytes.HasPrefix(bytes.TrimSpace(head), []byte(`{\rtf`)) {
			return ErrInvalidFileContent
		}
		return nil
	case "JPG", "JPEG":
		head, err := readHead(filePath, 4)
		if err != nil || len(head) < 3 || head[0] != 0xFF || head[1] != 0xD8 || head[2] != 0xFF {
			return ErrInvalidFileContent
		}
		return nil
	case "PNG":
		head, err := readHead(filePath, 8)
		if err != nil || !bytes.Equal(head, []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}) {
			return ErrInvalidFileContent
		}
		return nil
	case "GIF":
		head, err := readHead(filePath, 6)
		if err != nil || (!bytes.Equal(head, []byte("GIF87a")) && !bytes.Equal(head, []byte("GIF89a"))) {
			return ErrInvalidFileContent
		}
		return nil
	case "BMP":
		head, err := readHead(filePath, 2)
		if err != nil || !bytes.Equal(head, []byte("BM")) {
			return ErrInvalidFileContent
		}
		return nil
	case "WEBP":
		head, err := readHead(filePath, 12)
		if err != nil || len(head) < 12 || !bytes.Equal(head[:4], []byte("RIFF")) || !bytes.Equal(head[8:12], []byte("WEBP")) {
			return ErrInvalidFileContent
		}
		return nil
	case "MP3":
		head, err := readHead(filePath, 4)
		if err != nil || len(head) < 2 {
			return ErrInvalidFileContent
		}
		if bytes.HasPrefix(head, []byte("ID3")) || (head[0] == 0xFF && (head[1]&0xE0) == 0xE0) {
			return nil
		}
		return ErrInvalidFileContent
	case "WAV":
		head, err := readHead(filePath, 12)
		if err != nil || len(head) < 12 || !bytes.Equal(head[:4], []byte("RIFF")) || !bytes.Equal(head[8:12], []byte("WAVE")) {
			return ErrInvalidFileContent
		}
		return nil
	case "OGG":
		head, err := readHead(filePath, 4)
		if err != nil || !bytes.Equal(head, []byte("OggS")) {
			return ErrInvalidFileContent
		}
		return nil
	case "MP4":
		head, err := readHead(filePath, 12)
		if err != nil || len(head) < 8 || !bytes.Equal(head[4:8], []byte("ftyp")) {
			return ErrInvalidFileContent
		}
		return nil
	case "WEBM":
		head, err := readHead(filePath, 4)
		if err != nil || !bytes.Equal(head, []byte{0x1A, 0x45, 0xDF, 0xA3}) {
			return ErrInvalidFileContent
		}
		return nil
	case "CSV", "TSV", "TXT", "MD", "JSON", "XML", "LOG", "YAML", "YML", "INI", "CONF", "SQL", "GO", "JS", "TS", "VUE", "HTML", "HTM", "CSS", "PY", "SH", "BAT", "PS1":
		head, err := readHead(filePath, 8192)
		if err != nil || len(head) == 0 || bytes.IndexByte(head, 0) >= 0 {
			return ErrInvalidFileContent
		}
		if !utf8.Valid(head) && len(head) < 8192 {
			return ErrInvalidFileContent
		}
		return nil
	default:
		return nil
	}
}

func readHead(filePath string, n int) ([]byte, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	buf := make([]byte, n)
	readLen, err := io.ReadFull(f, buf)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, err
	}
	return buf[:readLen], nil
}

func validateZipContains(filePath string, requiredEntries ...string) error {
	r, err := zip.OpenReader(filePath)
	if err != nil {
		return ErrInvalidFileContent
	}
	defer r.Close()

	present := make(map[string]bool, len(r.File))
	for _, f := range r.File {
		present[f.Name] = true
	}
	for _, req := range requiredEntries {
		if !present[req] {
			return ErrInvalidFileContent
		}
	}
	return nil
}
