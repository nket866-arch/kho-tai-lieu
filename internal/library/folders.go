package library

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"time"
)

var (
	ErrInvalidFolderName    = errors.New("tên thư mục không được để trống")
	ErrParentFolderNotFound = errors.New("thư mục cha không tồn tại")
	ErrFolderNotFound       = errors.New("không tìm thấy thư mục")
)

// Folder đại diện cho một thư mục trong kho tài liệu.
type Folder struct {
	ID          string  `json:"id"`
	WorkspaceID string  `json:"workspace_id,omitempty"`
	Name        string  `json:"name"`
	ParentID    *string `json:"parent_id"`
	CreatedAt   string  `json:"created_at"`
}

// ListFolders đọc toàn bộ danh sách thư mục thuộc workspace từ SQLite.
func ListFolders(ctx context.Context, db *sql.DB, workspaceID string) ([]Folder, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT id, workspace_id, name, parent_id, created_at
		FROM folders
		WHERE workspace_id = ?
		ORDER BY name ASC, created_at ASC
	`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	folders := make([]Folder, 0)
	for rows.Next() {
		var f Folder
		if err := rows.Scan(&f.ID, &f.WorkspaceID, &f.Name, &f.ParentID, &f.CreatedAt); err != nil {
			return nil, err
		}
		folders = append(folders, f)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	return folders, nil
}

// CreateFolder tạo thư mục mới ở cấp gốc hoặc bên trong thư mục cha thuộc workspace.
func CreateFolder(ctx context.Context, db *sql.DB, workspaceID string, name string, parentID *string) (Folder, error) {
	trimmedName := strings.TrimSpace(name)
	if trimmedName == "" {
		return Folder{}, ErrInvalidFolderName
	}

	var normalizedParent *string
	if parentID != nil {
		trimmedParent := strings.TrimSpace(*parentID)
		if trimmedParent != "" && trimmedParent != "root" {
			var exists int
			err := db.QueryRowContext(ctx, `SELECT 1 FROM folders WHERE id = ? AND workspace_id = ?`, trimmedParent, workspaceID).Scan(&exists)
			if errors.Is(err, sql.ErrNoRows) {
				return Folder{}, ErrParentFolderNotFound
			}
			if err != nil {
				return Folder{}, err
			}
			normalizedParent = &trimmedParent
		}
	}

	id, err := newID()
	if err != nil {
		return Folder{}, err
	}
	createdAt := time.Now().UTC().Format(time.RFC3339)

	_, err = db.ExecContext(ctx, `
		INSERT INTO folders (id, workspace_id, name, parent_id, created_at)
		VALUES (?, ?, ?, ?, ?)
	`, id, workspaceID, trimmedName, normalizedParent, createdAt)
	if err != nil {
		return Folder{}, err
	}

	return Folder{
		ID:          id,
		WorkspaceID: workspaceID,
		Name:        trimmedName,
		ParentID:    normalizedParent,
		CreatedAt:   createdAt,
	}, nil
}

// RenameFolder đổi tên một thư mục hiện có trong SQLite thuộc workspace.
func RenameFolder(ctx context.Context, db *sql.DB, workspaceID string, id string, newName string) (Folder, error) {
	trimmedID := strings.TrimSpace(id)
	if trimmedID == "" {
		return Folder{}, ErrFolderNotFound
	}
	trimmedName := strings.TrimSpace(newName)
	if trimmedName == "" {
		return Folder{}, ErrInvalidFolderName
	}

	res, err := db.ExecContext(ctx, `UPDATE folders SET name = ? WHERE id = ? AND workspace_id = ?`, trimmedName, trimmedID, workspaceID)
	if err != nil {
		return Folder{}, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return Folder{}, err
	}
	if affected == 0 {
		return Folder{}, ErrFolderNotFound
	}

	var f Folder
	err = db.QueryRowContext(ctx, `
		SELECT id, workspace_id, name, parent_id, created_at
		FROM folders
		WHERE id = ? AND workspace_id = ?
	`, trimmedID, workspaceID).Scan(&f.ID, &f.WorkspaceID, &f.Name, &f.ParentID, &f.CreatedAt)
	if err != nil {
		return Folder{}, err
	}
	return f, nil
}

func newID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}
