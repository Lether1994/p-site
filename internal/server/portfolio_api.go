package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// handlePublicPortfolio returns the visible portfolio items.
func (s *Server) handlePublicPortfolio(w http.ResponseWriter, _ *http.Request) {
	if s.portfolio == nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "intro": "", "items": []PortfolioItemView{}})
		return
	}
	snap, _ := s.portfolio.snapshot(true)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "intro": snap.Intro, "links": snap.Links, "items": snap.Items})
}

// handleGetPortfolioAdmin returns the full document, including hidden items.
func (s *Server) handleGetPortfolioAdmin(w http.ResponseWriter, _ *http.Request) {
	if s.portfolio == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	snap, saved := s.portfolio.snapshot(false)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "saved": saved, "intro": snap.Intro, "links": snap.Links, "items": snap.Items})
}

// handleUpdatePortfolio saves intro + metadata (title/desc/tags/hidden) and
// order. Files are managed by the upload/replace endpoints.
func (s *Server) handleUpdatePortfolio(w http.ResponseWriter, r *http.Request) {
	if s.portfolio == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
	var req Portfolio
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式不正确"})
		return
	}
	snap, err := s.portfolio.updateMeta(req)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "intro": snap.Intro, "links": snap.Links, "items": snap.Items})
}

// handlePortfolioUpload accepts one multipart upload and creates an item.
func (s *Server) handlePortfolioUpload(w http.ResponseWriter, r *http.Request) {
	if s.portfolio == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, portfolioMaxUpload+16<<20)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "上传失败或文件过大"})
		return
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}
	file, hdr, err := r.FormFile("file")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "缺少文件字段 file"})
		return
	}
	defer file.Close()
	id := portfolioID()
	pf, err := s.portfolio.saveFile(id, hdr.Filename, file)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	// Re-key the file under the item id assigned by addItem: simplest is to let
	// addItem pick its own id, so move the file to match.
	item, aerr := s.portfolio.addItemWithID(id, strings.TrimSpace(r.FormValue("title")), pf)
	if aerr != nil {
		_ = os.Remove(filepath.Join(s.portfolio.files, filepath.Base(pf.Stored)))
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": aerr.Error()})
		return
	}
	snap, _ := s.portfolio.snapshot(false)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "item": s.portfolio.viewItem(item, false),
		"intro": snap.Intro, "links": snap.Links, "items": snap.Items,
	})
}

// addItemWithID appends an item whose id matches the saved file prefix.
func (s *portfolioStore) addItemWithID(id, title string, file *PortfolioFile) (PortfolioItem, error) {
	if title == "" && file != nil {
		title = strings.TrimSuffix(file.Orig, filepath.Ext(file.Orig))
	}
	title = strings.TrimSpace(title)
	if title == "" {
		title = "未命名作品"
	}
	item := PortfolioItem{ID: id, Title: title, File: file}
	if file != nil && file.Kind == "image" {
		if cov := s.autoCoverFromImage(id, file.Stored); cov != nil {
			item.Cover = cov
		}
	} else if file != nil {
		if cov := s.autoCoverFromZip(id, file.Stored); cov != nil {
			item.Cover = cov
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.doc.Items) >= maxPortfolioItems {
		return PortfolioItem{}, errTooManyPortfolio
	}
	next := Portfolio{Intro: s.doc.Intro, Links: s.doc.Links, Items: append(append([]PortfolioItem(nil), s.doc.Items...), item)}
	next = normalizePortfolio(next)
	if err := validatePortfolio(next); err != nil {
		return PortfolioItem{}, err
	}
	prev := s.doc
	s.doc = next
	if err := s.persistLocked(); err != nil {
		s.doc = prev
		return PortfolioItem{}, err
	}
	s.exists = true
	return item, nil
}

var errTooManyPortfolio = errors.New("作品数量已达上限")

// handlePortfolioDelete removes an item and its file.
func (s *Server) handlePortfolioDelete(w http.ResponseWriter, r *http.Request) {
	if s.portfolio == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	id := r.PathValue("id")
	if err := s.portfolio.deleteItem(id); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	snap, _ := s.portfolio.snapshot(false)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "intro": snap.Intro, "links": snap.Links, "items": snap.Items})
}

// handlePortfolioReplaceFile swaps the file of an existing item.
func (s *Server) handlePortfolioReplaceFile(w http.ResponseWriter, r *http.Request) {
	if s.portfolio == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	id := r.PathValue("id")
	r.Body = http.MaxBytesReader(w, r.Body, portfolioMaxUpload+16<<20)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "上传失败或文件过大"})
		return
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}
	file, hdr, err := r.FormFile("file")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "缺少文件字段 file"})
		return
	}
	defer file.Close()
	snap, err := s.portfolio.replaceFile(id, hdr.Filename, file)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "intro": snap.Intro, "links": snap.Links, "items": snap.Items})
}

