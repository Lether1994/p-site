package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	stdhtml "html"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type resumeFileInfo struct {
	name string
	size int64
}

func (f resumeFileInfo) Name() string       { return f.name }
func (f resumeFileInfo) Size() int64        { return f.size }
func (f resumeFileInfo) Mode() fs.FileMode  { return 0o444 }
func (f resumeFileInfo) ModTime() time.Time { return time.Time{} }
func (f resumeFileInfo) IsDir() bool        { return false }
func (f resumeFileInfo) Sys() any           { return nil }

func contentTypeForResume(typ string) string {
	switch typ {
	case "html":
		return "text/html; charset=utf-8"
	case "pdf":
		return "application/pdf"
	case "doc":
		return "application/msword"
	case "docx":
		return "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	}
	return "application/octet-stream"
}

// setPrintTitle keeps SiteConfig.PrintTitle in sync with the active resume's
// name (the print/PDF filename comes from the resume manager).
func (s *Server) setPrintTitle(name string) error {
	cand := s.cfgSnap()
	cand.PrintTitle = name
	cand = NormalizeSiteConfig(cand)
	if err := s.persistConfig(cand); err != nil {
		return err
	}
	s.mu.Lock()
	s.site = cand
	s.mu.Unlock()
	return nil
}

// activeResumePage renders the public index page for the active resume.
// HTML resumes are served as-is (then transformed with the site nav); PDF and
// Word resumes get a small wrapper page (inline viewer / download card).
func (s *Server) activeResumePage() ([]byte, bool) {
	if s.resumes == nil {
		return nil, false
	}
	r, ok := s.resumes.active()
	if !ok {
		return nil, false
	}
	switch r.Type {
	case "html":
		data, err := s.resumes.content(r)
		if err != nil {
			return nil, false
		}
		return data, true
	case "pdf":
		name := stdhtml.EscapeString(r.Name)
		page := `<!DOCTYPE html><html lang="zh-CN"><head><meta charset="UTF-8"><meta name="viewport" content="width=device-width, initial-scale=1"><meta name="robots" content="noindex, nofollow"><title>` + name + `</title><link rel="stylesheet" href="/assets/site.css"><style>
body{background:#f4f7fb}
.pg{max-width:1100px!important}
.rv-bar{display:flex;align-items:center;gap:10px;flex-wrap:wrap;margin-bottom:12px}
.rv-bar b{font-size:15px}
.rv-bar .sp{flex:1}
.rv-btn{padding:8px 14px;border-radius:9px;border:1px solid var(--line);background:#fff;color:var(--navy);font-size:13px;text-decoration:none;cursor:pointer;font-family:inherit}
.rv-btn.primary{background:var(--navy);color:#fff;border-color:var(--navy)}
#pdfView{min-height:300px;background:#e9eef5;padding:20px;border-radius:12px;border:1px solid var(--line);display:flex;flex-direction:column;align-items:center;gap:16px}
#pdfView canvas.pdf-page{display:block;width:100%;max-width:794px;height:auto;background:#fff;box-shadow:0 10px 30px -18px rgba(9,24,42,.35)}
.rv-loading,.rv-err{padding:40px 20px;text-align:center;color:#66788c;font-size:14px}
@media print{.side-nav,.rv-bar,.print-fab{display:none!important}body{padding:0!important;background:#fff!important}.pg{padding:0!important;max-width:none!important}#pdfView{display:block!important;background:#fff!important;padding:0!important;gap:0!important;border:0!important}#pdfView canvas.pdf-page{width:100%!important;max-width:100%!important;box-shadow:none!important;break-after:page;page-break-after:always}#pdfView canvas.pdf-page:last-child{break-after:auto;page-break-after:auto}}
</style></head><body><nav class="side-nav" aria-label="站点导航"></nav><main class="pg"><div class="rv-bar"><b>` + name + `</b><span class="sp"></span><a class="rv-btn" href="/resume-file" target="_blank" rel="noopener">新窗口打开</a><button class="rv-btn primary" type="button" onclick="window.print()">打印 / PDF</button></div><div id="pdfView"><div class="rv-loading">正在渲染 PDF…</div></div></main><script src="/assets/vendor/pdf.min.js"></script><script>
(async function(){
  var mount = document.getElementById('pdfView');
  try{
    if(!window.pdfjsLib) throw new Error('pdfjs');
    pdfjsLib.GlobalWorkerOptions.workerSrc = '/assets/vendor/pdf.worker.min.js';
    var pdf = await pdfjsLib.getDocument({ url: '/resume-file' }).promise;
    mount.innerHTML = '';
    var width = Math.max(320, Math.min(794, (mount.clientWidth || 794) - 40));
    var dpr = Math.min(3, Math.max(2, window.devicePixelRatio || 1));
    for(var i = 1; i <= pdf.numPages; i++){
      var page = await pdf.getPage(i);
      var base = page.getViewport({ scale: 1 });
      var vp = page.getViewport({ scale: (width / base.width) * dpr });
      var c = document.createElement('canvas');
      c.className = 'pdf-page';
      c.width = Math.floor(vp.width); c.height = Math.floor(vp.height);
      await page.render({ canvasContext: c.getContext('2d'), viewport: vp }).promise;
      c.style.width = ''; c.style.height = '';
      mount.appendChild(c);
    }
  }catch(e){
    mount.innerHTML = '<div class="rv-err">PDF 预览加载失败，请点上方「新窗口打开」查看。</div>';
  }
})();
</script></body></html>`
		return []byte(page), true
	case "docx":
		name := stdhtml.EscapeString(r.Name)
		if pv := s.resumePreviewView(r); pv != nil {
			var pages strings.Builder
			for i := 1; i <= pv.Count; i++ {
				pages.WriteString(`<img loading="lazy" src="` + pv.Base + "page-" + strconv.Itoa(i) + `.jpg" alt="">`)
			}
			page := `<!DOCTYPE html><html lang="zh-CN"><head><meta charset="UTF-8"><meta name="viewport" content="width=device-width, initial-scale=1"><meta name="robots" content="noindex, nofollow"><title>` + name + `</title><link rel="stylesheet" href="/assets/site.css"><style>
body{background:#f4f7fb}
.pg{max-width:1000px!important}
.rv-bar{display:flex;align-items:center;gap:10px;flex-wrap:wrap;margin-bottom:12px}
.rv-bar b{font-size:15px}
.rv-bar .sp{flex:1}
.rv-btn{padding:8px 14px;border-radius:9px;border:1px solid var(--line);background:#fff;color:var(--navy);font-size:13px;text-decoration:none;cursor:pointer;font-family:inherit}
.rv-btn.primary{background:var(--navy);color:#fff;border-color:var(--navy)}
#docxView{min-height:300px;background:#e9eef5;padding:20px;border-radius:12px;border:1px solid var(--line);display:flex;flex-direction:column;align-items:center;gap:16px}
#docxView img{display:block;width:100%;max-width:794px;height:auto;background:#fff;box-shadow:0 10px 30px -18px rgba(9,24,42,.35)}
@media print{.side-nav,.rv-bar,.print-fab{display:none!important}body{padding:0!important;background:#fff!important}.pg{padding:0!important;max-width:none!important}#docxView{display:block!important;background:#fff!important;padding:0!important;gap:0!important;border:0!important}#docxView img{width:100%!important;max-width:100%!important;box-shadow:none!important;break-after:page;page-break-after:always}#docxView img:last-child{break-after:auto;page-break-after:auto}}
</style></head><body><nav class="side-nav" aria-label="站点导航"></nav><main class="pg"><div class="rv-bar"><b>` + name + `</b><span class="sp"></span><a class="rv-btn" href="/resume-file" download>下载 Word 原件</a><button class="rv-btn primary" type="button" onclick="window.print()">打印 / PDF</button></div><div id="docxView">` + pages.String() + `</div></main></body></html>`
			return []byte(page), true
		}
		page := `<!DOCTYPE html><html lang="zh-CN"><head><meta charset="UTF-8"><meta name="viewport" content="width=device-width, initial-scale=1"><meta name="robots" content="noindex, nofollow"><title>` + name + `</title><link rel="stylesheet" href="/assets/site.css"><style>
body{background:#f4f7fb}
.pg{max-width:1000px!important}
.rv-bar{display:flex;align-items:center;gap:10px;flex-wrap:wrap;margin-bottom:12px}
.rv-bar b{font-size:15px}
.rv-bar .sp{flex:1}
.rv-btn{padding:8px 14px;border-radius:9px;border:1px solid var(--line);background:#fff;color:var(--navy);font-size:13px;text-decoration:none;cursor:pointer;font-family:inherit}
.rv-btn.primary{background:var(--navy);color:#fff;border-color:var(--navy)}
#docxView{min-height:300px;background:#e9eef5;padding:20px;border-radius:12px;border:1px solid var(--line);display:flex;flex-direction:column;align-items:center;gap:16px}
#docxView canvas.docx-page{display:block;width:100%;max-width:794px;height:auto;background:#fff;box-shadow:0 10px 30px -18px rgba(9,24,42,.35)}
.rv-loading,.rv-err{padding:40px 20px;text-align:center;color:#66788c;font-size:14px}
@media print{.side-nav,.rv-bar,.print-fab{display:none!important}body{padding:0!important;background:#fff!important}.pg{padding:0!important;max-width:none!important}#docxView{display:block!important;background:#fff!important;padding:0!important;gap:0!important;border:0!important}#docxView canvas.docx-page{width:100%!important;max-width:100%!important;box-shadow:none!important;break-after:page;page-break-after:always}#docxView canvas.docx-page:last-child{break-after:auto;page-break-after:auto}}
</style></head><body><nav class="side-nav" aria-label="站点导航"></nav><main class="pg"><div class="rv-bar"><b>` + name + `</b><span class="sp"></span><a class="rv-btn" href="/resume-file" download>下载 Word 原件</a><button class="rv-btn primary" type="button" onclick="window.print()">打印 / PDF</button></div><div id="docxView"><div class="rv-loading">正在渲染 Word 文档…</div></div></main><script type="module">
(async function(){
  var mount = document.getElementById('docxView');
  try{
    var mod = await import('/assets/vendor/ooxml/dist/docx.mjs');
    var resp = await fetch('/resume-file');
    if(!resp.ok) throw new Error('load');
    var buf = await resp.arrayBuffer();
    var doc = await mod.DocxDocument.load(buf);
    await doc.waitUntilLayoutComplete();
    var n = doc.pageCount;
    if(!n) throw new Error('empty');
    mount.innerHTML = '';
    var width = Math.max(320, Math.min(794, (mount.clientWidth || 794) - 40));
    var dpr = Math.min(3, Math.max(2, window.devicePixelRatio || 1));
    for(var i = 0; i < n; i++){
      var c = document.createElement('canvas');
      c.className = 'docx-page';
      await doc.renderPage(c, i, {width: width, dpr: dpr});
      c.style.width = '';
      c.style.height = '';
      c.style.display = '';
      mount.appendChild(c);
    }
    try { doc.destroy(); } catch(e){}
  }catch(e){
    mount.innerHTML = '<div class="rv-err">预览加载失败，请点上方「下载 Word 原件」查看。</div>';
  }
})();
</script></body></html>`
		return []byte(page), true
	default: // legacy doc (binary .doc has no browser renderer)
		name := stdhtml.EscapeString(r.Name)
		page := `<!DOCTYPE html><html lang="zh-CN"><head><meta charset="UTF-8"><meta name="viewport" content="width=device-width, initial-scale=1"><meta name="robots" content="noindex, nofollow"><title>` + name + `</title><link rel="stylesheet" href="/assets/site.css"></head><body><nav class="side-nav" aria-label="站点导航"></nav><main class="pg"><div class="rv-card" style="background:#fff;border:1px solid var(--line);border-radius:16px;padding:36px 30px;text-align:center;max-width:560px;margin:40px auto"><div style="font-size:44px;margin-bottom:8px">📄</div><h1 style="margin:0 0 6px;font-size:20px">` + name + `</h1><p style="color:#66788c;font-size:13px;line-height:1.7;margin:0 0 20px">该简历为旧版 Word 格式（.doc），浏览器无法直接渲染预览，请下载查看。<br>建议用 Word/WPS 另存为 .docx 或导出 PDF 后更新上传。</p><a class="rv-btn" style="display:inline-block;padding:10px 22px;border-radius:10px;background:#123253;color:#fff;text-decoration:none;font-size:14px" href="/resume-file">下载简历</a></div></main></body></html>`
		return []byte(page), true
	}
}

func (s *Server) handleResumeList(w http.ResponseWriter, _ *http.Request) {
	if s.resumes == nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "resumes": []Resume{}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "resumes": s.resumesWithPreview()})
}

