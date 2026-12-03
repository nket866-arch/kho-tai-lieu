package library

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var (
	ErrLibreOfficeNotFound = errors.New("chưa tìm thấy LibreOffice (soffice.exe) trên máy")
	ErrConversionTimeout   = errors.New("quá thời gian chuyển đổi bản xem trước Office")
)

type conversionCall struct {
	wg  sync.WaitGroup
	err error
}

// OfficeConverter quản lý chuyển đổi file Office sang PDF bằng LibreOffice headless.
type OfficeConverter struct {
	previewsDir string
	sem         chan struct{}
	mu          sync.Mutex
	inFlight    map[string]*conversionCall
}

// NewOfficeConverter tạo bộ chuyển đổi với giới hạn 2 lượt chạy đồng thời.
func NewOfficeConverter(previewsDir string) *OfficeConverter {
	return &OfficeConverter{
		previewsDir: previewsDir,
		sem:         make(chan struct{}, 2),
		inFlight:    make(map[string]*conversionCall),
	}
}

// PreviewPDFPath trả về đường dẫn file PDF cache gắn với ID và phiên bản (storage_key + size).
func (c *OfficeConverter) PreviewPDFPath(doc Document) string {
	base := strings.TrimSuffix(filepath.Base(doc.StorageKey), filepath.Ext(doc.StorageKey))
	cacheName := fmt.Sprintf("%s_%s_%d.pdf", doc.ID, base, doc.SizeBytes)
	return filepath.Join(c.previewsDir, cacheName)
}

// EnsurePDF đảm bảo bản PDF xem trước tồn tại trong data/previews/, dùng lại cache nếu đã có.
func (c *OfficeConverter) EnsurePDF(ctx context.Context, doc Document, sourcePath string) (pdfPath string, cached bool, err error) {
	pdfPath = c.PreviewPDFPath(doc)
	if info, statErr := os.Stat(pdfPath); statErr == nil && info.Size() > 0 {
		return pdfPath, true, nil
	}

	c.mu.Lock()
	if call, running := c.inFlight[pdfPath]; running {
		c.mu.Unlock()
		call.wg.Wait()
		if call.err != nil {
			return "", false, call.err
		}
		return pdfPath, false, nil
	}

	call := &conversionCall{}
	call.wg.Add(1)
	c.inFlight[pdfPath] = call
	c.mu.Unlock()

	defer func() {
		c.mu.Lock()
		delete(c.inFlight, pdfPath)
		c.mu.Unlock()
		call.wg.Done()
	}()

	// Kiểm tra lại cache sau khi vào vùng đơn luồng cho file này.
	if info, statErr := os.Stat(pdfPath); statErr == nil && info.Size() > 0 {
		return pdfPath, true, nil
	}

	sofficePath, findErr := ResolveSofficePath()
	if findErr != nil {
		call.err = findErr
		return "", false, findErr
	}

	// Giới hạn số lượt chuyển đổi đồng thời.
	select {
	case c.sem <- struct{}{}:
		defer func() { <-c.sem }()
	case <-ctx.Done():
		call.err = ctx.Err()
		return "", false, ctx.Err()
	}

	convErr := runLibreOfficeConvert(ctx, sofficePath, sourcePath, pdfPath)
	if convErr != nil {
		call.err = convErr
		return "", false, convErr
	}

	return pdfPath, false, nil
}

// ResolveSofficePath tìm đường dẫn tới soffice.exe từ biến môi trường hoặc vị trí cài đặt chuẩn.
func ResolveSofficePath() (string, error) {
	for _, envKey := range []string{"SOFFICE_PATH", "LIBREOFFICE_PATH"} {
		if raw := strings.TrimSpace(os.Getenv(envKey)); raw != "" {
			if info, err := os.Stat(raw); err == nil && !info.IsDir() {
				return raw, nil
			}
		}
	}

	candidates := []string{
		`C:\Program Files\LibreOffice\program\soffice.exe`,
		`C:\Program Files (x86)\LibreOffice\program\soffice.exe`,
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
	}

	for _, name := range []string{"soffice.exe", "soffice"} {
		if found, err := exec.LookPath(name); err == nil {
			return found, nil
		}
	}

	return "", ErrLibreOfficeNotFound
}

func runLibreOfficeConvert(parentCtx context.Context, sofficePath string, sourcePath string, targetPDFPath string) error {
	tempDir, err := os.MkdirTemp("", "kho-preview-*")
	if err != nil {
		return fmt.Errorf("tạo thư mục tạm: %w", err)
	}
	defer os.RemoveAll(tempDir)

	profileDir := filepath.Join(tempDir, "profile")
	outDir := filepath.Join(tempDir, "out")
	if err := os.MkdirAll(profileDir, 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}

	profileURL := "file:///" + strings.TrimPrefix(filepath.ToSlash(profileDir), "/")
	if _, err := url.Parse(profileURL); err != nil {
		profileURL = "file:///" + filepath.ToSlash(profileDir)
	}

	ctx, cancel := context.WithTimeout(parentCtx, 45*time.Second)
	defer cancel()

	cmd := exec.CommandContext(
		ctx,
		sofficePath,
		"-env:UserInstallation="+profileURL,
		"--headless",
		"--norestore",
		"--invisible",
		"--convert-to",
		"pdf",
		"--outdir",
		outDir,
		sourcePath,
	)
	output, err := cmd.CombinedOutput()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return ErrConversionTimeout
	}
	if err != nil {
		return fmt.Errorf("chuyển đổi LibreOffice thất bại (%v): %s", err, strings.TrimSpace(string(output)))
	}

	baseName := strings.TrimSuffix(filepath.Base(sourcePath), filepath.Ext(sourcePath))
	generatedPDF := filepath.Join(outDir, baseName+".pdf")
	if _, statErr := os.Stat(generatedPDF); statErr != nil {
		matches, _ := filepath.Glob(filepath.Join(outDir, "*.pdf"))
		if len(matches) == 0 {
			return fmt.Errorf("không tìm thấy file PDF sau khi chuyển đổi")
		}
		generatedPDF = matches[0]
	}

	if err := os.MkdirAll(filepath.Dir(targetPDFPath), 0o755); err != nil {
		return err
	}
	tempTarget := targetPDFPath + ".tmp"
	if err := copyFile(generatedPDF, tempTarget); err != nil {
		_ = os.Remove(tempTarget)
		return err
	}
	if err := os.Rename(tempTarget, targetPDFPath); err != nil {
		_ = os.Remove(tempTarget)
		return err
	}

	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
