package server

import (
	"bytes"
	"encoding/json"
	mimeMultipart "mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Lether1994/p-site/internal/auth"
)

func newTestServer(t *testing.T) *Server {
	t.Helper()
	hash, err := auth.HashPassword("s3cret-pw")
	if err != nil {
		t.Fatal(err)
	}
	web := fstest.MapFS{
		"index.html":       &fstest.MapFile{Data: []byte("<html>home</html>")},
		"home.html":        &fstest.MapFile{Data: []byte("<html>home</html>")},
		"portfolio.html":   &fstest.MapFile{Data: []byte("<html>portfolio</html>")},
		"admin/index.html": &fstest.MapFile{Data: []byte("<html>admin</html>")},
		"admin/login.html": &fstest.MapFile{Data: []byte("<html>login</html>")},
	}
	s, err := New(Config{
		WebFS:     web,
		SiteCfg:   SiteConfig{Owner: "站点主人", Badge: "站", Title: "测试主页", Tagline: "TEST"},
		AdminHash: hash, SessionSecret: []byte("0123456789abcdef0123456789abcdef"),
		SessionTTL: time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func do(t *testing.T, s http.Handler, method, target, body string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	return rec
}

func TestNoIndexHeaderEverywhere(t *testing.T) {
	s := newTestServer(t)
	for _, path := range []string{"/", "/portfolio.html", "/admin/", "/api/health", "/api/kb", "/robots.txt", "/missing.txt"} {
		rec := do(t, s, http.MethodGet, path, "")
		if got := rec.Header().Get("X-Robots-Tag"); got != "noindex, nofollow" {
			t.Errorf("%s X-Robots-Tag = %q, want noindex, nofollow", path, got)
		}
	}
}

func TestPublicPages(t *testing.T) {
	s := newTestServer(t)
	for _, tc := range []struct{ path, want string }{
		{"/", "home"},
		{"/portfolio.html", "portfolio"},
		{"/unknown-route", "home"}, // SPA fallback
		{"/admin/login.html", "login"},
	} {
		rec := do(t, s, http.MethodGet, tc.path, "")
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), tc.want) {
			t.Errorf("GET %s = %d %q, want 200 containing %q", tc.path, rec.Code, rec.Body.String(), tc.want)
		}
	}
	// Admin console HTML is gated server-side: without a session /admin/ must
	// redirect to the login page instead of serving index.html first.
	if rec := do(t, s, http.MethodGet, "/admin/", ""); rec.Code != http.StatusFound || rec.Header().Get("Location") != "/admin/login.html" {
		t.Errorf("unauth GET /admin/ = %d Location %q, want 302 /admin/login.html", rec.Code, rec.Header().Get("Location"))
	}
	if rec := do(t, s, http.MethodGet, "/admin", ""); rec.Code != http.StatusFound || rec.Header().Get("Location") != "/admin/" {
		t.Errorf("GET /admin = %d Location %q, want 302 /admin/", rec.Code, rec.Header().Get("Location"))
	}
	if rec := do(t, s, http.MethodGet, "/does-not-exist.css", ""); rec.Code != http.StatusNotFound {
		t.Errorf("missing asset = %d, want 404", rec.Code)
	}
	rec := do(t, s, http.MethodGet, "/", "")
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("html Cache-Control = %q", rec.Header().Get("Cache-Control"))
	}
	if rec.Header().Get("Last-Modified") != "" {
		t.Errorf("html must not send Last-Modified (causes stale 304): %q", rec.Header().Get("Last-Modified"))
	}
	// A conditional request must still get the full body (no 304).
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("If-Modified-Since", time.Now().Format(http.TimeFormat))
	condRec := httptest.NewRecorder()
	s.ServeHTTP(condRec, req)
	if condRec.Code != http.StatusOK {
		t.Errorf("conditional GET / = %d, want 200", condRec.Code)
	}
	if rec := do(t, s, http.MethodGet, "/admin/", ""); rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("admin Cache-Control = %q", rec.Header().Get("Cache-Control"))
	}
}

func TestHealth(t *testing.T) {
	s := newTestServer(t)
	rec := do(t, s, http.MethodGet, "/api/health", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("health = %d", rec.Code)
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out["ok"] != true {
		t.Fatalf("health body = %q", rec.Body.String())
	}
}

func TestAdminLoginFlow(t *testing.T) {
	s := newTestServer(t)

	// Protected endpoint without cookie.
	if rec := do(t, s, http.MethodGet, "/api/admin/session", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("session without cookie = %d, want 401", rec.Code)
	}

	// Wrong password.
	rec := do(t, s, http.MethodPost, "/api/admin/login", `{"password":"nope"}`)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong login = %d, want 401", rec.Code)
	}

	// Right password.
	rec = do(t, s, http.MethodPost, "/api/admin/login", `{"password":"s3cret-pw"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("login = %d %s", rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != cookieName || !cookies[0].HttpOnly {
		t.Fatalf("unexpected cookies: %+v", cookies)
	}

	// Authenticated session works.
	rec = do(t, s, http.MethodGet, "/api/admin/session", "", cookies[0])
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"authenticated":true`) {
		t.Fatalf("session with cookie = %d %s", rec.Code, rec.Body.String())
	}

	// Logout clears the cookie; old cookie is still valid until expiry (stateless
	// tokens), which is expected — we just check the clear-cookie response.
	rec = do(t, s, http.MethodPost, "/api/admin/logout", "", cookies[0])
	if rec.Code != http.StatusOK {
		t.Fatalf("logout = %d", rec.Code)
	}
	cleared := rec.Result().Cookies()
	if len(cleared) != 1 || cleared[0].MaxAge >= 0 {
		t.Fatalf("logout did not clear cookie: %+v", cleared)
	}
}

func TestSiteConfigEndpoint(t *testing.T) {
	s := newTestServer(t)
	rec := do(t, s, http.MethodGet, "/api/site", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("site config = %d", rec.Code)
	}
	var out SiteConfig
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Owner != "站点主人" || out.Title != "测试主页" {
		t.Fatalf("unexpected site config: %+v", out)
	}
}

