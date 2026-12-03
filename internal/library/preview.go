package library

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxTextPreviewBytes = 256 * 1024 // 256 KB
	maxTextPreviewLines = 2000
	maxTablePreviewRows = 200
	maxTablePreviewCols = 50
	maxZipPreviewItems  = 500
)

type PreviewResponse struct {
	Mode           string     `json:"mode"`
	ContentURL     string     `json:"content_url,omitempty"`
	MimeType       string     `json:"mime_type,omitempty"`
	Converted      bool       `json:"converted,omitempty"`
	Cached         bool       `json:"cached,omitempty"`
	IsPresentation bool       `json:"is_presentation,omitempty"`
	MatchPage      int        `json:"match_page,omitempty"`
	TotalPages     int        `json:"total_pages,omitempty"`
	Content        string     `json:"content,omitempty"`
	IsMarkdown     bool       `json:"is_markdown,omitempty"`
	TotalBytes     int64      `json:"total_bytes,omitempty"`
	Truncated      bool       `json:"truncated,omitempty"`
	Sheets         []string   `json:"sheets,omitempty"`
	ActiveSheet    string     `json:"active_sheet,omitempty"`
	Rows           [][]string `json:"rows,omitempty"`
	TotalRows      int        `json:"total_rows,omitempty"`
	MaxRows        int        `json:"max_rows,omitempty"`
	Entries        []ZipEntry `json:"entries,omitempty"`
	TotalEntries   int        `json:"total_entries,omitempty"`
}

type ZipEntry struct {
	Name             string `json:"name"`
	IsDir            bool   `json:"is_dir"`
	CompressedSize   uint64 `json:"compressed_size"`
	UncompressedSize uint64 `json:"uncompressed_size"`
	ModifiedAt       string `json:"modified_at"`
}

// BuildPreview tạo dữ liệu xem trước phù hợp cho từng nhóm định dạng.
func BuildPreview(ctx context.Context, converter *OfficeConverter, doc Document, filePath string, requestedSheet string, searchQuery string) (PreviewResponse, error) {
	if err := ValidateFileContent(filePath, doc.FileType); err != nil {
		return PreviewResponse{}, err
	}

	ft := strings.ToUpper(strings.TrimSpace(doc.FileType))
	switch ft {
	case "PDF":
		matchPage, totalPages := findPDFMatchPage(filePath, doc.ContentText, searchQuery)
		return PreviewResponse{
			Mode:       "pdf",
			ContentURL: fmt.Sprintf("/api/documents/%s/content", doc.ID),
			MimeType:   "application/pdf",
			MatchPage:  matchPage,
			TotalPages: totalPages,
		}, nil

	case "JPG", "JPEG", "PNG", "WEBP", "GIF", "BMP":
		return PreviewResponse{
			Mode:       "image",
			ContentURL: fmt.Sprintf("/api/documents/%s/content", doc.ID),
			MimeType:   ContentTypeForFileType(ft),
		}, nil

	case "MP3", "WAV", "OGG":
		return PreviewResponse{
			Mode:       "audio",
			ContentURL: fmt.Sprintf("/api/documents/%s/content", doc.ID),
			MimeType:   ContentTypeForFileType(ft),
		}, nil

	case "MP4", "WEBM":
		return PreviewResponse{
			Mode:       "video",
			ContentURL: fmt.Sprintf("/api/documents/%s/content", doc.ID),
			MimeType:   ContentTypeForFileType(ft),
		}, nil

	case "TXT", "MD", "JSON", "XML", "LOG", "YAML", "YML", "INI", "CONF", "SQL", "GO", "JS", "TS", "VUE", "HTML", "HTM", "CSS", "PY", "SH", "BAT", "PS1":
		return readTextPreview(filePath, doc.SizeBytes, ft == "MD")

	case "CSV", "TSV":
		delimiter := ','
		if ft == "TSV" {
			delimiter = '\t'
		}
		return readDelimitedTablePreview(filePath, delimiter)

	case "XLSX":
		return readXLSXPreview(filePath, requestedSheet)

	case "ZIP":
		return readZipPreview(filePath)

	case "DOCX", "DOC", "ODT", "RTF", "PPTX", "PPT", "ODP", "XLS", "ODS":
		pdfPath, cached, err := converter.EnsurePDF(ctx, doc, filePath)
		if err != nil {
			return PreviewResponse{}, err
		}
		isPresentation := ft == "PPTX" || ft == "PPT" || ft == "ODP"
		sourceText := doc.ContentText
		if sourceText == "" {
			sourceText = ExtractDocumentText(filePath, ft)
		}
		matchPage, totalPages := findPDFMatchPage(pdfPath, sourceText, searchQuery)
		return PreviewResponse{
			Mode:           "pdf",
			Converted:      true,
			Cached:         cached,
			IsPresentation: isPresentation,
			MatchPage:      matchPage,
			TotalPages:     totalPages,
			ContentURL:     fmt.Sprintf("/api/documents/%s/preview-pdf", doc.ID),
			MimeType:       "application/pdf",
		}, nil

	default:
		return PreviewResponse{Mode: "unsupported"}, nil
	}
}

