package library

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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

	convertSourcePath := sourcePath
	if strings.EqualFold(doc.FileType, "DOCX") || strings.EqualFold(filepath.Ext(sourcePath), ".docx") {
		if normPath, cleanupNorm, normErr := prepareReadingDOCXWithTimesNewRoman(sourcePath); normErr == nil {
			convertSourcePath = normPath
			defer cleanupNorm()
		}
	}

	convErr := runLibreOfficeConvert(ctx, sofficePath, convertSourcePath, pdfPath)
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

var (
	reDOCXRFontsTag    = regexp.MustCompile(`<w:rFonts\b[^>]*/?>`)
	reDOCXStylesOpen   = regexp.MustCompile(`<w:styles\b[^>]*>`)
	reDOCXDocDefaults  = regexp.MustCompile(`(?s)<w:docDefaults>.*?</w:docDefaults>`)
	reDOCXRPrDefault   = regexp.MustCompile(`(?s)<w:rPrDefault>.*?</w:rPrDefault>`)
	reDOCXThemeTypefac = regexp.MustCompile(`(<a:(?:latin|ea|cs)\b[^>]*\btypeface=)"[^"]*"`)
)

const timesNewRomanRFonts = `<w:rFonts w:ascii="Times New Roman" w:hAnsi="Times New Roman" w:cs="Times New Roman" w:eastAsia="Times New Roman"/>`

func normalizeDOCXFontsXML(partName string, content string) string {
	switch {
	case partName == "word/theme/theme1.xml":
		return reDOCXThemeTypefac.ReplaceAllString(content, `${1}"Times New Roman"`)
	case partName == "word/styles.xml":
		updated := reDOCXRFontsTag.ReplaceAllString(content, timesNewRomanRFonts)
		if !reDOCXDocDefaults.MatchString(updated) {
			if loc := reDOCXStylesOpen.FindStringIndex(updated); loc != nil {
				insert := `<w:docDefaults><w:rPrDefault><w:rPr>` + timesNewRomanRFonts + `</w:rPr></w:rPrDefault></w:docDefaults>`
				updated = updated[:loc[1]] + insert + updated[loc[1]:]
			}
		} else if !reDOCXRPrDefault.MatchString(updated) {
			updated = strings.Replace(updated, `<w:docDefaults>`, `<w:docDefaults><w:rPrDefault><w:rPr>`+timesNewRomanRFonts+`</w:rPr></w:rPrDefault>`, 1)
		}
		return updated
	case strings.HasPrefix(partName, "word/") && strings.HasSuffix(partName, ".xml"):
		return reDOCXRFontsTag.ReplaceAllString(content, timesNewRomanRFonts)
	default:
		return content
	}
}

// prepareReadingDOCXWithTimesNewRoman tạo bản sao tạm của file DOCX với font hiển thị
// chuẩn hóa sang Times New Roman để render bản đọc PDF mà không sửa file gốc.
func prepareReadingDOCXWithTimesNewRoman(sourcePath string) (string, func(), error) {
	zr, err := zip.OpenReader(sourcePath)
	if err != nil {
		return "", func() {}, err
	}
	defer zr.Close()

	tmpFile, err := os.CreateTemp("", "kho-read-tnr-*.docx")
	if err != nil {
		return "", func() {}, err
	}
	tmpPath := tmpFile.Name()
	cleanup := func() { _ = os.Remove(tmpPath) }

	zw := zip.NewWriter(tmpFile)
	for _, f := range zr.File {
		w, createErr := zw.Create(f.Name)
		if createErr != nil {
			_ = zw.Close()
			_ = tmpFile.Close()
			cleanup()
			return "", func() {}, createErr
		}
		rc, openErr := f.Open()
		if openErr != nil {
			_ = zw.Close()
			_ = tmpFile.Close()
			cleanup()
			return "", func() {}, openErr
		}

		if strings.HasPrefix(f.Name, "word/") && strings.HasSuffix(f.Name, ".xml") {
			rawBytes, readErr := io.ReadAll(io.LimitReader(rc, 32<<20))
			_ = rc.Close()
			if readErr != nil {
				_ = zw.Close()
				_ = tmpFile.Close()
				cleanup()
				return "", func() {}, readErr
			}
			normalized := normalizeDOCXFontsXML(f.Name, string(rawBytes))
			if _, writeErr := io.WriteString(w, normalized); writeErr != nil {
				_ = zw.Close()
				_ = tmpFile.Close()
				cleanup()
				return "", func() {}, writeErr
			}
			continue
		}

		if _, copyErr := io.Copy(w, rc); copyErr != nil {
			_ = rc.Close()
			_ = zw.Close()
			_ = tmpFile.Close()
			cleanup()
			return "", func() {}, copyErr
		}
		_ = rc.Close()
	}

	if err := zw.Close(); err != nil {
		_ = tmpFile.Close()
		cleanup()
		return "", func() {}, err
	}
	if err := tmpFile.Close(); err != nil {
		cleanup()
		return "", func() {}, err
	}
	return tmpPath, cleanup, nil
}