func TestContentOverlay(t *testing.T) {
	hash, _ := auth.HashPassword("pw")
	web := fstest.MapFS{
		"index.html":       &fstest.MapFile{Data: []byte("template home")},
		"home.html":        &fstest.MapFile{Data: []byte("template home")},
		"certs.html":       &fstest.MapFile{Data: []byte("template certs")},
		"admin/index.html": &fstest.MapFile{Data: []byte("template admin")},
	}
	content := fstest.MapFS{
		"index.html":       &fstest.MapFile{Data: []byte("custom home")},
		"home.html":        &fstest.MapFile{Data: []byte("custom home")},
		"admin/index.html": &fstest.MapFile{Data: []byte("evil admin")},
	}
	s, err := New(Config{
		WebFS: web, ContentFS: content, AdminHash: hash,
		SessionSecret: []byte("0123456789abcdef0123456789abcdef"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if rec := do(t, s, http.MethodGet, "/", ""); !strings.Contains(rec.Body.String(), "custom home") {
		t.Errorf("content did not override index: %q", rec.Body.String())
	}
	if rec := do(t, s, http.MethodGet, "/certs.html", ""); !strings.Contains(rec.Body.String(), "template certs") {
		t.Errorf("template fallback broken: %q", rec.Body.String())
	}
	login := do(t, s, http.MethodPost, "/api/admin/login", `{"password":"pw"}`)
	if login.Code != http.StatusOK || len(login.Result().Cookies()) == 0 {
		t.Fatalf("login = %d", login.Code)
	}
	if rec := do(t, s, http.MethodGet, "/admin/", "", login.Result().Cookies()[0]); !strings.Contains(rec.Body.String(), "template admin") {
		t.Errorf("content must not override admin UI: %q", rec.Body.String())
	}
}

func TestUnifiedNavRewrite(t *testing.T) {
	hash, _ := auth.HashPassword("pw")
	web := fstest.MapFS{
		"index.html":       &fstest.MapFile{Data: []byte(`<!DOCTYPE html><html><head><title>old home</title></head><body><nav class="side-nav" aria-label="old">LEGACY</nav><main>hi</main></body></html>`)},
		"home.html":        &fstest.MapFile{Data: []byte(`<!DOCTYPE html><html><head><title>old home</title></head><body><nav class="side-nav" aria-label="old">LEGACY</nav><main>hi</main></body></html>`)},
		"portfolio.html":   &fstest.MapFile{Data: []byte(`<html><head><title>old pf</title></head><body><nav class="side-nav">LEGACY</nav></body></html>`)},
		"admin/index.html": &fstest.MapFile{Data: []byte(`<html><body>admin</body></html>`)},
	}
	s, err := New(Config{
		WebFS: web, AdminHash: hash,
		SessionSecret: []byte("0123456789abcdef0123456789abcdef"),
		SiteCfg: SiteConfig{
			Owner: "张三", Badge: "张", Title: "张三 · 个人主页", Tagline: "主页", PrintTitle: "张三-简历",
			Modules: []Module{
				{Key: "resume", Label: "简历", Href: "index.html", Enabled: true},
				{Key: "portfolio", Label: "案例", Href: "portfolio.html", Enabled: true},
				{Key: "certs", Label: "证书", Href: "certs.html", Enabled: true},
				{Key: "kb", Label: "知识库", Href: "kb.html", Enabled: false},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := do(t, s, http.MethodGet, "/", "")
	body := rec.Body.String()
	for _, want := range []string{
		"<title>张三 · 个人主页</title>",
		`class="nav-item active" href="index.html"`, // active resume
		">简历<", ">案例<",
		`href="/admin/"`,
		`/assets/nav.css`,
		`window.SITE_CONFIG=`,
		`"printTitle":"张三-简历"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("index transform missing %q\nbody: %s", want, body)
		}
	}
	if strings.Contains(body, "LEGACY") || strings.Contains(body, ">知识库<") {
		t.Errorf("old nav or disabled module leaked into output: %s", body)
	}
	rec = do(t, s, http.MethodGet, "/portfolio.html", "")
	body = rec.Body.String()
	if !strings.Contains(body, "<title>案例 · 张三</title>") {
		t.Errorf("subpage title not rewritten: %s", body)
	}
	if !strings.Contains(body, `class="nav-item active" href="portfolio.html"`) {
		t.Errorf("portfolio module not active: %s", body)
	}
}

func loginCookie(t *testing.T, s *Server, password string) *http.Cookie {
	t.Helper()
	rec := do(t, s, http.MethodPost, "/api/admin/login", `{"password":"`+password+`"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("login = %d %s", rec.Code, rec.Body.String())
	}
	return rec.Result().Cookies()[0]
}

func TestAdminSettingsUpdate(t *testing.T) {
	hash, _ := auth.HashPassword("pw123456")
	web := fstest.MapFS{
		"index.html":       &fstest.MapFile{Data: []byte(`<html><head><title>t</title></head><body><nav class="side-nav"></nav></body></html>`)},
		"home.html":        &fstest.MapFile{Data: []byte(`<html><head><title>t</title></head><body><nav class="side-nav"></nav></body></html>`)},
		"admin/index.html": &fstest.MapFile{Data: []byte(`<html><body>admin</body></html>`)},
	}
	dir := t.TempDir()
	cfgPath := dir + "/site.config.json"
	s, err := New(Config{
		WebFS: web, AdminHash: hash, ConfigPath: cfgPath,
		SessionSecret: []byte("0123456789abcdef0123456789abcdef"),
	})
	if err != nil {
		t.Fatal(err)
	}
	ck := loginCookie(t, s, "pw123456")

	// Invalid: empty title rejected.
	rec := do(t, s, http.MethodPut, "/api/admin/settings/general", `{"title":""}`, ck)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty title = %d, want 400", rec.Code)
	}
	// Valid general update.
	rec = do(t, s, http.MethodPut, "/api/admin/settings/general",
		`{"title":"新标题","owner":"李四","badge":"李","tagline":"主页","description":"描述","printTitle":"李四-简历"}`, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("general update = %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"owner":"李四"`) {
		t.Fatalf("response missing new owner: %s", rec.Body.String())
	}
	// Persisted to disk.
	disk, err := os.ReadFile(cfgPath)
	if err != nil || !strings.Contains(string(disk), `"title": "新标题"`) {
		t.Fatalf("config not persisted: %v %s", err, disk)
	}
	// Public HTML reflects new title/owner without restart.
	body := do(t, s, http.MethodGet, "/", "").Body.String()
	if !strings.Contains(body, "<title>新标题</title>") || !strings.Contains(body, ">李四<") {
		t.Errorf("public page not updated: %s", body)
	}

	// Modules: invalid length rejected.
	rec = do(t, s, http.MethodPut, "/api/admin/settings/modules", `{"modules":[]}`, ck)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty modules = %d, want 400", rec.Code)
	}
	// Valid: hide kb, put portfolio first; built-in labels stay fixed.
	mods := `{"modules":[
		{"key":"home","label":"首页","href":"index.html","enabled":true},
		{"key":"portfolio","label":"改名无效","href":"hack.html","enabled":true},
		{"key":"resume","label":"简历","href":"index.html","enabled":true},
		{"key":"certs","label":"证书","href":"certs.html","enabled":true},
		{"key":"kb","label":"知识库","href":"kb.html","enabled":false},
		{"key":"guestbook","label":"留言板","href":"guestbook.html","enabled":true}]}`
	rec = do(t, s, http.MethodPut, "/api/admin/settings/modules", mods, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("modules update = %d %s", rec.Code, rec.Body.String())
	}
	body = do(t, s, http.MethodGet, "/", "").Body.String()
	if !strings.Contains(body, ">作品集<") || strings.Contains(body, ">知识库<") {
		t.Errorf("nav not updated from module settings: %s", body)
	}
	if idx := strings.Index(body, ">作品集<"); idx < 0 || idx > strings.Index(body, ">简历<") {
		t.Errorf("module order not applied: %s", body)
	}
}

func TestChangePassword(t *testing.T) {
	hash, _ := auth.HashPassword("oldpass123")
	web := fstest.MapFS{
		"admin/index.html": &fstest.MapFile{Data: []byte(`<html><body>admin</body></html>`)},
		"index.html":       &fstest.MapFile{Data: []byte(`<html><body>home</body></html>`)},
		"home.html":        &fstest.MapFile{Data: []byte(`<html><body>home</body></html>`)},
	}
	dir := t.TempDir()
	adminPath := dir + "/admin.json"
	s, err := New(Config{
		WebFS: web, AdminHash: hash, AdminHashPath: adminPath,
		SessionSecret: []byte("0123456789abcdef0123456789abcdef"),
	})
	if err != nil {
		t.Fatal(err)
	}
	ck := loginCookie(t, s, "oldpass123")

	// Wrong current password → 403.
	rec := do(t, s, http.MethodPost, "/api/admin/password", `{"current":"wrong","new":"newpass123"}`, ck)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("wrong current = %d, want 403", rec.Code)
	}
	// Too short new password → 400.
	rec = do(t, s, http.MethodPost, "/api/admin/password", `{"current":"oldpass123","new":"short"}`, ck)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("short new = %d, want 400", rec.Code)
	}
	// Success.
	rec = do(t, s, http.MethodPost, "/api/admin/password", `{"current":"oldpass123","new":"newpass123"}`, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("change password = %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(adminPath); err != nil {
		t.Fatalf("admin.json not written: %v", err)
	}
	// Old password now fails, new one works.
	if r := do(t, s, http.MethodPost, "/api/admin/login", `{"password":"oldpass123"}`); r.Code != http.StatusUnauthorized {
		t.Fatalf("old password still accepted: %d", r.Code)
	}
	if r := do(t, s, http.MethodPost, "/api/admin/login", `{"password":"newpass123"}`); r.Code != http.StatusOK {
		t.Fatalf("new password rejected: %d %s", r.Code, r.Body.String())
	}
	// Reload from disk picks up the changed hash.
	loaded, ok, err := LoadAdminHash(adminPath)
	if err != nil || !ok || !auth.VerifyPassword(loaded, "newpass123") {
		t.Fatalf("admin.json invalid: %v %v", err, ok)
	}
}

func TestDefaultAvatarAndFirstCharFallback(t *testing.T) {
	hash, _ := auth.HashPassword("pw")
	web := fstest.MapFS{
		"index.html":       &fstest.MapFile{Data: []byte(`<html><head><title>t</title></head><body><nav class="side-nav"></nav></body></html>`)},
		"home.html":        &fstest.MapFile{Data: []byte(`<html><head><title>t</title></head><body><nav class="side-nav"></nav></body></html>`)},
		"admin/index.html": &fstest.MapFile{Data: []byte(`<html><body>admin</body></html>`)},
	}
	s, err := New(Config{
		WebFS: web, AdminHash: hash,
		SessionSecret: []byte("0123456789abcdef0123456789abcdef"),
		SiteCfg:       SiteConfig{Owner: "张三", Title: "主页"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// No badge/avatar -> first rune of owner.
	if body := do(t, s, http.MethodGet, "/", "").Body.String(); !strings.Contains(body, `aria-hidden="true">张</div>`) {
		t.Errorf("first-char fallback missing: %s", body)
	}
	ck := loginCookie(t, s, "pw")
	// Pick a preset avatar.
	rec := do(t, s, http.MethodPut, "/api/admin/settings/general",
		`{"title":"主页","owner":"张三","badge":"","avatar":"preset:03"}`, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("set preset avatar = %d %s", rec.Code, rec.Body.String())
	}
	body := do(t, s, http.MethodGet, "/", "").Body.String()
	if !strings.Contains(body, `class="nav-badge nav-avatar"`) || !strings.Contains(body, `/assets/avatars/avatar03.svg`) {
		t.Errorf("preset avatar not rendered: %s", body)
	}
	// Bad avatar value rejected.
	if rec := do(t, s, http.MethodPut, "/api/admin/settings/general",
		`{"title":"主页","avatar":"preset:99"}`, ck); rec.Code != http.StatusBadRequest {
		t.Errorf("bad preset = %d, want 400", rec.Code)
	}
}

func TestLoadSiteConfigDemoDefault(t *testing.T) {
	cfg, err := LoadSiteConfig(filepath.Join(t.TempDir(), "missing.json"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Owner != "张三" || cfg.Title != "张三 · 个人主页" || cfg.PrintTitle != "张三-简历" {
		t.Fatalf("unexpected demo defaults: %+v", cfg)
	}
	if len(cfg.Dock) != 1 || cfg.Dock[0].Href != "https://github.com/Lether1994" || cfg.Dock[0].Label != "GitHub" {
		t.Fatalf("unexpected demo dock: %+v", cfg.Dock)
	}
}

func TestGeneralClearAndReEdit(t *testing.T) {
	hash, _ := auth.HashPassword("pw")
	web := fstest.MapFS{
		"index.html":       &fstest.MapFile{Data: []byte(`<html><head><title>t</title></head><body><nav class="side-nav"></nav></body></html>`)},
		"home.html":        &fstest.MapFile{Data: []byte(`<html><head><title>t</title></head><body><nav class="side-nav"></nav></body></html>`)},
		"admin/index.html": &fstest.MapFile{Data: []byte(`<html><body>admin</body></html>`)},
	}
	dir := t.TempDir()
	s, err := New(Config{
		WebFS: web, AdminHash: hash, ConfigPath: dir + "/site.config.json",
		SessionSecret: []byte("0123456789abcdef0123456789abcdef"),
	})
	if err != nil {
		t.Fatal(err)
	}
	ck := loginCookie(t, s, "pw")

	// Clearing owner + tagline must really clear them (no injected defaults).
	rec := do(t, s, http.MethodPut, "/api/admin/settings/general",
		`{"title":"T","owner":"","badge":"","avatar":"","tagline":"","description":""}`, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("clear = %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Config SiteConfig `json:"config"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Config.Owner != "" || out.Config.Tagline != "" {
		t.Fatalf("clear did not persist: %+v", out.Config)
	}
	body := do(t, s, http.MethodGet, "/", "").Body.String()
	if strings.Contains(body, "PERSONAL SITE") || strings.Contains(body, "站点主人") {
		t.Errorf("defaults leaked into nav after clearing: %s", body)
	}

	// Editing again after the clear must stick.
	rec = do(t, s, http.MethodPut, "/api/admin/settings/general",
		`{"title":"T","owner":"王五","badge":"","avatar":"","tagline":"新副标题","description":""}`, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("re-edit = %d %s", rec.Code, rec.Body.String())
	}
	body = do(t, s, http.MethodGet, "/", "").Body.String()
	if !strings.Contains(body, ">王五<") || !strings.Contains(body, ">新副标题<") {
		t.Errorf("re-edit not reflected: %s", body)
	}
	disk, err := os.ReadFile(dir + "/site.config.json")
	if err != nil || !strings.Contains(string(disk), `"owner": "王五"`) || !strings.Contains(string(disk), `"tagline": "新副标题"`) {
		t.Fatalf("re-edit not persisted: %v %s", err, disk)
	}
}

func TestDockAndResumePrintTitle(t *testing.T) {
	hash, _ := auth.HashPassword("pw")
	web := fstest.MapFS{
		"index.html":       &fstest.MapFile{Data: []byte(`<html><head><title>t</title></head><body><nav class="side-nav"></nav></body></html>`)},
		"home.html":        &fstest.MapFile{Data: []byte(`<html><head><title>t</title></head><body><nav class="side-nav"></nav></body></html>`)},
		"admin/index.html": &fstest.MapFile{Data: []byte(`<html><body>admin</body></html>`)},
	}
	dir := t.TempDir()
	s, err := New(Config{
		WebFS: web, AdminHash: hash, ConfigPath: dir + "/site.config.json",
		SessionSecret: []byte("0123456789abcdef0123456789abcdef"),
	})
	if err != nil {
		t.Fatal(err)
	}
	ck := loginCookie(t, s, "pw")
	mods := `{"modules":[
		{"key":"home","label":"首页","href":"index.html","enabled":true},
		{"key":"resume","label":"简历","href":"index.html","enabled":true},
		{"key":"portfolio","label":"作品集","href":"portfolio.html","enabled":true},
		{"key":"certs","label":"证书","href":"certs.html","enabled":true},
		{"key":"kb","label":"知识库","href":"kb.html","enabled":true},
		{"key":"guestbook","label":"留言板","href":"guestbook.html","enabled":true}],
		"dock":[
			{"id":"example","label":"示例站点","href":"https://example.com/","icon":"gamepad","enabled":true},
			{"id":"off","label":"隐藏站","href":"https://example.org/","enabled":false}],
		"printTitle":"张三-简历"}`
	rec := do(t, s, http.MethodPut, "/api/admin/settings/modules", mods, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("modules+dock = %d %s", rec.Code, rec.Body.String())
	}
	body := do(t, s, http.MethodGet, "/", "").Body.String()
	if !strings.Contains(body, `href="https://example.com/" target="_blank" rel="noopener" title="示例站点"`) || !strings.Contains(body, ">示例站点<") {
		t.Errorf("dock link missing: %s", body)
	}
	if strings.Contains(body, ">隐藏站<") {
		t.Errorf("disabled dock rendered: %s", body)
	}
	if !strings.Contains(body, `"printTitle":"张三-简历"`) {
		t.Errorf("printTitle not in injected config: %s", body)
	}
	// Dangerous dock URL rejected.
	bad := `{"modules":[
		{"key":"home","label":"首页","href":"index.html","enabled":true},
		{"key":"resume","label":"简历","href":"index.html","enabled":true},
		{"key":"portfolio","label":"作品集","href":"portfolio.html","enabled":true},
		{"key":"certs","label":"证书","href":"certs.html","enabled":true},
		{"key":"kb","label":"知识库","href":"kb.html","enabled":true}],
		"dock":[{"id":"x","label":"坏链接","href":"javascript:alert(1)","enabled":true}]}`
	if rec := do(t, s, http.MethodPut, "/api/admin/settings/modules", bad, ck); rec.Code != http.StatusBadRequest {
		t.Errorf("javascript dock = %d, want 400", rec.Code)
	}
	// Unknown dock icon rejected.
	badIcon := strings.Replace(mods, `"icon":"gamepad"`, `"icon":"nope"`, 1)
	if rec := do(t, s, http.MethodPut, "/api/admin/settings/modules", badIcon, ck); rec.Code != http.StatusBadRequest {
		t.Errorf("bad dock icon = %d, want 400", rec.Code)
	}
	// More than 5 dock entries rejected.
	six := make([]map[string]any, 0, 6)
	for i := 0; i < 6; i++ {
		six = append(six, map[string]any{"id": "d" + string(rune('a'+i)), "label": "站" + string(rune('a'+i)), "href": "https://example.com/", "enabled": true})
	}
	body6, _ := json.Marshal(map[string]any{"modules": []map[string]any{
		{"key": "home", "label": "首页", "href": "index.html", "enabled": true},
		{"key": "resume", "label": "简历", "href": "index.html", "enabled": true},
		{"key": "portfolio", "label": "作品集", "href": "portfolio.html", "enabled": true},
		{"key": "certs", "label": "证书", "href": "certs.html", "enabled": true},
		{"key": "kb", "label": "知识库", "href": "kb.html", "enabled": true},
		{"key": "guestbook", "label": "留言板", "href": "guestbook.html", "enabled": true},
	}, "dock": six})
	if rec := do(t, s, http.MethodPut, "/api/admin/settings/modules", string(body6), ck); rec.Code != http.StatusBadRequest {
		t.Errorf("6 dock entries = %d, want 400", rec.Code)
	}
	// Built-in module labels/hrefs are fixed: tampering is ignored.
	tamper := `{"modules":[
		{"key":"home","label":"首页","href":"index.html","enabled":true},
		{"key":"resume","label":"改名","href":"/hack.html","enabled":true},
		{"key":"portfolio","label":"作品集","href":"portfolio.html","enabled":true},
		{"key":"certs","label":"证书","href":"certs.html","enabled":true},
		{"key":"kb","label":"知识库","href":"kb.html","enabled":true},
		{"key":"guestbook","label":"留言板","href":"guestbook.html","enabled":true}],"dock":[]}`
	rec = do(t, s, http.MethodPut, "/api/admin/settings/modules", tamper, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("tamper update = %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Config SiteConfig `json:"config"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if m := out.Config.Modules[1]; m.Label != "简历" || m.Href != "resume.html" {
		t.Errorf("built-in module not canonicalized: %+v", m)
	}
}

func TestAvatarUploadAndServe(t *testing.T) {
	hash, _ := auth.HashPassword("pw")
	web := fstest.MapFS{
		"index.html":       &fstest.MapFile{Data: []byte(`<html><body>home</body></html>`)},
		"home.html":        &fstest.MapFile{Data: []byte(`<html><body>home</body></html>`)},
		"admin/index.html": &fstest.MapFile{Data: []byte(`<html><body>admin</body></html>`)},
	}
	dir := t.TempDir()
	s, err := New(Config{
		WebFS: web, AdminHash: hash, DataDir: dir, ConfigPath: dir + "/site.config.json",
		SessionSecret: []byte("0123456789abcdef0123456789abcdef"),
	})
	if err != nil {
		t.Fatal(err)
	}
	ck := loginCookie(t, s, "pw")

	// 1x1 PNG.
	png := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D, 0x49, 0x48, 0x44, 0x52,
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01, 0x08, 0x06, 0x00, 0x00, 0x00, 0x1F, 0x15, 0xC4, 0x89}
	upload := func(name string, data []byte) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		mw := mimeMultipart.NewWriter(&buf)
		fw, _ := mw.CreateFormFile("file", name)
		fw.Write(data)
		mw.Close()
		req := httptest.NewRequest(http.MethodPost, "/api/admin/avatar", &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.AddCookie(ck)
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		return rec
	}
	// Non-image rejected.
	if rec := upload("evil.txt", []byte("hello world")); rec.Code != http.StatusBadRequest {
		t.Fatalf("non-image upload = %d, want 400", rec.Code)
	}
	// PNG accepted.
	rec := upload("me.png", png)
	if rec.Code != http.StatusOK {
		t.Fatalf("avatar upload = %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		OK     bool       `json:"ok"`
		Config SiteConfig `json:"config"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || !out.OK {
		t.Fatalf("bad upload response: %s", rec.Body.String())
	}
	name := strings.TrimPrefix(out.Config.Avatar, "upload:")
	if !uploadNameRe.MatchString(name) || !strings.HasPrefix(out.Config.AvatarURL, "/media/avatars/") {
		t.Fatalf("unexpected avatar config: %+v", out.Config)
	}
	// Served back publicly with image content type.
	rec = do(t, s, http.MethodGet, "/media/avatars/"+name, "")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("serve avatar = %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	// Path traversal attempt rejected.
	if rec := do(t, s, http.MethodGet, "/media/avatars/..%2Fsite.config.json", ""); rec.Code == http.StatusOK {
		t.Fatalf("path traversal served: %d", rec.Code)
	}
}

func TestResumeLifecycle(t *testing.T) {
	hash, _ := auth.HashPassword("pw")
	dir := t.TempDir()
	web := fstest.MapFS{
		"index.html":                    &fstest.MapFile{Data: []byte(`<html><head><title>t</title></head><body>SITE TEMPLATE HOME</body></html>`)},
		"home.html":                     &fstest.MapFile{Data: []byte(`<html><head><title>t</title></head><body>SITE TEMPLATE HOME</body></html>`)},
		"admin/index.html":              &fstest.MapFile{Data: []byte(`<html><body>admin</body></html>`)},
		"resume-templates/classic.html": &fstest.MapFile{Data: []byte(`<html><head><title>tpl</title></head><body>TEMPLATE-CLASSIC-BODY</body></html>`)},
	}
	s, err := New(Config{
		WebFS: web, AdminHash: hash, DataDir: dir, ConfigPath: dir + "/site.config.json",
		SessionSecret: []byte("0123456789abcdef0123456789abcdef"),
		SiteCfg:       SiteConfig{Owner: "张三", Title: "张三 · 个人主页"},
	})
	if err != nil {
		t.Fatal(err)
	}
	ck := loginCookie(t, s, "pw")

	var listOut struct {
		Templates []ResumeTemplate `json:"templates"`
	}
	rec := do(t, s, http.MethodGet, "/api/admin/resume-templates", "", ck)
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &listOut) != nil || len(listOut.Templates) != 1 || listOut.Templates[0].ID != "classic" {
		t.Fatalf("templates list = %d %s", rec.Code, rec.Body.String())
	}

	// Create an editable copy from the read-only template.
	rec = do(t, s, http.MethodPost, "/api/admin/resumes/from-template", `{"template":"classic","name":"我的简历"}`, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("from-template = %d %s", rec.Code, rec.Body.String())
	}
	var fromOut struct {
		Resume Resume `json:"resume"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &fromOut); err != nil {
		t.Fatal(err)
	}
	id := fromOut.Resume.ID
	if id == "" || fromOut.Resume.CurrentVersion != 1 || len(fromOut.Resume.Versions) != 1 {
		t.Fatalf("unexpected resume: %+v", fromOut.Resume)
	}

	// Before activation the public home is still the site template.
	if body := do(t, s, http.MethodGet, "/", "").Body.String(); !strings.Contains(body, "SITE TEMPLATE HOME") {
		t.Fatalf("home before activate: %s", body)
	}

	// Activate -> public home shows the resume, printTitle follows the name.
	rec = do(t, s, http.MethodPost, "/api/admin/resumes/"+id+"/activate", "", ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("activate = %d %s", rec.Code, rec.Body.String())
	}
	var actOut struct {
		Config SiteConfig `json:"config"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &actOut)
	if actOut.Config.PrintTitle != "我的简历" {
		t.Errorf("printTitle after activate = %q", actOut.Config.PrintTitle)
	}
	body := do(t, s, http.MethodGet, "/resume.html", "").Body.String()
	if !strings.Contains(body, "TEMPLATE-CLASSIC-BODY") || !strings.Contains(body, `<nav class="side-nav" aria-label="站点导航">`) || !strings.Contains(body, `class="print-fab"`) {
		t.Errorf("active resume not shown/transformed (nav+print injected): %s", body)
	}

	// Save a new version; public page follows; restore goes back.
	rec = do(t, s, http.MethodPost, "/api/admin/resumes/"+id+"/save", `{"html":"<html><body>TEMPLATE-CLASSIC-V2</body></html>"}`, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("save = %d %s", rec.Code, rec.Body.String())
	}
	var saveOut struct {
		Resume Resume `json:"resume"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &saveOut)
	if saveOut.Resume.CurrentVersion != 2 || len(saveOut.Resume.Versions) != 2 {
		t.Fatalf("versioning wrong: %+v", saveOut.Resume)
	}
	if b := do(t, s, http.MethodGet, "/resume.html", "").Body.String(); !strings.Contains(b, "TEMPLATE-CLASSIC-V2") {
		t.Errorf("home not updated to v2")
	}
	rec = do(t, s, http.MethodPost, "/api/admin/resumes/"+id+"/restore", `{"version":1}`, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("restore = %d %s", rec.Code, rec.Body.String())
	}
	if b := do(t, s, http.MethodGet, "/resume.html", "").Body.String(); !strings.Contains(b, "TEMPLATE-CLASSIC-BODY") || strings.Contains(b, "TEMPLATE-CLASSIC-V2") {
		t.Errorf("restore did not revert public page")
	}
	// The built-in template must never be modified by editing its copy.
	tplBody := do(t, s, http.MethodGet, "/api/admin/resume-templates/classic/preview", "", ck).Body.String()
	if !strings.Contains(tplBody, "TEMPLATE-CLASSIC-BODY") || strings.Contains(tplBody, "V2") {
		t.Errorf("template embed was modified: %s", tplBody)
	}

	// Rename active resume -> printTitle updates.
	rec = do(t, s, http.MethodPost, "/api/admin/resumes/"+id+"/rename", `{"name":"张三-项目经理-简历"}`, ck)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"printTitle":"张三-项目经理-简历"`) {
		t.Errorf("rename = %d %s", rec.Code, rec.Body.String())
	}

	// Upload a PDF resume and activate it -> wrapper viewer page.
	var buf bytes.Buffer
	mw := mimeMultipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "示例简历.pdf")
	fw.Write([]byte("%PDF-1.4 test pdf"))
	mw.Close()
	upReq := httptest.NewRequest(http.MethodPost, "/api/admin/resumes/upload", &buf)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upReq.AddCookie(ck)
	upRec := httptest.NewRecorder()
	s.ServeHTTP(upRec, upReq)
	if upRec.Code != http.StatusOK || !strings.Contains(upRec.Body.String(), `"type":"pdf"`) {
		t.Fatalf("pdf upload = %d %s", upRec.Code, upRec.Body.String())
	}
	var upOut struct {
		Resume Resume `json:"resume"`
	}
	_ = json.Unmarshal(upRec.Body.Bytes(), &upOut)
	rec = do(t, s, http.MethodPost, "/api/admin/resumes/"+upOut.Resume.ID+"/activate", "", ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("activate pdf = %d", rec.Code)
	}
	body = do(t, s, http.MethodGet, "/resume.html", "").Body.String()
	if !strings.Contains(body, `id="pdfView"`) || !strings.Contains(body, `pdf.min.js`) || !strings.Contains(body, `url: '/resume-file'`) {
		t.Errorf("pdf wrapper missing: %s", body)
	}
	frec := do(t, s, http.MethodGet, "/resume-file", "")
	if frec.Code != http.StatusOK || frec.Header().Get("Content-Type") != "application/pdf" {
		t.Errorf("/resume-file = %d %q", frec.Code, frec.Header().Get("Content-Type"))
	}

	// Delete the active pdf resume -> printTitle cleared, home back to template.
	rec = do(t, s, http.MethodDelete, "/api/admin/resumes/"+upOut.Resume.ID, "", ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete = %d %s", rec.Code, rec.Body.String())
	}
	if b := do(t, s, http.MethodGet, "/resume.html", "").Body.String(); !strings.Contains(b, "SITE TEMPLATE HOME") {
		t.Errorf("resume page not back to template after delete")
	}
}

func TestAIConfigAndChat(t *testing.T) {
	hash, _ := auth.HashPassword("pw")
	dir := t.TempDir()
	web := fstest.MapFS{
		"index.html":       &fstest.MapFile{Data: []byte(`<html><body>home</body></html>`)},
		"home.html":        &fstest.MapFile{Data: []byte(`<html><body>home</body></html>`)},
		"admin/index.html": &fstest.MapFile{Data: []byte(`<html><body>admin</body></html>`)},
	}
	s, err := New(Config{
		WebFS: web, AdminHash: hash, DataDir: dir, ConfigPath: dir + "/site.config.json",
		SessionSecret: []byte("0123456789abcdef0123456789abcdef"),
	})
	if err != nil {
		t.Fatal(err)
	}
	ck := loginCookie(t, s, "pw")

	// Mock OpenAI-compatible upstream.
	var lastAuth, lastPath, lastModel string
	var lastMessages []map[string]any
	var lastMaxTokens int
	mode := "ok"
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastAuth = r.Header.Get("Authorization")
		lastPath = r.URL.Path
		var req struct {
			Model     string           `json:"model"`
			Messages  []map[string]any `json:"messages"`
			MaxTokens int              `json:"max_tokens"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		lastModel, lastMessages, lastMaxTokens = req.Model, req.Messages, req.MaxTokens
		if mode == "fail" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"invalid api key","type":"authentication_error"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"OK-来自模拟接口"},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":5,"total_tokens":17}}`))
	}))
	defer mock.Close()

	// Defaults.
	rec := do(t, s, http.MethodGet, "/api/admin/ai-config", "", ck)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"enabled":false`) || !strings.Contains(rec.Body.String(), `"hasKey":false`) {
		t.Fatalf("default ai-config = %d %s", rec.Code, rec.Body.String())
	}
	// Enable without fields -> 400.
	rec = do(t, s, http.MethodPut, "/api/admin/ai-config", `{"enabled":true}`, ck)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("enable incomplete = %d %s", rec.Code, rec.Body.String())
	}
	// Saving the default prompt text keeps default semantics; response exposes it.
	bodyDef := `{"enabled":false,"baseUrl":"` + mock.URL + `","apiKey":"k12345678","model":"mock-model","systemPrompt":"你是求职简历编辑助手。请遵守：\n1. 只基于用户提供的简历内容和事实提出修改建议，绝不编造工作经历、公司、项目、数字或证书。\n2. 优先给出可执行、简洁的建议（例如具体替换成哪句话、删哪些冗余、如何量化成果）。\n3. 修改建议尽量保持一页 A4 的篇幅；如果内容超页，指出精简优先顺序。\n4. 回答使用中文（除非用户要求其他语言），不要输出与任务无关的内容。"}`
	recDef := do(t, s, http.MethodPut, "/api/admin/ai-config", bodyDef, ck)
	if recDef.Code != http.StatusOK || !strings.Contains(recDef.Body.String(), `"systemPrompt":""`) || !strings.Contains(recDef.Body.String(), `"defaultPrompt":"你是求职简历编辑助手`) {
		t.Fatalf("default prompt normalization = %d %s", recDef.Code, recDef.Body.String())
	}
	// Custom prompt persists and defaultPrompt is always returned.
	recCustom := do(t, s, http.MethodPut, "/api/admin/ai-config", `{"enabled":false,"baseUrl":"`+mock.URL+`","model":"mock-model","systemPrompt":"自定义提示词"}`, ck)
	if recCustom.Code != http.StatusOK || !strings.Contains(recCustom.Body.String(), `"systemPrompt":"自定义提示词"`) || !strings.Contains(recCustom.Body.String(), `"defaultPrompt":"`) {
		t.Fatalf("custom prompt = %d %s", recCustom.Code, recCustom.Body.String())
	}
	// Save full config; key never echoed back.
	body := `{"enabled":true,"baseUrl":"` + mock.URL + `","apiKey":"secret-key-1234","model":"mock-model","maxTokens":500}`
	rec = do(t, s, http.MethodPut, "/api/admin/ai-config", body, ck)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "secret-key-1234") || !strings.Contains(rec.Body.String(), `"hasKey":true`) || !strings.Contains(rec.Body.String(), "••••1234") {
		t.Fatalf("save ai-config = %d %s", rec.Code, rec.Body.String())
	}
	// Empty apiKey keeps the stored key; clearKey removes it (and rejects enabling).
	rec = do(t, s, http.MethodPut, "/api/admin/ai-config", `{"enabled":false,"baseUrl":"`+mock.URL+`","apiKey":"","model":"mock-model","maxTokens":500}`, ck)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"hasKey":true`) {
		t.Fatalf("keep key = %d %s", rec.Code, rec.Body.String())
	}
	rec = do(t, s, http.MethodPut, "/api/admin/ai-config", `{"enabled":true,"baseUrl":"`+mock.URL+`","model":"mock-model","maxTokens":500}`, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("re-enable = %d %s", rec.Code, rec.Body.String())
	}

	// Test connection.
	rec = do(t, s, http.MethodPost, "/api/admin/ai-test", "", ck)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "OK-来自模拟接口") || !strings.Contains(rec.Body.String(), `"totalTokens":17`) {
		t.Fatalf("ai-test = %d %s", rec.Code, rec.Body.String())
	}
	if lastAuth != "Bearer secret-key-1234" || lastPath != "/v1/chat/completions" || lastModel != "mock-model" || lastMaxTokens != 500 {
		t.Fatalf("upstream request mismatch: auth=%q path=%q model=%q max=%d", lastAuth, lastPath, lastModel, lastMaxTokens)
	}

	// Upload an HTML resume and chat with context + selection.
	var buf bytes.Buffer
	mw := mimeMultipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "张三.html")
	_, _ = fw.Write([]byte(`<html><body><h1>张三</h1><p>负责示例项目交付</p><script>alert(1)</script></body></html>`))
	_ = mw.Close()
	upReq := httptest.NewRequest(http.MethodPost, "/api/admin/resumes/upload", &buf)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upReq.AddCookie(ck)
	upRec := httptest.NewRecorder()
	s.ServeHTTP(upRec, upReq)
	var up struct {
		Resume Resume `json:"resume"`
	}
	_ = json.Unmarshal(upRec.Body.Bytes(), &up)
	if up.Resume.ID == "" {
		t.Fatalf("upload resume for ai chat failed: %s", upRec.Body.String())
	}
	rec = do(t, s, http.MethodPost, "/api/admin/ai-chat", `{"message":"帮我诊断","resumeId":"`+up.Resume.ID+`","selection":"负责示例项目交付"}`, ck)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "OK-来自模拟接口") {
		t.Fatalf("ai-chat = %d %s", rec.Code, rec.Body.String())
	}
	if len(lastMessages) != 2 {
		t.Fatalf("expected system+user messages, got %d", len(lastMessages))
	}
	sys, _ := lastMessages[0]["content"].(string)
	if !strings.Contains(sys, "张三") || !strings.Contains(sys, "负责示例项目交付") {
		t.Fatalf("system context missing resume/selection: %q", sys)
	}
	if strings.Contains(sys, "alert(1)") || strings.Contains(sys, "<h1>") {
		t.Fatalf("system context leaked raw html/script: %q", sys)
	}
	if lastMessages[1]["role"] != "user" || lastMessages[1]["content"] != "帮我诊断" {
		t.Fatalf("user message mismatch: %v", lastMessages[1])
	}
	// Upstream error surfaces as 502 with its message.
	mode = "fail"
	rec = do(t, s, http.MethodPost, "/api/admin/ai-test", "", ck)
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "invalid api key") {
		t.Fatalf("ai-test upstream failure = %d %s", rec.Code, rec.Body.String())
	}
	// Disabled -> chat rejected.
	mode = "ok"
	do(t, s, http.MethodPut, "/api/admin/ai-config", `{"enabled":false,"baseUrl":"`+mock.URL+`","model":"mock-model"}`, ck)
	rec = do(t, s, http.MethodPost, "/api/admin/ai-chat", `{"message":"在吗"}`, ck)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "未启用") {
		t.Fatalf("chat while disabled = %d %s", rec.Code, rec.Body.String())
	}
	// Persistence across restart.
	st := newAIStore(dir)
	cfg := st.status()
	if cfg.BaseURL != mock.URL || cfg.Model != "mock-model" || !cfg.HasKey {
		t.Fatalf("ai config not persisted: %+v", cfg)
	}
}

func TestCertAccessAndNamedDownloadKeys(t *testing.T) {
	hash, _ := auth.HashPassword("pw")
	dir := t.TempDir()
	web := fstest.MapFS{
		"index.html":       &fstest.MapFile{Data: []byte(`<html><body>home</body></html>`)},
		"home.html":        &fstest.MapFile{Data: []byte(`<html><body>home</body></html>`)},
		"admin/index.html": &fstest.MapFile{Data: []byte(`<html><body>admin</body></html>`)},
	}
	s, err := New(Config{
		WebFS: web, AdminHash: hash, DataDir: dir, ConfigPath: dir + "/site.config.json",
		SessionSecret: []byte("0123456789abcdef0123456789abcdef"),
	})
	if err != nil {
		t.Fatal(err)
	}
	ck := loginCookie(t, s, "pw")

	// Defaults: downloads closed (opt-in), no keys, no contact info.
	rec := do(t, s, http.MethodGet, "/api/admin/cert-access", "", ck)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"downloadEnabled":false`) || !strings.Contains(rec.Body.String(), `"keyCount":0`) {
		t.Fatalf("default cert-access = %d %s", rec.Code, rec.Body.String())
	}
	// Close downloads + set manager contact + enable stats.
	rec = do(t, s, http.MethodPut, "/api/admin/cert-access", `{"downloadEnabled":false,"contactEmail":"boss@example.com","contactPhone":"138-0000-0000","statsEnabled":true}`, ck)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"downloadEnabled":false`) || !strings.Contains(rec.Body.String(), `"contactEmail":"boss@example.com"`) {
		t.Fatalf("update cert-access = %d %s", rec.Code, rec.Body.String())
	}
	// Public status exposes contact info, verify is refused with contact fields.
	rec = do(t, s, http.MethodGet, "/api/cert/access", "")
	if !strings.Contains(rec.Body.String(), `"downloadEnabled":false`) || !strings.Contains(rec.Body.String(), `138-0000-0000`) {
		t.Fatalf("public cert access = %s", rec.Body.String())
	}
	rec = do(t, s, http.MethodPost, "/api/download/verify", `{"password":"alpha-111"}`)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `boss@example.com`) {
		t.Fatalf("verify while closed = %d %s", rec.Code, rec.Body.String())
	}
	// Re-open downloads, create two named keys (one with 1h TTL, one forever).
	do(t, s, http.MethodPut, "/api/admin/cert-access", `{"downloadEnabled":true}`, ck)
	rec = do(t, s, http.MethodPost, "/api/admin/cert-access/keys", `{"name":"甲公司","password":"alpha-111","ttlHours":1}`, ck)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"name":"甲公司"`) || !strings.Contains(rec.Body.String(), `"expiresAt":"`) {
		t.Fatalf("create key A = %d %s", rec.Code, rec.Body.String())
	}
	var created struct {
		CreatedID string `json:"createdId"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	keyA := created.CreatedID
	rec = do(t, s, http.MethodPost, "/api/admin/cert-access/keys", `{"name":"乙公司","password":"beta-2222","ttlHours":0}`, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("create key B = %d %s", rec.Code, rec.Body.String())
	}
	var createdB struct {
		CreatedID string `json:"createdId"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &createdB)
	keyB := createdB.CreatedID
	if rec := do(t, s, http.MethodPost, "/api/admin/cert-access/keys", `{"name":"","password":"x1234"}`, ck); rec.Code != http.StatusBadRequest {
		t.Errorf("empty name = %d, want 400", rec.Code)
	}
	// Verify wrong -> 401; alpha -> 200 (甲), beta -> 200 (乙).
	if rec := do(t, s, http.MethodPost, "/api/download/verify", `{"password":"nope"}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong verify = %d", rec.Code)
	}
	rec = do(t, s, http.MethodPost, "/api/download/verify", `{"password":"alpha-111"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"keyName":"甲公司"`) {
		t.Fatalf("verify alpha = %d %s", rec.Code, rec.Body.String())
	}
	var grant *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == "dl_auth" {
			grant = c
		}
	}
	if grant == nil || grant.Value == "" {
		t.Fatalf("missing dl_auth cookie")
	}
	rec = do(t, s, http.MethodPost, "/api/download/verify", `{"password":"beta-2222"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"keyName":"乙公司"`) {
		t.Fatalf("verify beta = %d %s", rec.Code, rec.Body.String())
	}
	rec = do(t, s, http.MethodGet, "/api/download/status", "", grant)
	if !strings.Contains(rec.Body.String(), `"authorized":true`) || !strings.Contains(rec.Body.String(), `"keyName":"甲公司"`) {
		t.Fatalf("status with grant = %s", rec.Body.String())
	}
	// Rename does not invalidate existing grant.
	rec = do(t, s, http.MethodPut, "/api/admin/cert-access/keys/"+keyA, `{"name":"丙公司"}`, ck)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"name":"丙公司"`) {
		t.Fatalf("rename key = %d %s", rec.Code, rec.Body.String())
	}
	rec = do(t, s, http.MethodGet, "/api/download/status", "", grant)
	if !strings.Contains(rec.Body.String(), `"authorized":true`) {
		t.Fatalf("grant invalid after rename: %s", rec.Body.String())
	}
	// Stats track verify events + key names.
	s.dlGate.recordKey("cert-1.pdf", "download", "丙公司", "")
	rec = do(t, s, http.MethodGet, "/api/admin/download-stats?limit=10", "", ck)
	body := rec.Body.String()
	if !strings.Contains(body, `"verify_ok":2`) || !strings.Contains(body, `"verify_fail":1`) || !strings.Contains(body, `"download":1`) || !strings.Contains(body, `"甲公司"`) {
		t.Fatalf("stats = %s", body)
	}
	// Changing key password invalidates grant; old password no longer verifies.
	rec = do(t, s, http.MethodPut, "/api/admin/cert-access/keys/"+keyA, `{"password":"gamma-333","ttlHours":0}`, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("change key password = %d %s", rec.Code, rec.Body.String())
	}
	rec = do(t, s, http.MethodGet, "/api/download/status", "", grant)
	if !strings.Contains(rec.Body.String(), `"authorized":false`) {
		t.Fatalf("old grant still valid after password change: %s", rec.Body.String())
	}
	if rec := do(t, s, http.MethodPost, "/api/download/verify", `{"password":"alpha-111"}`); rec.Code != http.StatusUnauthorized {
		t.Errorf("old key password should fail, got %d", rec.Code)
	}
	if rec := do(t, s, http.MethodPost, "/api/download/verify", `{"password":"gamma-333"}`); rec.Code != http.StatusOK {
		t.Errorf("new key password should work, got %d", rec.Code)
	}
	// Delete key A; key B still works.
	if rec := do(t, s, http.MethodDelete, "/api/admin/cert-access/keys/"+keyA, "", ck); rec.Code != http.StatusOK {
		t.Fatalf("delete key = %d", rec.Code)
	}
	if rec := do(t, s, http.MethodPost, "/api/download/verify", `{"password":"beta-2222"}`); rec.Code != http.StatusOK {
		t.Fatalf("key B after delete A = %d", rec.Code)
	}
	if rec := do(t, s, http.MethodDelete, "/api/admin/cert-access/keys/"+keyB, "", ck); rec.Code != http.StatusOK {
		t.Fatalf("delete key B = %d", rec.Code)
	}
	// Expiry via direct gate with tiny TTL.
	if _, err := s.dlGate.createKey("临时公司", "temp-key-123", 30*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	time.Sleep(60 * time.Millisecond)
	if _, msg := s.dlGate.matchKey("temp-key-123"); msg == "" || !strings.Contains(msg, "过期") {
		// It could still match another key only if password collided (it doesn't).
		t.Fatalf("expired key match msg = %q", msg)
	}
	// Clear stats.
	if rec := do(t, s, http.MethodDelete, "/api/admin/download-stats", "", ck); rec.Code != http.StatusOK {
		t.Fatalf("clear stats = %d", rec.Code)
	}
	// Persistence: fresh gate reads keys + settings.
	g2 := newDownloadGate(dir)
	st := g2.status()
	if !st.DownloadEnabled || !st.StatsEnabled || st.ContactEmail != "boss@example.com" || st.KeyCount != 1 {
		t.Fatalf("gate state not persisted: %+v", st)
	}
}

func TestResumeAndTemplatePersistAcrossRestart(t *testing.T) {
	hash, _ := auth.HashPassword("pw")
	dir := t.TempDir()
	web := fstest.MapFS{
		"index.html":                    &fstest.MapFile{Data: []byte(`<html><body>home</body></html>`)},
		"home.html":                     &fstest.MapFile{Data: []byte(`<html><body>home</body></html>`)},
		"admin/index.html":              &fstest.MapFile{Data: []byte(`<html><body>admin</body></html>`)},
		"resume-templates/classic.html": &fstest.MapFile{Data: []byte(`<html><body>TPL</body></html>`)},
	}
	cfg := Config{
		WebFS: web, AdminHash: hash, DataDir: dir, ConfigPath: dir + "/site.config.json",
		SessionSecret: []byte("0123456789abcdef0123456789abcdef"),
	}
	s1, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ck := loginCookie(t, s1, "pw")
	// upload a resume + a custom template with server 1
	upMultipart := func(srv *Server, c *http.Cookie, target, filename string, data []byte, name string) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		mw := mimeMultipart.NewWriter(&buf)
		fw, _ := mw.CreateFormFile("file", filename)
		fw.Write(data)
		if name != "" {
			mw.WriteField("name", name)
		}
		mw.Close()
		req := httptest.NewRequest(http.MethodPost, target, &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.AddCookie(c)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}
	if rec := upMultipart(s1, ck, "/api/admin/resumes/upload", "a.pdf", []byte("%PDF-1.4 test"), ""); rec.Code != http.StatusOK {
		t.Fatalf("upload resume = %d %s", rec.Code, rec.Body.String())
	}
	if rec := upMultipart(s1, ck, "/api/admin/resume-templates/upload", "t.html", []byte(`<html><body>CUSTOM</body></html>`), "自定义"); rec.Code != http.StatusOK {
		t.Fatalf("upload template = %d %s", rec.Code, rec.Body.String())
	}

	// New server over the same data dir must reload both from disk.
	s2, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ck2 := loginCookie(t, s2, "pw")
	rec := do(t, s2, http.MethodGet, "/api/admin/resumes", "", ck2)
	var listOut struct {
		Resumes []Resume `json:"resumes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listOut); err != nil || len(listOut.Resumes) != 1 || listOut.Resumes[0].Name != "a" {
		t.Fatalf("resumes not reloaded after restart: %s", rec.Body.String())
	}
	rec = do(t, s2, http.MethodGet, "/api/admin/resume-templates", "", ck2)
	if !strings.Contains(rec.Body.String(), "自定义") {
		t.Fatalf("custom template not reloaded after restart: %s", rec.Body.String())
	}
}

func TestBinaryResumeReplaceAndPreview(t *testing.T) {
	hash, _ := auth.HashPassword("pw")
	dir := t.TempDir()
	web := fstest.MapFS{
		"index.html":                    &fstest.MapFile{Data: []byte(`<html><body>home</body></html>`)},
		"home.html":                     &fstest.MapFile{Data: []byte(`<html><body>home</body></html>`)},
		"admin/index.html":              &fstest.MapFile{Data: []byte(`<html><body>admin</body></html>`)},
		"resume-templates/classic.html": &fstest.MapFile{Data: []byte(`<html><body>TPL</body></html>`)},
	}
	s, err := New(Config{
		WebFS: web, AdminHash: hash, DataDir: dir, ConfigPath: dir + "/site.config.json",
		SessionSecret: []byte("0123456789abcdef0123456789abcdef"),
	})
	if err != nil {
		t.Fatal(err)
	}
	ck := loginCookie(t, s, "pw")

	upload := func(target, filename string, data []byte) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		mw := mimeMultipart.NewWriter(&buf)
		fw, _ := mw.CreateFormFile("file", filename)
		fw.Write(data)
		mw.Close()
		req := httptest.NewRequest(http.MethodPost, target, &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.AddCookie(ck)
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		return rec
	}

	// Upload a DOCX (v1).
	rec := upload("/api/admin/resumes/upload", "resume.docx", []byte("DOCX-V1"))
	if rec.Code != http.StatusOK {
		t.Fatalf("upload docx = %d %s", rec.Code, rec.Body.String())
	}
	var up struct {
		Resume Resume `json:"resume"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &up)
	id := up.Resume.ID
	if up.Resume.Type != "docx" || up.Resume.CurrentVersion != 1 || len(up.Resume.Versions) != 1 {
		t.Fatalf("unexpected uploaded docx: %+v", up.Resume)
	}
	rec = do(t, s, http.MethodGet, "/api/admin/resumes/"+id+"/preview", "", ck)
	if rec.Body.String() != "DOCX-V1" {
		t.Fatalf("preview v1 = %q", rec.Body.String())
	}

	// Replace with a new DOCX -> v2; content switches; old version kept.
	rec = upload("/api/admin/resumes/"+id+"/replace", "resume2.docx", []byte("DOCX-V2"))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"currentVersion":2`) {
		t.Fatalf("replace docx = %d %s", rec.Code, rec.Body.String())
	}
	rec = do(t, s, http.MethodGet, "/api/admin/resumes/"+id+"/preview", "", ck)
	if rec.Body.String() != "DOCX-V2" {
		t.Fatalf("preview v2 = %q", rec.Body.String())
	}
	// Wrong-format replacement is rejected.
	rec = upload("/api/admin/resumes/"+id+"/replace", "x.pdf", []byte("%PDF-1.4"))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("replace docx with pdf = %d, want 400", rec.Code)
	}
	// Restore v1 brings the original bytes back.
	rec = do(t, s, http.MethodPost, "/api/admin/resumes/"+id+"/restore", `{"version":1}`, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("restore v1 = %d %s", rec.Code, rec.Body.String())
	}
	rec = do(t, s, http.MethodGet, "/api/admin/resumes/"+id+"/preview", "", ck)
	if rec.Body.String() != "DOCX-V1" {
		t.Fatalf("preview after restore = %q", rec.Body.String())
	}

	// Active DOCX renders a browser viewer page (@silurus/ooxml canvas) with nav+print injected.
	do(t, s, http.MethodPost, "/api/admin/resumes/"+id+"/activate", ``, ck)
	rec = do(t, s, http.MethodGet, "/resume.html", "", ck)
	body := rec.Body.String()
	if !strings.Contains(body, "DOCX-V1") && !strings.Contains(body, "ooxml/dist/docx.mjs") {
		t.Errorf("active docx page missing viewer: %s", body)
	}
	if !strings.Contains(body, `<nav class="side-nav" aria-label="站点导航">`) || !strings.Contains(body, `rv-btn primary`) || strings.Contains(body, `class="print-fab"`) {
		t.Errorf("active docx page should use its own toolbar print button (no floating fab): %s", body)
	}

	// Deleting removes all version files.
	rec = do(t, s, http.MethodDelete, "/api/admin/resumes/"+id, "", ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete = %d", rec.Code)
	}
	if out, err := os.ReadDir(dir + "/resumes/versions"); err == nil && len(out) != 0 {
		t.Errorf("version files left behind: %v", out)
	}
}

func TestCustomResumeTemplate(t *testing.T) {
	hash, _ := auth.HashPassword("pw")
	dir := t.TempDir()
	web := fstest.MapFS{
		"index.html":                    &fstest.MapFile{Data: []byte(`<html><body>home</body></html>`)},
		"home.html":                     &fstest.MapFile{Data: []byte(`<html><body>home</body></html>`)},
		"admin/index.html":              &fstest.MapFile{Data: []byte(`<html><body>admin</body></html>`)},
		"resume-templates/classic.html": &fstest.MapFile{Data: []byte(`<html><body>BUILTIN-TPL</body></html>`)},
	}
	s, err := New(Config{
		WebFS: web, AdminHash: hash, DataDir: dir, ConfigPath: dir + "/site.config.json",
		SessionSecret: []byte("0123456789abcdef0123456789abcdef"),
	})
	if err != nil {
		t.Fatal(err)
	}
	ck := loginCookie(t, s, "pw")

	uploadTpl := func(filename string, data []byte, name string) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		mw := mimeMultipart.NewWriter(&buf)
		fw, _ := mw.CreateFormFile("file", filename)
		fw.Write(data)
		mw.WriteField("name", name)
		mw.Close()
		req := httptest.NewRequest(http.MethodPost, "/api/admin/resume-templates/upload", &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.AddCookie(ck)
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		return rec
	}
	// Non-HTML rejected.
	if rec := uploadTpl("evil.txt", []byte("x"), "bad"); rec.Code != http.StatusBadRequest {
		t.Fatalf("non-html template = %d, want 400", rec.Code)
	}
	// Upload a custom HTML template.
	rec := uploadTpl("mine.html", []byte(`<html><head><title>mine</title></head><body>CUSTOM-TPL-BODY</body></html>`), "我的模板")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"source":"custom"`) {
		t.Fatalf("upload template = %d %s", rec.Code, rec.Body.String())
	}
	var upOut struct {
		Template ResumeTemplate `json:"template"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &upOut); err != nil {
		t.Fatal(err)
	}
	cid := upOut.Template.ID
	if cid == "" || upOut.Template.Name != "我的模板" {
		t.Fatalf("unexpected custom template: %+v", upOut.Template)
	}

	// List contains builtin + custom.
	var listOut struct {
		Templates []ResumeTemplate `json:"templates"`
	}
	rec = do(t, s, http.MethodGet, "/api/admin/resume-templates", "", ck)
	if err := json.Unmarshal(rec.Body.Bytes(), &listOut); err != nil || len(listOut.Templates) != 2 {
		t.Fatalf("template list = %s", rec.Body.String())
	}
	// Preview serves the custom HTML.
	rec = do(t, s, http.MethodGet, "/api/admin/resume-templates/"+cid+"/preview", "", ck)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "CUSTOM-TPL-BODY") {
		t.Fatalf("custom preview = %d %s", rec.Code, rec.Body.String())
	}
	// Create an editable copy from the custom template.
	rec = do(t, s, http.MethodPost, "/api/admin/resumes/from-template", `{"template":"`+cid+`","name":"自定义模板简历"}`, ck)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "CUSTOM-TPL-BODY") {
		t.Fatalf("from custom template = %d %s", rec.Code, rec.Body.String())
	}
	// Built-in template delete only hides it (restorable); custom delete is permanent.
	if rec := do(t, s, http.MethodDelete, "/api/admin/resume-templates/classic", "", ck); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"hidden":true`) {
		t.Errorf("hide builtin = %d %s", rec.Code, rec.Body.String())
	}
	var hiddenOut struct {
		Templates []ResumeTemplate `json:"templates"`
	}
	rec = do(t, s, http.MethodGet, "/api/admin/resume-templates", "", ck)
	_ = json.Unmarshal(rec.Body.Bytes(), &hiddenOut)
	foundHidden := false
	for _, tp := range hiddenOut.Templates {
		if tp.ID == "classic" && tp.Hidden {
			foundHidden = true
		}
	}
	if !foundHidden || len(hiddenOut.Templates) != 2 {
		t.Errorf("hidden builtin not flagged (should still be listed): %s", rec.Body.String())
	}
	if rec := do(t, s, http.MethodPost, "/api/admin/resume-templates/classic/restore", "", ck); rec.Code != http.StatusOK {
		t.Errorf("restore builtin = %d %s", rec.Code, rec.Body.String())
	}
	rec = do(t, s, http.MethodGet, "/api/admin/resume-templates", "", ck)
	var restoredOut struct {
		Templates []ResumeTemplate `json:"templates"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &restoredOut)
	for _, tp := range restoredOut.Templates {
		if tp.ID == "classic" && tp.Hidden {
			t.Errorf("restored builtin still hidden: %s", rec.Body.String())
		}
	}
	if rec := do(t, s, http.MethodPost, "/api/admin/resume-templates/nope/restore", "", ck); rec.Code != http.StatusNotFound {
		t.Errorf("restore unknown = %d, want 404", rec.Code)
	}
	if rec := do(t, s, http.MethodDelete, "/api/admin/resume-templates/"+cid, "", ck); rec.Code != http.StatusOK {
		t.Errorf("delete custom = %d %s", rec.Code, rec.Body.String())
	}
	rec = do(t, s, http.MethodGet, "/api/admin/resume-templates", "", ck)
	_ = json.Unmarshal(rec.Body.Bytes(), &listOut)
	if len(listOut.Templates) != 1 {
		t.Errorf("custom template not removed: %s", rec.Body.String())
	}
}

func TestOriginCheckOnAdminWrites(t *testing.T) {
	s := newTestServer(t)
	ck := loginCookie(t, s, "s3cret-pw")
	req := httptest.NewRequest(http.MethodPut, "/api/admin/settings/general", strings.NewReader(`{"title":"x"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://evil.example")
	req.AddCookie(ck)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin write = %d, want 403", rec.Code)
	}
}

func TestLoginRateLimit(t *testing.T) {
	s := newTestServer(t)
	for i := 0; i < 5; i++ {
		rec := do(t, s, http.MethodPost, "/api/admin/login", `{"password":"bad"}`)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d = %d", i, rec.Code)
		}
	}
	rec := do(t, s, http.MethodPost, "/api/admin/login", `{"password":"s3cret-pw"}`)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("after 5 failures = %d, want 429", rec.Code)
	}
}

func TestSecureCookieBehindTLSProxy(t *testing.T) {
	s := newTestServer(t)
	req := httptest.NewRequest(http.MethodPost, "/api/admin/login", strings.NewReader(`{"password":"s3cret-pw"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Forwarded-Proto", "https")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("login = %d", rec.Code)
	}
	if c := rec.Result().Cookies(); len(c) != 1 || !c[0].Secure {
		t.Fatalf("expected Secure cookie behind https proxy, got %+v", rec.Result().Cookies())
	}
}

func TestClientIPTrustProxyHeaders(t *testing.T) {
	postWrong := func(s *Server, remote, xff string) int {
		req := httptest.NewRequest(http.MethodPost, "/api/admin/login", strings.NewReader(`{"password":"wrong"}`))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = remote
		if xff != "" {
			req.Header.Set("X-Forwarded-For", xff)
		}
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		return rec.Code
	}
	// Default: proxy headers are ignored. Varying X-Forwarded-For must still
	// hit the same RemoteAddr bucket and trip the limit on the 6th attempt.
	s := newTestServer(t)
	for i := 0; i < 5; i++ {
		if code := postWrong(s, "203.0.113.5:4000", "198.51.100."+strconv.Itoa(i+1)); code != http.StatusUnauthorized {
			t.Fatalf("attempt %d = %d, want 401", i+1, code)
		}
	}
	if code := postWrong(s, "203.0.113.5:4000", "198.51.100.99"); code != http.StatusTooManyRequests {
		t.Fatalf("forged XFF bypassed limiter: 6th attempt = %d, want 429", code)
	}

	// TrustProxyHeaders=true: distinct X-Forwarded-For values get their own buckets.
	hash, err := auth.HashPassword("s3cret-pw")
	if err != nil {
		t.Fatal(err)
	}
	web := fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("<html>home</html>")}}
	s2, err := New(Config{
		WebFS: web, SiteCfg: SiteConfig{Owner: "张三", Badge: "张", Title: "测试主页"},
		AdminHash: hash, SessionSecret: []byte("0123456789abcdef0123456789abcdef"),
		SessionTTL: time.Hour, TrustProxyHeaders: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 8; i++ {
		if code := postWrong(s2, "203.0.113.5:4000", "198.51.100."+strconv.Itoa(i+1)); code != http.StatusUnauthorized {
			t.Fatalf("trusted proxy attempt %d = %d, want 401 (each XFF has its own bucket)", i+1, code)
		}
	}
	// Same trusted XFF still gets blocked after 5 failures.
	for i := 0; i < 5; i++ {
		_ = postWrong(s2, "203.0.113.5:4000", "198.51.100.200")
	}
	if code := postWrong(s2, "203.0.113.5:4000", "198.51.100.200"); code != http.StatusTooManyRequests {
		t.Fatalf("same trusted XFF 6th attempt = %d, want 429", code)
	}
}

func TestChangePasswordRevokesExistingSessions(t *testing.T) {
	hash, err := auth.HashPassword("oldpass123")
	if err != nil {
		t.Fatal(err)
	}
	web := fstest.MapFS{
		"index.html":       &fstest.MapFile{Data: []byte("<html><body>home</body></html>")},
		"admin/index.html": &fstest.MapFile{Data: []byte("<html><body>admin</body></html>")},
	}
	dir := t.TempDir()
	adminPath := dir + "/admin.json"
	secret := []byte("0123456789abcdef0123456789abcdef")
	newServer := func(h string) *Server {
		t.Helper()
		s, err := New(Config{WebFS: web, AdminHash: h, AdminHashPath: adminPath, SessionSecret: secret})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := newServer(hash)
	ckOld := loginCookie(t, s, "oldpass123")
	if rec := do(t, s, http.MethodGet, "/api/admin/session", "", ckOld); rec.Code != http.StatusOK {
		t.Fatalf("session before change = %d", rec.Code)
	}
	if rec := do(t, s, http.MethodPost, "/api/admin/password", `{"current":"oldpass123","new":"newpass123"}`, ckOld); rec.Code != http.StatusOK {
		t.Fatalf("change password = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(t, s, http.MethodGet, "/api/admin/session", "", ckOld); rec.Code != http.StatusUnauthorized {
		t.Fatalf("old cookie still valid after password change: %d", rec.Code)
	}
	ckNew := loginCookie(t, s, "newpass123")
	if rec := do(t, s, http.MethodGet, "/api/admin/session", "", ckNew); rec.Code != http.StatusOK {
		t.Fatalf("new session = %d", rec.Code)
	}
	// Restart: load the updated hash + persisted epoch from admin.json.
	loaded, ok, err := LoadAdminHash(adminPath)
	if err != nil || !ok {
		t.Fatalf("reload admin.json: ok=%v err=%v", ok, err)
	}
	s2 := newServer(loaded)
	if rec := do(t, s2, http.MethodGet, "/api/admin/session", "", ckOld); rec.Code != http.StatusUnauthorized {
		t.Fatalf("old cookie valid after restart: %d", rec.Code)
	}
	if rec := do(t, s2, http.MethodGet, "/api/admin/session", "", ckNew); rec.Code != http.StatusOK {
		t.Fatalf("new session lost after restart: %d", rec.Code)
	}
}

func TestFirstRunForcesPasswordChange(t *testing.T) {
	hash, err := auth.HashPassword("admin123456")
	if err != nil {
		t.Fatal(err)
	}
	web := fstest.MapFS{
		"index.html":       &fstest.MapFile{Data: []byte("<html><body>home</body></html>")},
		"admin/index.html": &fstest.MapFile{Data: []byte("<html><body>admin</body></html>")},
		"admin/setup.html": &fstest.MapFile{Data: []byte("<html><body>setup</body></html>")},
		"admin/login.html": &fstest.MapFile{Data: []byte("<html><body>login</body></html>")},
	}
	dir := t.TempDir()
	adminPath := dir + "/admin.json"
	secret := []byte("0123456789abcdef0123456789abcdef")
	newSrv := func(h string) *Server {
		t.Helper()
		s, err := New(Config{WebFS: web, AdminHash: h, AdminHashPath: adminPath, SessionSecret: secret})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := newSrv(hash)
	// Login reports that the initial password must be changed.
	rec := do(t, s, http.MethodPost, "/api/admin/login", `{"password":"admin123456"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"mustChangePassword":true`) {
		t.Fatalf("first login = %d %s", rec.Code, rec.Body.String())
	}
	ck := rec.Result().Cookies()[0]
	// Session is allowed and reports the flag; normal admin APIs are blocked.
	if rec := do(t, s, http.MethodGet, "/api/admin/session", "", ck); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"mustChangePassword":true`) {
		t.Fatalf("session while forced = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(t, s, http.MethodGet, "/api/admin/settings", "", ck); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `"password_change_required"`) {
		t.Fatalf("settings while forced = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(t, s, http.MethodGet, "/api/admin/kb", "", ck); rec.Code != http.StatusForbidden {
		t.Fatalf("kb while forced = %d", rec.Code)
	}
	// New password must differ from the current/initial one (server-side check).
	if rec := do(t, s, http.MethodPost, "/api/admin/password", `{"current":"admin123456","new":"admin123456"}`, ck); rec.Code != http.StatusBadRequest {
		t.Fatalf("same password change = %d %s, want 400", rec.Code, rec.Body.String())
	}
	if rec := do(t, s, http.MethodGet, "/api/admin/settings", "", ck); rec.Code != http.StatusForbidden {
		t.Fatalf("settings after rejected same-password change = %d, want 403", rec.Code)
	}
	// Changing the password unlocks the console and invalidates old sessions.
	if rec := do(t, s, http.MethodPost, "/api/admin/password", `{"current":"admin123456","new":"mynewpass1"}`, ck); rec.Code != http.StatusOK {
		t.Fatalf("forced change = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(t, s, http.MethodGet, "/api/admin/settings", "", ck); rec.Code != http.StatusUnauthorized {
		t.Fatalf("old cookie after change = %d, want 401", rec.Code)
	}
	ck2 := loginCookie(t, s, "mynewpass1")
	if rec := do(t, s, http.MethodGet, "/api/admin/session", "", ck2); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"mustChangePassword":false`) {
		t.Fatalf("session after change = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(t, s, http.MethodGet, "/api/admin/settings", "", ck2); rec.Code != http.StatusOK {
		t.Fatalf("settings after change = %d %s", rec.Code, rec.Body.String())
	}
	// Restart: admin.json exists, so no forced change anymore.
	loaded, ok, err := LoadAdminHash(adminPath)
	if err != nil || !ok {
		t.Fatalf("reload admin.json: ok=%v err=%v", ok, err)
	}
	s2 := newSrv(loaded)
	rec = do(t, s2, http.MethodPost, "/api/admin/login", `{"password":"mynewpass1"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"mustChangePassword":false`) {
		t.Fatalf("restart login = %d %s", rec.Code, rec.Body.String())
	}
}

func TestRequireAuthNoStoreOnErrors(t *testing.T) {
	s := newTestServer(t)
	// 401 unauthenticated.
	rec := do(t, s, http.MethodGet, "/api/admin/settings", "")
	if rec.Code != http.StatusUnauthorized || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("401 no-store = %d %q", rec.Code, rec.Header().Get("Cache-Control"))
	}
	// 403 origin mismatch on a write.
	ck := loginCookie(t, s, "s3cret-pw")
	req := httptest.NewRequest(http.MethodPut, "/api/admin/settings/general", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://evil.example")
	req.AddCookie(ck)
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("403 origin no-store = %d %q", rec.Code, rec.Header().Get("Cache-Control"))
	}
	// 403 password_change_required on first-run deployment.
	hash, err := auth.HashPassword("pw123456")
	if err != nil {
		t.Fatal(err)
	}
	web := fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("<html>home</html>")}}
	s2, err := New(Config{
		WebFS: web, AdminHash: hash, AdminHashPath: t.TempDir() + "/admin.json",
		SessionSecret: []byte("0123456789abcdef0123456789abcdef"),
	})
	if err != nil {
		t.Fatal(err)
	}
	ck2 := loginCookie(t, s2, "pw123456")
	rec = do(t, s2, http.MethodGet, "/api/admin/settings", "", ck2)
	if rec.Code != http.StatusForbidden || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("403 forced-change no-store = %d %q", rec.Code, rec.Header().Get("Cache-Control"))
	}
}

func TestGeneratedInitialPasswordSkipsForcedChange(t *testing.T) {
	hash, err := auth.HashPassword("randomInitialPw1")
	if err != nil {
		t.Fatal(err)
	}
	web := fstest.MapFS{
		"index.html":       &fstest.MapFile{Data: []byte("<html><body>home</body></html>")},
		"admin/index.html": &fstest.MapFile{Data: []byte("<html><body>admin</body></html>")},
	}
	s, err := New(Config{
		WebFS: web, AdminHash: hash, AdminHashPath: t.TempDir() + "/admin.json",
		SessionSecret:            []byte("0123456789abcdef0123456789abcdef"),
		GeneratedInitialPassword: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := do(t, s, http.MethodPost, "/api/admin/login", `{"password":"randomInitialPw1"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"mustChangePassword":false`) {
		t.Fatalf("generated password login = %d %s", rec.Code, rec.Body.String())
	}
	ck := rec.Result().Cookies()[0]
	if rec := do(t, s, http.MethodGet, "/api/admin/settings", "", ck); rec.Code != http.StatusOK {
		t.Fatalf("settings after generated password login = %d %s", rec.Code, rec.Body.String())
	}
}
