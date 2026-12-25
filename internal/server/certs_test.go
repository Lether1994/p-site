package server

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Lether1994/p-site/internal/auth"
)

func newCertsTestServer(t *testing.T) (*Server, string) {
	t.Helper()
	hash, err := auth.HashPassword("pw123456")
	if err != nil {
		t.Fatal(err)
	}
	web := fstest.MapFS{
		"index.html":       &fstest.MapFile{Data: []byte(`<html><head><title>t</title></head><body><nav class="side-nav"></nav></body></html>`)},
		"home.html":        &fstest.MapFile{Data: []byte(`<html><head><title>t</title></head><body><nav class="side-nav"></nav></body></html>`)},
		"certs.html":       &fstest.MapFile{Data: []byte(`<html><head><title>c</title></head><body><nav class="side-nav"></nav><div id="certGrid"></div></body></html>`)},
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

func testPNG(t *testing.T, w, h int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type certsListResp struct {
	OK    bool           `json:"ok"`
	Saved bool           `json:"saved"`
	Items []CertItemView `json:"items"`
	Error string         `json:"error"`
}

func decodeCerts(t *testing.T, rec *httptest.ResponseRecorder) certsListResp {
	t.Helper()
	var out certsListResp
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("bad json (%d): %s", rec.Code, rec.Body.String())
	}
	return out
}

func uploadCert(t *testing.T, s *Server, ck *http.Cookie, filename string, data []byte, fields map[string]string) (CertItemView, certsListResp) {
	t.Helper()
	rec := doUpload(t, s, "/api/admin/certs/upload", filename, data, fields, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("cert upload %s = %d %s", filename, rec.Code, rec.Body.String())
	}
	var up struct {
		OK    bool           `json:"ok"`
		Item  CertItemView   `json:"item"`
		Items []CertItemView `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &up); err != nil {
		t.Fatal(err)
	}
	if !up.OK || up.Item.ID == "" {
		t.Fatalf("upload response = %s", rec.Body.String())
	}
	return up.Item, certsListResp{OK: true, Items: up.Items}
}

func TestCertsAuthAndDefaults(t *testing.T) {
	s, _ := newCertsTestServer(t)

	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/admin/certs", ""},
		{http.MethodPut, "/api/admin/certs", `{"items":[]}`},
		{http.MethodPost, "/api/admin/certs/upload", ""},
		{http.MethodDelete, "/api/admin/certs/ct-x", ""},
		{http.MethodPost, "/api/admin/certs/ct-x/replace", ""},
		{http.MethodGet, "/api/admin/certs/ct-x/file", ""},
		{http.MethodGet, "/api/admin/certs/ct-x/preview", ""},
	} {
		if rec := do(t, s, tc.method, tc.path, tc.body); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without login = %d, want 401", tc.method, tc.path, rec.Code)
		}
	}

	rec := do(t, s, http.MethodGet, "/api/certs", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Fatalf("public certs before save = %d %s", rec.Code, rec.Body.String())
	}
	if body := do(t, s, http.MethodGet, "/certs.html", "").Body.String(); strings.Contains(body, "CERTS_DATA") {
		t.Errorf("certs page must not inject data before first upload")
	}

	ck := loginCookie(t, s, "pw123456")
	got := decodeCerts(t, do(t, s, http.MethodGet, "/api/admin/certs", "", ck))
	if !got.OK || got.Saved || len(got.Items) != 0 {
		t.Fatalf("admin default = %+v", got)
	}
}

func TestCertsUploadPreviewAndPublic(t *testing.T) {
	s, dir := newCertsTestServer(t)
	ck := loginCookie(t, s, "pw123456")

	orig := testPNG(t, 300, 180, color.RGBA{R: 200, G: 40, B: 40, A: 255})
	item, _ := uploadCert(t, s, ck, "pmp.png", orig, map[string]string{
		"title": " PMP 项目管理专业人士 ", "issuer": "PMI", "date": "2023.06", "desc": "证书编号尾号 1234",
	})
	if item.Title != "PMP 项目管理专业人士" || item.Issuer != "PMI" || item.Date != "2023.06" || item.Kind != "image" || item.Size != int64(len(orig)) {
		t.Fatalf("uploaded item = %+v", item)
	}
	if !strings.HasPrefix(item.Preview, "/api/admin/certs/") || !strings.Contains(item.Download, "/api/admin/certs/") {
		t.Errorf("admin urls = preview %q download %q", item.Preview, item.Download)
	}

	// Stored original + generated preview exist on disk.
	if _, err := os.Stat(filepath.Join(dir, "certs.json")); err != nil {
		t.Errorf("certs.json missing: %v", err)
	}
	origPath := filepath.Join(dir, "cert-files", item.ID+".png")
	if _, err := os.Stat(origPath); err != nil {
		t.Errorf("original file missing: %v", err)
	}
	prevPath := filepath.Join(dir, "certs-preview", item.ID+".jpg")
	pb, err := os.ReadFile(prevPath)
	if err != nil {
		t.Fatalf("preview missing: %v", err)
	}
	pimg, err := jpeg.Decode(bytes.NewReader(pb))
	if err != nil {
		t.Fatalf("preview not a valid jpeg: %v", err)
	}
	if b := pimg.Bounds(); b.Dx() != 300 || b.Dy() != 180 {
		t.Errorf("preview size = %dx%d, want 300x180", b.Dx(), b.Dy())
	}
	// Watermark stripes tint some pixels toward the site blue: uniform red
	// input must not stay perfectly uniform.
	first := pixAt(pimg, 0, 0)
	found := false
	for y := 0; y < 20 && !found; y++ {
		for x := 0; x < 80; x++ {
			if pixAt(pimg, x, y) != first {
				found = true
				break
			}
		}
	}
	if !found {
		t.Errorf("preview has no watermark stripe variation")
	}

	// Public list exposes the preview URL but never an original-file route.
	pub := decodeCerts(t, do(t, s, http.MethodGet, "/api/certs", ""))
	if len(pub.Items) != 1 || !strings.HasPrefix(pub.Items[0].Preview, "/cert-preview/") {
		t.Fatalf("public certs = %+v", pub)
	}
	if strings.Contains(pub.Items[0].Preview, "cert-files") || strings.Contains(pub.Items[0].Preview, item.ID+".png") {
		t.Errorf("public preview leaks original: %q", pub.Items[0].Preview)
	}

	// Preview endpoint serves the watermarked JPEG publicly.
	prevURL := strings.SplitN(pub.Items[0].Preview, "?", 2)[0]
	rec := do(t, s, http.MethodGet, prevURL, "")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatalf("public preview = %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "public, no-cache" {
		t.Errorf("public cert preview Cache-Control = %q, want public, no-cache", cc)
	}
	if bytes.Equal(rec.Body.Bytes(), orig) {
		t.Errorf("public preview returned the original bytes")
	}
	if _, err := jpeg.Decode(bytes.NewReader(rec.Body.Bytes())); err != nil {
		t.Errorf("public preview body not jpeg: %v", err)
	}

	// Default fresh-install state: downloads are closed, only watermarked previews.
	rec = do(t, s, http.MethodGet, "/cert-file/"+item.ID, "")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "下载已关闭") {
		t.Fatalf("default closed download = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(t, s, http.MethodPut, "/api/admin/cert-access", `{"downloadEnabled":true}`, ck); rec.Code != http.StatusOK {
		t.Fatalf("enable downloads = %d %s", rec.Code, rec.Body.String())
	}
	// With downloads enabled, the original still requires a password grant.
	rec = do(t, s, http.MethodGet, "/cert-file/"+item.ID, "")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "needPassword") {
		t.Fatalf("gated download without grant = %d %s", rec.Code, rec.Body.String())
	}

	// Admin preview and file endpoints work for logged-in admins.
	if rec := do(t, s, http.MethodGet, "/api/admin/certs/"+item.ID+"/preview", "", ck); rec.Code != http.StatusOK {
		t.Errorf("admin preview = %d", rec.Code)
	} else if cc := rec.Header().Get("Cache-Control"); cc != "private, no-store" {
		t.Errorf("admin preview Cache-Control = %q, want private, no-store", cc)
	}
	rec = do(t, s, http.MethodGet, "/api/admin/certs/"+item.ID+"/file", "", ck)
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), orig) {
		t.Errorf("admin file = %d (bytes equal=%v)", rec.Code, bytes.Equal(rec.Body.Bytes(), orig))
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "private, no-store" {
		t.Errorf("admin cert file Cache-Control = %q, want private, no-store", cc)
	}
	// Even with a matching ?v= content tag, admin file downloads must not turn immutable/public.
	if tag := cacheContentTag(origPath); tag != "" {
		rec = do(t, s, http.MethodGet, "/api/admin/certs/"+item.ID+"/file?v="+tag, "", ck)
		if cc := rec.Header().Get("Cache-Control"); rec.Code != http.StatusOK || cc != "private, no-store" {
			t.Errorf("admin cert file ?v= = %d Cache-Control %q, want 200 private, no-store", rec.Code, cc)
		}
	}

	// Page injection: saved certs are embedded into certs.html.
	if body := do(t, s, http.MethodGet, "/certs.html", "").Body.String(); !strings.Contains(body, "window.CERTS_DATA=") {
		t.Errorf("certs page missing injected CERTS_DATA")
	}
}

func pixAt(img image.Image, x, y int) [3]uint32 {
	r, g, b, _ := img.At(x, y).RGBA()
	return [3]uint32{r, g, b}
}

func TestCertsDownloadGateAndStats(t *testing.T) {
	s, _ := newCertsTestServer(t)
	ck := loginCookie(t, s, "pw123456")
	orig := testPNG(t, 120, 80, color.RGBA{R: 10, G: 120, B: 200, A: 255})
	item, _ := uploadCert(t, s, ck, "cert.png", orig, map[string]string{"title": "CISSP"})

	// Enable stats.
	if rec := do(t, s, http.MethodPut, "/api/admin/cert-access", `{"downloadEnabled":true,"statsEnabled":true}`, ck); rec.Code != http.StatusOK {
		t.Fatalf("enable stats = %d %s", rec.Code, rec.Body.String())
	}
	// Create a named download key.
	if rec := do(t, s, http.MethodPost, "/api/admin/cert-access/keys", `{"name":"ACME HR","password":"pass1234","ttlHours":0}`, ck); rec.Code != http.StatusOK {
		t.Fatalf("create key = %d %s", rec.Code, rec.Body.String())
	}

	// Correct password → grant cookie; wrong password → 401.
	// (download switch is enabled above together with stats)
	rec := do(t, s, http.MethodPost, "/api/download/verify", `{"password":"wrong"}`)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("wrong password verify = %d", rec.Code)
	}
	rec = do(t, s, http.MethodPost, "/api/download/verify", `{"password":"pass1234"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("verify = %d %s", rec.Code, rec.Body.String())
	}
	var grantCookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == "dl_auth" {
			grantCookie = c
		}
	}
	if grantCookie == nil {
		t.Fatalf("verify did not set dl_auth cookie")
	}

	// With the grant the original is served as an attachment.
	rec = do(t, s, http.MethodGet, "/cert-file/"+item.ID+"?dl=1", "", grantCookie)
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), orig) {
		t.Fatalf("authorized download = %d (bytes equal=%v)", rec.Code, bytes.Equal(rec.Body.Bytes(), orig))
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, "attachment") {
		t.Errorf("download disposition = %q", cd)
	}

	// Stats recorded the download under the key name and cert title.
	rec = do(t, s, http.MethodGet, "/api/admin/download-stats?limit=10", "", ck)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"key":"ACME HR"`) || !strings.Contains(rec.Body.String(), `"file":"CISSP"`) {
		t.Errorf("stats = %d %s", rec.Code, rec.Body.String())
	}

	// Downloads disabled: grant no longer works; contact info returned.
	if rec := do(t, s, http.MethodPut, "/api/admin/cert-access", `{"downloadEnabled":false,"contactEmail":"me@example.com"}`, ck); rec.Code != http.StatusOK {
		t.Fatalf("disable downloads = %d %s", rec.Code, rec.Body.String())
	}
	rec = do(t, s, http.MethodGet, "/cert-file/"+item.ID, "", grantCookie)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "下载已关闭") || !strings.Contains(rec.Body.String(), "me@example.com") {
		t.Fatalf("disabled download = %d %s", rec.Code, rec.Body.String())
	}
	rec = do(t, s, http.MethodPost, "/api/download/verify", `{"password":"pass1234"}`)
	if rec.Code != http.StatusForbidden {
		t.Errorf("verify while disabled = %d", rec.Code)
	}
	rec = do(t, s, http.MethodGet, "/api/admin/download-stats?limit=10", "", ck)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"event":"denied"`) {
		t.Errorf("denied stat missing: %s", rec.Body.String())
	}
}