func (s *Server) handleResumeUpload(w http.ResponseWriter, r *http.Request) {
	if s.resumes == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 15<<20)
	if err := r.ParseMultipartForm(15 << 20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "上传失败或文件过大（上限 10 MB）"})
		return
	}
	file, hdr, err := r.FormFile("file")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "缺少文件字段 file"})
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, 10<<20+1))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "读取文件失败"})
		return
	}
	if len(data) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "文件为空"})
		return
	}
	if len(data) > 10<<20 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "简历文件不能超过 10 MB"})
		return
	}
	typ, base, ok := resumeTypeFromFilename(hdr.Filename)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "只支持 HTML / PDF / DOC / DOCX 格式"})
		return
	}
	name := strings.TrimSpace(base)
	if name == "" {
		name = "我的简历"
	}
	if utf8.RuneCountInString(name) > 60 {
		name = string([]rune(name)[:60])
	}
	var res Resume
	if typ == "html" {
		res, err = s.resumes.createHTML(name, hdr.Filename, "", data)
	} else {
		res, err = s.resumes.createBinary(name, hdr.Filename, typ, data)
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "保存简历失败：" + err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "resume": res, "resumes": s.resumesWithPreview()})
}

func (s *Server) handleResumeReplace(w http.ResponseWriter, r *http.Request) {
	if s.resumes == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	cur, ok := s.resumes.get(r.PathValue("id"))
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "简历不存在"})
		return
	}
	if cur.Type == "html" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "HTML 简历请在简历编辑里修改保存"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 15<<20)
	if err := r.ParseMultipartForm(15 << 20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "上传失败或文件过大（上限 10 MB）"})
		return
	}
	file, hdr, err := r.FormFile("file")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "缺少文件字段 file"})
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, 10<<20+1))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "读取文件失败"})
		return
	}
	if len(data) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "文件为空"})
		return
	}
	if len(data) > 10<<20 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "简历文件不能超过 10 MB"})
		return
	}
	typ, base, ok := resumeTypeFromFilename(hdr.Filename)
	if !ok || typ == "html" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "更新文件只支持 PDF / DOC / DOCX"})
		return
	}
	res, err := s.resumes.replaceBinary(cur.ID, typ, hdr.Filename, data)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	_ = base
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "resume": res, "resumes": s.resumesWithPreview(), "config": s.cfgSnap()})
}

