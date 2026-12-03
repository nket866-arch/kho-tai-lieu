package library

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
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

func (s *LocalStore) ListFolders(ctx context.Context) ([]Folder, error) {
	return ListFolders(ctx, s.db)
}

func (s *LocalStore) CreateFolder(ctx context.Context, name string, parentID *string) (Folder, error) {
	return CreateFolder(ctx, s.db, name, parentID)
}

func (s *LocalStore) RenameFolder(ctx context.Context, id string, newName string) (Folder, error) {
	return RenameFolder(ctx, s.db, id, newName)
}

func (s *LocalStore) ListDocuments(ctx context.Context, folderID *string) ([]Document, error) {
	return ListDocuments(ctx, s.db, folderID)
}

func (s *LocalStore) GetDocumentByID(ctx context.Context, id string) (Document, error) {
	return GetDocumentByID(ctx, s.db, id)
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

	if err := CreateDocument(ctx, s.db, doc); err != nil {
		_ = os.Remove(targetPath)
		return err
	}
	return nil
}

func (s *LocalStore) RenameDocument(ctx context.Context, id string, newName string) (Document, error) {
	return RenameDocument(ctx, s.db, id, newName)
}

func (s *LocalStore) DeleteDocument(ctx context.Context, id string) error {
	return DeleteDocument(ctx, s.db, s.uploadsDir, s.previewsDir, id)
}

func (s *LocalStore) OpenLocalFile(_ context.Context, doc Document) (string, func(), error) {
	fullPath := filepath.Join(s.uploadsDir, filepath.Base(doc.StorageKey))
	if _, err := os.Stat(fullPath); err != nil {
		return "", func() {}, err
	}
	return fullPath, func() {}, nil
}

var ErrDocumentNotFound = errors.New("không tìm thấy tài liệu")