func TestCertsHiddenOrderAndMeta(t *testing.T) {
	s, _ := newCertsTestServer(t)
	ck := loginCookie(t, s, "pw123456")
	a, _ := uploadCert(t, s, ck, "a.png", testPNG(t, 60, 40, color.RGBA{R: 255, A: 255}), map[string]string{"title": "A", "issuer": "IA", "date": "2020.01"})
	b, _ := uploadCert(t, s, ck, "b.png", testPNG(t, 60, 40, color.RGBA{G: 255, A: 255}), map[string]string{"title": "B"})

	// Reorder (B first), rename A, hide A.
	body := `{"items":[` +
		`{"id":"` + b.ID + `","title":"B2","issuer":"IB","date":"2021","hidden":false},` +
		`{"id":"` + a.ID + `","title":"A2","issuer":"IA2","date":"2019","desc":"d","hidden":true}` +
		`]}`
	rec := do(t, s, http.MethodPut, "/api/admin/certs", body, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("update meta = %d %s", rec.Code, rec.Body.String())
	}
	admin := decodeCerts(t, do(t, s, http.MethodGet, "/api/admin/certs", "", ck))
	if len(admin.Items) != 2 || admin.Items[0].ID != b.ID || admin.Items[0].Title != "B2" || admin.Items[1].Title != "A2" || !admin.Items[1].Hidden {
		t.Fatalf("admin after update = %+v", admin.Items)
	}

	// Public list hides A; its preview and file return 404.
	pub := decodeCerts(t, do(t, s, http.MethodGet, "/api/certs", ""))
	if len(pub.Items) != 1 || pub.Items[0].ID != b.ID {
		t.Fatalf("public after hide = %+v", pub.Items)
	}
	if rec := do(t, s, http.MethodGet, "/cert-preview/"+a.ID, ""); rec.Code != http.StatusNotFound {
		t.Errorf("hidden preview = %d, want 404", rec.Code)
	}
	if rec := do(t, s, http.MethodGet, "/cert-file/"+a.ID, ""); rec.Code != http.StatusNotFound {
		t.Errorf("hidden file = %d, want 404", rec.Code)
	}

	// Removed item: dropping from the list deletes its files.
	rec = do(t, s, http.MethodPut, "/api/admin/certs", `{"items":[{"id":"`+b.ID+`","title":"B2","hidden":false}]}`, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("drop item = %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(s.certs.files, a.ID+".png")); !os.IsNotExist(err) {
		t.Errorf("dropped item file still exists (err=%v)", err)
	}
	if _, err := os.Stat(s.certs.previewPath(a.ID)); !os.IsNotExist(err) {
		t.Errorf("dropped item preview still exists (err=%v)", err)
	}
}

func TestCertsReplaceAndDelete(t *testing.T) {
	s, dir := newCertsTestServer(t)
	ck := loginCookie(t, s, "pw123456")
	item, _ := uploadCert(t, s, ck, "old.png", testPNG(t, 100, 100, color.RGBA{R: 100, A: 255}), map[string]string{"title": "T"})
	oldPrev, _ := os.ReadFile(s.certs.previewPath(item.ID))

	// Replace with a larger image of another format (jpg).
	img := image.NewRGBA(image.Rect(0, 0, 200, 100))
	for i := range img.Pix {
		img.Pix[i] = 0xff
	}
	var jb bytes.Buffer
	if err := jpeg.Encode(&jb, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	rec := doUpload(t, s, "/api/admin/certs/"+item.ID+"/replace", "new.jpg", jb.Bytes(), nil, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("replace = %d %s", rec.Code, rec.Body.String())
	}
	got := decodeCerts(t, rec)
	if len(got.Items) != 1 || got.Items[0].FileName != "new.jpg" || got.Items[0].Title != "T" {
		t.Fatalf("after replace = %+v", got.Items)
	}
	if _, err := os.Stat(filepath.Join(dir, "cert-files", item.ID+".png")); !os.IsNotExist(err) {
		t.Errorf("old original still present (err=%v)", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "cert-files", item.ID+".jpg")); err != nil {
		t.Errorf("new original missing: %v", err)
	}
	newPrev, _ := os.ReadFile(s.certs.previewPath(item.ID))
	if bytes.Equal(oldPrev, newPrev) {
		t.Errorf("preview did not change after replacing image")
	}

	// Invalid replace keeps the existing item intact.
	rec = doUpload(t, s, "/api/admin/certs/"+item.ID+"/replace", "bad.txt", []byte("nope"), nil, ck)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("bad replace = %d, want 400", rec.Code)
	}
	if got := decodeCerts(t, do(t, s, http.MethodGet, "/api/admin/certs", "", ck)); len(got.Items) != 1 {
		t.Errorf("item lost after failed replace: %+v", got.Items)
	}

	if rec := do(t, s, http.MethodDelete, "/api/admin/certs/"+item.ID, "", ck); rec.Code != http.StatusOK {
		t.Fatalf("delete = %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "cert-files", item.ID+".jpg")); !os.IsNotExist(err) {
		t.Errorf("deleted original still present (err=%v)", err)
	}
	if _, err := os.Stat(s.certs.previewPath(item.ID)); !os.IsNotExist(err) {
		t.Errorf("deleted preview still present (err=%v)", err)
	}
	if rec := do(t, s, http.MethodDelete, "/api/admin/certs/"+item.ID, "", ck); rec.Code != http.StatusNotFound {
		t.Errorf("second delete = %d, want 404", rec.Code)
	}
}

func TestCertsPDFUploadAndPreviewUpload(t *testing.T) {
	s, dir := newCertsTestServer(t)
	ck := loginCookie(t, s, "pw123456")

	pdf := []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\ntrailer\n<<>>\n%%EOF\n")
	item, _ := uploadCert(t, s, ck, "PMP证书.pdf", pdf, map[string]string{"title": "PMP PDF", "type": "培训证书", "issuer": "PMI"})
	if item.Kind != "pdf" || item.Preview != "" || item.Type != "培训证书" {
		t.Fatalf("pdf item = kind %q preview %q type %q", item.Kind, item.Preview, item.Type)
	}
	if _, err := os.Stat(filepath.Join(dir, "cert-files", item.ID+".pdf")); err != nil {
		t.Errorf("pdf original missing: %v", err)
	}
	// Public list shows the pdf item without a preview URL; preview 404s.
	pub := decodeCerts(t, do(t, s, http.MethodGet, "/api/certs", ""))
	if len(pub.Items) != 1 || pub.Items[0].Preview != "" || pub.Items[0].Kind != "pdf" {
		t.Fatalf("public pdf item = %+v", pub.Items)
	}
	if rec := do(t, s, http.MethodGet, "/cert-preview/"+item.ID, ""); rec.Code != http.StatusNotFound {
		t.Errorf("pdf preview before upload = %d, want 404", rec.Code)
	}

	// Admin browser uploads a rendered first-page preview image.
	prevImg := testPNG(t, 200, 100, color.RGBA{G: 100, B: 200, A: 255})
	rec := doUpload(t, s, "/api/admin/certs/"+item.ID+"/preview", "preview.jpg", prevImg, nil, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview upload = %d %s", rec.Code, rec.Body.String())
	}
	got := decodeCerts(t, rec)
	if len(got.Items) != 1 || !strings.HasPrefix(got.Items[0].Preview, "/api/admin/certs/") {
		t.Fatalf("after preview upload = %+v", got.Items)
	}
	pb, err := os.ReadFile(filepath.Join(dir, "certs-preview", item.ID+".jpg"))
	if err != nil {
		t.Fatalf("preview file missing: %v", err)
	}
	img, err := jpeg.Decode(bytes.NewReader(pb))
	if err != nil || img.Bounds().Dx() != 200 || img.Bounds().Dy() != 100 {
		t.Fatalf("stored preview invalid: err=%v", err)
	}
	// Public preview now serves the watermarked jpeg.
	rec = do(t, s, http.MethodGet, "/cert-preview/"+item.ID, "")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/jpeg" {
		t.Errorf("public pdf preview = %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}

	// Download gate serves the original PDF bytes once authorized.
	if rec := do(t, s, http.MethodPut, "/api/admin/cert-access", `{"downloadEnabled":true}`, ck); rec.Code != http.StatusOK {
		t.Fatalf("enable downloads = %d", rec.Code)
	}
	if rec := do(t, s, http.MethodPost, "/api/admin/cert-access/keys", `{"name":"PDF简历","password":"pdfpass1"}`, ck); rec.Code != http.StatusOK {
		t.Fatalf("create key = %d", rec.Code)
	}
	rec = do(t, s, http.MethodPost, "/api/download/verify", `{"password":"pdfpass1"}`)
	grant := rec.Result().Cookies()
	rec = do(t, s, http.MethodGet, "/cert-file/"+item.ID+"?dl=1", "", grant...)
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), pdf) {
		t.Fatalf("pdf download = %d equal=%v", rec.Code, bytes.Equal(rec.Body.Bytes(), pdf))
	}

	// Replacing the PDF with an image generates a server preview and drops the
	// uploaded one; replacing back with a PDF removes the preview again.
	rec = doUpload(t, s, "/api/admin/certs/"+item.ID+"/replace", "scan.png", testPNG(t, 90, 60, color.RGBA{R: 50, A: 255}), nil, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("replace pdf->image = %d %s", rec.Code, rec.Body.String())
	}
	before, _ := os.ReadFile(filepath.Join(dir, "certs-preview", item.ID+".jpg"))
	if got := decodeCerts(t, rec); got.Items[0].Kind != "image" || got.Items[0].Preview == "" {
		t.Fatalf("after replace to image = %+v", got.Items[0])
	}
	rec = doUpload(t, s, "/api/admin/certs/"+item.ID+"/replace", "again.pdf", pdf, nil, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("replace image->pdf = %d %s", rec.Code, rec.Body.String())
	}
	if got := decodeCerts(t, rec); got.Items[0].Kind != "pdf" || got.Items[0].Preview != "" {
		t.Fatalf("after replace to pdf = %+v", got.Items[0])
	}
	after, _ := os.ReadFile(filepath.Join(dir, "certs-preview", item.ID+".jpg"))
	if bytes.Equal(before, after) {
		t.Errorf("preview not removed/rebuilt on pdf replacement")
	}
	if _, err := os.Stat(filepath.Join(dir, "certs-preview", item.ID+".jpg")); !os.IsNotExist(err) && len(after) > 0 {
		t.Errorf("pdf should not keep an image preview")
	}

	// Invalid PDF header rejected; bad preview image rejected.
	if rec := doUpload(t, s, "/api/admin/certs/upload", "fake.pdf", []byte("not a pdf"), nil, ck); rec.Code != http.StatusBadRequest {
		t.Errorf("fake pdf upload = %d, want 400", rec.Code)
	}
	if rec := doUpload(t, s, "/api/admin/certs/"+item.ID+"/preview", "bad.jpg", []byte("nope"), nil, ck); rec.Code != http.StatusBadRequest {
		t.Errorf("bad preview upload = %d, want 400", rec.Code)
	}
}

func TestCertsPdfPreviewPageSelection(t *testing.T) {
	s, dir := newCertsTestServer(t)
	ck := loginCookie(t, s, "pw123456")
	pdf := []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\ntrailer\n<<>>\n%%EOF\n")
	item, _ := uploadCert(t, s, ck, "multi.pdf", pdf, map[string]string{"title": "多页 PDF"})
	prevImg := testPNG(t, 120, 80, color.RGBA{B: 200, A: 255})

	// The admin browser renders page 3 and reports it as the preview page.
	rec := doUpload(t, s, "/api/admin/certs/"+item.ID+"/preview", "p3.jpg", prevImg, map[string]string{"page": "3"}, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview upload page 3 = %d %s", rec.Code, rec.Body.String())
	}
	got := decodeCerts(t, rec)
	if len(got.Items) != 1 || got.Items[0].PreviewPage != 3 {
		t.Fatalf("previewPage after page upload = %+v", got.Items)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "certs.json"))
	if err != nil || !strings.Contains(string(raw), `"previewPage": 3`) {
		t.Fatalf("previewPage not persisted in certs.json: err=%v body=%s", err, raw)
	}

	// An upload without the page field keeps the stored choice.
	rec = doUpload(t, s, "/api/admin/certs/"+item.ID+"/preview", "p3b.jpg", prevImg, nil, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview upload without page = %d %s", rec.Code, rec.Body.String())
	}
	if got := decodeCerts(t, rec); got.Items[0].PreviewPage != 3 {
		t.Fatalf("previewPage reset without page field: %+v", got.Items[0])
	}

	// Bad page values are rejected.
	for _, bad := range []string{"0", "-1", "abc", "1000"} {
		if rec := doUpload(t, s, "/api/admin/certs/"+item.ID+"/preview", "p.jpg", prevImg, map[string]string{"page": bad}, ck); rec.Code != http.StatusBadRequest {
			t.Errorf("page %q = %d, want 400", bad, rec.Code)
		}
	}
	if got := decodeCerts(t, do(t, s, http.MethodGet, "/api/admin/certs", "", ck)); got.Items[0].PreviewPage != 3 {
		t.Errorf("rejected upload changed previewPage: %+v", got.Items[0])
	}

	// The public list does not expose the admin-only previewPage field.
	pub := do(t, s, http.MethodGet, "/api/certs", "")
	if strings.Contains(pub.Body.String(), "previewPage") {
		t.Errorf("public certs leaked previewPage: %s", pub.Body.String())
	}

	// Replacing the PDF resets the page choice to the first page.
	rec = doUpload(t, s, "/api/admin/certs/"+item.ID+"/replace", "new.pdf", pdf, nil, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("replace pdf = %d %s", rec.Code, rec.Body.String())
	}
	if got := decodeCerts(t, rec); got.Items[0].PreviewPage != 0 {
		t.Errorf("previewPage after replace = %d, want 0", got.Items[0].PreviewPage)
	}
}