type resumeFromTemplateRequest struct {
	Template string `json:"template"`
	Name     string `json:"name"`
}

func (s *Server) handleResumeFromTemplate(w http.ResponseWriter, r *http.Request) {
	if s.resumes == nil || s.tplFS == nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "简历模板不可用"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	var req resumeFromTemplateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式不正确"})
		return
	}
	tpl, html, ok := s.templateByID(req.Template)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "模板不存在"})
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = tpl.Name + " 简历"
	}
	if utf8.RuneCountInString(name) > 60 {
		name = string([]rune(name)[:60])
	}
	// The built-in template is read-only: we copy its HTML into a new resume.
	res, err := s.resumes.createHTML(name, "", tpl.ID, html)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "创建失败：" + err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "resume": res, "resumes": s.resumesWithPreview(), "html": string(html)})
}

func (s *Server) handleResumeActivate(w http.ResponseWriter, r *http.Request) {
	if s.resumes == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	res, err := s.resumes.activate(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if err := s.setPrintTitle(res.Name); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "保存打印文件名失败：" + err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "resume": res, "resumes": s.resumesWithPreview(), "config": s.cfgSnap()})
}

type resumeRenameRequest struct {
	Name string `json:"name"`
}

func (s *Server) handleResumeRename(w http.ResponseWriter, r *http.Request) {
	if s.resumes == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	var req resumeRenameRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式不正确"})
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || utf8.RuneCountInString(name) > 60 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "名称不能为空，且不超过 60 字"})
		return
	}
	res, err := s.resumes.rename(r.PathValue("id"), name)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if res.Active {
		_ = s.setPrintTitle(res.Name)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "resume": res, "resumes": s.resumesWithPreview(), "config": s.cfgSnap()})
}

