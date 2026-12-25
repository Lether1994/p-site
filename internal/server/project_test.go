package server

import (
	"net/http"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/Lether1994/p-site/internal/auth"
)

func TestAboutProjectPageIsHardcoded(t *testing.T) {
	hash, err := auth.HashPassword("pw123456")
	if err != nil {
		t.Fatal(err)
	}
	web := fstest.MapFS{
		"index.html":       &fstest.MapFile{Data: []byte(`<html><head><title>首页</title></head><body><nav class="side-nav"></nav><main>home</main></body></html>`)},
		"home.html":        &fstest.MapFile{Data: []byte(`<html><head><title>首页</title></head><body><nav class="side-nav"></nav><main>home</main></body></html>`)},
		"about.html":       &fstest.MapFile{Data: []byte(`<html><head><title>关于项目 · P-site</title></head><body><nav class="side-nav"></nav><main>ABOUT PAGE</main></body></html>`)},
		"admin/index.html": &fstest.MapFile{Data: []byte(`<html><body>admin</body></html>`)},
	}
	s, err := New(Config{
		WebFS:         web,
		AdminHash:     hash,
		SessionSecret: []byte("0123456789abcdef0123456789abcdef"),
		SiteCfg:       SiteConfig{Owner: "张三", Title: "主页"},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Every public page gets the 关于项目 link at the bottom of the sidebar.
	home := do(t, s, http.MethodGet, "/", "")
	if home.Code != http.StatusOK || !strings.Contains(home.Body.String(), `href="/about.html"`) || !strings.Contains(home.Body.String(), `关于项目`) {
		t.Fatalf("home missing about link: %d %s", home.Code, home.Body.String())
	}
	// About page is always embedded, gets the active nav state and fixed title.
	about := do(t, s, http.MethodGet, "/about.html", "")
	if about.Code != http.StatusOK || !strings.Contains(about.Body.String(), `ABOUT PAGE`) {
		t.Fatalf("about page = %d %s", about.Code, about.Body.String())
	}
	if cc := about.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("about Cache-Control = %q, want no-store", cc)
	}
	body := about.Body.String()
	if !strings.Contains(body, `<title>关于项目 · P-site</title>`) {
		t.Errorf("about title not fixed: %s", body[:min(len(body), 500)])
	}
	if !strings.Contains(body, `class="nav-item nav-project active" href="/about.html"`) {
		t.Errorf("about nav link not active")
	}
	// Project attribution is not part of admin-editable site config.
	if rec := do(t, s, http.MethodGet, "/api/site", ""); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"project"`) {
		t.Errorf("/api/site should not expose editable project config: %d %s", rec.Code, rec.Body.String())
	}
}