func readTextPreview(filePath string, totalBytes int64, isMarkdown bool) (PreviewResponse, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return PreviewResponse{}, err
	}
	defer f.Close()

	buf := make([]byte, maxTextPreviewBytes+1)
	n, err := io.ReadFull(f, buf)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return PreviewResponse{}, err
	}
	truncatedByBytes := n > maxTextPreviewBytes
	if truncatedByBytes {
		n = maxTextPreviewBytes
	}

	raw := buf[:n]
	// Cắt ở ranh giới UTF-8 hợp lệ nếu bị cắt giữa ký tự.
	for len(raw) > 0 && !utf8.Valid(raw) {
		raw = raw[:len(raw)-1]
	}

	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 64*1024), maxTextPreviewBytes)
	var lines []string
	truncatedByLines := false
	for scanner.Scan() {
		if len(lines) >= maxTextPreviewLines {
			truncatedByLines = true
			break
		}
		lines = append(lines, scanner.Text())
	}

	content := strings.Join(lines, "\n")
	return PreviewResponse{
		Mode:       "text",
		Content:    content,
		IsMarkdown: isMarkdown,
		TotalBytes: totalBytes,
		Truncated:  truncatedByBytes || truncatedByLines,
	}, nil
}

func readDelimitedTablePreview(filePath string, delimiter rune) (PreviewResponse, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return PreviewResponse{}, err
	}
	defer f.Close()

	reader := csv.NewReader(f)
	reader.Comma = delimiter
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = true

	rows := make([][]string, 0)
	totalRows := 0
	truncated := false

	for {
		rec, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return PreviewResponse{}, ErrInvalidFileContent
		}
		totalRows++
		if len(rows) < maxTablePreviewRows {
			if len(rec) > maxTablePreviewCols {
				rec = rec[:maxTablePreviewCols]
			}
			rows = append(rows, rec)
		} else {
			truncated = true
		}
	}

	return PreviewResponse{
		Mode:        "table",
		Sheets:      []string{"Dữ liệu"},
		ActiveSheet: "Dữ liệu",
		Rows:        rows,
		TotalRows:   totalRows,
		Truncated:   truncated,
		MaxRows:     maxTablePreviewRows,
	}, nil
}

func readZipPreview(filePath string) (PreviewResponse, error) {
	r, err := zip.OpenReader(filePath)
	if err != nil {
		return PreviewResponse{}, ErrInvalidFileContent
	}
	defer r.Close()

	total := len(r.File)
	limit := total
	truncated := false
	if limit > maxZipPreviewItems {
		limit = maxZipPreviewItems
		truncated = true
	}

	entries := make([]ZipEntry, 0, limit)
	for i := 0; i < limit; i++ {
		f := r.File[i]
		entries = append(entries, ZipEntry{
			Name:             f.Name,
			IsDir:            f.FileInfo().IsDir(),
			CompressedSize:   f.CompressedSize64,
			UncompressedSize: f.UncompressedSize64,
			ModifiedAt:       f.Modified.UTC().Format(time.RFC3339),
		})
	}

	return PreviewResponse{
		Mode:         "zip",
		Entries:      entries,
		TotalEntries: total,
		Truncated:    truncated,
	}, nil
}

// --- Pure Go XLSX OOXML Reader ---

type xlsxWorkbookXML struct {
	Sheets []struct {
		Name    string `xml:"name,attr"`
		SheetID string `xml:"sheetId,attr"`
		RID     string `xml:"id,attr"`
	} `xml:"sheets>sheet"`
}

type xlsxRelsXML struct {
	Relationships []struct {
		ID     string `xml:"Id,attr"`
		Target string `xml:"Target,attr"`
	} `xml:"Relationship"`
}