func (s *Server) handleResumeDelete(w http.ResponseWriter, r *http.Request) {
	if s.resumes == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	id := r.PathValue("id")
	wasActive := false
	if res, ok := s.resumes.get(id); ok && res.Active {
		wasActive = true
	}
	if err := s.resumes.remove(id); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if wasActive {
		_ = s.setPrintTitle("")
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "resumes": s.resumesWithPreview(), "config": s.cfgSnap()})
}

func (s *Server) serveResumeBytes(w http.ResponseWriter, res Resume, attachment bool) {
	data, err := s.resumes.content(res)
	if err != nil {
		http.NotFound(w, nil)
		return
	}
	s.serveResumeData(w, res, data, attachment)
}

func (s *Server) serveResumeData(w http.ResponseWriter, res Resume, data []byte, attachment bool) {
	ext := "." + res.Type
	if res.Type == "html" {
		ext = ".html"
	}
	fname := res.Name + ext
	disp := "inline"
	if attachment {
		disp = "attachment"
	}
	w.Header().Set("Content-Type", contentTypeForResume(res.Type))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disp, map[string]string{"filename": fname}))
	_, _ = w.Write(data)
}

func (s *Server) handleResumePreview(w http.ResponseWriter, r *http.Request) {
	res, ok := s.resumeFromRequest(w, r)
	if !ok {
		return
	}
	// Optional ?v=N previews a historical version without changing the current one.
	if q := r.URL.Query().Get("v"); q != "" {
		if v, err := strconv.Atoi(q); err == nil && v > 0 {
			data, verr := s.resumes.versionBytes(res, v)
			if verr != nil {
				http.NotFound(w, r)
				return
			}
			s.serveResumeData(w, res, data, false)
			return
		}
	}
	s.serveResumeBytes(w, res, false)
}

