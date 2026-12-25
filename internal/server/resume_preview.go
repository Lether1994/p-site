package server

import (
	"bytes"
	"crypto/sha1"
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
	resumePreviewDirName       = "resume-preview"
	maxResumePreviewPages      = 30
	resumePreviewCacheVersion  = 2 // v2: 1600px-wide pages for 2x displays/print
	resumePreviewPageWidth     = 1600
	maxResumePreviewPageBytes  = 2 << 20
	maxResumePreviewTotalBytes = 40 << 20
	resumePreviewJPEGSOIMarker = "\xff\xd8"
)

type ResumePreviewView struct {
	Count int    `json:"count"`
	Base  string `json:"base"`
}

type resumePreviewMeta struct {
	Version     int    `json:"version"`
	SourceFile  string `json:"sourceFile"`
	SourceSize  int64  `json:"sourceSize"`
	SourceMtime int64  `json:"sourceMtime"`
	ContentHash string `json:"contentHash,omitempty"`
	Fingerprint string `json:"fingerprint"`
	Count       int    `json:"count"`
}

var resumePreviewPageRe = regexp.MustCompile(`^page-([0-9]{1,3})\.jpg$`)

func resumePreviewFingerprint(file string, size, mtime int64) string {
	h := sha1.Sum([]byte(fmt.Sprintf("%s|%d|%d", file, size, mtime)))
	return hex.EncodeToString(h[:6])
}

// currentFilePath resolves a resume's current display file relative to the
// resume store dir and on disk.
func (s *resumeStore) currentFilePath(r Resume) (rel, abs string, info os.FileInfo, ok bool) {
	if len(r.Versions) > 0 {
		for _, ver := range r.Versions {
			if ver.V == r.CurrentVersion {
				rel = ver.File
				abs = filepath.Join(s.dir, filepath.FromSlash(ver.File))
				if fi, err := os.Stat(abs); err == nil {
					return rel, abs, fi, true
				}
				return "", "", nil, false
			}
		}
		return "", "", nil, false
	}
	if r.Type == "html" {
		return "", "", nil, false
	}
	rel = "files/" + r.ID + "." + r.Type
	abs = filepath.Join(s.filesDir(), r.ID+"."+r.Type)
	if fi, err := os.Stat(abs); err == nil {
		return rel, abs, fi, true
	}
	return "", "", nil, false
}

func (s *Server) resumePreviewRoot() string {
	return filepath.Join(filepath.Dir(s.resumes.dir), resumePreviewDirName)
}
func (s *Server) resumePreviewDir(id string) string {
	return filepath.Join(s.resumePreviewRoot(), filepath.Base(id))
}
func (s *Server) resumePreviewMetaPath(id string) string {
	return filepath.Join(s.resumePreviewDir(id), "meta.json")
}

func (s *Server) readResumePreviewMeta(id string) (resumePreviewMeta, bool) {
	var m resumePreviewMeta
	b, err := os.ReadFile(s.resumePreviewMetaPath(id))
	if err != nil || json.Unmarshal(b, &m) != nil {
		return m, false
	}
	if m.Count <= 0 || m.Count > maxResumePreviewPages || m.Fingerprint == "" || m.Version != resumePreviewCacheVersion {
		return m, false
	}
	return m, true
}

func (s *Server) currentResumePreviewMeta(r Resume) (resumePreviewMeta, bool) {
	if s.resumes == nil || r.Type != "docx" {
		return resumePreviewMeta{}, false
	}
	rel, abs, info, ok := s.resumes.currentFilePath(r)
	if !ok {
		return resumePreviewMeta{}, false
	}
	m, ok := s.readResumePreviewMeta(r.ID)
	if !ok || m.SourceSize != info.Size() {
		return m, false
	}
	if m.ContentHash == "" {
		if m.SourceFile != rel {
			return m, false
		}
		if ch, herr := cacheContentHash(abs); herr == nil {
			m.ContentHash = ch
			if mb, merr := json.MarshalIndent(m, "", "  "); merr == nil {
				_ = writeFileAtomic(s.resumePreviewMetaPath(r.ID), mb, 0o600)
			}
		}
	}
	if m.SourceFile != rel || info.ModTime().UnixNano() != m.SourceMtime {
		ch, herr := cacheContentHash(abs)
		if herr != nil || m.ContentHash == "" || ch != m.ContentHash {
			return m, false
		}
		m.SourceFile = rel
		m.SourceMtime = info.ModTime().UnixNano()
		if mb, merr := json.MarshalIndent(m, "", "  "); merr == nil {
			_ = writeFileAtomic(s.resumePreviewMetaPath(r.ID), mb, 0o600)
		}
	}
	return m, true
}

