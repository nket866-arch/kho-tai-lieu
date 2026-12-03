package library

import (
	"strings"
	"unicode"
)

// SearchResult mở rộng Document kèm thông tin đoạn trích khớp từ khóa.
type SearchResult struct {
	Document
	MatchType string `json:"match_type"`
	Snippet   string `json:"snippet,omitempty"`
}

// MatchAndBuildSnippet kiểm tra khớp từ khóa (không phân biệt hoa/thường và hỗ trợ tìm không dấu)
// trên tên file và nội dung văn bản, trả về loại khớp và đoạn trích ngắn.
func MatchAndBuildSnippet(doc Document, contentText string, query string) (matched bool, matchType string, snippet string) {
	q := strings.TrimSpace(query)
	if q == "" {
		return false, "", ""
	}

	nameMatch := containsFold(doc.DisplayName, q)
	idx, matchLen := findFoldRange(contentText, q)
	contentMatch := idx >= 0

	if !nameMatch && !contentMatch {
		return false, "", ""
	}

	switch {
	case nameMatch && contentMatch:
		matchType = "both"
	case contentMatch:
		matchType = "content"
	default:
		matchType = "name"
	}

	if contentMatch {
		snippet = extractSnippet(contentText, idx, matchLen)
	}
	return true, matchType, snippet
}

func containsFold(haystack, needle string) bool {
	idx, _ := findFoldRange(haystack, needle)
	return idx >= 0
}

func findFoldRange(haystack, needle string) (startByte int, matchBytes int) {
	if haystack == "" || needle == "" {
		return -1, 0
	}

	// 1. Khớp trực tiếp không phân biệt hoa thường (giữ nguyên dấu tiếng Việt).
	lowerH := strings.ToLower(haystack)
	lowerN := strings.ToLower(needle)
	if pos := strings.Index(lowerH, lowerN); pos >= 0 {
		return pos, len(lowerN)
	}

	// 2. Khớp không dấu tiếng Việt (ví dụ gõ "thuyet hanh vi" tìm được "Thuyết hành vi").
	foldedH, byteOffsets := foldVietnameseWithOffsets(haystack)
	foldedN, _ := foldVietnameseWithOffsets(needle)
	if foldedN == "" {
		return -1, 0
	}
	if pos := strings.Index(foldedH, foldedN); pos >= 0 {
		origStart := byteOffsets[pos]
		endIdx := pos + len(foldedN)
		origEnd := len(haystack)
		if endIdx < len(byteOffsets) {
			origEnd = byteOffsets[endIdx]
		}
		return origStart, origEnd - origStart
	}

	return -1, 0
}

func extractSnippet(text string, matchStart int, matchLen int) string {
	runes := []rune(text)
	runeStart := len([]rune(text[:matchStart]))
	runeEnd := len([]rune(text[:matchStart+matchLen]))

	ctxBefore := 45
	ctxAfter := 85

	start := runeStart - ctxBefore
	if start < 0 {
		start = 0
	}
	end := runeEnd + ctxAfter
	if end > len(runes) {
		end = len(runes)
	}

	prefix := ""
	if start > 0 {
		prefix = "..."
	}
	suffix := ""
	if end < len(runes) {
		suffix = "..."
	}

	snippet := strings.ReplaceAll(string(runes[start:end]), "\n", " ")
	return prefix + strings.TrimSpace(snippet) + suffix
}

func foldVietnameseWithOffsets(s string) (string, []int) {
	var sb strings.Builder
	offsets := make([]int, 0, len(s))
	for byteIdx, r := range s {
		folded := foldVietnameseRune(unicode.ToLower(r))
		for i := 0; i < len(folded); i++ {
			sb.WriteByte(folded[i])
			offsets = append(offsets, byteIdx)
		}
	}
	return sb.String(), offsets
}

func foldVietnameseRune(r rune) string {
	switch r {
	case 'à', 'á', 'ạ', 'ả', 'ã', 'â', 'ầ', 'ấ', 'ậ', 'ẩ', 'ẫ', 'ă', 'ằ', 'ắ', 'ặ', 'ẳ', 'ẵ':
		return "a"
	case 'è', 'é', 'ẹ', 'ẻ', 'ẽ', 'ê', 'ề', 'ế', 'ệ', 'ể', 'ễ':
		return "e"
	case 'ì', 'í', 'ị', 'ỉ', 'ĩ':
		return "i"
	case 'ò', 'ó', 'ọ', 'ỏ', 'õ', 'ô', 'ồ', 'ố', 'ộ', 'ổ', 'ỗ', 'ơ', 'ờ', 'ớ', 'ợ', 'ở', 'ỡ':
		return "o"
	case 'ù', 'ú', 'ụ', 'ủ', 'ũ', 'ư', 'ừ', 'ứ', 'ự', 'ử', 'ữ':
		return "u"
	case 'ỳ', 'ý', 'ỵ', 'ỷ', 'ỹ':
		return "y"
	case 'đ':
		return "d"
	default:
		return string(r)
	}
}