func (s *Server) handleResumeDownload(w http.ResponseWriter, r *http.Request) {
	res, ok := s.resumeFromRequest(w, r)
	if !ok {
		return
	}
	if q := r.URL.Query().Get("v"); q != "" {
		if v, err := strconv.Atoi(q); err == nil && v > 0 {
			data, verr := s.resumes.versionBytes(res, v)
			if verr != nil {
				http.NotFound(w, r)
				return
			}
			s.serveResumeData(w, res, data, true)
			return
		}
	}
	s.serveResumeBytes(w, res, true)
}

func (s *Server) resumeFromRequest(w http.ResponseWriter, r *http.Request) (Resume, bool) {
	if s.resumes == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return Resume{}, false
	}
	res, ok := s.resumes.get(r.PathValue("id"))
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "简历不存在"})
		return Resume{}, false
	}
	return res, true
}

func (s *Server) handleResumeContent(w http.ResponseWriter, r *http.Request) {
	res, ok := s.resumeFromRequest(w, r)
	if !ok {
		return
	}
	if res.Type != "html" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "只有 HTML 简历可以在线编辑"})
		return
	}
	data, err := s.resumes.versionBytes(res, res.CurrentVersion)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "读取内容失败"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "resume": res, "html": string(data)})
}

type resumeSaveRequest struct {
	HTML string `json:"html"`
}

func (s *Server) handleResumeSave(w http.ResponseWriter, r *http.Request) {
	if s.resumes == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 5<<20)
	var req resumeSaveRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式不正确或内容过大"})
		return
	}
	if strings.TrimSpace(req.HTML) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "内容不能为空"})
		return
	}
	res, err := s.resumes.saveVersion(r.PathValue("id"), []byte(req.HTML))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "resume": res, "resumes": s.resumesWithPreview()})
}

func (s *Server) handleResumeVersions(w http.ResponseWriter, r *http.Request) {
	res, ok := s.resumeFromRequest(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "resume": res, "versions": res.Versions, "currentVersion": res.CurrentVersion,
	})
}

type resumeRestoreRequest struct {
	Version int `json:"version"`
}

func (s *Server) handleResumeRestore(w http.ResponseWriter, r *http.Request) {
	if s.resumes == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<10)
	var req resumeRestoreRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式不正确"})
		return
	}
	res, err := s.resumes.restoreVersion(r.PathValue("id"), req.Version)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "resume": res, "resumes": s.resumesWithPreview()})
}

// templateByID resolves a built-in or user-uploaded template and returns its HTML.
func (s *Server) templateByID(id string) (ResumeTemplate, []byte, bool) {
	for _, t := range s.tplList {
		if t.ID == id && s.tplFS != nil {
			if b, err := fs.ReadFile(s.tplFS, t.File); err == nil {
				return t, b, true
			}
		}
	}
	if s.tplStore != nil {
		if ut, ok := s.tplStore.get(id); ok {
			if b, err := s.tplStore.content(ut); err == nil {
				desc := ut.Desc
				if desc == "" {
					desc = "自定义上传模板"
				}
				return ResumeTemplate{ID: ut.ID, Name: ut.Name, Desc: desc, Source: "custom"}, b, true
			}
		}
	}
	return ResumeTemplate{}, nil, false
}

