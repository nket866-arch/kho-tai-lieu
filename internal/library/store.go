package library

import "context"

// Store trừu tượng hóa lưu trữ metadata và file gốc theo từng workspace riêng.
type Store interface {
	Ping(ctx context.Context) error
	ListFolders(ctx context.Context, workspaceID string) ([]Folder, error)
	CreateFolder(ctx context.Context, workspaceID string, name string, parentID *string) (Folder, error)
	RenameFolder(ctx context.Context, workspaceID string, id string, newName string) (Folder, error)

	ListDocuments(ctx context.Context, workspaceID string, folderID *string) ([]Document, error)
	SearchDocuments(ctx context.Context, workspaceID string, query string, folderID *string) ([]SearchResult, error)
	GetDocumentByID(ctx context.Context, workspaceID string, id string) (Document, error)
	CreateDocument(ctx context.Context, doc Document, localFilePath string) error
	UpdateDocumentContent(ctx context.Context, workspaceID string, id string, localFilePath string) (Document, error)
	RenameDocument(ctx context.Context, workspaceID string, id string, newName string) (Document, error)
	DeleteDocument(ctx context.Context, workspaceID string, id string) error

	// OpenLocalFile trả về đường dẫn file trên đĩa cục bộ để xem trước/tải xuống
	// cùng hàm dọn dẹp (nếu file được tải tạm từ cloud storage).
	OpenLocalFile(ctx context.Context, doc Document) (localPath string, cleanup func(), err error)
}
