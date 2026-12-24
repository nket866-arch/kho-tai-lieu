package library

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	supabaseQueryTimeout   = 15 * time.Second
	supabaseMaxAttempts    = 3
	supabaseRetryBaseDelay = 450 * time.Millisecond
)

// SupabaseStore lưu metadata bằng Supabase PostgREST và file gốc trong Supabase Storage bucket.
type SupabaseStore struct {
	baseURL     string
	serviceKey  string
	bucket      string
	previewsDir string
	client      *http.Client
}

func NewSupabaseStore(baseURL string, serviceKey string, bucket string, previewsDir string) *SupabaseStore {
	if strings.TrimSpace(bucket) == "" {
		bucket = "uploads"
	}
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 25 * time.Second,
		IdleConnTimeout:       90 * time.Second,
		MaxIdleConns:          20,
	}
	return &SupabaseStore{
		baseURL:     strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		serviceKey:  strings.TrimSpace(serviceKey),
		bucket:      bucket,
		previewsDir: previewsDir,
		client: &http.Client{
			Timeout:   90 * time.Second,
			Transport: transport,
		},
	}
}

func isRetryableSupabaseStatus(status int) bool {
	switch status {
	case http.StatusRequestTimeout,
		http.StatusTooManyRequests,
		http.StatusInternalServerError,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

func readSupabaseErrorSnippet(body io.Reader) string {
	if body == nil {
		return ""
	}
	data, err := io.ReadAll(io.LimitReader(body, 512))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func parseRetryAfterHeader(raw string) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if secs, err := strconv.Atoi(raw); err == nil {
		if secs <= 0 {
			return 0
		}
		d := time.Duration(secs) * time.Second
		if d > 10*time.Second {
			return 10 * time.Second
		}
		return d
	}
	if ts, err := http.ParseTime(raw); err == nil {
		d := time.Until(ts)
		if d <= 0 {
			return 0
		}
		if d > 10*time.Second {
			return 10 * time.Second
		}
		return d
	}
	return 0
}

func waitRetryDelay(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func waitRetryBackoff(ctx context.Context, attempt int, retryAfter time.Duration) error {
	delay := time.Duration(attempt) * supabaseRetryBaseDelay
	if retryAfter > delay {
		delay = retryAfter
	}
	return waitRetryDelay(ctx, delay)
}

func (s *SupabaseStore) newRequest(ctx context.Context, method, path string, body io.Reader, contentType string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, s.baseURL+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("apikey", s.serviceKey)
	req.Header.Set("Authorization", "Bearer "+s.serviceKey)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	return req, nil
}

// doRequestWithRetry thực thi request với retry cho lỗi mạng hoặc 408/429/5xx tạm thời.
func (s *SupabaseStore) doRequestWithRetry(
	ctx context.Context,
	perAttemptTimeout time.Duration,
	maxAttempts int,
	buildReq func(attemptCtx context.Context) (*http.Request, error),
) (*http.Response, func(), error) {
	if maxAttempts < 1 {
		maxAttempts = 1
	}

	var nextRetryAfter time.Duration
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if attempt > 0 {
			if err := waitRetryBackoff(ctx, attempt, nextRetryAfter); err != nil {
				return nil, func() {}, err
			}
			nextRetryAfter = 0
		}

		attemptCtx := ctx
		cancel := func() {}
		if perAttemptTimeout > 0 {
			attemptCtx, cancel = context.WithTimeout(ctx, perAttemptTimeout)
		}

		req, err := buildReq(attemptCtx)
		if err != nil {
			cancel()
			return nil, func() {}, err
		}

		resp, err := s.client.Do(req)
		if err != nil {
			cancel()
			if ctx.Err() == nil && attempt+1 < maxAttempts {
				continue
			}
			return nil, func() {}, err
		}

		if isRetryableSupabaseStatus(resp.StatusCode) && attempt+1 < maxAttempts {
			nextRetryAfter = parseRetryAfterHeader(resp.Header.Get("Retry-After"))
			_ = readSupabaseErrorSnippet(resp.Body)
			_ = resp.Body.Close()
			cancel()
			continue
		}

		return resp, cancel, nil
	}

	return nil, func() {}, context.DeadlineExceeded
}

func (s *SupabaseStore) doJSONRequest(
	ctx context.Context,
	method string,
	path string,
	payload []byte,
	headers map[string]string,
	opName string,
	out any,
) error {
	resp, cancel, err := s.doRequestWithRetry(ctx, supabaseQueryTimeout, supabaseMaxAttempts, func(attemptCtx context.Context) (*http.Request, error) {
		var body io.Reader
		contentType := ""
		if payload != nil {
			body = bytes.NewReader(payload)
			contentType = "application/json"
		}
		req, reqErr := s.newRequest(attemptCtx, method, path, body, contentType)
		if reqErr != nil {
			return nil, reqErr
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		return req, nil
	})
	if err != nil {
		return fmt.Errorf("%s: %w", opName, err)
	}
	defer func() {
		_ = resp.Body.Close()
		cancel()
	}()

	if resp.StatusCode >= 400 {
		snippet := readSupabaseErrorSnippet(resp.Body)
		if snippet != "" {
			return fmt.Errorf("%s status %d: %s", opName, resp.StatusCode, snippet)
		}
		return fmt.Errorf("%s status %d", opName, resp.StatusCode)
	}

	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			return fmt.Errorf("%s decode: %w", opName, err)
		}
	}
	return nil
}

func (s *SupabaseStore) Ping(ctx context.Context) error {
	return s.doJSONRequest(ctx, http.MethodGet, "/rest/v1/folders?select=id&limit=1", nil, nil, "supabase ping", nil)
}

func (s *SupabaseStore) ListFolders(ctx context.Context, workspaceID string) ([]Folder, error) {
	path := "/rest/v1/folders?select=id,workspace_id,name,parent_id,created_at&workspace_id=eq." + url.QueryEscape(workspaceID) + "&order=name.asc,created_at.asc"
	folders := make([]Folder, 0)
	if err := s.doJSONRequest(ctx, http.MethodGet, path, nil, nil, "supabase list folders", &folders); err != nil {
		return nil, err
	}
	return folders, nil
}

func (s *SupabaseStore) folderExists(ctx context.Context, workspaceID string, id string) (bool, error) {
	path := "/rest/v1/folders?select=id&id=eq." + url.QueryEscape(id) + "&workspace_id=eq." + url.QueryEscape(workspaceID) + "&limit=1"
	var items []struct {
		ID string `json:"id"`
	}
	if err := s.doJSONRequest(ctx, http.MethodGet, path, nil, nil, "supabase check folder", &items); err != nil {
		return false, err
	}
	return len(items) > 0, nil
}

func (s *SupabaseStore) CreateFolder(ctx context.Context, workspaceID string, name string, parentID *string) (Folder, error) {
	trimmedName := strings.TrimSpace(name)
	if trimmedName == "" {
		return Folder{}, ErrInvalidFolderName
	}

	var normalizedParent *string
	if parentID != nil {
		trimmedParent := strings.TrimSpace(*parentID)
		if trimmedParent != "" && trimmedParent != "root" {
			exists, err := s.folderExists(ctx, workspaceID, trimmedParent)
			if err != nil {
				return Folder{}, err
			}
			if !exists {
				return Folder{}, ErrParentFolderNotFound
			}
			normalizedParent = &trimmedParent
		}
	}

	id, err := newID()
	if err != nil {
		return Folder{}, err
	}
	folder := Folder{
		ID:          id,
		WorkspaceID: workspaceID,
		Name:        trimmedName,
		ParentID:    normalizedParent,
		CreatedAt:   time.Now().UTC().Format(time.RFC3339),
	}

	payload, _ := json.Marshal(folder)
	headers := map[string]string{"Prefer": "return=representation"}
	if err := s.doJSONRequest(ctx, http.MethodPost, "/rest/v1/folders", payload, headers, "supabase create folder", nil); err != nil {
		return Folder{}, err
	}
	return folder, nil
}

func (s *SupabaseStore) RenameFolder(ctx context.Context, workspaceID string, id string, newName string) (Folder, error) {
	trimmedID := strings.TrimSpace(id)
	if trimmedID == "" {
		return Folder{}, ErrFolderNotFound
	}
	trimmedName := strings.TrimSpace(newName)
	if trimmedName == "" {
		return Folder{}, ErrInvalidFolderName
	}

	payload, _ := json.Marshal(map[string]string{"name": trimmedName})
	path := "/rest/v1/folders?id=eq." + url.QueryEscape(trimmedID) + "&workspace_id=eq." + url.QueryEscape(workspaceID)
	headers := map[string]string{"Prefer": "return=representation"}
	var updated []Folder
	if err := s.doJSONRequest(ctx, http.MethodPatch, path, payload, headers, "supabase rename folder", &updated); err != nil {
		return Folder{}, err
	}
	if len(updated) == 0 {
		return Folder{}, ErrFolderNotFound
	}
	return updated[0], nil
}

func (s *SupabaseStore) ListDocuments(ctx context.Context, workspaceID string, folderID *string) ([]Document, error) {
	path := "/rest/v1/documents?select=id,workspace_id,folder_id,display_name,storage_key,file_type,size_bytes,created_at&workspace_id=eq." + url.QueryEscape(workspaceID) + "&order=created_at.desc,display_name.asc"
	if folderID != nil {
		if *folderID == "root" {
			path += "&folder_id=is.null"
		} else {
			path += "&folder_id=eq." + url.QueryEscape(*folderID)
		}
	}
	docs := make([]Document, 0)
	if err := s.doJSONRequest(ctx, http.MethodGet, path, nil, nil, "supabase list docs", &docs); err != nil {
		return nil, err
	}
	return docs, nil
}

func (s *SupabaseStore) GetDocumentByID(ctx context.Context, workspaceID string, id string) (Document, error) {
	path := "/rest/v1/documents?select=id,workspace_id,folder_id,display_name,storage_key,file_type,size_bytes,created_at&id=eq." + url.QueryEscape(id) + "&workspace_id=eq." + url.QueryEscape(workspaceID) + "&limit=1"
	var docs []Document
	if err := s.doJSONRequest(ctx, http.MethodGet, path, nil, nil, "supabase get doc", &docs); err != nil {
		return Document{}, err
	}
	if len(docs) == 0 {
		return Document{}, sql.ErrNoRows
	}
	return docs[0], nil
}

func (s *SupabaseStore) SearchDocuments(ctx context.Context, workspaceID string, query string, folderID *string) ([]SearchResult, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return make([]SearchResult, 0), nil
	}

	path := "/rest/v1/documents?select=id,workspace_id,folder_id,display_name,storage_key,file_type,size_bytes,content_text,created_at&workspace_id=eq." + url.QueryEscape(workspaceID) + "&order=created_at.desc,display_name.asc"
	if folderID != nil {
		if *folderID == "root" {
			path += "&folder_id=is.null"
		} else {
			path += "&folder_id=eq." + url.QueryEscape(*folderID)
		}
	}

	docs := make([]Document, 0)
	if err := s.doJSONRequest(ctx, http.MethodGet, path, nil, nil, "supabase search docs", &docs); err != nil {
		return nil, err
	}

	results := make([]SearchResult, 0)
	for _, d := range docs {
		if d.ContentText == "" {
			if localPath, cleanup, openErr := s.OpenLocalFile(ctx, d); openErr == nil {
				extracted := ExtractDocumentText(localPath, d.FileType)
				cleanup()
				if extracted == "" {
					extracted = " "
				}
				d.ContentText = extracted
				s.updateContentText(ctx, workspaceID, d.ID, extracted)
			}
		}

		if matched, matchType, snippet := MatchAndBuildSnippet(d, d.ContentText, q); matched {
			d.ContentText = ""
			results = append(results, SearchResult{
				Document:  d,
				MatchType: matchType,
				Snippet:   snippet,
			})
		}
	}
	return results, nil
}