// handlePortfolioAdminFile serves any item's file to a logged-in admin (works
// for hidden items too).
func (s *Server) handlePortfolioAdminFile(w http.ResponseWriter, r *http.Request) {
	if s.portfolio == nil {
		http.NotFound(w, r)
		return
	}
	id := r.PathValue("id")
	s.portfolio.mu.Lock()
	it, ok := s.portfolio.find(id)
	s.portfolio.mu.Unlock()
	if !ok || it.File == nil {
		http.NotFound(w, r)
		return
	}
	s.servePortfolioStored(w, r, it.File.Stored, it.File.Orig, false)
}

// handlePortfolioAdminCover serves an item's cover image to a logged-in admin.
func (s *Server) handlePortfolioAdminCover(w http.ResponseWriter, r *http.Request) {
	if s.portfolio == nil {
		http.NotFound(w, r)
		return
	}
	id := r.PathValue("id")
	s.portfolio.mu.Lock()
	it, ok := s.portfolio.find(id)
	s.portfolio.mu.Unlock()
	if !ok || it.Cover == nil {
		http.NotFound(w, r)
		return
	}
	s.servePortfolioStored(w, r, it.Cover.Stored, it.Cover.Orig, false)
}

// handlePortfolioCoverUpload sets/replaces an item's cover image.
func (s *Server) handlePortfolioCoverUpload(w http.ResponseWriter, r *http.Request) {
	if s.portfolio == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	id := r.PathValue("id")
	r.Body = http.MaxBytesReader(w, r.Body, maxPortfolioCover+4<<20)
	if err := r.ParseMultipartForm(4 << 20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "上传失败或图片过大"})
		return
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}
	file, hdr, err := r.FormFile("file")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "缺少文件字段 file"})
		return
	}
	defer file.Close()
	snap, err := s.portfolio.setCover(id, hdr.Filename, file)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "intro": snap.Intro, "links": snap.Links, "items": snap.Items})
}

// handlePortfolioCoverDelete removes an item's cover image.
func (s *Server) handlePortfolioCoverDelete(w http.ResponseWriter, r *http.Request) {
	if s.portfolio == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	snap, err := s.portfolio.removeCover(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "intro": snap.Intro, "links": snap.Links, "items": snap.Items})
}

// handlePortfolioPublicFile serves a visible item's file or cover by stored name.
func (s *Server) handlePortfolioPublicFile(w http.ResponseWriter, r *http.Request) {
	if s.portfolio == nil {
		http.NotFound(w, r)
		return
	}
	stored := filepath.Base(r.PathValue("name"))
	s.portfolio.mu.Lock()
	it, ok := s.portfolio.findStored(stored)
	s.portfolio.mu.Unlock()
	if !ok || it.Hidden {
		http.NotFound(w, r)
		return
	}
	orig, ok := storedOrigName(it, stored)
	if !ok {
		http.NotFound(w, r)
		return
	}
	s.servePortfolioStored(w, r, stored, orig, true)
}

// fileVersionTag returns a cache-busting token for a stored file based on its
// size + mtime so versioned URLs can be cached immutably.
func fileVersionTag(path string) string {
	info, err := os.Stat(path)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x-%x", info.ModTime().UnixNano(), info.Size())
}

func (s *Server) servePortfolioStored(w http.ResponseWriter, r *http.Request, stored, orig string, public bool) {
	path := filepath.Join(s.portfolio.files, filepath.Base(stored))
	f, err := os.Open(path)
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
	ext := strings.ToLower(filepath.Ext(stored))
	ct := mime.TypeByExtension(ext)
	if ct == "" {
		ct = "application/octet-stream"
	}
	h := w.Header()
	h.Set("Content-Type", ct)
	h.Set("X-Content-Type-Options", "nosniff")
	etag := fmt.Sprintf(`"%x-%x"`, info.ModTime().UnixNano(), info.Size())
	h.Set("Etag", etag)
	if public {
		// Allow the browser to cache the bytes but revalidate each time: ServeContent
		// answers matching If-None-Match / If-Modified-Since with 304, so reopening a
		// preview skips the re-download while a replaced file (new size/mtime) misses.
		h.Set("Cache-Control", "private, no-cache")
		if v := r.URL.Query().Get("v"); v != "" {
			// Fingerprint-versioned URL: immutable cache. Accept both the legacy
			// size+mtime tag and the content-hash tag used for covers.
			immutable := v == strings.Trim(etag, `"`)
			if !immutable {
				if ch, herr := cacheContentHash(path); herr == nil && len(ch) >= 16 && v == ch[:16] {
					immutable = true
				}
			}
			if immutable {
				h.Set("Cache-Control", "private, max-age=31536000, immutable")
			}
		}
	} else {
		// Admin endpoints may serve hidden items; never public-cache or mark immutable.
		h.Set("Cache-Control", "private, no-store")
	}
	disposition := "inline"
	if r.URL.Query().Get("dl") == "1" {
		disposition = "attachment"
	}
	h.Set("Content-Disposition", disposition+"; filename*=UTF-8''"+url.PathEscape(orig))
	http.ServeContent(w, r, orig, info.ModTime(), f)
}
