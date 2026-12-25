package server

import (
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// handlePublicKB returns the public knowledge-base snapshot (visible documents
// only, Markdown already rendered to HTML).
func (s *Server) handlePublicKB(w http.ResponseWriter, _ *http.Request) {
	if s.kb == nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "saved": false, "categories": []KBCategory{}, "docs": []KBPublicDoc{}})
		return
	}
	snap := s.kb.snapshot(true)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "saved": snap.Saved, "categories": snap.Categories, "docs": snap.Docs,
	})
}

func (s *Server) handleGetKBAdmin(w http.ResponseWriter, _ *http.Request) {
	if s.kb == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	list := s.kb.adminList()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "saved": list.Saved, "categories": list.Categories, "docs": list.Docs,
	})
}

func (s *Server) handleKBSaveCategories(w http.ResponseWriter, r *http.Request) {
	if s.kb == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	var req struct {
		Categories []KBCategory `json:"categories"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式不正确"})
		return
	}
	list, err := s.kb.saveCategories(req.Categories)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "saved": list.Saved, "categories": list.Categories, "docs": list.Docs,
	})
}

func (s *Server) handleKBAdminDoc(w http.ResponseWriter, r *http.Request) {
	if s.kb == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	id := r.PathValue("id")
	doc, ok := s.kb.adminDoc(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "文档不存在"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "doc": doc})
}

func (s *Server) handleKBCreateDoc(w http.ResponseWriter, r *http.Request) {
	if s.kb == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxKBMarkdown+64<<10)
	var req struct {
		Title      string   `json:"title"`
		CategoryID string   `json:"categoryId"`
		Summary    string   `json:"summary"`
		Tags       []string `json:"tags"`
		Hidden     bool     `json:"hidden"`
		Pinned     bool     `json:"pinned"`
		Markdown   string   `json:"markdown"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式不正确"})
		return
	}
	doc, list, err := s.kb.createDoc(req.Title, req.CategoryID, req.Summary, req.Tags, req.Hidden, req.Pinned, req.Markdown)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "doc": doc, "saved": list.Saved, "categories": list.Categories, "docs": list.Docs,
	})
}

func (s *Server) handleKBUpdateDoc(w http.ResponseWriter, r *http.Request) {
	if s.kb == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	id := r.PathValue("id")
	r.Body = http.MaxBytesReader(w, r.Body, maxKBMarkdown+64<<10)
	var p kbDocPatch
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式不正确"})
		return
	}
	doc, list, err := s.kb.updateDoc(id, p)
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "不存在") {
			status = http.StatusNotFound
		}
		writeJSON(w, status, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "doc": doc, "saved": list.Saved, "categories": list.Categories, "docs": list.Docs,
	})
}

func (s *Server) handleKBDeleteDoc(w http.ResponseWriter, r *http.Request) {
	if s.kb == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	list, err := s.kb.deleteDoc(r.PathValue("id"))
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "不存在") {
			status = http.StatusNotFound
		}
		writeJSON(w, status, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "saved": list.Saved, "categories": list.Categories, "docs": list.Docs,
	})
}

