package server

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	mimeMultipart "mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Lether1994/p-site/internal/auth"
	"github.com/Lether1994/p-site/web"
)

func newPortfolioTestServer(t *testing.T) (*Server, string) {
	t.Helper()
	hash, err := auth.HashPassword("pw123456")
	if err != nil {
		t.Fatal(err)
	}
	web := fstest.MapFS{
		"index.html":       &fstest.MapFile{Data: []byte(`<html><head><title>t</title></head><body><nav class="side-nav"></nav></body></html>`)},
		"home.html":        &fstest.MapFile{Data: []byte(`<html><head><title>t</title></head><body><nav class="side-nav"></nav></body></html>`)},
		"portfolio.html":   &fstest.MapFile{Data: []byte(`<html><head><title>p</title></head><body><nav class="side-nav"></nav><div id="pfGrid"></div></body></html>`)},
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

func doUpload(t *testing.T, s http.Handler, path, filename string, content []byte, fields map[string]string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	mw := mimeMultipart.NewWriter(&buf)
	if filename != "" {
		fw, err := mw.CreateFormFile("file", filename)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, path, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	return rec
}

type pfListResp struct {
	OK    bool                `json:"ok"`
	Saved bool                `json:"saved"`
	Intro string              `json:"intro"`
	Items []PortfolioItemView `json:"items"`
	Error string              `json:"error"`
}

func decodePF(t *testing.T, rec *httptest.ResponseRecorder) pfListResp {
	t.Helper()
	var out pfListResp
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("bad json (%d): %s", rec.Code, rec.Body.String())
	}
	return out
}

func TestPortfolioAuthAndDefaults(t *testing.T) {
	s, _ := newPortfolioTestServer(t)

	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/admin/portfolio", ""},
		{http.MethodPut, "/api/admin/portfolio", `{"items":[]}`},
		{http.MethodPost, "/api/admin/portfolio/upload", ""},
		{http.MethodDelete, "/api/admin/portfolio/pf-x", ""},
		{http.MethodPost, "/api/admin/portfolio/pf-x/replace", ""},
		{http.MethodGet, "/api/admin/portfolio/pf-x/file", ""},
	} {
		if rec := do(t, s, tc.method, tc.path, tc.body); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without login = %d, want 401", tc.method, tc.path, rec.Code)
		}
	}

	rec := do(t, s, http.MethodGet, "/api/portfolio", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Fatalf("public portfolio before save = %d %s", rec.Code, rec.Body.String())
	}
	if body := do(t, s, http.MethodGet, "/portfolio.html", "").Body.String(); strings.Contains(body, "PORTFOLIO_DATA") {
		t.Errorf("portfolio page must not inject data before first upload")
	}

	ck := loginCookie(t, s, "pw123456")
	rec = do(t, s, http.MethodGet, "/api/admin/portfolio", "", ck)
	got := decodePF(t, rec)
	if rec.Code != http.StatusOK || !got.OK || got.Saved || len(got.Items) != 0 {
		t.Fatalf("admin default = %d %+v", rec.Code, got)
	}
}

