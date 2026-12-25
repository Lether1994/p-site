package server

import (
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
)

const (
	portfolioPreviewDirName       = "portfolio-preview"
	maxPortfolioPreviewPages      = 30
	portfolioPreviewCacheVersion  = 2 // v2: 1600px-wide pages for 2x displays/print
	portfolioPreviewPageWidth     = 1600
	maxPortfolioPreviewPageBytes  = 2 << 20
	maxPortfolioPreviewTotalBytes = 60 << 20
	portfolioPreviewJPEGSOIMarker = "\xff\xd8"
)

// PortfolioPreviewView tells the browser where to find cached preview page
// images for an item. Pages live at <Base>page-1.jpg ... page-<Count>.jpg and
// are immutable for a given fingerprint (source file size + mtime).
type PortfolioPreviewView struct {
	Count int    `json:"count"`
	Base  string `json:"base"`
}

type portfolioPreviewMeta struct {
	Version      int    `json:"version"`
	SourceStored string `json:"sourceStored"`
	SourceSize   int64  `json:"sourceSize"`
	SourceMtime  int64  `json:"sourceMtime"`
	ContentHash  string `json:"contentHash,omitempty"`
	Fingerprint  string `json:"fingerprint"`
	Count        int    `json:"count"`
}

// cacheContentHash returns the SHA-256 of a file's bytes, used as the cache
// identity: identical content reuses the same preview even if mtime changes.
func cacheContentHash(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

var portfolioPreviewPageRe = regexp.MustCompile(`^page-([0-9]{1,3})\.jpg$`)

func previewFingerprint(stored string, size, mtime int64) string {
	h := sha1.Sum([]byte(fmt.Sprintf("%s|%d|%d", stored, size, mtime)))
	return hex.EncodeToString(h[:6])
}

func (s *portfolioStore) previewRoot() string { return filepath.Join(s.dir, portfolioPreviewDirName) }
func (s *portfolioStore) previewDir(id string) string {
	return filepath.Join(s.previewRoot(), filepath.Base(id))
}
func (s *portfolioStore) previewMetaPath(id string) string {
	return filepath.Join(s.previewDir(id), "meta.json")
}

func (s *portfolioStore) readPreviewMeta(id string) (portfolioPreviewMeta, bool) {
	var m portfolioPreviewMeta
	b, err := os.ReadFile(s.previewMetaPath(id))
	if err != nil || json.Unmarshal(b, &m) != nil {
		return m, false
	}
	if m.Count <= 0 || m.Count > maxPortfolioPreviewPages || m.Fingerprint == "" || m.Version != portfolioPreviewCacheVersion {
		return m, false
	}
	return m, true
}

// currentPreviewMeta validates the cached preview against the item's current
// source file. Fast path: stored+size+mtime match. If mtime changed, compare
// content hashes so replacing a file with identical bytes (or touching it)
// keeps the existing preview and its fingerprinted URL unchanged.
func (s *portfolioStore) currentPreviewMeta(it PortfolioItem) (portfolioPreviewMeta, bool) {
	if it.File == nil || (it.File.Kind != "doc" && it.File.Kind != "ppt") {
		return portfolioPreviewMeta{}, false
	}
	m, ok := s.readPreviewMeta(it.ID)
	if !ok || m.SourceStored != it.File.Stored || m.SourceSize != it.File.Size {
		return m, false
	}
	srcPath := filepath.Join(s.files, filepath.Base(it.File.Stored))
	info, err := os.Stat(srcPath)
	if err != nil || info.Size() != m.SourceSize {
		return m, false
	}
	if m.ContentHash == "" {
		if ch, herr := cacheContentHash(srcPath); herr == nil {
			m.ContentHash = ch
			if mb, merr := json.MarshalIndent(m, "", "  "); merr == nil {
				_ = writeFileAtomic(s.previewMetaPath(it.ID), mb, 0o600)
			}
		}
	}
	if info.ModTime().UnixNano() != m.SourceMtime {
		ch, herr := cacheContentHash(srcPath)
		if herr != nil || m.ContentHash == "" || ch != m.ContentHash {
			return m, false
		}
		m.SourceMtime = info.ModTime().UnixNano()
		if mb, merr := json.MarshalIndent(m, "", "  "); merr == nil {
			_ = writeFileAtomic(s.previewMetaPath(it.ID), mb, 0o600)
		}
	}
	return m, true
}

func (s *portfolioStore) previewView(it PortfolioItem, public bool) *PortfolioPreviewView {
	m, ok := s.currentPreviewMeta(it)
	if !ok {
		return nil
	}
	base := "/portfolio-preview/" + url.PathEscape(it.ID) + "/" + m.Fingerprint + "/"
	if !public {
		base = "/api/admin/portfolio/" + url.PathEscape(it.ID) + "/preview/" + m.Fingerprint + "/"
	}
	return &PortfolioPreviewView{Count: m.Count, Base: base}
}

// handlePortfolioPreviewUpload stores browser-rendered JPEG page images for an
// Office item (docx/pptx) as its persistent preview cache. Multipart fields
// named "pages" are taken in order; meta.json ties the cache to the current
// source file's size + mtime.
func (s *Server) handlePortfolioPreviewUpload(w http.ResponseWriter, r *http.Request) {
	if s.portfolio == nil {
		http.NotFound(w, r)
		return
	}
	id := r.PathValue("id")
	r.Body = http.MaxBytesReader(w, r.Body, maxPortfolioPreviewTotalBytes+8<<20)
	mr, err := r.MultipartReader()
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式不正确"})
		return
	}
	root := s.portfolio.previewRoot()
	if err := os.MkdirAll(root, 0o700); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "无法创建预览缓存目录"})
		return
	}
	tmp, err := os.MkdirTemp(root, ".tmp-preview-"+filepath.Base(id)+"-")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "无法创建预览缓存目录"})
		return
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(tmp)
		}
	}()
	count := 0
	var total int64
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "上传失败"})
			return
		}
		if part.FormName() != "pages" {
			part.Close()
			continue
		}
		count++
		if count > maxPortfolioPreviewPages {
			part.Close()
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": fmt.Sprintf("预览页最多 %d 页", maxPortfolioPreviewPages)})
			return
		}
		data, rerr := io.ReadAll(io.LimitReader(part, maxPortfolioPreviewPageBytes+1))
		part.Close()
		if rerr != nil || len(data) == 0 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "预览页读取失败"})
			return
		}
		if len(data) > maxPortfolioPreviewPageBytes {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "单页预览图过大"})
			return
		}
		if !bytes.HasPrefix(data, []byte(portfolioPreviewJPEGSOIMarker)) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "预览页需为 JPEG 图片"})
			return
		}
		total += int64(len(data))
		if total > maxPortfolioPreviewTotalBytes {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "预览缓存总量过大"})
			return
		}
		name := fmt.Sprintf("page-%d.jpg", count)
		if err := writeFileAtomic(filepath.Join(tmp, name), data, 0o600); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "写入预览缓存失败"})
			return
		}
	}
	if count == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "缺少预览页"})
		return
	}

	s.portfolio.mu.Lock()
	var item PortfolioItem
	found := false
	for _, it := range s.portfolio.doc.Items {
		if it.ID == id {
			item = it
			found = true
			break
		}
	}
	if !found || item.File == nil {
		s.portfolio.mu.Unlock()
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "作品不存在"})
		return
	}
	if item.File.Kind != "doc" && item.File.Kind != "ppt" {
		s.portfolio.mu.Unlock()
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "仅 Word / PPT 支持预览缓存"})
		return
	}
	info, err := os.Stat(filepath.Join(s.portfolio.files, filepath.Base(item.File.Stored)))
	if err != nil {
		s.portfolio.mu.Unlock()
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "源文件不存在"})
		return
	}
	contentHash, herr := cacheContentHash(filepath.Join(s.portfolio.files, filepath.Base(item.File.Stored)))
	if herr != nil {
		s.portfolio.mu.Unlock()
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "源文件校验失败"})
		return
	}
	meta := portfolioPreviewMeta{
		Version:      portfolioPreviewCacheVersion,
		SourceStored: item.File.Stored,
		SourceSize:   info.Size(),
		SourceMtime:  info.ModTime().UnixNano(),
		ContentHash:  contentHash,
		Fingerprint:  contentHash[:16],
		Count:        count,
	}
	mb, err := json.Marshal(meta)
	if err != nil {
		s.portfolio.mu.Unlock()
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "预览元数据生成失败"})
		return
	}
	if err := writeFileAtomic(filepath.Join(tmp, "meta.json"), mb, 0o600); err != nil {
		s.portfolio.mu.Unlock()
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "写入预览元数据失败"})
		return
	}
	finalDir := s.portfolio.previewDir(id)
	_ = os.RemoveAll(finalDir)
	if err := os.Rename(tmp, finalDir); err != nil {
		s.portfolio.mu.Unlock()
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "保存预览缓存失败"})
		return
	}
	cleanup = false
	s.portfolio.mu.Unlock()

	snap, _ := s.portfolio.snapshot(false)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "intro": snap.Intro, "links": snap.Links, "items": snap.Items})
}