func (s *Server) resumePreviewView(r Resume) *ResumePreviewView {
	m, ok := s.currentResumePreviewMeta(r)
	if !ok {
		return nil
	}
	return &ResumePreviewView{
		Count: m.Count,
		Base:  "/resume-preview/" + url.PathEscape(r.ID) + "/" + m.Fingerprint + "/",
	}
}

// handleResumePreviewCacheUpload stores browser-rendered JPEG pages for a
// DOCX resume; the public homepage renders these directly instead of parsing
// the document on every visit.
func (s *Server) handleResumePreviewCacheUpload(w http.ResponseWriter, r *http.Request) {
	if s.resumes == nil {
		http.NotFound(w, r)
		return
	}
	id := r.PathValue("id")
	res, ok := s.resumes.get(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "简历不存在"})
		return
	}
	if res.Type != "docx" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "仅 .docx 简历支持首页预览缓存"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxResumePreviewTotalBytes+8<<20)
	mr, err := r.MultipartReader()
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式不正确"})
		return
	}
	root := s.resumePreviewRoot()
	if err := os.MkdirAll(root, 0o700); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "无法创建预览缓存目录"})
		return
	}
	tmp, err := os.MkdirTemp(root, ".tmp-resume-"+filepath.Base(id)+"-")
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
		if count > maxResumePreviewPages {
			part.Close()
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": fmt.Sprintf("预览页最多 %d 页", maxResumePreviewPages)})
			return
		}
		data, rerr := io.ReadAll(io.LimitReader(part, maxResumePreviewPageBytes+1))
		part.Close()
		if rerr != nil || len(data) == 0 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "预览页读取失败"})
			return
		}
		if len(data) > maxResumePreviewPageBytes {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "单页预览图过大"})
			return
		}
		if !bytes.HasPrefix(data, []byte(resumePreviewJPEGSOIMarker)) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "预览页需为 JPEG 图片"})
			return
		}
		total += int64(len(data))
		if total > maxResumePreviewTotalBytes {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "预览缓存总量过大"})
			return
		}
		if err := writeFileAtomic(filepath.Join(tmp, fmt.Sprintf("page-%d.jpg", count)), data, 0o600); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "写入预览缓存失败"})
			return
		}
	}
	if count == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "缺少预览页"})
		return
	}
	rel, abs, info, ok := s.resumes.currentFilePath(res)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "源文件不存在"})
		return
	}
	contentHash, herr := cacheContentHash(abs)
	if herr != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "源文件校验失败"})
		return
	}
	meta := resumePreviewMeta{
		Version:     resumePreviewCacheVersion,
		SourceFile:  rel,
		SourceSize:  info.Size(),
		SourceMtime: info.ModTime().UnixNano(),
		ContentHash: contentHash,
		Fingerprint: contentHash[:16],
		Count:       count,
	}
	mb, err := json.Marshal(meta)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "预览元数据生成失败"})
		return
	}
	if err := writeFileAtomic(filepath.Join(tmp, "meta.json"), mb, 0o600); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "写入预览元数据失败"})
		return
	}
	finalDir := s.resumePreviewDir(id)
	_ = os.RemoveAll(finalDir)
	if err := os.Rename(tmp, finalDir); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "保存预览缓存失败"})
		return
	}
	cleanup = false
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "preview": s.resumePreviewView(res)})
}

func (s *Server) handleResumePublicPreviewFile(w http.ResponseWriter, r *http.Request) {
	if s.resumes == nil {
		http.NotFound(w, r)
		return
	}
	id := r.PathValue("id")
	fp := r.PathValue("fp")
	name := r.PathValue("name")
	mm := resumePreviewPageRe.FindStringSubmatch(name)
	if mm == nil {
		http.NotFound(w, r)
		return
	}
	idx, _ := strconv.Atoi(mm[1])
	res, ok := s.resumes.active()
	if !ok || res.ID != id {
		http.NotFound(w, r)
		return
	}
	meta, ok := s.currentResumePreviewMeta(res)
	if !ok || meta.Fingerprint != fp || idx < 1 || idx > meta.Count {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(filepath.Join(s.resumePreviewDir(id), fmt.Sprintf("page-%d.jpg", idx)))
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
	h.Set("Cache-Control", "public, max-age=31536000, immutable")
	h.Set("Etag", fmt.Sprintf(`"%s-%d"`, meta.Fingerprint, idx))
	http.ServeContent(w, r, name, info.ModTime(), f)
}

// resumesWithPreview returns copies of the resume list annotated with whether
// the active preview cache is present and current for DOCX resumes.
func (s *Server) resumesWithPreview() []Resume {
	list := s.resumes.list()
	out := make([]Resume, len(list))
	copy(out, list)
	for i := range out {
		if out[i].Type == "docx" && s.resumePreviewView(out[i]) != nil {
			out[i].PreviewReady = true
		}
	}
	return out
}
