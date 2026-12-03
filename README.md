# Kho Tài Liệu

Ứng dụng web quản lý tài liệu cá nhân chạy trên máy cục bộ, gồm backend Go (`net/http`), SQLite thuần Go (hỗ trợ FTS5) và frontend Vue 3 + Vite.

## Yêu cầu môi trường

- Go 1.22 trở lên
- Node.js 20 trở lên và npm
- (Tùy chọn) **LibreOffice** để xem trước các file Office (`.docx`, `.doc`, `.odt`, `.rtf`, `.pptx`, `.ppt`, `.odp`, `.xls`, `.ods`) ngay trong trình duyệt

## Định dạng hỗ trợ

| Nhóm định dạng | Đuôi file hỗ trợ | Cách xem trước |
|---|---|---|
| PDF | `.pdf` | Trình xem PDF trực tiếp + mở rộng |
| Tài liệu Office | `.docx`, `.doc`, `.odt`, `.rtf` | Chuyển sang PDF bằng LibreOffice headless, lưu cache tại `data/previews/` |
| Trình chiếu | `.pptx`, `.ppt`, `.odp` | Chuyển sang PDF bằng LibreOffice headless, chuyển slide bằng thanh điều hướng PDF |
| Bảng tính | `.xlsx`, `.csv`, `.tsv` | Đọc trực tiếp dạng bảng có cuộn, giới hạn 200 dòng/lần, chuyển tab giữa nhiều sheet |
| Bảng tính Office cũ | `.xls`, `.ods` | Chuyển sang PDF bằng LibreOffice headless |
| Văn bản & mã nguồn | `.txt`, `.md`, `.json`, `.xml`, `.log`, `.yaml`, `.yml`, `.ini`, `.conf`, `.sql`, `.go`, `.js`, `.ts`, `.vue`, `.html`, `.htm`, `.css`, `.py`, `.sh`, `.bat`, `.ps1` | Hiển thị văn bản an toàn, giữ thụt lề; hỗ trợ Markdown đã làm sạch HTML; cắt phần đầu với file lớn |
| Hình ảnh | `.jpg`, `.jpeg`, `.png`, `.webp`, `.gif`, `.bmp` | Xem ảnh trực tiếp với chế độ Vừa khung / Kích thước thật / Mở rộng |
| Âm thanh / Video | `.mp3`, `.wav`, `.ogg`, `.mp4`, `.webm` | Phát trực tiếp bằng trình duyệt (khi hỗ trợ codec) hoặc tải xuống file gốc |
| Gói nén | `.zip` | Liệt kê tên, loại và dung lượng các mục bên trong mà không bung ra ổ đĩa |

## Cấu hình LibreOffice trên Windows

Backend tự tìm `soffice.exe` theo thứ tự:
1. Biến môi trường `SOFFICE_PATH` hoặc `LIBREOFFICE_PATH`
2. `C:\Program Files\LibreOffice\program\soffice.exe`
3. `C:\Program Files (x86)\LibreOffice\program\soffice.exe`
4. `PATH` hệ thống (`soffice.exe`)

Nếu cài LibreOffice ở đường dẫn khác, đặt biến môi trường trước khi chạy Go:

```powershell
$env:SOFFICE_PATH = "D:\Tools\LibreOffice\program\soffice.exe"
go run .
```

Khi máy chưa cài LibreOffice, ứng dụng vẫn chạy và xem được tất cả các định dạng trực tiếp khác (PDF, XLSX, CSV, văn bản, ảnh, media, ZIP), đồng thời hiển thị hướng dẫn cấu hình ngay trong khung xem trước khi mở file Office.

## Chạy ở chế độ phát triển (2 terminal)

**Terminal 1 — Khởi động backend Go:**

```bash
go run .
```

Backend tự tạo `data/uploads/`, `data/previews/`, khởi tạo `data/library.sqlite3` và lắng nghe tại `http://127.0.0.1:8080`.

**Terminal 2 — Khởi động frontend Vite:**

```bash
cd frontend
npm install
npm run dev
```

Mở trình duyệt tại địa chỉ Vite hiển thị (mặc định `http://127.0.0.1:5173`).

## Chạy bản đã build bằng Go

1. Build frontend:

```bash
cd frontend
npm install
npm run build
```

2. Quay về thư mục gốc và chạy backend Go:

```bash
cd ..
go run .
```

Truy cập `http://127.0.0.1:8080/`.

## Kiểm thử

```bash
gofmt -w .
go mod tidy
go test ./...
```

## Deploy lên Railway (Backend) + Vercel (Frontend)

### 1. Deploy Backend lên Railway

1. Đưa mã nguồn lên một repository GitHub.
2. Trong dự án Railway, chọn **New -> GitHub Repo** và trỏ tới repository của bạn. Railway sẽ tự dùng [Dockerfile](Dockerfile) (đã cài sẵn Go + LibreOffice + font tiếng Việt).
3. Trong mục **Variables**, giữ hoặc đặt `DATA_DIR=/app/data`.
4. Trong mục **Volumes**, gắn một **Volume** tại đường dẫn `/app/data` để lưu bền vững `library.sqlite3`, `uploads/` và `previews/`.
5. Trong mục **Settings -> Networking**, bấm **Generate Domain** để lấy tên miền công khai `https://<your-railway-domain>.up.railway.app`.

### 2. Deploy Frontend lên Vercel

1. Mở [frontend/vercel.json](frontend/vercel.json) và thay `YOUR_RAILWAY_DOMAIN.up.railway.app` bằng tên miền Railway vừa tạo.
2. Push thay đổi lên GitHub.
3. Trên Vercel (**New Project**), chọn repository và đặt **Root Directory** là `frontend` (Framework Preset: `Vite`, Build Command: `npm run build`, Output Directory: `dist`).
4. Bấm **Deploy** để nhận domain miễn phí `https://<your-project>.vercel.app`.