func (s *SupabaseStore) updateContentText(ctx context.Context, workspaceID string, id string, text string) {
	payload, _ := json.Marshal(map[string]string{"content_text": text})
	path := "/rest/v1/documents?id=eq." + url.QueryEscape(id) + "&workspace_id=eq." + url.QueryEscape(workspaceID)
	_ = s.doJSONRequest(ctx, http.MethodPatch, path, payload, nil, "supabase update content_text", nil)
}

func (s *SupabaseStore) uploadStorageObject(ctx context.Context, storageKey string, fileType string, localFilePath string) error {
	f, err := os.Open(localFilePath)
	if err != nil {
		return err
	}
	defer f.Close()

	objectPath := fmt.Sprintf("/storage/v1/object/%s/%s", url.PathEscape(s.bucket), url.PathEscape(filepath.Base(storageKey)))
	contentType := ContentTypeForFileType(fileType)
	resp, cancel, err := s.doRequestWithRetry(ctx, 0, supabaseMaxAttempts, func(attemptCtx context.Context) (*http.Request, error) {
		if _, seekErr := f.Seek(0, io.SeekStart); seekErr != nil {
			return nil, seekErr
		}
		req, reqErr := s.newRequest(attemptCtx, http.MethodPost, objectPath, f, contentType)
		if reqErr != nil {
			return nil, reqErr
		}
		req.Header.Set("x-upsert", "true")
		return req, nil
	})
	if err != nil {
		return fmt.Errorf("supabase storage upload: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
		cancel()
	}()
	if resp.StatusCode >= 400 {
		snippet := readSupabaseErrorSnippet(resp.Body)
		if snippet != "" {
			return fmt.Errorf("supabase storage upload status %d: %s", resp.StatusCode, snippet)
		}
		return fmt.Errorf("supabase storage upload status %d", resp.StatusCode)
	}
	return nil
}

func (s *SupabaseStore) CreateDocument(ctx context.Context, doc Document, localFilePath string) error {
	if doc.FolderID != nil {
		exists, err := s.folderExists(ctx, doc.WorkspaceID, *doc.FolderID)
		if err != nil {
			return err
		}
		if !exists {
			return ErrParentFolderNotFound
		}
	}

	if doc.ContentText == "" {
		doc.ContentText = ExtractDocumentText(localFilePath, doc.FileType)
	}

	defer func() {
		_ = os.Remove(localFilePath)
	}()

	if err := s.uploadStorageObject(ctx, doc.StorageKey, doc.FileType, localFilePath); err != nil {
		return err
	}

	payload, _ := json.Marshal(doc)
	if err := s.doJSONRequest(ctx, http.MethodPost, "/rest/v1/documents", payload, nil, "supabase insert doc", nil); err != nil {
		s.deleteStorageObject(context.Background(), doc.StorageKey)
		return err
	}
	return nil
}

func (s *SupabaseStore) UpdateDocumentContent(ctx context.Context, workspaceID string, id string, localFilePath string) (Document, error) {
	doc, err := s.GetDocumentByID(ctx, workspaceID, id)
	if err != nil {
		return Document{}, err
	}
	info, err := os.Stat(localFilePath)
	if err != nil {
		return Document{}, err
	}
	extracted := ExtractDocumentText(localFilePath, doc.FileType)
	if extracted == "" {
		extracted = " "
	}

	defer func() {
		_ = os.Remove(localFilePath)
	}()

	if err := s.uploadStorageObject(ctx, doc.StorageKey, doc.FileType, localFilePath); err != nil {
		return Document{}, err
	}

	payload, _ := json.Marshal(map[string]any{
		"size_bytes":   info.Size(),
		"content_text": extracted,
	})
	patchPath := "/rest/v1/documents?id=eq." + url.QueryEscape(id) + "&workspace_id=eq." + url.QueryEscape(workspaceID)
	if err := s.doJSONRequest(ctx, http.MethodPatch, patchPath, payload, nil, "supabase metadata update", nil); err != nil {
		return Document{}, err
	}

	doc.SizeBytes = info.Size()
	doc.ContentText = extracted
	return doc, nil
}

func (s *SupabaseStore) RenameDocument(ctx context.Context, workspaceID string, id string, newName string) (Document, error) {
	trimmedID := strings.TrimSpace(id)
	if trimmedID == "" {
		return Document{}, sql.ErrNoRows
	}
	trimmedName := strings.TrimSpace(newName)
	if trimmedName == "" {
		return Document{}, ErrInvalidDocumentName
	}

	payload, _ := json.Marshal(map[string]string{"display_name": trimmedName})
	path := "/rest/v1/documents?id=eq." + url.QueryEscape(trimmedID) + "&workspace_id=eq." + url.QueryEscape(workspaceID)
	headers := map[string]string{"Prefer": "return=representation"}
	var updated []Document
	if err := s.doJSONRequest(ctx, http.MethodPatch, path, payload, headers, "supabase rename doc", &updated); err != nil {
		return Document{}, err
	}
	if len(updated) == 0 {
		return Document{}, sql.ErrNoRows
	}
	return updated[0], nil
}

func (s *SupabaseStore) DeleteDocument(ctx context.Context, workspaceID string, id string) error {
	doc, err := s.GetDocumentByID(ctx, workspaceID, id)
	if err != nil {
		return err
	}

	path := "/rest/v1/documents?id=eq." + url.QueryEscape(doc.ID) + "&workspace_id=eq." + url.QueryEscape(workspaceID)
	if err := s.doJSONRequest(ctx, http.MethodDelete, path, nil, nil, "supabase delete doc", nil); err != nil {
		return err
	}

	s.deleteStorageObject(ctx, doc.StorageKey)
	if s.previewsDir != "" {
		pattern := filepath.Join(s.previewsDir, doc.ID+"_*")
		if matches, globErr := filepath.Glob(pattern); globErr == nil {
			for _, match := range matches {
				_ = os.Remove(match)
			}
		}
	}
	return nil
}

func (s *SupabaseStore) OpenLocalFile(ctx context.Context, doc Document) (string, func(), error) {
	objectPath := fmt.Sprintf("/storage/v1/object/%s/%s", url.PathEscape(s.bucket), url.PathEscape(filepath.Base(doc.StorageKey)))
	resp, cancel, err := s.doRequestWithRetry(ctx, 0, supabaseMaxAttempts, func(attemptCtx context.Context) (*http.Request, error) {
		return s.newRequest(attemptCtx, http.MethodGet, objectPath, nil, "")
	})
	if err != nil {
		return "", func() {}, err
	}
	defer func() {
		_ = resp.Body.Close()
		cancel()
	}()
	if resp.StatusCode == http.StatusNotFound {
		return "", func() {}, os.ErrNotExist
	}
	if resp.StatusCode >= 400 {
		snippet := readSupabaseErrorSnippet(resp.Body)
		if snippet != "" {
			return "", func() {}, fmt.Errorf("supabase download status %d: %s", resp.StatusCode, snippet)
		}
		return "", func() {}, fmt.Errorf("supabase download status %d", resp.StatusCode)
	}

	ext := filepath.Ext(doc.StorageKey)
	tmpFile, err := os.CreateTemp("", "kho-sb-*"+ext)
	if err != nil {
		return "", func() {}, err
	}
	tmpPath := tmpFile.Name()
	if _, err := io.Copy(tmpFile, resp.Body); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return "", func() {}, err
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", func() {}, err
	}
	return tmpPath, func() { _ = os.Remove(tmpPath) }, nil
}

func (s *SupabaseStore) deleteStorageObject(ctx context.Context, storageKey string) {
	objectPath := fmt.Sprintf("/storage/v1/object/%s/%s", url.PathEscape(s.bucket), url.PathEscape(filepath.Base(storageKey)))
	_ = s.doJSONRequest(ctx, http.MethodDelete, objectPath, nil, nil, "supabase delete storage object", nil)
}
