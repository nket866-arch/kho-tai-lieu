package library

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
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
	return &SupabaseStore{
		baseURL:     strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		serviceKey:  strings.TrimSpace(serviceKey),
		bucket:      bucket,
		previewsDir: previewsDir,
		client:      &http.Client{Timeout: 60 * time.Second},
	}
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

func (s *SupabaseStore) Ping(ctx context.Context) error {
	req, err := s.newRequest(ctx, http.MethodGet, "/rest/v1/folders?select=id&limit=1", nil, "")
	if err != nil {
		return err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("supabase ping status %d", resp.StatusCode)
	}
	return nil
}

func (s *SupabaseStore) ListFolders(ctx context.Context, workspaceID string) ([]Folder, error) {
	path := "/rest/v1/folders?select=id,workspace_id,name,parent_id,created_at&workspace_id=eq." + url.QueryEscape(workspaceID) + "&order=name.asc,created_at.asc"
	req, err := s.newRequest(ctx, http.MethodGet, path, nil, "")
	if err != nil {
		return nil, err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("supabase list folders status %d", resp.StatusCode)
	}
	folders := make([]Folder, 0)
	if err := json.NewDecoder(resp.Body).Decode(&folders); err != nil {
		return nil, err
	}
	return folders, nil
}

func (s *SupabaseStore) folderExists(ctx context.Context, workspaceID string, id string) (bool, error) {
	path := "/rest/v1/folders?select=id&id=eq." + url.QueryEscape(id) + "&workspace_id=eq." + url.QueryEscape(workspaceID) + "&limit=1"
	req, err := s.newRequest(ctx, http.MethodGet, path, nil, "")
	if err != nil {
		return false, err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return false, fmt.Errorf("supabase check folder status %d", resp.StatusCode)
	}
	var items []struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&items); err != nil {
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
	req, err := s.newRequest(ctx, http.MethodPost, "/rest/v1/folders", bytes.NewReader(payload), "application/json")
	if err != nil {
		return Folder{}, err
	}
	req.Header.Set("Prefer", "return=representation")
	resp, err := s.client.Do(req)
	if err != nil {
		return Folder{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return Folder{}, fmt.Errorf("supabase create folder status %d", resp.StatusCode)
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
	req, err := s.newRequest(ctx, http.MethodPatch, path, bytes.NewReader(payload), "application/json")
	if err != nil {
		return Folder{}, err
	}
	req.Header.Set("Prefer", "return=representation")
	resp, err := s.client.Do(req)
	if err != nil {
		return Folder{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return Folder{}, fmt.Errorf("supabase rename folder status %d", resp.StatusCode)
	}
	var updated []Folder
	if err := json.NewDecoder(resp.Body).Decode(&updated); err != nil {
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
	req, err := s.newRequest(ctx, http.MethodGet, path, nil, "")
	if err != nil {
		return nil, err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("supabase list docs status %d", resp.StatusCode)
	}
	docs := make([]Document, 0)
	if err := json.NewDecoder(resp.Body).Decode(&docs); err != nil {
		return nil, err
	}
	return docs, nil
}

func (s *SupabaseStore) GetDocumentByID(ctx context.Context, workspaceID string, id string) (Document, error) {
	path := "/rest/v1/documents?select=id,workspace_id,folder_id,display_name,storage_key,file_type,size_bytes,created_at&id=eq." + url.QueryEscape(id) + "&workspace_id=eq." + url.QueryEscape(workspaceID) + "&limit=1"
	req, err := s.newRequest(ctx, http.MethodGet, path, nil, "")
	if err != nil {
		return Document{}, err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return Document{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return Document{}, fmt.Errorf("supabase get doc status %d", resp.StatusCode)
	}
	var docs []Document
	if err := json.NewDecoder(resp.Body).Decode(&docs); err != nil {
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

	req, err := s.newRequest(ctx, http.MethodGet, path, nil, "")
	if err != nil {
		return nil, err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("supabase search docs status %d", resp.StatusCode)
	}

	docs := make([]Document, 0)
	if err := json.NewDecoder(resp.Body).Decode(&docs); err != nil {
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
	req, err := s.newRequest(ctx, http.MethodPatch, path, bytes.NewReader(payload), "application/json")
	if err != nil {
		return
	}
	resp, err := s.client.Do(req)
	if err == nil {
		_ = resp.Body.Close()
	}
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

	f, err := os.Open(localFilePath)
	if err != nil {
		return err
	}
	defer func() {
		_ = f.Close()
		_ = os.Remove(localFilePath)
	}()

	objectPath := fmt.Sprintf("/storage/v1/object/%s/%s", url.PathEscape(s.bucket), url.PathEscape(filepath.Base(doc.StorageKey)))
	uploadReq, err := s.newRequest(ctx, http.MethodPost, objectPath, f, ContentTypeForFileType(doc.FileType))
	if err != nil {
		return err
	}
	uploadReq.Header.Set("x-upsert", "true")
	uploadResp, err := s.client.Do(uploadReq)
	if err != nil {
		return err
	}
	_ = uploadResp.Body.Close()
	if uploadResp.StatusCode >= 400 {
		return fmt.Errorf("supabase storage upload status %d", uploadResp.StatusCode)
	}

	payload, _ := json.Marshal(doc)
	metaReq, err := s.newRequest(ctx, http.MethodPost, "/rest/v1/documents", bytes.NewReader(payload), "application/json")
	if err != nil {
		s.deleteStorageObject(context.Background(), doc.StorageKey)
		return err
	}
	metaResp, err := s.client.Do(metaReq)
	if err != nil {
		s.deleteStorageObject(context.Background(), doc.StorageKey)
		return err
	}
	_ = metaResp.Body.Close()
	if metaResp.StatusCode >= 400 {
		s.deleteStorageObject(context.Background(), doc.StorageKey)
		return fmt.Errorf("supabase insert doc status %d", metaResp.StatusCode)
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

	f, err := os.Open(localFilePath)
	if err != nil {
		return Document{}, err
	}
	defer func() {
		_ = f.Close()
		_ = os.Remove(localFilePath)
	}()

	objectPath := fmt.Sprintf("/storage/v1/object/%s/%s", url.PathEscape(s.bucket), url.PathEscape(filepath.Base(doc.StorageKey)))
	uploadReq, err := s.newRequest(ctx, http.MethodPost, objectPath, f, ContentTypeForFileType(doc.FileType))
	if err != nil {
		return Document{}, err
	}
	uploadReq.Header.Set("x-upsert", "true")
	uploadResp, err := s.client.Do(uploadReq)
	if err != nil {
		return Document{}, err
	}
	_ = uploadResp.Body.Close()
	if uploadResp.StatusCode >= 400 {
		return Document{}, fmt.Errorf("supabase storage upload status %d", uploadResp.StatusCode)
	}

	payload, _ := json.Marshal(map[string]any{
		"size_bytes":   info.Size(),
		"content_text": extracted,
	})
	patchPath := "/rest/v1/documents?id=eq." + url.QueryEscape(id) + "&workspace_id=eq." + url.QueryEscape(workspaceID)
	patchReq, err := s.newRequest(ctx, http.MethodPatch, patchPath, bytes.NewReader(payload), "application/json")
	if err != nil {
		return Document{}, err
	}
	patchResp, err := s.client.Do(patchReq)
	if err != nil {
		return Document{}, err
	}
	_ = patchResp.Body.Close()
	if patchResp.StatusCode >= 400 {
		return Document{}, fmt.Errorf("supabase metadata update status %d", patchResp.StatusCode)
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
	req, err := s.newRequest(ctx, http.MethodPatch, path, bytes.NewReader(payload), "application/json")
	if err != nil {
		return Document{}, err
	}
	req.Header.Set("Prefer", "return=representation")
	resp, err := s.client.Do(req)
	if err != nil {
		return Document{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return Document{}, fmt.Errorf("supabase rename doc status %d", resp.StatusCode)
	}
	var updated []Document
	if err := json.NewDecoder(resp.Body).Decode(&updated); err != nil {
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
	req, err := s.newRequest(ctx, http.MethodDelete, path, nil, "")
	if err != nil {
		return err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("supabase delete doc status %d", resp.StatusCode)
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
	req, err := s.newRequest(ctx, http.MethodGet, objectPath, nil, "")
	if err != nil {
		return "", func() {}, err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return "", func() {}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return "", func() {}, os.ErrNotExist
	}
	if resp.StatusCode >= 400 {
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
	req, err := s.newRequest(ctx, http.MethodDelete, objectPath, nil, "")
	if err != nil {
		return
	}
	resp, err := s.client.Do(req)
	if err == nil {
		_ = resp.Body.Close()
	}
}
