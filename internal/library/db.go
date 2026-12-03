package library

import (
	"database/sql"
	"fmt"
	"net/url"

	_ "modernc.org/sqlite"
)

const schemaSQL = `
CREATE TABLE IF NOT EXISTS folders (
	id TEXT PRIMARY KEY,
	workspace_id TEXT NOT NULL DEFAULT 'default',
	name TEXT NOT NULL,
	parent_id TEXT REFERENCES folders(id) ON DELETE CASCADE,
	created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS documents (
	id TEXT PRIMARY KEY,
	workspace_id TEXT NOT NULL DEFAULT 'default',
	folder_id TEXT REFERENCES folders(id) ON DELETE SET NULL,
	display_name TEXT NOT NULL,
	storage_key TEXT NOT NULL,
	file_type TEXT NOT NULL,
	size_bytes INTEGER NOT NULL DEFAULT 0,
	content_text TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL
);
`

// OpenDB mở kết nối SQLite thuần Go (hỗ trợ FTS5), bật khóa ngoại và khởi tạo bảng.
func OpenDB(dbPath string) (*sql.DB, error) {
	dsn := fmt.Sprintf("file:%s?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)", url.PathEscape(dbPath))
	if dbPath == ":memory:" {
		dsn = "file::memory:?cache=shared&_pragma=foreign_keys(1)"
	}

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("mở sqlite: %w", err)
	}

	// SQLite hoạt động ổn định nhất với một kết nối ghi tuần tự.
	db.SetMaxOpenConns(1)

	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("kiểm tra kết nối sqlite: %w", err)
	}

	if _, err := db.Exec("PRAGMA foreign_keys = ON;"); err != nil {
		db.Close()
		return nil, fmt.Errorf("bật khóa ngoại: %w", err)
	}

	if _, err := db.Exec(schemaSQL); err != nil {
		db.Close()
		return nil, fmt.Errorf("tạo bảng: %w", err)
	}

	// Bổ sung cột cho database cũ nếu chưa có.
	_, _ = db.Exec(`ALTER TABLE documents ADD COLUMN content_text TEXT NOT NULL DEFAULT '';`)
	_, _ = db.Exec(`ALTER TABLE folders ADD COLUMN workspace_id TEXT NOT NULL DEFAULT 'default';`)
	_, _ = db.Exec(`ALTER TABLE documents ADD COLUMN workspace_id TEXT NOT NULL DEFAULT 'default';`)
	_, _ = db.Exec(`UPDATE folders SET workspace_id = 'default' WHERE workspace_id = '';`)
	_, _ = db.Exec(`UPDATE documents SET workspace_id = 'default' WHERE workspace_id = '';`)

	return db, nil
}
