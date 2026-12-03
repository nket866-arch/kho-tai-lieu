package library

import "context"

// Store trừu tượng hóa lưu trữ metadata và file gốc (SQLite cục bộ hoặc Supabase trên cloud).
type Store interface {
	Ping(ctx context.Context) error
	ListFolders(ctx context.Context) ([]Folder, error)
	CreateFolder(ctx context.Context, name string, parentID *string) (Folder, error)
	RenameFolder(ctx context.Context, id string, newName string) (Folder, error)

	ListDocuments(ctx context.Context, folderID *string) ([]Document, error)
	SearchDocuments(ctx context.Context, query string, folderID *string) ([]SearchResult, error)
	GetDocumentByID(ctx context.Context, id string) (Document, error)
	CreateDocument(ctx context.Context, doc Document, localFilePath string) error
	RenameDocument(ctx context.Context, id string, newName string) (Document, error)
	DeleteDocument(ctx context.Context, id string) error

	// OpenLocalFile trả về đường dẫn file trên đĩa cục bộ để xem trước/tải xuống
	// cùng hàm dọn dẹp (nếu file được tải tạm từ cloud storage).
	OpenLocalFile(ctx context.Context, doc Document) (localPath string, cleanup func(), err error)
}
