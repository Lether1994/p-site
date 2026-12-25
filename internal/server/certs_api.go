package server

import (
	"encoding/json"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// certWatermarkPublic resolves the watermark template for the public page:
// {owner} → site owner, {site} → site title, {date} → today (YYYY-MM-DD).
func (s *Server) certWatermarkPublic() CertWatermarkView {
	wm := defaultCertWatermark()
	if s.certs != nil {
		wm = s.certs.watermark()
	}
	cfg := s.cfgSnap()
	repl := strings.NewReplacer("{owner}", cfg.Owner, "{site}", cfg.Title, "{date}", time.Now().Format("2006-01-02"))
	text := cleanWatermarkText(repl.Replace(wm.Text))
	if text == "" {
		text = defaultCertWMText
	}
	showStripes := wm.ShowStripes == nil || *wm.ShowStripes
	return CertWatermarkView{
		Enabled: wm.Enabled, Text: text, Opacity: wm.Opacity, Size: wm.Size,
		Angle: wm.Angle, Gap: wm.Gap, ShowStripes: showStripes,
	}
}

func cleanWatermarkText(s string) string {
	s = strings.TrimSpace(s)
	for i := 0; i < 8; i++ {
		prev := s
		s = strings.ReplaceAll(s, " ·  · ", " · ")
		s = strings.ReplaceAll(s, "·  ·", "·")
		s = strings.ReplaceAll(s, "  ", " ")
		s = strings.TrimSpace(s)
		if s == prev {
			break
		}
	}
	s = strings.Trim(s, "· ")
	return strings.TrimSpace(s)
}

// handlePublicCerts returns the visible certificates (watermarked preview
// URLs only; originals are protected by the download gate).
func (s *Server) handlePublicCerts(w http.ResponseWriter, _ *http.Request) {
	if s.certs == nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "items": []CertItemView{}, "watermark": s.certWatermarkPublic()})
		return
	}
	snap, _ := s.certs.snapshot(true)
	snap.Watermark = s.certWatermarkPublic()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "items": snap.Items, "watermark": snap.Watermark})
}

// handleGetCertsAdmin returns every certificate including hidden ones.
func (s *Server) handleGetCertsAdmin(w http.ResponseWriter, _ *http.Request) {
	if s.certs == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	snap, saved := s.certs.snapshot(false)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "saved": saved, "items": snap.Items, "watermark": s.certs.watermark()})
}

// handleGetCertWatermark returns the raw watermark template for editing.
func (s *Server) handleGetCertWatermark(w http.ResponseWriter, _ *http.Request) {
	if s.certs == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "watermark": s.certs.watermark()})
}

// handleUpdateCertWatermark saves the watermark toggle + template text.
func (s *Server) handleUpdateCertWatermark(w http.ResponseWriter, r *http.Request) {
	if s.certs == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	var req CertWatermark
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式不正确"})
		return
	}
	wm, err := s.certs.setWatermark(req)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "watermark": wm})
}

// handleCertWatermarkFontUpload stores an uploaded TTF/OTF font and makes it
// the active watermark font (all previews are re-baked).
func (s *Server) handleCertWatermarkFontUpload(w http.ResponseWriter, r *http.Request) {
	if s.certs == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxCertFontBytes+4<<20)
	if err := r.ParseMultipartForm(4 << 20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "上传失败或字体文件过大"})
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
	wm, werr := s.certs.setWatermarkFont(hdr.Filename, file)
	if werr != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": werr.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "watermark": wm})
}

// handleCertWatermarkFontClear removes the custom watermark font.
func (s *Server) handleCertWatermarkFontClear(w http.ResponseWriter, _ *http.Request) {
	if s.certs == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	wm, err := s.certs.clearWatermarkFont()
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "watermark": wm})
}

// handleCertWatermarkFontSelect switches to a built-in font id.
func (s *Server) handleCertWatermarkFontSelect(w http.ResponseWriter, r *http.Request) {
	if s.certs == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	var req struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式不正确"})
		return
	}
	wm, err := s.certs.setWatermarkFontID(req.ID)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "watermark": wm})
}

