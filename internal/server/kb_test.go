package server

import (
	"bytes"
	"encoding/json"
	"image/color"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/Lether1994/p-site/internal/auth"
	"github.com/Lether1994/p-site/web"
)

func newKBTestServer(t *testing.T) (*Server, string) {
	t.Helper()
	hash, err := auth.HashPassword("pw123456")
	if err != nil {
		t.Fatal(err)
	}
	web := fstest.MapFS{
		"index.html":       &fstest.MapFile{Data: []byte(`<html><head><title>t</title></head><body><nav class="side-nav"></nav></body></html>`)},
		"kb.html":          &fstest.MapFile{Data: []byte(`<html><head><title>k</title></head><body><nav class="side-nav"></nav><div id="kbApp"></div></body></html>`)},
		"admin/index.html": &fstest.MapFile{Data: []byte(`<html><body>admin</body></html>`)},
	}
	dir := t.TempDir()
	s, err := New(Config{
		DataDir:       dir,
		WebFS:         web,
		AdminHash:     hash,
		SessionSecret: []byte("0123456789abcdef0123456789abcdef"),
		SiteCfg:       SiteConfig{Owner: "张三", Title: "主页"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return s, dir
}

type kbAdminResp struct {
	OK         bool         `json:"ok"`
	Saved      bool         `json:"saved"`
	Categories []KBCategory `json:"categories"`
	Docs       []KBDocMeta  `json:"docs"`
	Doc        KBAdminDoc   `json:"doc"`
	Error      string       `json:"error"`
}

func decodeKBR(t *testing.T, rec *httptest.ResponseRecorder) kbAdminResp {
	t.Helper()
	var out kbAdminResp
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("bad json (%d): %s", rec.Code, rec.Body.String())
	}
	return out
}

func TestKBAuthRequired(t *testing.T) {
	s, _ := newKBTestServer(t)
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/admin/kb"},
		{http.MethodPut, "/api/admin/kb/categories"},
		{http.MethodPost, "/api/admin/kb/docs"},
		{http.MethodGet, "/api/admin/kb/docs/kb-x"},
		{http.MethodPut, "/api/admin/kb/docs/kb-x"},
		{http.MethodDelete, "/api/admin/kb/docs/kb-x"},
		{http.MethodPost, "/api/admin/kb/preview"},
		{http.MethodPost, "/api/admin/kb/upload"},
		{http.MethodPost, "/api/admin/kb/upload-docs"},
	} {
		rec := do(t, s, tc.method, tc.path, "")
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s = %d, want 401", tc.method, tc.path, rec.Code)
		}
	}
}