func (s *Server) servePortfolioPreviewFile(w http.ResponseWriter, r *http.Request, id, fp, name string, public bool) {
	if s.portfolio == nil {
		http.NotFound(w, r)
		return
	}
	mm := portfolioPreviewPageRe.FindStringSubmatch(name)
	if mm == nil {
		http.NotFound(w, r)
		return
	}
	idx, _ := strconv.Atoi(mm[1])
	s.portfolio.mu.Lock()
	var it PortfolioItem
	found := false
	for _, x := range s.portfolio.doc.Items {
		if x.ID == id {
			it = x
			found = true
			break
		}
	}
	s.portfolio.mu.Unlock()
	if !found || it.File == nil || (public && it.Hidden) {
		http.NotFound(w, r)
		return
	}
	meta, ok := s.portfolio.currentPreviewMeta(it)
	if !ok || meta.Fingerprint != fp || idx < 1 || idx > meta.Count {
		http.NotFound(w, r)
		return
	}
	p := filepath.Join(s.portfolio.previewDir(id), fmt.Sprintf("page-%d.jpg", idx))
	f, err := os.Open(p)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "image/jpeg")
	h.Set("X-Content-Type-Options", "nosniff")
	if public {
		// Immutable: the URL contains the file fingerprint, so a replaced source
		// file produces a new base URL.
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		// Admin responses may expose hidden items; never let shared caches keep them.
		h.Set("Cache-Control", "private, no-store")
	}
	h.Set("Etag", fmt.Sprintf(`"%s-%d"`, meta.Fingerprint, idx))
	http.ServeContent(w, r, name, info.ModTime(), f)
}

func (s *Server) handlePortfolioPublicPreviewFile(w http.ResponseWriter, r *http.Request) {
	s.servePortfolioPreviewFile(w, r, r.PathValue("id"), r.PathValue("fp"), r.PathValue("name"), true)
}

func (s *Server) handlePortfolioAdminPreviewFile(w http.ResponseWriter, r *http.Request) {
	s.servePortfolioPreviewFile(w, r, r.PathValue("id"), r.PathValue("fp"), r.PathValue("name"), false)
}

// cacheContentTag returns a short content-hash tag for a stored asset (used
// for immutable cover URLs): identical bytes keep the same URL across
// re-uploads; falls back to size+mtime if the file cannot be hashed.
func cacheContentTag(path string) string {
	if ch, err := cacheContentHash(path); err == nil && len(ch) >= 16 {
		return ch[:16]
	}
	return fileVersionTag(path)
}