// handleCertWatermarkFontFile serves a built-in font (?id=sans|serif|kai), the
// active custom/built-in watermark font, or the default built-in font
// (?default=1) so the admin UI can preview it via the FontFace API.
func (s *Server) handleCertWatermarkFontFile(w http.ResponseWriter, r *http.Request) {
	if s.certs == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	q := r.URL.Query()
	data := certwmFontBytes
	ct := "font/ttf"
	if id := strings.TrimSpace(q.Get("id")); id != "" {
		if bf, ok := certBuiltinFontByID(strings.ToLower(id)); ok {
			data = bf.Bytes
		}
	} else if q.Get("default") != "1" {
		if wm := s.certs.watermark(); wm.Font != "" {
			if strings.HasPrefix(wm.Font, "font-") {
				if b, err := os.ReadFile(s.certs.fontPath(wm.Font)); err == nil && len(b) > 0 {
					data = b
					if strings.EqualFold(filepath.Ext(wm.Font), ".otf") {
						ct = "font/otf"
					}
				}
			} else if bf, ok := certBuiltinFontByID(wm.Font); ok {
				data = bf.Bytes
			}
		}
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// handleCertRestoreVersion restores an archived version as the current file.
func (s *Server) handleCertRestoreVersion(w http.ResponseWriter, r *http.Request) {
	if s.certs == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	id := r.PathValue("id")
	ver, err := strconv.Atoi(r.PathValue("ver"))
	if err != nil || ver <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "版本号不正确"})
		return
	}
	snap, rerr := s.certs.restoreVersion(id, ver)
	if rerr != nil {
		status := http.StatusBadRequest
		if strings.Contains(rerr.Error(), "不存在") {
			status = http.StatusNotFound
		}
		writeJSON(w, status, map[string]any{"ok": false, "error": rerr.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "items": snap.Items})
}

// handleUpdateCerts saves title/issuer/date/desc/hidden and order.
func (s *Server) handleUpdateCerts(w http.ResponseWriter, r *http.Request) {
	if s.certs == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
	var req Certs
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式不正确"})
		return
	}
	snap, err := s.certs.updateMeta(req)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "items": snap.Items})
}

// handleCertUpload accepts one multipart image upload and creates an item.
func (s *Server) handleCertUpload(w http.ResponseWriter, r *http.Request) {
	if s.certs == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxCertFileBytes+4<<20)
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
	id := certID()
	cf, err := s.certs.saveCertFile(id, hdr.Filename, file)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	item, aerr := s.certs.addItemWithID(id, strings.TrimSpace(r.FormValue("title")),
		strings.TrimSpace(r.FormValue("type")),
		strings.TrimSpace(r.FormValue("issuer")), strings.TrimSpace(r.FormValue("date")),
		strings.TrimSpace(r.FormValue("desc")), cf)
	if aerr != nil {
		_ = os.Remove(filepath.Join(s.certs.files, filepath.Base(cf.Stored)))
		_ = os.Remove(s.certs.previewPath(id))
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": aerr.Error()})
		return
	}
	snap, _ := s.certs.snapshot(false)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "item": s.certs.viewItem(item, false), "items": snap.Items,
	})
}

// handleCertReplace swaps the image of an existing certificate.
func (s *Server) handleCertReplace(w http.ResponseWriter, r *http.Request) {
	if s.certs == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	id := r.PathValue("id")
	r.Body = http.MaxBytesReader(w, r.Body, maxCertFileBytes+4<<20)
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
	snap, err := s.certs.replaceFile(id, hdr.Filename, file)
	if err != nil {
		status := http.StatusBadRequest
		if err.Error() == "证书不存在" {
			status = http.StatusNotFound
		}
		writeJSON(w, status, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "items": snap.Items})
}

// handleCertPreviewUpload stores a watermarked preview image for a
// certificate. Used for PDF certificates: the admin browser renders the
// chosen page (multipart field "page", default 1) with PDF.js and uploads
// that canvas image here.
func (s *Server) handleCertPreviewUpload(w http.ResponseWriter, r *http.Request) {
	if s.certs == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	id := r.PathValue("id")
	r.Body = http.MaxBytesReader(w, r.Body, 8<<20+4<<20)
	if err := r.ParseMultipartForm(4 << 20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "上传失败或图片过大"})
		return
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}
	file, _, err := r.FormFile("file")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "缺少文件字段 file"})
		return
	}
	defer file.Close()
	page := 0
	if raw := strings.TrimSpace(r.FormValue("page")); raw != "" {
		n, perr := strconv.Atoi(raw)
		if perr != nil || n < 1 || n > maxCertPrevPage {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "预览页码不正确"})
			return
		}
		page = n
	}
	if err := s.certs.setPreviewFromImage(id, page, file); err != nil {
		status := http.StatusBadRequest
		if err.Error() == "证书不存在" {
			status = http.StatusNotFound
		}
		writeJSON(w, status, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	snap, _ := s.certs.snapshot(false)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "items": snap.Items})
}

// handleCertDelete removes a certificate, its file and its preview.
func (s *Server) handleCertDelete(w http.ResponseWriter, r *http.Request) {
	if s.certs == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	if err := s.certs.deleteItem(r.PathValue("id")); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	snap, _ := s.certs.snapshot(false)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "items": snap.Items})
}

