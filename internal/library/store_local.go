package library

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// LocalStore lưu metadata bằng SQLite và file gốc trong data/uploads/.
type LocalStore struct {
	db          *sql.DB
	uploadsDir  string
	previewsDir string
}

func NewLocalStore(db *sql.DB, uploadsDir string, previewsDir string) *LocalStore {
	return &LocalStore{
		db:          db,
		uploadsDir:  uploadsDir,
		previewsDir: previewsDir,
	}
}

func (s *LocalStore) Ping(ctx context.Context) error {
	return s.db.PingContext(ctx)
}

func (s *LocalStore) ListFolders(ctx context.Context, workspaceID string) ([]Folder, error) {
	return ListFolders(ctx, s.db, workspaceID)
}

func (s *LocalStore) CreateFolder(ctx context.Context, workspaceID string, name string, parentID *string) (Folder, error) {
	return CreateFolder(ctx, s.db, workspaceID, name, parentID)
}

func (s *LocalStore) RenameFolder(ctx context.Context, workspaceID string, id string, newName string) (Folder, error) {
	return RenameFolder(ctx, s.db, workspaceID, id, newName)
}

func (s *LocalStore) ListDocuments(ctx context.Context, workspaceID string, folderID *string) ([]Document, error) {
	return ListDocuments(ctx, s.db, workspaceID, folderID)
}

func (s *LocalStore) GetDocumentByID(ctx context.Context, workspaceID string, id string) (Document, error) {
	return GetDocumentByID(ctx, s.db, workspaceID, id)
}

func (s *LocalStore) CreateDocument(ctx context.Context, doc Document, localFilePath string) error {
	targetPath := filepath.Join(s.uploadsDir, filepath.Base(doc.StorageKey))
	if localFilePath != targetPath {
		if err := os.Rename(localFilePath, targetPath); err != nil {
			if copyErr := copyFile(localFilePath, targetPath); copyErr != nil {
				return copyErr
			}
			_ = os.Remove(localFilePath)
		}
	}

	if doc.ContentText == "" {
		doc.ContentText = ExtractDocumentText(targetPath, doc.FileType)
	}

	if err := CreateDocument(ctx, s.db, doc); err != nil {
		_ = os.Remove(targetPath)
		return err
	}
	return nil
}

func (s *LocalStore) UpdateDocumentContent(ctx context.Context, workspaceID string, id string, localFilePath string) (Document, error) {
	doc, err := GetDocumentByID(ctx, s.db, workspaceID, id)
	if err != nil {
		return Document{}, err
	}
	info, err := os.Stat(localFilePath)
	if err != nil {
		return Document{}, err
	}
	targetPath := filepath.Join(s.uploadsDir, filepath.Base(doc.StorageKey))
	if localFilePath != targetPath {
		if err := copyFile(localFilePath, targetPath); err != nil {
			return Document{}, err
		}
		_ = os.Remove(localFilePath)
	}

	extracted := ExtractDocumentText(targetPath, doc.FileType)
	if extracted == "" {
		extracted = " "
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE documents SET size_bytes = ?, content_text = ? WHERE id = ? AND workspace_id = ?`, info.Size(), extracted, id, workspaceID); err != nil {
		return Document{}, err
	}
	doc.SizeBytes = info.Size()
	doc.ContentText = extracted
	return doc, nil
}

func (s *LocalStore) SearchDocuments(ctx context.Context, workspaceID string, query string, folderID *string) ([]SearchResult, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return make([]SearchResult, 0), nil
	}

	sqlQuery := `
		SELECT id, workspace_id, folder_id, display_name, storage_key, file_type, size_bytes, content_text, created_at
		FROM documents
		WHERE workspace_id = ?
	`
	args := []any{workspaceID}
	if folderID != nil {
		if *folderID == "root" {
			sqlQuery += ` AND folder_id IS NULL`
		} else {
			sqlQuery += ` AND folder_id = ?`
			args = append(args, *folderID)
		}
	}
	sqlQuery += ` ORDER BY created_at DESC, display_name ASC`

	rows, err := s.db.QueryContext(ctx, sqlQuery, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var docs []Document
	for rows.Next() {
		var d Document
		if err := rows.Scan(
			&d.ID, &d.WorkspaceID, &d.FolderID, &d.DisplayName, &d.StorageKey,
			&d.FileType, &d.SizeBytes, &d.ContentText, &d.CreatedAt,
		); err != nil {
			return nil, err
		}
		docs = append(docs, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	results := make([]SearchResult, 0)
	for _, d := range docs {
		if d.ContentText == "" {
			if localPath, cleanup, openErr := s.OpenLocalFile(ctx, d); openErr == nil {
				extracted := ExtractDocumentText(localPath, d.FileType)
				cleanup()
				if extracted == "" {
					extracted = " "
				}
				d.ContentText = extracted
				_, _ = s.db.ExecContext(ctx, `UPDATE documents SET content_text = ? WHERE id = ? AND workspace_id = ?`, extracted, d.ID, workspaceID)
			}
		}

		if matched, matchType, snippet := MatchAndBuildSnippet(d, d.ContentText, q); matched {
			d.ContentText = ""
			results = append(results, SearchResult{
				Document:  d,
				MatchType: matchType,
				Snippet:   snippet,
			})
		}
	}

	return results, nil
}

func (s *LocalStore) RenameDocument(ctx context.Context, workspaceID string, id string, newName string) (Document, error) {
	return RenameDocument(ctx, s.db, workspaceID, id, newName)
}

func (s *LocalStore) DeleteDocument(ctx context.Context, workspaceID string, id string) error {
	return DeleteDocument(ctx, s.db, s.uploadsDir, s.previewsDir, workspaceID, id)
}

func (s *LocalStore) OpenLocalFile(_ context.Context, doc Document) (string, func(), error) {
	fullPath := filepath.Join(s.uploadsDir, filepath.Base(doc.StorageKey))
	if _, err := os.Stat(fullPath); err != nil {
		return "", func() {}, err
	}
	return fullPath, func() {}, nil
}

var ErrDocumentNotFound = errors.New("không tìm thấy tài liệu")