type xlsxSSTXML struct {
	Items []struct {
		T    string `xml:"t"`
		Runs []struct {
			T string `xml:"t"`
		} `xml:"r"`
	} `xml:"si"`
}

type xlsxWorksheetXML struct {
	Rows []struct {
		R     int `xml:"r,attr"`
		Cells []struct {
			Ref    string `xml:"r,attr"`
			Type   string `xml:"t,attr"`
			Value  string `xml:"v"`
			Inline struct {
				T    string `xml:"t"`
				Runs []struct {
					T string `xml:"t"`
				} `xml:"r"`
			} `xml:"is"`
		} `xml:"c"`
	} `xml:"sheetData>row"`
}

func readXLSXPreview(filePath string, requestedSheet string) (PreviewResponse, error) {
	zr, err := zip.OpenReader(filePath)
	if err != nil {
		return PreviewResponse{}, ErrInvalidFileContent
	}
	defer zr.Close()

	fileMap := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		fileMap[f.Name] = f
	}

	var wb xlsxWorkbookXML
	if err := decodeZipXML(fileMap["xl/workbook.xml"], &wb); err != nil || len(wb.Sheets) == 0 {
		return PreviewResponse{}, ErrInvalidFileContent
	}

	relTargets := map[string]string{}
	if relFile, ok := fileMap["xl/_rels/workbook.xml.rels"]; ok {
		var rels xlsxRelsXML
		if err := decodeZipXML(relFile, &rels); err == nil {
			for _, rel := range rels.Relationships {
				target := strings.TrimPrefix(rel.Target, "/")
				if !strings.HasPrefix(target, "xl/") {
					target = path.Clean("xl/" + target)
				}
				relTargets[rel.ID] = target
			}
		}
	}

	var sharedStrings []string
	if sstFile, ok := fileMap["xl/sharedStrings.xml"]; ok {
		var sst xlsxSSTXML
		if err := decodeZipXML(sstFile, &sst); err == nil {
			sharedStrings = make([]string, len(sst.Items))
			for i, item := range sst.Items {
				if item.T != "" {
					sharedStrings[i] = item.T
				} else if len(item.Runs) > 0 {
					var sb strings.Builder
					for _, run := range item.Runs {
						sb.WriteString(run.T)
					}
					sharedStrings[i] = sb.String()
				}
			}
		}
	}

	sheetNames := make([]string, 0, len(wb.Sheets))
	activeIndex := 0
	for i, s := range wb.Sheets {
		sheetNames = append(sheetNames, s.Name)
		if requestedSheet != "" && s.Name == requestedSheet {
			activeIndex = i
		}
	}

	selected := wb.Sheets[activeIndex]
	sheetPath := relTargets[selected.RID]
	if sheetPath == "" {
		sheetPath = fmt.Sprintf("xl/worksheets/sheet%d.xml", activeIndex+1)
	}

	sheetZipFile, ok := fileMap[sheetPath]
	if !ok {
		return PreviewResponse{}, ErrInvalidFileContent
	}

	var ws xlsxWorksheetXML
	if err := decodeZipXML(sheetZipFile, &ws); err != nil {
		return PreviewResponse{}, ErrInvalidFileContent
	}

	totalRows := len(ws.Rows)
	truncated := totalRows > maxTablePreviewRows
	rowLimit := totalRows
	if rowLimit > maxTablePreviewRows {
		rowLimit = maxTablePreviewRows
	}

	maxCols := 0
	parsedRows := make([][]string, 0, rowLimit)
	for i := 0; i < rowLimit; i++ {
		row := ws.Rows[i]
		rowCells := make([]string, 0)
		for colFallback, cell := range row.Cells {
			colIdx := colFallback
			if parsedIdx, ok := parseColumnIndex(cell.Ref); ok {
				colIdx = parsedIdx
			}
			if colIdx >= maxTablePreviewCols {
				continue
			}
			for len(rowCells) <= colIdx {
				rowCells = append(rowCells, "")
			}

			val := cell.Value
			switch cell.Type {
			case "s":
				if idx, err := strconv.Atoi(strings.TrimSpace(cell.Value)); err == nil && idx >= 0 && idx < len(sharedStrings) {
					val = sharedStrings[idx]
				}
			case "inlineStr":
				if cell.Inline.T != "" {
					val = cell.Inline.T
				} else if len(cell.Inline.Runs) > 0 {
					var sb strings.Builder
					for _, run := range cell.Inline.Runs {
						sb.WriteString(run.T)
					}
					val = sb.String()
				}
			case "b":
				if cell.Value == "1" {
					val = "TRUE"
				} else if cell.Value == "0" {
					val = "FALSE"
				}
			}
			rowCells[colIdx] = val
		}
		if len(rowCells) > maxCols {
			maxCols = len(rowCells)
		}
		parsedRows = append(parsedRows, rowCells)
	}

	// Chuẩn hóa độ dài các hàng cho bảng đều nhau.
	for i := range parsedRows {
		for len(parsedRows[i]) < maxCols {
			parsedRows[i] = append(parsedRows[i], "")
		}
	}

	return PreviewResponse{
		Mode:        "table",
		Sheets:      sheetNames,
		ActiveSheet: selected.Name,
		Rows:        parsedRows,
		TotalRows:   totalRows,
		Truncated:   truncated,
		MaxRows:     maxTablePreviewRows,
	}, nil
}