// handleCertAdminFile serves the original scan to a logged-in admin.
func (s *Server) handleCertAdminFile(w http.ResponseWriter, r *http.Request) {
	if s.certs == nil {
		http.NotFound(w, r)
		return
	}
	s.certs.mu.Lock()
	it, ok := s.certs.find(r.PathValue("id"))
	s.certs.mu.Unlock()
	if !ok || it.File == nil {
		http.NotFound(w, r)
		return
	}
	disposition := "inline"
	if r.URL.Query().Get("dl") == "1" {
		disposition = "attachment"
	}
	s.serveCertStored(w, r, filepath.Join(s.certs.files, filepath.Base(it.File.Stored)), it.File.Orig, disposition, "private, no-store", false)
}

// handleCertAdminPreview serves the watermarked preview to a logged-in admin
// (hidden certificates included).
func (s *Server) handleCertAdminPreview(w http.ResponseWriter, r *http.Request) {
	if s.certs == nil {
		http.NotFound(w, r)
		return
	}
	s.certs.mu.Lock()
	it, ok := s.certs.find(r.PathValue("id"))
	s.certs.mu.Unlock()
	if !ok || it.File == nil {
		http.NotFound(w, r)
		return
	}
	s.serveCertPreview(w, r, it, false)
}

// handleCertPublicPreview serves the watermarked preview of a visible
// certificate. The original scan is never exposed here.
func (s *Server) handleCertPublicPreview(w http.ResponseWriter, r *http.Request) {
	if s.certs == nil {
		http.NotFound(w, r)
		return
	}
	s.certs.mu.Lock()
	it, ok := s.certs.find(r.PathValue("id"))
	s.certs.mu.Unlock()
	if !ok || it.Hidden || it.File == nil {
		http.NotFound(w, r)
		return
	}
	s.serveCertPreview(w, r, it, true)
}

// handleCertPublicFile serves the original scan as a download. It requires
// downloads to be enabled and a valid download-grant cookie obtained from a
// named download password; every successful download is recorded in stats.
func (s *Server) handleCertPublicFile(w http.ResponseWriter, r *http.Request) {
	if s.certs == nil || s.dlGate == nil {
		http.NotFound(w, r)
		return
	}
	s.certs.mu.Lock()
	it, ok := s.certs.find(r.PathValue("id"))
	s.certs.mu.Unlock()
	if !ok || it.Hidden || it.File == nil {
		http.NotFound(w, r)
		return
	}
	st := s.dlGate.status()
	if !st.DownloadEnabled {
		s.dlGate.recordKey(certStatName(it), "denied", "", "下载已关闭")
		writeJSON(w, http.StatusForbidden, map[string]any{
			"ok": false, "error": "下载已关闭，如需下载请联系管理人",
			"contactEmail": st.ContactEmail, "contactPhone": st.ContactPhone,
		})
		return
	}
	key, authorized := s.downloadGrant(r)
	if !authorized {
		writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "需要先输入下载口令", "needPassword": true})
		return
	}
	if r.Method == http.MethodGet {
		s.dlGate.recordKey(certStatName(it), "download", key.Name, "")
	}
	s.serveCertStored(w, r, filepath.Join(s.certs.files, filepath.Base(it.File.Stored)), it.File.Orig, "attachment", "private, no-store", false)
}

func certStatName(it CertItem) string {
	if it.Title != "" {
		return it.Title
	}
	if it.File != nil {
		return it.File.Orig
	}
	return it.ID
}

func (s *Server) serveCertPreview(w http.ResponseWriter, r *http.Request, it CertItem, public bool) {
	p := s.certs.previewPath(it.ID)
	if _, err := os.Stat(p); err != nil {
		// Lazily rebuild a missing preview from the clean base / original.
		_ = s.certs.rebuildPreview(it.ID)
	}
	cacheControl, allowImmutable := "private, no-store", false
	if public {
		cacheControl, allowImmutable = "public, no-cache", true
	}
	s.serveCertStored(w, r, p, it.ID+".jpg", "inline", cacheControl, allowImmutable)
}

func (s *Server) serveCertStored(w http.ResponseWriter, r *http.Request, path, dispName, disposition, cacheControl string, allowImmutable bool) {
	f, err := os.Open(path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}
	ct := mime.TypeByExtension(strings.ToLower(filepath.Ext(path)))
	if ct == "" {
		ct = "application/octet-stream"
	}
	h := w.Header()
	h.Set("Content-Type", ct)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", cacheControl)
	h.Set("Etag", `"`+fileVersionTag(path)+`"`)
	if allowImmutable && r.URL.Query().Get("v") == cacheContentTag(path) && r.URL.Query().Get("v") != "" {
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	if dispName == "" {
		dispName = filepath.Base(path)
	}
	h.Set("Content-Disposition", disposition+"; filename*=UTF-8''"+url.PathEscape(dispName))
	http.ServeContent(w, r, dispName, info.ModTime(), f)
}
