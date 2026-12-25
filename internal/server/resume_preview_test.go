package server

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func resumeUpload(t *testing.T, s http.Handler, ck *http.Cookie, path, filename string, content []byte) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, path, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.AddCookie(ck)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	return rec
}

func TestResumePreviewCacheAndFileRevalidate(t *testing.T) {
	s, _ := newPortfolioTestServer(t)
	ck := loginCookie(t, s, "pw123456")

	rec := resumeUpload(t, s, ck, "/api/admin/resumes/upload", "resume.docx", []byte("DOCX-V1"))
	if rec.Code != http.StatusOK {
		t.Fatalf("upload docx = %d %s", rec.Code, rec.Body.String())
	}
	var up struct {
		OK     bool   `json:"ok"`
		Resume Resume `json:"resume"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &up); err != nil || !up.OK {
		t.Fatalf("upload json: %v %s", err, rec.Body.String())
	}
	id := up.Resume.ID
	if rec := do(t, s, http.MethodPost, "/api/admin/resumes/"+id+"/activate", "", ck); rec.Code != http.StatusOK {
		t.Fatalf("activate docx = %d %s", rec.Code, rec.Body.String())
	}

	postPages := func(pages [][]byte) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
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
		req := httptest.NewRequest(http.MethodPost, "/api/admin/resumes/"+id+"/preview-cache", &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.AddCookie(ck)
		r := httptest.NewRecorder()
		s.ServeHTTP(r, req)
		return r
	}

	// Unauthenticated rejected.
	req := httptest.NewRequest(http.MethodPost, "/api/admin/resumes/"+id+"/preview-cache", strings.NewReader(""))
	unauth := httptest.NewRecorder()
	s.ServeHTTP(unauth, req)
	if unauth.Code != http.StatusUnauthorized {
		t.Errorf("preview-cache without login = %d, want 401", unauth.Code)
	}

	page1 := []byte("\xff\xd8\xff\xe0resume-page-one")
	page2 := []byte("\xff\xd8\xff\xe0resume-page-two")
	up2 := postPages([][]byte{page1, page2})
	if up2.Code != http.StatusOK {
		t.Fatalf("preview-cache upload = %d %s", up2.Code, up2.Body.String())
	}

	// The public homepage now embeds cached page images instead of the WASM viewer.
	home := do(t, s, http.MethodGet, "/resume.html", "").Body.String()
	if !strings.Contains(home, "/resume-preview/"+id+"/") || !strings.Contains(home, "page-1.jpg") || strings.Contains(home, "ooxml/dist/docx.mjs") {
		t.Fatalf("active docx page should use cached page images; got: %.300s", home)
	}

	// Find the public base from the homepage HTML.
	idx := strings.Index(home, "/resume-preview/"+id+"/")
	if idx < 0 {
		t.Fatal("preview base missing")
	}
	rest := home[idx:]
	start := rest[:strings.Index(rest, "page-1.jpg")]
	purl := start + "page-2.jpg"
	pg := do(t, s, http.MethodGet, purl, "")
	if pg.Code != http.StatusOK || !bytes.Equal(pg.Body.Bytes(), page2) {
		t.Fatalf("cached resume page = %d (%d bytes)", pg.Code, pg.Body.Len())
	}
	if cc := pg.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Errorf("resume page Cache-Control = %q, want immutable", cc)
	}
	if rec := do(t, s, http.MethodGet, start+"page-3.jpg", ""); rec.Code != http.StatusNotFound {
		t.Errorf("resume page beyond count = %d, want 404", rec.Code)
	}

	// /resume-file supports conditional revalidation (304) and no-store is gone.
	frec := do(t, s, http.MethodGet, "/resume-file", "")
	if frec.Code != http.StatusOK {
		t.Fatalf("/resume-file = %d", frec.Code)
	}
	etag := frec.Header().Get("Etag")
	if etag == "" || frec.Header().Get("Cache-Control") != "private, no-cache" {
		t.Errorf("/resume-file headers: etag=%q cc=%q", etag, frec.Header().Get("Cache-Control"))
	}
	req304 := httptest.NewRequest(http.MethodGet, "/resume-file", nil)
	req304.Header.Set("If-None-Match", etag)
	rec304 := httptest.NewRecorder()
	s.ServeHTTP(rec304, req304)
	if rec304.Code != http.StatusNotModified {
		t.Errorf("/resume-file If-None-Match = %d, want 304", rec304.Code)
	}

	// Touching the source file without changing its bytes keeps the cache.
	if cur, ok := s.resumes.get(id); ok {
		if _, abs, _, ok2 := s.resumes.currentFilePath(cur); ok2 {
			touch := time.Now().Add(2 * time.Hour)
			if err := os.Chtimes(abs, touch, touch); err != nil {
				t.Fatalf("chtimes resume: %v", err)
			}
		}
	}
	if rec := do(t, s, http.MethodGet, start+"page-1.jpg", ""); rec.Code != http.StatusOK {
		t.Errorf("resume preview page after mtime-only change = %d, want 200", rec.Code)
	}

	// Replacing the file with different content invalidates the resume preview cache.
	rep := resumeUpload(t, s, ck, "/api/admin/resumes/"+id+"/replace", "resume.docx", []byte("DOCX-V2-new-content"))
	if rep.Code != http.StatusOK {
		t.Fatalf("replace = %d %s", rep.Code, rep.Body.String())
	}
	if rec := do(t, s, http.MethodGet, start+"page-1.jpg", ""); rec.Code != http.StatusNotFound {
		t.Errorf("stale resume preview page = %d, want 404", rec.Code)
	}
	home2 := do(t, s, http.MethodGet, "/resume.html", "").Body.String()
	if strings.Contains(home2, "/resume-preview/") {
		t.Errorf("homepage should fall back to live viewer after replace")
	}
}