func (s *Server) handleKBPreview(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxKBMarkdown+16<<10)
	var req struct {
		Markdown string `json:"markdown"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式不正确"})
		return
	}
	if len(req.Markdown) > maxKBMarkdown {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "Markdown 正文过长"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "html": renderKBMarkdown(req.Markdown)})
}

func (s *Server) handleKBUpload(w http.ResponseWriter, r *http.Request) {
	if s.kb == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxKBFileBytes+1<<20)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "上传数据过大或格式不正确"})
		return
	}
	f, hdr, err := r.FormFile("file")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请选择要上传的附件"})
		return
	}
	defer f.Close()
	docID := r.FormValue("docId")
	orig := ""
	if hdr != nil {
		orig = hdr.Filename
	}
	link, name, err := s.kb.saveFile(docID, orig, io.LimitReader(f, maxKBFileBytes+1))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "url": link, "name": name})
}

// handleKBUploadDocs accepts one or more uploaded documents (multipart field
// "files") and creates KB documents: .md becomes an editable Markdown doc,
// other supported formats become file documents with a public preview URL.
func (s *Server) handleKBUploadDocs(w http.ResponseWriter, r *http.Request) {
	if s.kb == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, int64(20)*maxKBFileBytes+4<<20)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "上传数据过大或格式不正确"})
		return
	}
	catID := strings.TrimSpace(r.FormValue("categoryId"))
	var files []*multipart.FileHeader
	if r.MultipartForm != nil {
		files = r.MultipartForm.File["files"]
	}
	if len(files) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请选择要上传的文档"})
		return
	}
	if len(files) > 20 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "一次最多上传 20 个文档"})
		return
	}
	created := 0
	errs := []string{}
	list := s.kb.adminList()
	for _, fh := range files {
		name := fh.Filename
		if fh.Size > maxKBFileBytes {
			errs = append(errs, name+"：超过 "+humanSize(maxKBFileBytes))
			continue
		}
		f, err := fh.Open()
		if err != nil {
			errs = append(errs, name+"：无法读取")
			continue
		}
		data, rerr := io.ReadAll(io.LimitReader(f, maxKBFileBytes+1))
		_ = f.Close()
		if rerr != nil {
			errs = append(errs, name+"：读取失败")
			continue
		}
		if len(data) > maxKBFileBytes {
			errs = append(errs, name+"：超过 "+humanSize(maxKBFileBytes))
			continue
		}
		_, nl, err := s.kb.createFileDoc(name, data, catID)
		if err != nil {
			errs = append(errs, name+"："+err.Error())
			continue
		}
		list = nl
		created++
	}
	if created == 0 {
		msg := "上传失败"
		if len(errs) > 0 {
			msg = strings.Join(errs, "；")
		}
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": msg})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "created": created, "errors": errs,
		"saved": list.Saved, "categories": list.Categories, "docs": list.Docs,
	})
}

// handleKBAdminFile serves a file-type document's stored file to an
// authenticated admin (hidden docs included), inline for previews or as an
// attachment when ?dl=1 is passed.
func (s *Server) handleKBAdminFile(w http.ResponseWriter, r *http.Request) {
	if s.kb == nil {
		http.NotFound(w, r)
		return
	}
	p, orig, ok := s.kb.adminFile(r.PathValue("id"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(p)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ext := strings.ToLower(filepath.Ext(p))
	ct := mime.TypeByExtension(ext)
	if ct == "" {
		ct = "application/octet-stream"
	}
	disposition := "attachment"
	switch ext {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".pdf", ".txt", ".csv", ".json":
		disposition = "inline"
	}
	if r.URL.Query().Get("dl") == "1" {
		disposition = "attachment"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Disposition", disposition+`; filename="`+orig+`"`)
	w.Header().Set("Cache-Control", "private, no-store")
	http.ServeContent(w, r, orig, fi.ModTime().UTC().Truncate(time.Second), f)
}

func (s *Server) handleKBPublicFile(w http.ResponseWriter, r *http.Request) {
	if s.kb == nil {
		http.NotFound(w, r)
		return
	}
	docID := r.PathValue("docId")
	name := r.PathValue("name")
	p, ok := s.kb.publicFile(docID, name)
	if !ok {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(p)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ext := strings.ToLower(filepath.Ext(name))
	ct := mime.TypeByExtension(ext)
	if ct == "" {
		ct = "application/octet-stream"
	}
	disposition := "attachment"
	switch ext {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".pdf", ".txt", ".md":
		disposition = "inline"
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Disposition", disposition+`; filename="`+name+`"`)
	w.Header().Set("Cache-Control", "public, max-age=3600, no-cache")
	http.ServeContent(w, r, name, fi.ModTime().UTC().Truncate(time.Second), f)
}