func TestPortfolioUploadKindsAndValidation(t *testing.T) {
	s, _ := newPortfolioTestServer(t)
	ck := loginCookie(t, s, "pw123456")

	// Unsupported extension rejected.
	if rec := doUpload(t, s, "/api/admin/portfolio/upload", "evil.exe", []byte("x"), nil, ck); rec.Code != http.StatusBadRequest {
		t.Errorf("exe upload = %d, want 400 (%s)", rec.Code, rec.Body.String())
	}
	// Empty file rejected.
	if rec := doUpload(t, s, "/api/admin/portfolio/upload", "empty.pdf", nil, nil, ck); rec.Code != http.StatusBadRequest {
		t.Errorf("empty upload = %d, want 400", rec.Code)
	}
	// Missing file field rejected.
	if rec := doUpload(t, s, "/api/admin/portfolio/upload", "", nil, nil, ck); rec.Code != http.StatusBadRequest {
		t.Errorf("missing file field = %d, want 400", rec.Code)
	}

	png := []byte("\x89PNG\r\n\x1a\nfakedata")
	rec := doUpload(t, s, "/api/admin/portfolio/upload", "方案截图.PNG", png, nil, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("png upload = %d %s", rec.Code, rec.Body.String())
	}
	var up struct {
		OK   bool              `json:"ok"`
		Item PortfolioItemView `json:"item"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &up); err != nil {
		t.Fatal(err)
	}
	if !up.OK || up.Item.Kind != "image" || up.Item.Size != int64(len(png)) || up.Item.Title != "方案截图" {
		t.Fatalf("uploaded item = %+v", up.Item)
	}
	if !strings.HasPrefix(up.Item.URL, "/api/admin/portfolio/") || !strings.HasSuffix(up.Item.URL, "/file") {
		t.Errorf("admin url = %q", up.Item.URL)
	}

	// PDF + MP4 uploads get their own kinds and limits; title override allowed.
	if rec := doUpload(t, s, "/api/admin/portfolio/upload", "项目复盘.pdf", []byte("%PDF-1.4 fake"), map[string]string{"title": "  项目复盘文档 "}, ck); rec.Code != http.StatusOK {
		t.Fatalf("pdf upload = %d %s", rec.Code, rec.Body.String())
	}
	if rec := doUpload(t, s, "/api/admin/portfolio/upload", "演示.mp4", []byte("fakevideo"), nil, ck); rec.Code != http.StatusOK {
		t.Fatalf("mp4 upload = %d %s", rec.Code, rec.Body.String())
	}

	got := decodePF(t, do(t, s, http.MethodGet, "/api/admin/portfolio", "", ck))
	if len(got.Items) != 3 {
		t.Fatalf("items = %d, want 3", len(got.Items))
	}
	kinds := []string{got.Items[0].Kind, got.Items[1].Kind, got.Items[2].Kind}
	if kinds[0] != "image" || kinds[1] != "pdf" || kinds[2] != "video" {
		t.Errorf("kinds = %v", kinds)
	}
	if got.Items[1].Title != "项目复盘文档" {
		t.Errorf("title override failed: %q", got.Items[1].Title)
	}
	if got.Items[0].URL == "" || got.Items[1].KindName == "" {
		t.Errorf("view missing fields: %+v", got.Items[0])
	}
}

func TestPortfolioVisibilityMetaFilesAndDelete(t *testing.T) {
	s, dir := newPortfolioTestServer(t)
	ck := loginCookie(t, s, "pw123456")

	// Upload visible image + hidden pdf.
	r1 := doUpload(t, s, "/api/admin/portfolio/upload", "public.png", []byte("PUBLICIMAGE"), nil, ck)
	r2 := doUpload(t, s, "/api/admin/portfolio/upload", "secret.pdf", []byte("SECRETDOC"), map[string]string{"title": "内部草稿"}, ck)
	if r1.Code != http.StatusOK || r2.Code != http.StatusOK {
		t.Fatalf("uploads failed: %d %d", r1.Code, r2.Code)
	}
	var u1, u2 struct {
		Item PortfolioItemView `json:"item"`
	}
	_ = json.Unmarshal(r1.Body.Bytes(), &u1)
	_ = json.Unmarshal(r2.Body.Bytes(), &u2)

	// Meta PUT: hide the pdf, rename image, reorder (pdf first).
	body := `{"intro":" 作品展示 ","items":[
		{"id":"` + u2.Item.ID + `","title":"内部草稿","hidden":true,"tags":["内部"," 内部 ",""]},
		{"id":"` + u1.Item.ID + `","title":"公开截图","desc":"说明文字","tags":["脱敏"],"hidden":false}
	]}`
	rec := do(t, s, http.MethodPut, "/api/admin/portfolio", body, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("meta put = %d %s", rec.Code, rec.Body.String())
	}
	got := decodePF(t, rec)
	if len(got.Items) != 2 || got.Items[0].ID != u2.Item.ID || got.Items[1].Title != "公开截图" || got.Intro != "作品展示" {
		t.Fatalf("meta result = %+v", got)
	}

	// Unknown id / missing title rejected.
	if rec := do(t, s, http.MethodPut, "/api/admin/portfolio", `{"items":[{"id":"pf-nope","title":"X"}]}`, ck); rec.Code != http.StatusBadRequest {
		t.Errorf("unknown id = %d, want 400", rec.Code)
	}
	if rec := do(t, s, http.MethodPut, "/api/admin/portfolio", `{"items":[{"id":"`+u1.Item.ID+`","title":"  "}]}`, ck); rec.Code != http.StatusBadRequest {
		t.Errorf("empty title = %d, want 400", rec.Code)
	}

	// Public API hides hidden item; public file route 404 for hidden; works for visible.
	pub := do(t, s, http.MethodGet, "/api/portfolio", "")
	pubGot := decodePF(t, pub)
	if len(pubGot.Items) != 1 || pubGot.Items[0].ID != u1.Item.ID {
		t.Fatalf("public items = %+v", pubGot.Items)
	}
	pubURL := pubGot.Items[0].URL
	if !strings.HasPrefix(pubURL, "/portfolio-files/") {
		t.Fatalf("public url = %q", pubURL)
	}
	fileRec := do(t, s, http.MethodGet, pubURL, "")
	if fileRec.Code != http.StatusOK || fileRec.Body.String() != "PUBLICIMAGE" {
		t.Errorf("public file = %d %q", fileRec.Code, fileRec.Body.String())
	}
	if ct := fileRec.Header().Get("Content-Type"); !strings.Contains(ct, "png") {
		t.Errorf("content-type = %q", ct)
	}
	// Hidden file name can be derived from admin URL -> /api/admin/portfolio/<id>/file works with auth, public by stored name must 404.
	if rec := do(t, s, http.MethodGet, "/api/admin/portfolio/"+u2.Item.ID+"/file", "", ck); rec.Code != http.StatusOK || rec.Body.String() != "SECRETDOC" {
		t.Errorf("admin hidden file = %d", rec.Code)
	} else if cc := rec.Header().Get("Cache-Control"); cc != "private, no-store" {
		t.Errorf("admin hidden file Cache-Control = %q, want private, no-store", cc)
	}
	stored := strings.TrimPrefix(u2.Item.URL, "/api/admin/portfolio/")
	stored = strings.TrimSuffix(stored, "/file")
	entries, _ := os.ReadDir(filepath.Join(dir, "portfolio-files"))
	hiddenStored := ""
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), stored+".") {
			hiddenStored = e.Name()
		}
	}
	if hiddenStored == "" {
		t.Fatalf("hidden stored file not found for %s", stored)
	}
	if tag := cacheContentTag(filepath.Join(dir, "portfolio-files", hiddenStored)); tag != "" {
		if rec := do(t, s, http.MethodGet, "/api/admin/portfolio/"+u2.Item.ID+"/file?v="+tag, "", ck); rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "private, no-store" {
			t.Errorf("admin hidden file ?v= = %d Cache-Control %q, want 200 private, no-store", rec.Code, rec.Header().Get("Cache-Control"))
		}
	}
	if rec := do(t, s, http.MethodGet, "/portfolio-files/"+hiddenStored, ""); rec.Code != http.StatusNotFound {
		t.Errorf("hidden public file = %d, want 404", rec.Code)
	}

	// Page injection contains visible only.
	page := do(t, s, http.MethodGet, "/portfolio.html", "").Body.String()
	if !strings.Contains(page, "window.PORTFOLIO_DATA=") || !strings.Contains(page, "公开截图") || strings.Contains(page, "内部草稿") {
		t.Errorf("page injection mismatch")
	}

	// Replace file: PNG -> PDF; old stored file removed, kind/url updated.
	rep := doUpload(t, s, "/api/admin/portfolio/"+u1.Item.ID+"/replace", "新版本.pdf", []byte("%PDF new"), nil, ck)
	if rep.Code != http.StatusOK {
		t.Fatalf("replace = %d %s", rep.Code, rep.Body.String())
	}
	after := decodePF(t, rep)
	if len(after.Items) != 2 || after.Items[1].Kind != "pdf" || after.Items[1].Size != 8 {
		t.Fatalf("after replace = %+v", after.Items)
	}
	if _, err := os.Stat(filepath.Join(dir, "portfolio-files", strings.TrimPrefix(pubURL, "/portfolio-files/"))); !os.IsNotExist(err) {
		t.Errorf("old file still present after replace: %v", err)
	}

	// Delete hidden item removes metadata + its file.
	if del := do(t, s, http.MethodDelete, "/api/admin/portfolio/"+u2.Item.ID, "", ck); del.Code != http.StatusOK {
		t.Fatalf("delete = %d %s", del.Code, del.Body.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "portfolio-files", hiddenStored)); !os.IsNotExist(err) {
		t.Errorf("deleted item's file still present")
	}
	if rec := do(t, s, http.MethodDelete, "/api/admin/portfolio/"+u2.Item.ID, "", ck); rec.Code != http.StatusNotFound {
		t.Errorf("second delete = %d, want 404", rec.Code)
	}

	// Persistence: new store reads saved data and files.
	s2, err := New(Config{
		DataDir:       dir,
		WebFS:         fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("x")}, "home.html": &fstest.MapFile{Data: []byte("x")}, "admin/index.html": &fstest.MapFile{Data: []byte("x")}},
		AdminHash:     s.currentAdminHash(),
		SessionSecret: []byte("0123456789abcdef0123456789abcdef"),
		SiteCfg:       SiteConfig{Owner: "张三", Title: "主页"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if body := do(t, s2, http.MethodGet, "/api/portfolio", "").Body.String(); !strings.Contains(body, "公开截图") {
		t.Errorf("data not loaded after restart: %s", body)
	}
	if _, err := io.ReadAll(strings.NewReader("")); err != nil { // keep io import used across Go versions
		t.Fatal(err)
	}
}

func TestPortfolioCover(t *testing.T) {
	s, dir := newPortfolioTestServer(t)
	ck := loginCookie(t, s, "pw123456")

	up := doUpload(t, s, "/api/admin/portfolio/upload", "demo.mp4", []byte("fakevideo"), map[string]string{"title": "视频演示"}, ck)
	if up.Code != http.StatusOK {
		t.Fatalf("upload = %d %s", up.Code, up.Body.String())
	}
	resp := decodePF(t, up)
	id := resp.Items[0].ID

	// non-image cover rejected
	if rec := doUpload(t, s, "/api/admin/portfolio/"+id+"/cover", "note.txt", []byte("hi"), nil, ck); rec.Code != http.StatusBadRequest {
		t.Errorf("non-image cover = %d, want 400", rec.Code)
	}

	// upload png cover
	cov := doUpload(t, s, "/api/admin/portfolio/"+id+"/cover", "cover.png", []byte("\x89PNG\r\n\x1a\nxx"), nil, ck)
	if cov.Code != http.StatusOK {
		t.Fatalf("cover upload = %d %s", cov.Code, cov.Body.String())
	}
	cr := decodePF(t, cov)
	if cr.Items[0].Cover == "" {
		t.Fatalf("cover URL missing: %+v", cr.Items[0])
	}
	oldStored := id + "-cover.png"
	if _, err := os.Stat(filepath.Join(dir, "portfolio-files", oldStored)); err != nil {
		t.Fatalf("cover file missing: %v", err)
	}
	// admin cover URL is auth-protected (401 without cookie)
	if rec := do(t, s, http.MethodGet, cr.Items[0].Cover, ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("admin cover without cookie = %d, want 401", rec.Code)
	}
	// public API exposes cover under /portfolio-files/, and it is fetchable
	pubBody := do(t, s, http.MethodGet, "/api/portfolio", "").Body.String()
	var pubResp struct {
		Items []PortfolioItemView `json:"items"`
	}
	if err := json.Unmarshal([]byte(pubBody), &pubResp); err != nil || len(pubResp.Items) != 1 || pubResp.Items[0].Cover == "" {
		t.Fatalf("public cover URL missing: %s", pubBody)
	}
	pub := do(t, s, http.MethodGet, pubResp.Items[0].Cover, "")
	if pub.Code != http.StatusOK || !strings.Contains(pub.Header().Get("Content-Type"), "image/png") {
		t.Errorf("public cover fetch = %d ct=%q", pub.Code, pub.Header().Get("Content-Type"))
	}
	// replace with jpg removes old file
	cov2 := doUpload(t, s, "/api/admin/portfolio/"+id+"/cover", "cover.jpg", []byte("\xff\xd8\xff\xe0xx"), nil, ck)
	if cov2.Code != http.StatusOK {
		t.Fatalf("cover replace = %d %s", cov2.Code, cov2.Body.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "portfolio-files", oldStored)); !os.IsNotExist(err) {
		t.Errorf("old cover file should be removed")
	}
	// hidden item's cover is not public
	meta := decodePF(t, cov2)
	items := []PortfolioItem{}
	for _, it := range meta.Items {
		items = append(items, PortfolioItem{ID: it.ID, Title: it.Title, Hidden: true})
	}
	if rec := do(t, s, http.MethodPut, "/api/admin/portfolio", toJSON(Portfolio{Intro: meta.Intro, Items: items}), ck); rec.Code != http.StatusOK {
		t.Fatalf("hide = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(t, s, http.MethodGet, "/portfolio-files/"+id+"-cover.jpg", ""); rec.Code != http.StatusNotFound {
		t.Errorf("hidden item's cover public = %d, want 404", rec.Code)
	}
	// admin can still fetch hidden cover
	if rec := do(t, s, http.MethodGet, "/api/admin/portfolio/"+id+"/cover", "", ck); rec.Code != http.StatusOK {
		t.Errorf("admin hidden cover = %d, want 200", rec.Code)
	}
	// delete cover
	if rec := do(t, s, http.MethodDelete, "/api/admin/portfolio/"+id+"/cover", "", ck); rec.Code != http.StatusOK {
		t.Fatalf("cover delete = %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "portfolio-files", id+"-cover.jpg")); !os.IsNotExist(err) {
		t.Errorf("cover file should be removed on delete")
	}
	// cover + item delete removes both files
	doUpload(t, s, "/api/admin/portfolio/"+id+"/cover", "c.png", []byte("png"), nil, ck)
	if rec := do(t, s, http.MethodDelete, "/api/admin/portfolio/"+id, "", ck); rec.Code != http.StatusOK {
		t.Fatalf("item delete = %d", rec.Code)
	}
	if _, err := os.Stat(filepath.Join(dir, "portfolio-files", id+"-cover.png")); !os.IsNotExist(err) {
		t.Errorf("cover file should be removed with item")
	}
}

func toJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestPortfolioMoreLinks(t *testing.T) {
	s, _ := newPortfolioTestServer(t)
	ck := loginCookie(t, s, "pw123456")

	// invalid scheme rejected
	bad := `{"intro":"","links":[{"name":"x","url":"javascript:alert(1)","enabled":true}],"items":[]}`
	if rec := do(t, s, http.MethodPut, "/api/admin/portfolio", bad, ck); rec.Code != http.StatusBadRequest {
		t.Errorf("bad link url = %d, want 400", rec.Code)
	}
	// missing name rejected
	noname := `{"intro":"","links":[{"name":"","url":"https://example.com","enabled":true}],"items":[]}`
	if rec := do(t, s, http.MethodPut, "/api/admin/portfolio", noname, ck); rec.Code != http.StatusBadRequest {
		t.Errorf("missing name = %d, want 400", rec.Code)
	}
	// valid links saved
	good := `{"intro":"说明","links":[{"name":"B站","url":"https://space.bilibili.com/123","desc":"视频作品","enabled":true},{"name":"花瓣","url":"https://huaban.com/x","desc":"","enabled":false}],"items":[]}`
	if rec := do(t, s, http.MethodPut, "/api/admin/portfolio", good, ck); rec.Code != http.StatusOK {
		t.Fatalf("save links = %d %s", rec.Code, rec.Body.String())
	}
	pub := do(t, s, http.MethodGet, "/api/portfolio", "").Body.String()
	if !strings.Contains(pub, `"name":"B站"`) || !strings.Contains(pub, `"url":"https://space.bilibili.com/123"`) || !strings.Contains(pub, `"desc":"视频作品"`) {
		t.Errorf("public links missing: %s", pub)
	}
	// Site-relative main-site link accepted; protocol-relative rejected.
	rel := `{"intro":"","links":[{"name":"主站","url":"/","desc":"返回个人主页","enabled":true}],"items":[]}`
	if rec := do(t, s, http.MethodPut, "/api/admin/portfolio", rel, ck); rec.Code != http.StatusOK {
		t.Errorf("relative main link = %d %s", rec.Code, rec.Body.String())
	}
	protoRel := `{"intro":"","links":[{"name":"x","url":"//evil.example.com","enabled":true}],"items":[]}`
	if rec := do(t, s, http.MethodPut, "/api/admin/portfolio", protoRel, ck); rec.Code != http.StatusBadRequest {
		t.Errorf("protocol-relative link = %d, want 400", rec.Code)
	}
	// 6 links rejected
	var sb strings.Builder
	sb.WriteString(`{"intro":"","links":[`)
	for i := 0; i < 6; i++ {
		if i > 0 {
			sb.WriteString(",")
		}
		sb.WriteString(`{"name":"l","url":"https://e.com/` + string(rune('a'+i)) + `","enabled":true}`)
	}
	sb.WriteString(`],"items":[]}`)
	if rec := do(t, s, http.MethodPut, "/api/admin/portfolio", sb.String(), ck); rec.Code != http.StatusBadRequest {
		t.Errorf("6 links = %d, want 400", rec.Code)
	}
	if maxPortfolioItems != 20 || maxPortfolioLinks != 5 {
		t.Errorf("limits = items %d links %d, want 20/5", maxPortfolioItems, maxPortfolioLinks)
	}
}

func TestPortfolioAutoCoverFromDocx(t *testing.T) {
	s, _ := newPortfolioTestServer(t)
	ck := loginCookie(t, s, "pw123456")

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("docProps/thumbnail.jpeg")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("\xff\xd8\xff\xe0thumb")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	rec := doUpload(t, s, "/api/admin/portfolio/upload", "report.docx", buf.Bytes(), map[string]string{"title": "文档"}, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("upload docx = %d %s", rec.Code, rec.Body.String())
	}
	resp := decodePF(t, rec)
	if len(resp.Items) != 1 || resp.Items[0].Cover == "" {
		t.Fatalf("auto cover missing: %+v", resp.Items)
	}
	id := resp.Items[0].ID
	if _, err := os.Stat(filepath.Join(s.portfolio.files, id+"-cover.jpg")); err != nil {
		t.Fatalf("auto cover file missing: %v", err)
	}
	if pub := do(t, s, http.MethodGet, "/api/portfolio", "").Body.String(); !strings.Contains(pub, id+"-cover.jpg") {
		t.Errorf("public cover URL missing: %s", pub)
	}
	if got := do(t, s, http.MethodGet, "/portfolio-files/"+id+"-cover.jpg", ""); got.Code != http.StatusOK {
		t.Errorf("public auto cover fetch = %d", got.Code)
	}
}

func TestPortfolioPreviewCache(t *testing.T) {
	s, _ := newPortfolioTestServer(t)
	ck := loginCookie(t, s, "pw123456")

	rec := doUpload(t, s, "/api/admin/portfolio/upload", "slides.pptx", []byte("PK\x03\x04fakepptx"), map[string]string{"title": "演示"}, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("upload pptx = %d %s", rec.Code, rec.Body.String())
	}
	resp := decodePF(t, rec)
	if len(resp.Items) != 1 || resp.Items[0].Kind != "ppt" || resp.Items[0].Preview != nil {
		t.Fatalf("unexpected item before preview cache: %+v", resp.Items)
	}
	id := resp.Items[0].ID

	postPages := func(pages [][]byte) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		mw := mimeMultipart.NewWriter(&buf)
		for i, p := range pages {
			fw, err := mw.CreateFormFile("pages", "page-"+itoa(i+1)+".jpg")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := fw.Write(p); err != nil {
				t.Fatal(err)
			}
		}
		if err := mw.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/admin/portfolio/"+id+"/preview", &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.AddCookie(ck)
		r := httptest.NewRecorder()
		s.ServeHTTP(r, req)
		return r
	}

	// Unauthenticated upload rejected.
	req := httptest.NewRequest(http.MethodPost, "/api/admin/portfolio/"+id+"/preview", strings.NewReader(""))
	unauth := httptest.NewRecorder()
	s.ServeHTTP(unauth, req)
	if unauth.Code != http.StatusUnauthorized {
		t.Errorf("preview upload without login = %d, want 401", unauth.Code)
	}

	// Non-JPEG page rejected.
	if bad := postPages([][]byte{[]byte("not a jpeg")}); bad.Code != http.StatusBadRequest {
		t.Errorf("non-jpeg preview page = %d, want 400", bad.Code)
	}

	page1 := []byte("\xff\xd8\xff\xe0page-one")
	page2 := []byte("\xff\xd8\xff\xe0page-two")
	up := postPages([][]byte{page1, page2})
	if up.Code != http.StatusOK {
		t.Fatalf("preview upload = %d %s", up.Code, up.Body.String())
	}
	got := decodePF(t, up)
	if len(got.Items) != 1 || got.Items[0].Preview == nil || got.Items[0].Preview.Count != 2 {
		t.Fatalf("preview view missing: %+v", got.Items)
	}
	if !strings.HasPrefix(got.Items[0].Preview.Base, "/api/admin/portfolio/"+id+"/preview/") {
		t.Fatalf("admin preview base = %q", got.Items[0].Preview.Base)
	}
	if arec := do(t, s, http.MethodGet, got.Items[0].Preview.Base+"page-1.jpg", "", ck); arec.Code != http.StatusOK || !bytes.Equal(arec.Body.Bytes(), page1) {
		t.Fatalf("admin preview page1 = %d (%d bytes)", arec.Code, arec.Body.Len())
	} else if cc := arec.Header().Get("Cache-Control"); cc != "private, no-store" {
		t.Errorf("admin preview Cache-Control = %q, want private, no-store", cc)
	}

	// Public list exposes a public base URL; pages are immutable-cacheable.
	var pub struct {
		Items []PortfolioItemView `json:"items"`
	}
	if err := json.Unmarshal(do(t, s, http.MethodGet, "/api/portfolio", "").Body.Bytes(), &pub); err != nil {
		t.Fatal(err)
	}
	if len(pub.Items) != 1 || pub.Items[0].Preview == nil || !strings.HasPrefix(pub.Items[0].Preview.Base, "/portfolio-preview/"+id+"/") {
		t.Fatalf("public preview view = %+v", pub.Items)
	}
	pbase := pub.Items[0].Preview.Base
	if rec := do(t, s, http.MethodGet, pbase+"page-1.jpg", ""); rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), page1) {
		t.Fatalf("public preview page1 = %d (%d bytes)", rec.Code, rec.Body.Len())
	} else if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Errorf("preview page Cache-Control = %q, want immutable", cc)
	}
	if rec := do(t, s, http.MethodGet, pbase+"page-3.jpg", ""); rec.Code != http.StatusNotFound {
		t.Errorf("preview page beyond count = %d, want 404", rec.Code)
	}

	// Touching the source file without changing its bytes keeps the cache/URL.
	touch := time.Now().Add(2 * time.Hour)
	if err := os.Chtimes(filepath.Join(s.portfolio.files, id+".pptx"), touch, touch); err != nil {
		t.Fatalf("chtimes source: %v", err)
	}
	if rec := do(t, s, http.MethodGet, pbase+"page-1.jpg", ""); rec.Code != http.StatusOK {
		t.Errorf("preview page after mtime-only change = %d, want 200", rec.Code)
	}

	// Replacing the source file with different content invalidates the cache.
	rep := doUpload(t, s, "/api/admin/portfolio/"+id+"/replace", "slides.pptx", []byte("PK\x03\x04newpptx-content"), nil, ck)
	if rep.Code != http.StatusOK {
		t.Fatalf("replace pptx = %d %s", rep.Code, rep.Body.String())
	}
	if rec := do(t, s, http.MethodGet, pbase+"page-1.jpg", ""); rec.Code != http.StatusNotFound {
		t.Errorf("stale preview page after replace = %d, want 404", rec.Code)
	}
	pub = struct {
		Items []PortfolioItemView `json:"items"`
	}{}
	if err := json.Unmarshal(do(t, s, http.MethodGet, "/api/portfolio", "").Body.Bytes(), &pub); err != nil {
		t.Fatal(err)
	}
	if len(pub.Items) != 1 || pub.Items[0].Preview != nil {
		t.Errorf("preview should be stale after replace: %+v", pub.Items[0].Preview)
	}
}

func itoa(n int) string {
	if n < 10 {
		return string(rune('0' + n))
	}
	return string(rune('0'+n/10)) + string(rune('0'+n%10))
}

func TestPortfolioImageAutoCover(t *testing.T) {
	s, _ := newPortfolioTestServer(t)
	ck := loginCookie(t, s, "pw123456")

	makeJPEG := func(r, g, b uint8, w, h int) []byte {
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				img.Set(x, y, color.RGBA{r, g, b, 255})
			}
		}
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	photo := makeJPEG(200, 30, 30, 64, 40)
	rec := doUpload(t, s, "/api/admin/portfolio/upload", "photo.jpg", photo, map[string]string{"title": "红图"}, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("upload jpg = %d %s", rec.Code, rec.Body.String())
	}
	resp := decodePF(t, rec)
	if len(resp.Items) != 1 || resp.Items[0].Cover == "" {
		t.Fatalf("image auto cover missing: %+v", resp.Items)
	}
	id := resp.Items[0].ID
	coverPath := filepath.Join(s.portfolio.files, id+"-cover.jpg")
	if st, err := os.Stat(coverPath); err != nil || st.Size() == 0 {
		t.Fatalf("generated cover file missing: %v", err)
	}

	var pub struct {
		Items []PortfolioItemView `json:"items"`
	}
	if err := json.Unmarshal(do(t, s, http.MethodGet, "/api/portfolio", "").Body.Bytes(), &pub); err != nil {
		t.Fatal(err)
	}
	coverURL := pub.Items[0].Cover
	parts := strings.SplitN(coverURL, "?v=", 2)
	if len(parts) != 2 || len(parts[1]) != 16 {
		t.Fatalf("cover URL should carry 16-char content hash, got %q", coverURL)
	}
	crec := do(t, s, http.MethodGet, coverURL, "")
	if crec.Code != http.StatusOK {
		t.Fatalf("cover fetch = %d", crec.Code)
	}
	if cc := crec.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Errorf("cover Cache-Control = %q, want immutable", cc)
	}
	if arec := do(t, s, http.MethodGet, "/api/admin/portfolio/"+id+"/cover?v="+parts[1], "", ck); arec.Code != http.StatusOK {
		t.Errorf("admin cover = %d", arec.Code)
	} else if cc := arec.Header().Get("Cache-Control"); cc != "private, no-store" {
		t.Errorf("admin cover Cache-Control = %q, want private, no-store", cc)
	}

	// Re-uploading the same cover bytes keeps the same content-hash URL.
	coverBytes := crec.Body.Bytes()
	rec2 := doUpload(t, s, "/api/admin/portfolio/"+id+"/cover", "same.jpg", coverBytes, nil, ck)
	if rec2.Code != http.StatusOK {
		t.Fatalf("cover reupload = %d %s", rec2.Code, rec2.Body.String())
	}
	resp2 := decodePF(t, rec2)
	_ = resp2
	pub2 := struct {
		Items []PortfolioItemView `json:"items"`
	}{}
	if err := json.Unmarshal(do(t, s, http.MethodGet, "/api/portfolio", "").Body.Bytes(), &pub2); err != nil {
		t.Fatal(err)
	}
	if pub2.Items[0].Cover != coverURL {
		t.Errorf("same cover bytes changed URL: %q -> %q", coverURL, pub2.Items[0].Cover)
	}

	// Replacing the image regenerates the derived thumbnail for the new bytes.
	blue := makeJPEG(20, 30, 200, 40, 40)
	rep := doUpload(t, s, "/api/admin/portfolio/"+id+"/replace", "blue.jpg", blue, nil, ck)
	if rep.Code != http.StatusOK {
		t.Fatalf("replace image = %d %s", rep.Code, rep.Body.String())
	}
	resp3 := decodePF(t, rep)
	if resp3.Items[0].Cover == "" || resp3.Items[0].Cover == coverURL {
		t.Errorf("cover should regenerate with new content hash: old=%q new=%q", coverURL, resp3.Items[0].Cover)
	}
}

func TestFreshDeploymentSeedsSamplePortfolio(t *testing.T) {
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
	page := do(t, s, http.MethodGet, "/portfolio.html", "").Body.String()
	for _, want := range []string{"window.PORTFOLIO_DATA=", "示例文档 · 项目复盘", "示例图片", "示例演示文稿"} {
		if !strings.Contains(page, want) {
			t.Errorf("seeded portfolio page missing %q", want)
		}
	}
	rec := do(t, s, http.MethodGet, "/api/portfolio", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("public portfolio = %d", rec.Code)
	}
	var pub struct {
		Intro string              `json:"intro"`
		Items []PortfolioItemView `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &pub); err != nil {
		t.Fatal(err)
	}
	if len(pub.Items) != 3 {
		t.Fatalf("seeded portfolio items = %d, want 3", len(pub.Items))
	}
	kinds := map[string]bool{}
	for _, it := range pub.Items {
		kinds[it.Kind] = true
		if it.URL == "" {
			t.Errorf("seeded item %s has no URL", it.Title)
			continue
		}
		fr := do(t, s, http.MethodGet, it.URL, "")
		if fr.Code != http.StatusOK || fr.Body.Len() == 0 {
			t.Errorf("seeded item file %s = %d (%d bytes)", it.Title, fr.Code, fr.Body.Len())
		}
	}
	for _, k := range []string{"pdf", "image", "ppt"} {
		if !kinds[k] {
			t.Errorf("seeded portfolio missing kind %q", k)
		}
	}
	// Without SeedSamples (legacy/tests default) nothing is seeded.
	s2, err := New(Config{
		DataDir:       t.TempDir(),
		WebFS:         web.FS,
		AdminHash:     hash,
		SessionSecret: []byte("0123456789abcdef0123456789abcdef"),
		SiteCfg:       SiteConfig{Owner: "张三", Title: "主页"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if body := do(t, s2, http.MethodGet, "/portfolio.html", "").Body.String(); !strings.Contains(body, "pfGrid") {
		t.Errorf("unseeded portfolio page unexpected")
	}
	if p2 := do(t, s2, http.MethodGet, "/api/portfolio", "").Body.String(); strings.Contains(p2, "示例文档 · 项目复盘") {
		t.Errorf("unseeded portfolio should stay empty: %s", p2)
	}
}