func TestCertsSeedSamples(t *testing.T) {
	hash, err := auth.HashPassword("pw123456")
	if err != nil {
		t.Fatal(err)
	}
	web := fstest.MapFS{
		"index.html":                          &fstest.MapFile{Data: []byte(`<html><head><title>t</title></head><body></body></html>`)},
		"certs.html":                          &fstest.MapFile{Data: []byte(`<html><head><title>c</title></head><body><div id="certGrid"></div></body></html>`)},
		"admin/index.html":                    &fstest.MapFile{Data: []byte(`<html><body>admin</body></html>`)},
		"assets/certs/sample-certificate.png": &fstest.MapFile{Data: testPNG(t, 120, 80, color.RGBA{B: 200, A: 255})},
		"assets/certs/sample-certificate.pdf": &fstest.MapFile{Data: []byte("%PDF-1.4\n%%EOF\n")},
	}
	dir := t.TempDir()
	s, err := New(Config{
		DataDir: dir, WebFS: web, AdminHash: hash,
		SessionSecret: []byte("0123456789abcdef0123456789abcdef"),
		SiteCfg:       SiteConfig{Owner: "张三", Title: "主页"},
	})
	if err != nil {
		t.Fatal(err)
	}
	pub := decodeCerts(t, do(t, s, http.MethodGet, "/api/certs", ""))
	if len(pub.Items) != 2 {
		t.Fatalf("seeded public items = %d, want 2", len(pub.Items))
	}
	kinds := map[string]bool{}
	for _, it := range pub.Items {
		kinds[it.Kind] = true
		if it.Preview == "" || it.Type != "示例类型" || it.Issuer != "示例颁证机构" {
			t.Errorf("seeded item = %+v", it)
		}
	}
	if !kinds["image"] || !kinds["pdf"] {
		t.Errorf("seeded kinds = %v, want image+pdf", kinds)
	}
	if _, err := os.Stat(filepath.Join(dir, "certs.json")); err != nil {
		t.Errorf("certs.json not persisted: %v", err)
	}
	// Admin sees the same two seeded items (linked with front-end data).
	ck := loginCookie(t, s, "pw123456")
	adm := decodeCerts(t, do(t, s, http.MethodGet, "/api/admin/certs", "", ck))
	if len(adm.Items) != 2 || !adm.Saved {
		t.Fatalf("admin seeded = %d saved=%v", len(adm.Items), adm.Saved)
	}
	// Deleting all items persists an empty list (no reseed on restart).
	for _, it := range adm.Items {
		if rec := do(t, s, http.MethodDelete, "/api/admin/certs/"+it.ID, "", ck); rec.Code != http.StatusOK {
			t.Fatalf("delete seeded = %d", rec.Code)
		}
	}
	s2, err := New(Config{
		DataDir: dir, WebFS: web, AdminHash: hash,
		SessionSecret: []byte("0123456789abcdef0123456789abcdef"),
		SiteCfg:       SiteConfig{Owner: "张三", Title: "主页"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := decodeCerts(t, do(t, s2, http.MethodGet, "/api/certs", "")); len(got.Items) != 0 {
		t.Errorf("after deleting all items, restart shows %d items", len(got.Items))
	}
}

func TestCertsVersionReplaceRestore(t *testing.T) {
	s, dir := newCertsTestServer(t)
	ck := loginCookie(t, s, "pw123456")

	a := testPNG(t, 120, 80, color.RGBA{R: 220, A: 255})
	b := testPNG(t, 140, 90, color.RGBA{G: 220, A: 255})
	item, _ := uploadCert(t, s, ck, "a.png", a, map[string]string{"title": "版本证书"})
	if item.CurrentVersion != 1 || len(item.Versions) != 0 {
		t.Fatalf("fresh item versions = %d/%d", item.CurrentVersion, len(item.Versions))
	}

	rec := doUpload(t, s, "/api/admin/certs/"+item.ID+"/replace", "b.png", b, nil, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("replace = %d %s", rec.Code, rec.Body.String())
	}
	got := decodeCerts(t, rec).Items[0]
	if got.CurrentVersion != 2 || len(got.Versions) != 1 || got.Versions[0].Version != 1 || got.Versions[0].FileName != "a.png" {
		t.Fatalf("after replace versions = %+v cur=%d", got.Versions, got.CurrentVersion)
	}
	if _, err := os.Stat(filepath.Join(dir, "cert-files", item.ID+"-v1.png")); err != nil {
		t.Fatalf("archived v1 file missing: %v", err)
	}
	// Current admin download is the new file B.
	rec = do(t, s, http.MethodGet, "/api/admin/certs/"+item.ID+"/file", "", ck)
	if !bytes.Equal(rec.Body.Bytes(), b) {
		t.Fatalf("current file is not B")
	}

	// Restore v1: current becomes A, B is archived as v2.
	rec = do(t, s, http.MethodPost, "/api/admin/certs/"+item.ID+"/versions/1/restore", "", ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("restore = %d %s", rec.Code, rec.Body.String())
	}
	got = decodeCerts(t, rec).Items[0]
	if got.CurrentVersion != 3 || len(got.Versions) != 1 || got.Versions[0].Version != 2 {
		t.Fatalf("after restore versions = %+v cur=%d", got.Versions, got.CurrentVersion)
	}
	rec = do(t, s, http.MethodGet, "/api/admin/certs/"+item.ID+"/file", "", ck)
	if !bytes.Equal(rec.Body.Bytes(), a) {
		t.Fatalf("restored current file is not A")
	}
	if _, err := os.Stat(filepath.Join(dir, "cert-files", item.ID+"-v2.png")); err != nil {
		t.Fatalf("archived v2 file missing: %v", err)
	}
	// Restoring a non-existent version fails.
	if rec := do(t, s, http.MethodPost, "/api/admin/certs/"+item.ID+"/versions/99/restore", "", ck); rec.Code != http.StatusNotFound {
		t.Errorf("restore missing version = %d, want 404", rec.Code)
	}
	// Deleting the cert removes archived version files too.
	if rec := do(t, s, http.MethodDelete, "/api/admin/certs/"+item.ID, "", ck); rec.Code != http.StatusOK {
		t.Fatalf("delete = %d", rec.Code)
	}
	if _, err := os.Stat(filepath.Join(dir, "cert-files", item.ID+"-v2.png")); !os.IsNotExist(err) {
		t.Errorf("version file left behind after delete")
	}
}

func TestCertsWatermarkSettings(t *testing.T) {
	s, _ := newCertsTestServer(t)
	ck := loginCookie(t, s, "pw123456")

	// Defaults from GET admin watermark.
	rec := do(t, s, http.MethodGet, "/api/admin/cert-watermark", "", ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("get watermark = %d", rec.Code)
	}
	var gw struct {
		OK        bool          `json:"ok"`
		Watermark CertWatermark `json:"watermark"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &gw); err != nil {
		t.Fatal(err)
	}
	if !gw.Watermark.Enabled || gw.Watermark.Text != defaultCertWMText {
		t.Fatalf("default watermark = %+v", gw.Watermark)
	}

	// Save a template using placeholders.
	today := time.Now().Format("2006-01-02")
	body := `{"enabled":true,"text":"仅供 {owner} 审核使用 · 他用无效 · {date}"}`
	if rec := do(t, s, http.MethodPut, "/api/admin/cert-watermark", body, ck); rec.Code != http.StatusOK {
		t.Fatalf("put watermark = %d %s", rec.Code, rec.Body.String())
	}
	// Public response resolves placeholders.
	pub := do(t, s, http.MethodGet, "/api/certs", "")
	var pw struct {
		Watermark CertWatermarkView `json:"watermark"`
	}
	if err := json.Unmarshal(pub.Body.Bytes(), &pw); err != nil {
		t.Fatal(err)
	}
	want := "仅供 张三 审核使用 · 他用无效 · " + today
	if !pw.Watermark.Enabled || pw.Watermark.Text != want {
		t.Fatalf("public watermark = %+v, want %q", pw.Watermark, want)
	}
	// Disabled + too long validation.
	if rec := do(t, s, http.MethodPut, "/api/admin/cert-watermark", `{"enabled":false,"text":"仅供预览"}`, ck); rec.Code != http.StatusOK {
		t.Fatalf("disable watermark = %d", rec.Code)
	}
	pub = do(t, s, http.MethodGet, "/api/certs", "")
	if err := json.Unmarshal(pub.Body.Bytes(), &pw); err != nil {
		t.Fatal(err)
	}
	if pw.Watermark.Enabled || pw.Watermark.Text != "仅供预览" {
		t.Fatalf("disabled watermark = %+v", pw.Watermark)
	}
	long := strings.Repeat("水", maxCertWatermark+1)
	if rec := do(t, s, http.MethodPut, "/api/admin/cert-watermark", `{"enabled":true,"text":"`+long+`"}`, ck); rec.Code != http.StatusBadRequest {
		t.Errorf("long watermark = %d, want 400", rec.Code)
	}
	// Editing item metadata keeps watermark settings intact.
	item, _ := uploadCert(t, s, ck, "wm.png", testPNG(t, 80, 60, color.RGBA{B: 180, A: 255}), map[string]string{"title": "水印测试"})
	if rec := do(t, s, http.MethodPut, "/api/admin/certs", `{"items":[{"id":"`+item.ID+`","title":"改名","type":"","issuer":"","date":"","desc":"","hidden":false}]}`, ck); rec.Code != http.StatusOK {
		t.Fatalf("update meta = %d", rec.Code)
	}
	rec = do(t, s, http.MethodGet, "/api/admin/cert-watermark", "", ck)
	if err := json.Unmarshal(rec.Body.Bytes(), &gw); err != nil {
		t.Fatal(err)
	}
	if gw.Watermark.Enabled {
		t.Errorf("watermark setting lost after metadata update: %+v", gw.Watermark)
	}
}

func certImageDiffPixels(t *testing.T, a, b []byte) int {
	t.Helper()
	ia, err := jpeg.Decode(bytes.NewReader(a))
	if err != nil {
		t.Fatalf("decode a: %v", err)
	}
	ib, err := jpeg.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("decode b: %v", err)
	}
	ra, rb := ia.Bounds(), ib.Bounds()
	w, h := ra.Dx(), rb.Dy()
	if rb.Dx() < w {
		w = rb.Dx()
	}
	if ra.Dy() < h {
		h = ra.Dy()
	}
	n := 0
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r1, g1, b1, _ := ia.At(ra.Min.X+x, ra.Min.Y+y).RGBA()
			r2, g2, b2, _ := ib.At(rb.Min.X+x, rb.Min.Y+y).RGBA()
			d := int(r1>>8) - int(r2>>8)
			if d < 0 {
				d = -d
			}
			d2 := int(g1>>8) - int(g2>>8)
			if d2 < 0 {
				d2 = -d2
			}
			d3 := int(b1>>8) - int(b2>>8)
			if d3 < 0 {
				d3 = -d3
			}
			if d+d2+d3 > 60 {
				n++
			}
		}
	}
	return n
}

func TestCertsWatermarkBakedIntoPreview(t *testing.T) {
	s, dir := newCertsTestServer(t)
	ck := loginCookie(t, s, "pw123456")
	white := color.RGBA{R: 246, G: 246, B: 246, A: 255}
	item, _ := uploadCert(t, s, ck, "plain.png", testPNG(t, 440, 300, white), map[string]string{"title": "烘焙水印"})
	pv := filepath.Join(dir, "certs-preview", item.ID+".jpg")
	base := filepath.Join(dir, "certs-preview", item.ID+".base.jpg")
	b1, err := os.ReadFile(pv)
	if err != nil {
		t.Fatalf("preview missing: %v", err)
	}
	bb, err := os.ReadFile(base)
	if err != nil {
		t.Fatalf("base missing: %v", err)
	}
	// Default watermark must be baked into the preview (unlike the clean base).
	if n := certImageDiffPixels(t, b1, bb); n < 50 {
		t.Fatalf("preview looks unwatermarked vs base (diff pixels %d)", n)
	}

	// Saving new watermark settings re-bakes existing previews immediately.
	body := `{"enabled":true,"text":"仅供水印测试","opacity":60,"size":26,"angle":-30,"gap":100,"showStripes":false}`
	if rec := do(t, s, http.MethodPut, "/api/admin/cert-watermark", body, ck); rec.Code != http.StatusOK {
		t.Fatalf("put watermark = %d %s", rec.Code, rec.Body.String())
	}
	b2, err := os.ReadFile(pv)
	if err != nil || bytes.Equal(b1, b2) {
		t.Fatalf("preview was not re-baked after watermark change")
	}
	if n := certImageDiffPixels(t, b2, bb); n < 50 {
		t.Fatalf("re-baked preview has no watermark pixels (%d)", n)
	}

	// PDF preview: the browser-rendered page image is stored as base and the
	// watermark is baked into the served preview JPEG.
	pdfItem, _ := uploadCert(t, s, ck, "p.pdf", []byte("%PDF-1.4\n%%EOF\n"), map[string]string{"title": "PDF 烘焙"})
	rec := doUpload(t, s, "/api/admin/certs/"+pdfItem.ID+"/preview", "page.png", testPNG(t, 420, 300, white), nil, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("pdf preview upload = %d %s", rec.Code, rec.Body.String())
	}
	pdfPv, err := os.ReadFile(filepath.Join(dir, "certs-preview", pdfItem.ID+".jpg"))
	if err != nil {
		t.Fatalf("pdf preview missing: %v", err)
	}
	pdfBase, err := os.ReadFile(filepath.Join(dir, "certs-preview", pdfItem.ID+".base.jpg"))
	if err != nil {
		t.Fatalf("pdf base missing: %v", err)
	}
	if n := certImageDiffPixels(t, pdfPv, pdfBase); n < 50 {
		t.Fatalf("pdf preview not watermarked (%d)", n)
	}

	// Disabling the watermark removes text/stripes on the next bake.
	body = `{"enabled":false,"text":"仅供水印测试","opacity":60,"size":26,"angle":-30,"gap":100,"showStripes":false}`
	if rec := do(t, s, http.MethodPut, "/api/admin/cert-watermark", body, ck); rec.Code != http.StatusOK {
		t.Fatalf("disable watermark = %d", rec.Code)
	}
	b3, err := os.ReadFile(pv)
	if err != nil || bytes.Equal(b2, b3) {
		t.Fatalf("preview not re-baked after disabling watermark")
	}
	if n2, n3 := certImageDiffPixels(t, b2, bb), certImageDiffPixels(t, b3, bb); n3 >= n2 {
		t.Errorf("disabled preview still differs from base like a watermarked one (%d vs %d)", n3, n2)
	}
}

func TestCertsWatermarkFontUpload(t *testing.T) {
	s, dir := newCertsTestServer(t)
	ck := loginCookie(t, s, "pw123456")
	item, _ := uploadCert(t, s, ck, "f.png", testPNG(t, 300, 200, color.RGBA{R: 240, G: 240, B: 240, A: 255}), map[string]string{"title": "字体测试"})
	pv := filepath.Join(dir, "certs-preview", item.ID+".jpg")
	before, err := os.ReadFile(pv)
	if err != nil {
		t.Fatalf("preview missing: %v", err)
	}

	rec := doUpload(t, s, "/api/admin/cert-watermark/font", "myfont.ttf", certwmFontBytes, nil, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("font upload = %d %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		OK        bool          `json:"ok"`
		Watermark CertWatermark `json:"watermark"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.OK || resp.Watermark.Font == "" || resp.Watermark.FontName != "myfont.ttf" {
		t.Fatalf("font upload resp = %+v", resp.Watermark)
	}
	fontFile := filepath.Join(dir, "certs-fonts", resp.Watermark.Font)
	if _, err := os.Stat(fontFile); err != nil {
		t.Fatalf("stored font missing: %v", err)
	}
	// Preview is re-baked and still valid.
	after, err := os.ReadFile(pv)
	if err != nil || len(after) == 0 {
		t.Fatalf("preview unreadable after font change")
	}
	// Saving text/params keeps the custom font.
	if rec := do(t, s, http.MethodPut, "/api/admin/cert-watermark", `{"enabled":true,"text":"供水印字体测试","opacity":30,"size":16,"angle":-25,"gap":140,"showStripes":true}`, ck); rec.Code != http.StatusOK {
		t.Fatalf("put watermark with custom font = %d %s", rec.Code, rec.Body.String())
	}
	var gw struct {
		Watermark CertWatermark `json:"watermark"`
	}
	if err := json.Unmarshal(do(t, s, http.MethodGet, "/api/admin/cert-watermark", "", ck).Body.Bytes(), &gw); err != nil {
		t.Fatal(err)
	}
	if gw.Watermark.Font != resp.Watermark.Font {
		t.Fatalf("font lost after saving text settings: %+v", gw.Watermark)
	}
	// Font file endpoint serves the active font (and built-in with ?default=1).
	if recF := do(t, s, http.MethodGet, "/api/admin/cert-watermark/font/file", "", ck); recF.Code != http.StatusOK || !bytes.Equal(recF.Body.Bytes(), certwmFontBytes) {
		t.Errorf("font file endpoint = %d len %d", recF.Code, recF.Body.Len())
	}
	if recF := do(t, s, http.MethodGet, "/api/admin/cert-watermark/font/file?default=1", "", ck); recF.Code != http.StatusOK || !bytes.Equal(recF.Body.Bytes(), certwmFontBytes) {
		t.Errorf("default font file endpoint = %d len %d", recF.Code, recF.Body.Len())
	}

	// Invalid font bytes and unsupported extensions are rejected.
	if rec := doUpload(t, s, "/api/admin/cert-watermark/font", "bad.ttf", []byte("not a font"), nil, ck); rec.Code != http.StatusBadRequest {
		t.Errorf("bad font upload = %d, want 400", rec.Code)
	}
	if rec := doUpload(t, s, "/api/admin/cert-watermark/font", "x.ttc", certwmFontBytes, nil, ck); rec.Code != http.StatusBadRequest {
		t.Errorf("ttc font upload = %d, want 400", rec.Code)
	}

	// Clearing reverts to the built-in font and removes the stored file.
	rec = do(t, s, http.MethodDelete, "/api/admin/cert-watermark/font", "", ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("clear font = %d %s", rec.Code, rec.Body.String())
	}
	var clr struct {
		OK        bool          `json:"ok"`
		Watermark CertWatermark `json:"watermark"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &clr); err != nil {
		t.Fatal(err)
	}
	if !clr.OK || clr.Watermark.Font != "" || clr.Watermark.FontName != "" {
		t.Fatalf("font not cleared: %+v", clr.Watermark)
	}
	if _, err := os.Stat(fontFile); !os.IsNotExist(err) {
		t.Errorf("custom font file not removed")
	}
	if b2, err := os.ReadFile(pv); err != nil || len(b2) == 0 {
		t.Fatalf("preview broken after clearing font")
	}
	_ = before
}

func TestCertsWatermarkBuiltinFontSelect(t *testing.T) {
	s, dir := newCertsTestServer(t)
	ck := loginCookie(t, s, "pw123456")
	item, _ := uploadCert(t, s, ck, "b.png", testPNG(t, 300, 200, color.RGBA{R: 240, G: 240, B: 240, A: 255}), map[string]string{"title": "内置字体"})
	pv := filepath.Join(dir, "certs-preview", item.ID+".jpg")
	var prevBytes []byte
	for _, id := range []string{"serif", "kai", "sans"} {
		rec := do(t, s, http.MethodPost, "/api/admin/cert-watermark/font/select", `{"id":"`+id+`"}`, ck)
		if rec.Code != http.StatusOK {
			t.Fatalf("select %s = %d %s", id, rec.Code, rec.Body.String())
		}
		var resp struct {
			OK        bool          `json:"ok"`
			Watermark CertWatermark `json:"watermark"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if !resp.OK || resp.Watermark.Font != id || resp.Watermark.FontName != "" {
			t.Fatalf("select %s resp = %+v", id, resp.Watermark)
		}
		cur, err := os.ReadFile(pv)
		if err != nil || len(cur) == 0 {
			t.Fatalf("preview missing after select %s", id)
		}
		if len(prevBytes) > 0 && bytes.Equal(prevBytes, cur) {
			t.Errorf("preview not re-baked after switching to %s", id)
		}
		prevBytes = cur
	}
	// Invalid id rejected.
	if rec := do(t, s, http.MethodPost, "/api/admin/cert-watermark/font/select", `{"id":"nope"}`, ck); rec.Code != http.StatusBadRequest {
		t.Errorf("invalid font id = %d, want 400", rec.Code)
	}
	// Built-in font bytes are served by id.
	rec := do(t, s, http.MethodGet, "/api/admin/cert-watermark/font/file?id=serif", "", ck)
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), certwmFontSerif) {
		t.Errorf("serif font file = %d len %d", rec.Code, rec.Body.Len())
	}
	rec = do(t, s, http.MethodGet, "/api/admin/cert-watermark/font/file?id=kai", "", ck)
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), certwmFontKai) {
		t.Errorf("kai font file = %d len %d", rec.Code, rec.Body.Len())
	}
	// Uploading a custom font then selecting a built-in removes the custom file.
	if rec := doUpload(t, s, "/api/admin/cert-watermark/font", "custom.ttf", certwmFontBytes, nil, ck); rec.Code != http.StatusOK {
		t.Fatalf("custom upload = %d", rec.Code)
	}
	var up struct {
		Watermark CertWatermark `json:"watermark"`
	}
	_ = json.Unmarshal(do(t, s, http.MethodGet, "/api/admin/cert-watermark", "", ck).Body.Bytes(), &up)
	customStored := up.Watermark.Font
	if !strings.HasPrefix(customStored, "font-") {
		t.Fatalf("custom font not active: %+v", up.Watermark)
	}
	if rec := do(t, s, http.MethodPost, "/api/admin/cert-watermark/font/select", `{"id":"serif"}`, ck); rec.Code != http.StatusOK {
		t.Fatalf("select after custom = %d", rec.Code)
	}
	if _, err := os.Stat(filepath.Join(dir, "certs-fonts", customStored)); !os.IsNotExist(err) {
		t.Errorf("custom font file kept after switching to built-in")
	}
}