func decodeZipXML(zf *zip.File, dst any) error {
	if zf == nil {
		return ErrInvalidFileContent
	}
	rc, err := zf.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	return xml.NewDecoder(io.LimitReader(rc, 20<<20)).Decode(dst)
}

func parseColumnIndex(cellRef string) (int, bool) {
	if cellRef == "" {
		return 0, false
	}
	col := 0
	foundLetter := false
	for i := 0; i < len(cellRef); i++ {
		ch := cellRef[i]
		if ch >= 'A' && ch <= 'Z' {
			foundLetter = true
			col = col*26 + int(ch-'A'+1)
		} else if ch >= 'a' && ch <= 'z' {
			foundLetter = true
			col = col*26 + int(ch-'a'+1)
		} else {
			break
		}
	}
	if !foundLetter {
		return 0, false
	}
	return col - 1, true
}

var pdfPageTypeRe = regexp.MustCompile(`/Type\s*/Page\b`)

func findPDFMatchPage(pdfPath string, fallbackText string, query string) (matchPage int, totalPages int) {
	q := strings.TrimSpace(query)
	if q == "" || pdfPath == "" {
		return 0, 0
	}

	// 1. Dùng pdftotext nếu có (chính xác từng trang theo ký tự \f).
	if pdftotextPath, err := exec.LookPath("pdftotext"); err == nil {
		if out, runErr := exec.Command(pdftotextPath, "-enc", "UTF-8", "-q", pdfPath, "-").Output(); runErr == nil && len(out) > 0 {
			pages := strings.Split(string(out), "\f")
			if len(pages) > 1 && strings.TrimSpace(pages[len(pages)-1]) == "" {
				pages = pages[:len(pages)-1]
			}
			totalPages = len(pages)
			for i, pageText := range pages {
				if containsFold(pageText, q) {
					return i + 1, totalPages
				}
			}
		}
	}

	// 2. Dùng thư viện thuần Go (ledongthuc/pdf) để tìm chính xác từng trang khi không có pdftotext.
	if pages, total := extractPDFPagesWithGo(pdfPath); total > 0 {
		totalPages = total
		hasText := false
		for i, pageText := range pages {
			if strings.TrimSpace(pageText) != "" {
				hasText = true
			}
			if containsFold(pageText, q) {
				return i + 1, totalPages
			}
		}
		if hasText {
			return 0, totalPages
		}
	}

	// 3. Fallback: đếm số trang PDF và ước lượng vị trí trang theo chỉ số từ khóa trong văn bản.
	if totalPages <= 0 {
		if data, err := os.ReadFile(pdfPath); err == nil {
			if len(data) > 16<<20 {
				data = data[:16<<20]
			}
			totalPages = len(pdfPageTypeRe.FindAllIndex(data, -1))
		}
	}
	if totalPages <= 0 {
		totalPages = 1
	}

	if fallbackText == "" {
		return 0, totalPages
	}
	idx, _ := findFoldRange(fallbackText, q)
	if idx < 0 {
		return 0, totalPages
	}

	ratio := float64(idx) / float64(len(fallbackText))
	estimated := int(ratio*float64(totalPages)) + 1
	if estimated < 1 {
		estimated = 1
	}
	if estimated > totalPages {
		estimated = totalPages
	}
	return estimated, totalPages
}