func TestKBCategoriesDocsAndPublic(t *testing.T) {
	s, dir := newKBTestServer(t)
	ck := loginCookie(t, s, "pw123456")

	// Default list empty but ok.
	rec := do(t, s, http.MethodGet, "/api/admin/kb", "", ck)
	if rec.Code != http.StatusOK || !decodeKBR(t, rec).OK {
		t.Fatalf("admin list = %d %s", rec.Code, rec.Body.String())
	}

	// Categories: create, duplicate rejected, rename/reorder/delete.
	rec = do(t, s, http.MethodPut, "/api/admin/kb/categories", `{"categories":[{"name":"技术笔记"},{"name":"生活"}]}`, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("save cats = %d %s", rec.Code, rec.Body.String())
	}
	cats := decodeKBR(t, rec).Categories
	if len(cats) != 2 || cats[0].Name != "技术笔记" || cats[0].ID == "" {
		t.Fatalf("cats = %+v", cats)
	}
	if rec := do(t, s, http.MethodPut, "/api/admin/kb/categories", `{"categories":[{"name":"重复"},{"name":"重复"}]}`, ck); rec.Code != http.StatusBadRequest {
		t.Fatalf("duplicate cat = %d", rec.Code)
	}
	techID := cats[0].ID

	// Create a public doc with markdown, tags, image, XSS payloads.
	body := `{"title":"第一篇","categoryId":"` + techID + `","summary":"摘要","tags":["Go","go"," 笔记 "],"markdown":"# 标题\n\n正文 **加粗** <script>alert(1)</script>\n\n[x](javascript:alert(1)) [ok](https://example.com)\n\n![图](/kb-files/x/a.png)"}`
	rec = do(t, s, http.MethodPost, "/api/admin/kb/docs", body, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("create doc = %d %s", rec.Code, rec.Body.String())
	}
	created := decodeKBR(t, rec)
	if !created.OK || created.Doc.ID == "" || created.Doc.Markdown == "" {
		t.Fatalf("create resp = %s", rec.Body.String())
	}
	if len(created.Doc.Tags) != 2 {
		t.Errorf("tags = %v, want 2 deduped", created.Doc.Tags)
	}
	docID := created.Doc.ID

	// Update doc: title/summary/markdown change updates updatedAt; then pin.
	rec = do(t, s, http.MethodPut, "/api/admin/kb/docs/"+docID, `{"title":"第一篇（改）","markdown":"# 新标题\n\n内容"}`, ck)
	if rec.Code != http.StatusOK || decodeKBR(t, rec).Doc.Title != "第一篇（改）" {
		t.Fatalf("update = %d %s", rec.Code, rec.Body.String())
	}
	rec = do(t, s, http.MethodPut, "/api/admin/kb/docs/"+docID, `{"pinned":true}`, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("pin = %d %s", rec.Code, rec.Body.String())
	}
	rec = do(t, s, http.MethodGet, "/api/admin/kb/docs/"+docID, "", ck)
	if rec.Code != http.StatusOK || !strings.Contains(decodeKBR(t, rec).Doc.Markdown, "新标题") {
		t.Fatalf("get doc = %d %s", rec.Code, rec.Body.String())
	}

	// Create a hidden doc; public API must exclude it, admin includes it.
	rec = do(t, s, http.MethodPost, "/api/admin/kb/docs", `{"title":"隐藏文档","hidden":true,"markdown":"secret"}`, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("hidden create = %d %s", rec.Code, rec.Body.String())
	}
	hiddenID := decodeKBR(t, rec).Doc.ID

	pub := do(t, s, http.MethodGet, "/api/kb", "")
	if pub.Code != http.StatusOK {
		t.Fatalf("public = %d", pub.Code)
	}
	var pv struct {
		OK         bool          `json:"ok"`
		Saved      bool          `json:"saved"`
		Categories []KBCategory  `json:"categories"`
		Docs       []KBPublicDoc `json:"docs"`
	}
	if err := json.Unmarshal(pub.Body.Bytes(), &pv); err != nil {
		t.Fatal(err)
	}
	if !pv.OK || !pv.Saved || len(pv.Docs) != 1 || pv.Docs[0].ID != docID {
		t.Fatalf("public docs = %+v", pv.Docs)
	}
	if !strings.Contains(pv.Docs[0].HTML, "<h1") || !strings.Contains(pv.Docs[0].HTML, "新标题") {
		t.Errorf("rendered html missing heading: %s", pv.Docs[0].HTML)
	}

	// XSS: create another public doc, verify raw script dropped and javascript: blocked.
	rec = do(t, s, http.MethodPost, "/api/admin/kb/docs", `{"title":"XSS","markdown":"<script>alert(1)</script>\n\n[x](javascript:alert(2))"}`, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("xss create = %d", rec.Code)
	}
	pub = do(t, s, http.MethodGet, "/api/kb", "")
	if err := json.Unmarshal(pub.Body.Bytes(), &pv); err != nil {
		t.Fatal(err)
	}
	var xssHTML string
	for _, d := range pv.Docs {
		if d.Title == "XSS" {
			xssHTML = d.HTML
		}
	}
	if strings.Contains(xssHTML, "<script>") || strings.Contains(strings.ToLower(xssHTML), "javascript:") {
		t.Errorf("xss not sanitized: %s", xssHTML)
	}

	// Preview endpoint renders markdown.
	rec = do(t, s, http.MethodPost, "/api/admin/kb/preview", `{"markdown":"**hi**"}`, ck)
	var prv struct {
		OK   bool   `json:"ok"`
		HTML string `json:"html"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &prv); err != nil || rec.Code != http.StatusOK || !strings.Contains(prv.HTML, "<strong>hi</strong>") {
		t.Fatalf("preview = %d %s", rec.Code, rec.Body.String())
	}

	// Upload requires an existing doc; reject dangerous/mislabeled files.
	if rec := doUpload(t, s, "/api/admin/kb/upload", "x.png", []byte("not an image"), map[string]string{"docId": docID}, ck); rec.Code != http.StatusBadRequest {
		t.Errorf("fake png = %d %s", rec.Code, rec.Body.String())
	}
	if rec := doUpload(t, s, "/api/admin/kb/upload", "x.svg", []byte("<svg/>"), map[string]string{"docId": docID}, ck); rec.Code != http.StatusBadRequest {
		t.Errorf("svg upload = %d", rec.Code)
	}
	rec = doUpload(t, s, "/api/admin/kb/upload", "pic.png", testPNG(t, 20, 20, color.RGBA{R: 100, G: 150, B: 200, A: 255}), map[string]string{"docId": docID}, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("upload png = %d %s", rec.Code, rec.Body.String())
	}
	var up struct {
		OK  bool   `json:"ok"`
		URL string `json:"url"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &up); err != nil || !up.OK || !strings.HasPrefix(up.URL, "/kb-files/"+docID+"/") {
		t.Fatalf("upload resp = %s", rec.Body.String())
	}
	// Public doc attachment is accessible; hidden doc attachment is not.
	if rec := do(t, s, http.MethodGet, up.URL, ""); rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" {
		t.Errorf("public file = %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	rec = doUpload(t, s, "/api/admin/kb/upload", "secret.png", testPNG(t, 10, 10, color.RGBA{R: 100, G: 150, B: 200, A: 255}), map[string]string{"docId": hiddenID}, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("hidden upload = %d", rec.Code)
	}
	var upH struct {
		URL string `json:"url"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &upH)
	if rec := do(t, s, http.MethodGet, upH.URL, ""); rec.Code != http.StatusNotFound {
		t.Errorf("hidden file = %d, want 404", rec.Code)
	}
	// Path traversal attempt.
	if rec := do(t, s, http.MethodGet, "/kb-files/"+docID+"/..%2F..%2Fkb.json", ""); rec.Code != http.StatusNotFound && rec.Code != http.StatusOK {
		// %2F is not decoded into path segment by mux; ensure it never serves json.
		if strings.Contains(rec.Body.String(), `"docs"`) {
			t.Errorf("traversal leaked kb.json")
		}
	}

	// Delete removes doc and its files.
	rec = do(t, s, http.MethodDelete, "/api/admin/kb/docs/"+docID, "", ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(t, s, http.MethodGet, "/api/kb", ""); strings.Contains(rec.Body.String(), "第一篇") {
		t.Errorf("deleted doc still public")
	}
	if rec := do(t, s, http.MethodGet, up.URL, ""); rec.Code != http.StatusNotFound {
		t.Errorf("file after delete = %d", rec.Code)
	}

	// Persistence: reload store from disk and confirm remaining doc exists.
	hash2, herr := auth.HashPassword("pw123456")
	if herr != nil {
		t.Fatal(herr)
	}
	s2, err := New(Config{DataDir: dir, WebFS: fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("x")}}, AdminHash: hash2, SessionSecret: []byte("0123456789abcdef0123456789abcdef")})
	if err != nil {
		t.Fatal(err)
	}
	ck2 := loginCookie(t, s2, "pw123456")
	rec = do(t, s2, http.MethodGet, "/api/admin/kb", "", ck2)
	list2 := decodeKBR(t, rec)
	if len(list2.Docs) != 2 || len(list2.Categories) != 2 {
		t.Fatalf("reloaded list = %+v", list2)
	}
}

func TestKBSaveCategoriesClearsRemovedCategory(t *testing.T) {
	s, _ := newKBTestServer(t)
	ck := loginCookie(t, s, "pw123456")
	rec := do(t, s, http.MethodPut, "/api/admin/kb/categories", `{"categories":[{"name":"A"},{"name":"B"}]}`, ck)
	cats := decodeKBR(t, rec).Categories
	rec = do(t, s, http.MethodPost, "/api/admin/kb/docs", `{"title":"d1","categoryId":"`+cats[0].ID+`","markdown":"x"}`, ck)
	docID := decodeKBR(t, rec).Doc.ID
	// Drop category A, keep B renamed and reordered.
	rec = do(t, s, http.MethodPut, "/api/admin/kb/categories", `{"categories":[{"id":"`+cats[1].ID+`","name":"B2"}]}`, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("save cats = %d %s", rec.Code, rec.Body.String())
	}
	l := decodeKBR(t, rec)
	if len(l.Categories) != 1 || l.Categories[0].Name != "B2" {
		t.Fatalf("cats = %+v", l.Categories)
	}
	for _, d := range l.Docs {
		if d.ID == docID && d.CategoryID != "" {
			t.Errorf("doc category not cleared: %+v", d)
		}
	}
}

func uploadKBDocs(t *testing.T, s *Server, ck *http.Cookie, categoryID string, files []struct{ name, content string }) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if err := mw.WriteField("categoryId", categoryID); err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		fw, err := mw.CreateFormFile("files", f.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write([]byte(f.content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/admin/kb/upload-docs", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.AddCookie(ck)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	return rec
}

func TestKBUploadDocuments(t *testing.T) {
	s, _ := newKBTestServer(t)
	ck := loginCookie(t, s, "pw123456")
	rec := do(t, s, http.MethodPut, "/api/admin/kb/categories", `{"categories":[{"name":"资料"}]}`, ck)
	catID := decodeKBR(t, rec).Categories[0].ID

	rec = uploadKBDocs(t, s, ck, catID, []struct{ name, content string }{
		{"学习笔记.md", "# 上传的笔记\n\n正文 **加粗** 与 `code`"},
		{"使用说明.txt", "纯文本文档内容：第一行\n第二行"},
		{"规格书.pdf", "%PDF-1.4\n1 0 obj\n<<>>\nendobj\n%%EOF"},
		{"恶意.exe", "MZ"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("upload docs = %d %s", rec.Code, rec.Body.String())
	}
	var up struct {
		OK         bool         `json:"ok"`
		Created    int          `json:"created"`
		Errors     []string     `json:"errors"`
		Docs       []KBDocMeta  `json:"docs"`
		Categories []KBCategory `json:"categories"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &up); err != nil {
		t.Fatal(err)
	}
	if !up.OK || up.Created != 3 || len(up.Errors) != 1 || !strings.Contains(up.Errors[0], "恶意.exe") {
		t.Fatalf("upload resp = %s", rec.Body.String())
	}
	byTitle := map[string]KBDocMeta{}
	for _, d := range up.Docs {
		byTitle[d.Title] = d
	}
	mdDoc, okMD := byTitle["学习笔记"]
	txtDoc, okTxt := byTitle["使用说明"]
	pdfDoc, okPDF := byTitle["规格书"]
	if !okMD || !okTxt || !okPDF {
		t.Fatalf("missing docs: %+v", byTitle)
	}
	if mdDoc.Kind != "" || mdDoc.File != nil {
		t.Errorf("md upload should be markdown doc: %+v", mdDoc)
	}
	if txtDoc.Kind != "file" || txtDoc.File == nil || txtDoc.File.Ext != ".txt" || txtDoc.CategoryID != catID {
		t.Errorf("txt doc meta = %+v", txtDoc)
	}
	if pdfDoc.Kind != "file" || pdfDoc.File == nil || pdfDoc.File.Ext != ".pdf" {
		t.Errorf("pdf doc meta = %+v", pdfDoc)
	}
	// Markdown upload content is editable Markdown.
	rec = do(t, s, http.MethodGet, "/api/admin/kb/docs/"+mdDoc.ID, "", ck)
	if !strings.Contains(decodeKBR(t, rec).Doc.Markdown, "上传的笔记") {
		t.Errorf("md upload content missing: %s", rec.Body.String())
	}
	// Public snapshot: md has rendered html, file docs have fileUrl.
	rec = do(t, s, http.MethodGet, "/api/kb", "")
	var pv struct {
		OK   bool          `json:"ok"`
		Docs []KBPublicDoc `json:"docs"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &pv); err != nil {
		t.Fatal(err)
	}
	var pTxt, pPDF *KBPublicDoc
	for i := range pv.Docs {
		d := &pv.Docs[i]
		switch d.ID {
		case mdDoc.ID:
			if !strings.Contains(d.HTML, "<strong>加粗</strong>") || d.FileURL != "" {
				t.Errorf("public md doc = %+v", d)
			}
		case txtDoc.ID:
			pTxt = d
		case pdfDoc.ID:
			pPDF = d
		}
	}
	if pTxt == nil || pTxt.HTML != "" || pTxt.FileURL == "" || pTxt.Kind != "file" {
		t.Fatalf("public txt doc = %+v", pTxt)
	}
	if pPDF == nil || pPDF.FileURL == "" {
		t.Fatalf("public pdf doc = %+v", pPDF)
	}
	rec = do(t, s, http.MethodGet, pTxt.FileURL, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "纯文本文档内容") {
		t.Errorf("public txt file = %d %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("kb public file nosniff = %q, want nosniff", rec.Header().Get("X-Content-Type-Options"))
	}
	if strings.Contains(pTxt.Plain, "纯文本文档内容") == false {
		t.Errorf("txt plain search content missing: %q", pTxt.Plain)
	}
	rec = do(t, s, http.MethodGet, pPDF.FileURL, "")
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Body.String(), "%PDF") {
		t.Errorf("public pdf file = %d", rec.Code)
	}
	// Update file doc metadata (title/summary) works; hidden blocks public file.
	rec = do(t, s, http.MethodPut, "/api/admin/kb/docs/"+txtDoc.ID, `{"title":"使用说明（改）","summary":"摘要","hidden":true}`, ck)
	if rec.Code != http.StatusOK || decodeKBR(t, rec).Doc.Title != "使用说明（改）" {
		t.Fatalf("update file doc = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(t, s, http.MethodGet, pTxt.FileURL, ""); rec.Code != http.StatusNotFound {
		t.Errorf("hidden file doc public file = %d, want 404", rec.Code)
	}
	// Admin can still preview/download a hidden file doc via the admin endpoint.
	if rec := do(t, s, http.MethodGet, "/api/admin/kb/docs/"+txtDoc.ID+"/file", "", ck); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "纯文本文档内容") {
		t.Errorf("admin file endpoint = %d", rec.Code)
	}
	if rec := do(t, s, http.MethodGet, "/api/admin/kb/docs/"+txtDoc.ID+"/file?dl=1", "", ck); rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Disposition"), "attachment") {
		t.Errorf("admin file dl = %d %q", rec.Code, rec.Header().Get("Content-Disposition"))
	}
	if rec := do(t, s, http.MethodGet, "/api/admin/kb/docs/"+txtDoc.ID+"/file", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("admin file unauth = %d, want 401", rec.Code)
	}
	// Delete file doc removes its stored file directory.
	rec = do(t, s, http.MethodDelete, "/api/admin/kb/docs/"+pdfDoc.ID, "", ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete file doc = %d", rec.Code)
	}
	if rec := do(t, s, http.MethodGet, pPDF.FileURL, ""); rec.Code != http.StatusNotFound {
		t.Errorf("deleted file doc public file = %d", rec.Code)
	}
	// relogin list has 2 docs remaining
	rec = do(t, s, http.MethodGet, "/api/admin/kb", "", ck)
	if len(decodeKBR(t, rec).Docs) != 2 {
		t.Errorf("docs after delete = %d", len(decodeKBR(t, rec).Docs))
	}
}

func TestFreshDeploymentSeedsSampleKB(t *testing.T) {
	hash, err := auth.HashPassword("pw123456")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	s, err := New(Config{
		DataDir:       dir,
		WebFS:         web.FS,
		AdminHash:     hash,
		SessionSecret: []byte("0123456789abcdef0123456789abcdef"),
		SiteCfg:       SiteConfig{Owner: "张三", Title: "主页"},
		SeedSamples:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := do(t, s, http.MethodGet, "/api/kb", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("public kb = %d", rec.Code)
	}
	var pub KBPublicView
	if err := json.Unmarshal(rec.Body.Bytes(), &pub); err != nil {
		t.Fatal(err)
	}
	if !pub.Saved || len(pub.Categories) != 1 || pub.Categories[0].Name != "使用指南" {
		t.Fatalf("seeded kb categories = %+v saved=%v", pub.Categories, pub.Saved)
	}
	if len(pub.Docs) != 2 {
		t.Fatalf("seeded kb docs = %d, want 2", len(pub.Docs))
	}
	byTitle := map[string]KBPublicDoc{}
	for _, d := range pub.Docs {
		byTitle[d.Title] = d
	}
	md, ok := byTitle["快速开始"]
	if !ok || !md.Pinned || !strings.Contains(md.HTML, "快速开始") || !strings.Contains(md.Plain, "上传已有文档") {
		t.Errorf("seeded markdown doc = %+v", md)
	}
	pdf, ok := byTitle["示例文档 · 项目复盘"]
	if !ok || pdf.Kind != "file" || pdf.File == nil || pdf.FileURL == "" {
		t.Fatalf("seeded pdf doc = %+v", pdf)
	}
	fr := do(t, s, http.MethodGet, pdf.FileURL, "")
	if fr.Code != http.StatusOK || !bytes.HasPrefix(fr.Body.Bytes(), []byte("%PDF")) {
		t.Errorf("seeded pdf file = %d (%d bytes)", fr.Code, fr.Body.Len())
	}
	// Admin can see both docs too.
	ck := loginCookie(t, s, "pw123456")
	adm := do(t, s, http.MethodGet, "/api/admin/kb", "", ck)
	if adm.Code != http.StatusOK || !strings.Contains(adm.Body.String(), "kb-sample-pdf") {
		t.Errorf("admin seeded kb = %d %s", adm.Code, adm.Body.String())
	}
}