func TestCertAccessKeyDefaultTTL24h(t *testing.T) {
	s, _ := newCertsTestServer(t)
	ck := loginCookie(t, s, "pw123456")
	rec := do(t, s, http.MethodPost, "/api/admin/cert-access/keys", `{"name":"默认有效期","password":"ttlpass1"}`, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("create key = %d %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Keys []struct {
			Name      string `json:"name"`
			ExpiresAt string `json:"expiresAt"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, k := range resp.Keys {
		if k.Name != "默认有效期" {
			continue
		}
		found = true
		if k.ExpiresAt == "" {
			t.Fatalf("default key has no expiry, want ~24h")
		}
		exp, err := time.Parse(time.RFC3339, k.ExpiresAt)
		if err != nil {
			t.Fatalf("bad expiresAt %q: %v", k.ExpiresAt, err)
		}
		d := time.Until(exp)
		if d < 23*time.Hour || d > 25*time.Hour {
			t.Fatalf("default key expiry = %v from now, want ~24h", d)
		}
	}
	if !found {
		t.Fatalf("created key not found in response")
	}
	// Explicit ttlHours 0 still means never expires.
	rec = do(t, s, http.MethodPost, "/api/admin/cert-access/keys", `{"name":"永不过期","password":"ttlpass2","ttlHours":0}`, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("create never key = %d", rec.Code)
	}
	resp.Keys = nil
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	for _, k := range resp.Keys {
		if k.Name == "永不过期" && k.ExpiresAt != "" {
			t.Fatalf("ttlHours 0 should never expire, got %q", k.ExpiresAt)
		}
	}
}

func TestCertAccessKeyDuplicatePasswordAndStats(t *testing.T) {
	s, _ := newCertsTestServer(t)
	ck := loginCookie(t, s, "pw123456")

	// Duplicate password rejected.
	if rec := do(t, s, http.MethodPost, "/api/admin/cert-access/keys", `{"name":"甲","password":"duppass1","ttlHours":0}`, ck); rec.Code != http.StatusOK {
		t.Fatalf("create first = %d %s", rec.Code, rec.Body.String())
	}
	rec := do(t, s, http.MethodPost, "/api/admin/cert-access/keys", `{"name":"乙","password":"duppass1","ttlHours":0}`, ck)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "已被下载密码") {
		t.Fatalf("duplicate password = %d %s", rec.Code, rec.Body.String())
	}

	// Download burst dedupe + CSV export.
	if rec := do(t, s, http.MethodPut, "/api/admin/cert-access", `{"downloadEnabled":true,"statsEnabled":true}`, ck); rec.Code != http.StatusOK {
		t.Fatalf("enable stats = %d", rec.Code)
	}
	item, _ := uploadCert(t, s, ck, "s.png", testPNG(t, 80, 60, color.RGBA{R: 200, A: 255}), map[string]string{"title": "统计证书"})
	rec = do(t, s, http.MethodPost, "/api/download/verify", `{"password":"duppass1"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("verify = %d", rec.Code)
	}
	grant := rec.Result().Cookies()
	for i := 0; i < 3; i++ {
		if r := do(t, s, http.MethodGet, "/cert-file/"+item.ID+"?dl=1", "", grant...); r.Code != http.StatusOK {
			t.Fatalf("download %d = %d", i, r.Code)
		}
	}
	rec = do(t, s, http.MethodGet, "/api/admin/download-stats?limit=10", "", ck)
	if n := strings.Count(rec.Body.String(), `"event":"download"`); n != 1 {
		t.Errorf("download stats recorded %d times for 3 rapid downloads, want 1; body=%s", n, rec.Body.String())
	}
	// Export CSV contains header + label.
	rec = do(t, s, http.MethodGet, "/api/admin/download-stats/export", "", ck)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "text/csv") {
		t.Fatalf("export = %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	body := rec.Body.String()
	if !strings.Contains(body, "时间,事件,下载密码 / 公司,文件,备注") || !strings.Contains(body, "文件下载") {
		t.Errorf("export csv missing header/rows: %q", body[:minInt(len(body), 200)])
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func TestCertsUploadValidation(t *testing.T) {
	s, _ := newCertsTestServer(t)
	ck := loginCookie(t, s, "pw123456")

	if rec := doUpload(t, s, "/api/admin/certs/upload", "evil.txt", []byte("hello"), nil, ck); rec.Code != http.StatusBadRequest {
		t.Errorf("txt upload = %d, want 400", rec.Code)
	}
	if rec := doUpload(t, s, "/api/admin/certs/upload", "fake.pdf", []byte("not a pdf"), nil, ck); rec.Code != http.StatusBadRequest {
		t.Errorf("fake pdf upload = %d, want 400", rec.Code)
	}
	if rec := doUpload(t, s, "/api/admin/certs/upload", "evil.png", []byte("not an image"), nil, ck); rec.Code != http.StatusBadRequest {
		t.Errorf("fake png upload = %d, want 400", rec.Code)
	}
	if rec := doUpload(t, s, "/api/admin/certs/upload", "empty.png", nil, nil, ck); rec.Code != http.StatusBadRequest {
		t.Errorf("empty upload = %d, want 400", rec.Code)
	}
	if rec := doUpload(t, s, "/api/admin/certs/upload", "", nil, nil, ck); rec.Code != http.StatusBadRequest {
		t.Errorf("missing file upload = %d, want 400", rec.Code)
	}

	// Missing title defaults to the file name stem.
	item, _ := uploadCert(t, s, ck, "CISAW证书.png", testPNG(t, 40, 30, color.RGBA{B: 255, A: 255}), nil)
	if item.Title != "CISAW证书" {
		t.Errorf("default title = %q", item.Title)
	}
	// Overlong title rejected.
	long := strings.Repeat("长", 81)
	if rec := doUpload(t, s, "/api/admin/certs/upload", "x.png", testPNG(t, 30, 30, color.RGBA{A: 255}), map[string]string{"title": long}, ck); rec.Code != http.StatusBadRequest {
		t.Errorf("overlong title upload = %d, want 400", rec.Code)
	}
	// Unknown id on update rejected.
	if rec := do(t, s, http.MethodPut, "/api/admin/certs", `{"items":[{"id":"ct-nope","title":"x"}]}`, ck); rec.Code != http.StatusBadRequest {
		t.Errorf("unknown id update = %d, want 400", rec.Code)
	}
}