func (s *Server) handleResumeTemplateList(w http.ResponseWriter, _ *http.Request) {
	list := make([]ResumeTemplate, 0, len(s.tplList)+4)
	for _, base := range s.tplList {
		base.Hidden = s.tplStore != nil && s.tplStore.isHidden(base.ID)
		list = append(list, base)
	}
	if s.tplStore != nil {
		for _, ut := range s.tplStore.list() {
			desc := ut.Desc
			if desc == "" {
				desc = "自定义上传模板"
			}
			list = append(list, ResumeTemplate{ID: ut.ID, Name: ut.Name, Desc: desc, Source: "custom"})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "templates": list})
}

func (s *Server) handleResumeTemplateUpload(w http.ResponseWriter, r *http.Request) {
	if s.tplStore == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
	if err := r.ParseMultipartForm(4 << 20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "上传失败或文件过大（上限 2 MB）"})
		return
	}
	file, hdr, err := r.FormFile("file")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "缺少文件字段 file"})
		return
	}
	defer file.Close()
	ext := strings.ToLower(filepath.Ext(hdr.Filename))
	if ext != ".html" && ext != ".htm" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "模板只支持 HTML 文件（.html / .htm）"})
		return
	}
	data, err := io.ReadAll(io.LimitReader(file, 2<<20+1))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "读取文件失败"})
		return
	}
	if len(data) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "文件为空"})
		return
	}
	if len(data) > 2<<20 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "模板文件不能超过 2 MB"})
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		name = strings.TrimSuffix(filepath.Base(hdr.Filename), filepath.Ext(hdr.Filename))
	}
	if n := utf8.RuneCountInString(name); n == 0 || n > 30 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "模板名称不能为空，且不超过 30 字"})
		return
	}
	desc := strings.TrimSpace(r.FormValue("desc"))
	if utf8.RuneCountInString(desc) > 100 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "模板描述不超过 100 字"})
		return
	}
	ut, err := s.tplStore.create(name, desc, data)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	descOut := ut.Desc
	if descOut == "" {
		descOut = "自定义上传模板"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"template": ResumeTemplate{ID: ut.ID, Name: ut.Name, Desc: descOut, Source: "custom"},
	})
}

func (s *Server) handleResumeTemplateDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if s.tplStore == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	for _, t := range s.tplList {
		if t.ID == id {
			// Soft delete: built-in templates are only hidden and can be restored.
			if err := s.tplStore.hideBuiltin(id); err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "隐藏失败：" + err.Error()})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "hidden": true})
			return
		}
	}
	if err := s.tplStore.remove(id); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleResumeTemplateRestore(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if s.tplStore == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	builtin := false
	for _, t := range s.tplList {
		if t.ID == id {
			builtin = true
			break
		}
	}
	if !builtin {
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "内置模板不存在"})
		return
	}
	if err := s.tplStore.restoreBuiltin(id); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "恢复失败：" + err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleResumeTemplatePreview(w http.ResponseWriter, r *http.Request) {
	if _, data, ok := s.templateByID(r.PathValue("id")); ok {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(data)
		return
	}
	http.NotFound(w, r)
}

// handlePublicResumeFile serves the active resume file publicly (inline) for
// the PDF viewer wrapper and download card.
func (s *Server) handlePublicResumeFile(w http.ResponseWriter, r *http.Request) {
	if s.resumes == nil {
		http.NotFound(w, r)
		return
	}
	res, ok := s.resumes.active()
	if !ok {
		http.NotFound(w, r)
		return
	}
	data, err := s.resumes.content(res)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ext := "." + res.Type
	if res.Type == "html" {
		ext = ".html"
	}
	fname := res.Name + ext
	h := w.Header()
	h.Set("Content-Type", contentTypeForResume(res.Type))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": fname, "filename*": "UTF-8''" + url.PathEscape(fname)}))
	if _, _, info, ok := s.resumes.currentFilePath(res); ok {
		// Cached bytes + conditional revalidation: refreshing the PDF/DOCX
		// homepage preview reuses the file via 304 instead of re-downloading.
		h.Set("Cache-Control", "private, no-cache")
		h.Set("Etag", fmt.Sprintf(`"%x-%x"`, info.ModTime().UnixNano(), info.Size()))
		http.ServeContent(w, r, fname, info.ModTime(), bytes.NewReader(data))
		return
	}
	h.Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}
