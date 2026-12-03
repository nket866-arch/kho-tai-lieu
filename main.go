package main

import (
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"kho-tai-lieu/internal/library"
)

func resolveListenAddr() string {
	if custom := strings.TrimSpace(os.Getenv("LISTEN_ADDR")); custom != "" {
		return custom
	}
	if port := strings.TrimSpace(os.Getenv("PORT")); port != "" {
		return "0.0.0.0:" + port
	}
	return "127.0.0.1:8080"
}

func main() {
	dataDir := strings.TrimSpace(os.Getenv("DATA_DIR"))
	if dataDir == "" {
		dataDir = filepath.Join(".", "data")
	}
	uploadsDir := filepath.Join(dataDir, "uploads")
	previewsDir := filepath.Join(dataDir, "previews")
	dbPath := filepath.Join(dataDir, "library.sqlite3")
	frontendDistDir := filepath.Join(".", "frontend", "dist")

	if err := os.MkdirAll(uploadsDir, 0o755); err != nil {
		log.Fatalf("không thể tạo thư mục dữ liệu %s: %v", uploadsDir, err)
	}
	if err := os.MkdirAll(previewsDir, 0o755); err != nil {
		log.Fatalf("không thể tạo thư mục bản xem trước %s: %v", previewsDir, err)
	}

	var store library.Store
	supabaseURL := strings.TrimSpace(os.Getenv("SUPABASE_URL"))
	supabaseKey := strings.TrimSpace(os.Getenv("SUPABASE_SERVICE_KEY"))
	supabaseBucket := strings.TrimSpace(os.Getenv("SUPABASE_BUCKET"))

	if supabaseURL != "" && supabaseKey != "" {
		store = library.NewSupabaseStore(supabaseURL, supabaseKey, supabaseBucket, previewsDir)
		log.Printf("Kho Tài Liệu đang dùng chế độ lưu trữ Supabase (%s)", supabaseURL)
	} else {
		db, err := library.OpenDB(dbPath)
		if err != nil {
			log.Fatalf("không thể mở cơ sở dữ liệu %s: %v", dbPath, err)
		}
		defer db.Close()
		store = library.NewLocalStore(db, uploadsDir, previewsDir)
	}

	handler := library.NewRouterWithStore(store, previewsDir, frontendDistDir)
	listenAddr := resolveListenAddr()

	log.Printf("Kho Tài Liệu đang chạy tại http://%s", listenAddr)
	if err := http.ListenAndServe(listenAddr, handler); err != nil {
		log.Fatalf("lỗi máy chủ HTTP: %v", err)
	}
}
