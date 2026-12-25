package server

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Lether1994/p-site/internal/auth"
)

func newHomeTestServer(t *testing.T) (*Server, string) {
	t.Helper()
	hash, err := auth.HashPassword("pw123456")
	if err != nil {
		t.Fatal(err)
	}
	web := fstest.MapFS{
		"index.html":                    &fstest.MapFile{Data: []byte(`<!DOCTYPE html><html><head><title>old</title></head><body><nav class="side-nav"></nav><main>legacy</main></body></html>`)},
		"home.html":                     &fstest.MapFile{Data: []byte(`<!DOCTYPE html><html><head><title>old</title></head><body><nav class="side-nav"></nav><main>legacy</main></body></html>`)},
		"home-templates/welcome.html":   &fstest.MapFile{Data: []byte(`<!DOCTYPE html><html><head><title>首页</title></head><body><nav class="side-nav"></nav><main id="welcome">WELCOME {{owner}} | {{welcome}} | {{tagline}} | {{photo_url}} | {{social}}</main></body></html>`)},
		"home-templates/minimal.html":   &fstest.MapFile{Data: []byte(`<!DOCTYPE html><html><head><title>首页</title></head><body><nav class="side-nav"></nav><main id="minimal">MINIMAL {{welcome}} {{social}}</main></body></html>`)},
		"home-templates/split.html":     &fstest.MapFile{Data: []byte(`<!DOCTYPE html><html><head><title>首页</title></head><body><nav class="side-nav"></nav><main id="split">SPLIT {{welcome}}</main></body></html>`)},
		"admin/index.html":              &fstest.MapFile{Data: []byte(`<html><body>admin</body></html>`)},
		"resume-templates/classic.html": &fstest.MapFile{Data: []byte(`<html><body>TPL</body></html>`)},
	}
	dir := t.TempDir()
	s, err := New(Config{
		DataDir:       dir,
		WebFS:         web,
		AdminHash:     hash,
		ConfigPath:    dir + "/site.config.json",
		SessionSecret: []byte("0123456789abcdef0123456789abcdef"),
		SiteCfg:       SiteConfig{Owner: "张三", Tagline: "个人主页", Title: "张三 · 个人主页"},
		Now:           time.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	return s, dir
}

func TestHomeWelcomeTemplatesAndConfig(t *testing.T) {
	s, _ := newHomeTestServer(t)
	ck := loginCookie(t, s, "pw123456")

	// Default welcome page renders with tokens replaced and HOME_CONFIG injected.
	body := do(t, s, http.MethodGet, "/", "").Body.String()
	for _, want := range []string{"WELCOME 张三", "你好，欢迎来到我的个人主页。", "/assets/home-placeholder.svg", "B站", "window.HOME_CONFIG="} {
		if !strings.Contains(body, want) {
			t.Errorf("default home missing %q: %.400s", want, body)
		}
	}

	// Admin GET returns default config + 3 builtin templates.
	rec := do(t, s, http.MethodGet, "/api/admin/home", "", ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/admin/home = %d %s", rec.Code, rec.Body.String())
	}
	var got struct {
		OK        bool           `json:"ok"`
		Config    HomeConfigView `json:"config"`
		Templates []HomeTemplate `json:"templates"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || !got.OK {
		t.Fatalf("home json: %v %s", err, rec.Body.String())
	}
	if got.Config.Template != "welcome" || got.Config.Welcome == "" || len(got.Config.Links) != 4 || len(got.Templates) != 7 {
		t.Fatalf("unexpected default home config: %+v templates=%d", got.Config, len(got.Templates))
	}

	// Update config: fixed contacts + social platforms (one hidden, one text-only).
	upd := `{"template":"minimal","welcome":"你好，很高兴认识你。","contacts":{"email":"me@example.com","mobile":"13800138000","qq":"123456789","wechat":"wxid_abc"},"links":[{"name":"GitHub","username":"lether","url":"https://github.com/example","icon":"github"},{"name":"微博","username":"lether","url":"","icon":"weibo"},{"name":"站酷","username":"zcool","url":"https://www.zcool.com.cn/","icon":"zcool","hidden":true}]}`
	rec = do(t, s, http.MethodPut, "/api/admin/home", upd, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT home = %d %s", rec.Code, rec.Body.String())
	}
	body = do(t, s, http.MethodGet, "/", "").Body.String()
	for _, want := range []string{"MINIMAL", "你好，很高兴认识你。", "href=\"mailto:me@example.com\"", "href=\"tel:13800138000\"", "class=\"hs-link hs-copy\" data-copy=\"123456789\"", "hs-val\">123456789", "data-copy=\"wxid_abc\"", "href=\"https://github.com/example\"", "hs-name\">微博", "hs-val\">lether"} {
		if !strings.Contains(body, want) {
			t.Errorf("updated home missing %q: %.400s", want, body)
		}
	}
	if strings.Contains(body, "zcool.com.cn") {
		t.Errorf("hidden social platform should not render")
	}
	if strings.Contains(body, "WELCOME 张三") {
		t.Errorf("old template still rendered")
	}

	// Invalid link scheme rejected; invalid email rejected.
	bad := `{"template":"minimal","welcome":"x","links":[{"name":"bad","url":"javascript:alert(1)","icon":"link"}]}`
	if rec := do(t, s, http.MethodPut, "/api/admin/home", bad, ck); rec.Code != http.StatusBadRequest {
		t.Errorf("bad social url = %d, want 400", rec.Code)
	}
	badMail := `{"template":"minimal","welcome":"x","contacts":{"email":"not-an-email"},"links":[]}`
	if rec := do(t, s, http.MethodPut, "/api/admin/home", badMail, ck); rec.Code != http.StatusBadRequest {
		t.Errorf("bad email = %d, want 400", rec.Code)
	}

	// Import custom HTML template (auto-selected).
	custom := []byte(`<!DOCTYPE html><html><head><title>x</title></head><body><nav class="side-nav"></nav><main>CUSTOM {{welcome}} {{social}}</main></body></html>`)
	rec = doUpload(t, s, "/api/admin/home-templates/upload", "my-home.html", custom, map[string]string{"name": "我的主页模板"}, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("upload template = %d %s", rec.Code, rec.Body.String())
	}
	var up struct {
		Template HomeTemplate `json:"template"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &up)
	if up.Template.ID == "" || up.Template.Source != "custom" {
		t.Fatalf("uploaded template = %+v", up.Template)
	}
	body = do(t, s, http.MethodGet, "/", "").Body.String()
	if !strings.Contains(body, "CUSTOM 你好，很高兴认识你。") {
		t.Errorf("custom template not used: %.400s", body)
	}
	if prev := do(t, s, http.MethodGet, "/api/admin/home-templates/"+up.Template.ID+"/preview", "", ck); prev.Code != http.StatusOK || !strings.Contains(prev.Body.String(), "CUSTOM") || prev.Header().Get("Content-Security-Policy") != "sandbox allow-same-origin" {
		t.Errorf("template preview = %d", prev.Code)
	}
	// Upload a photo and confirm media URL + page token.
	var pbuf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			img.Set(x, y, color.RGBA{120, 160, 200, 255})
		}
	}
	if err := png.Encode(&pbuf, img); err != nil {
		t.Fatal(err)
	}
	prec := doUpload(t, s, "/api/admin/home/photo", "photo.png", pbuf.Bytes(), nil, ck)
	if prec.Code != http.StatusOK {
		t.Fatalf("upload photo = %d %s", prec.Code, prec.Body.String())
	}
	var pout struct {
		Config HomeConfigView `json:"config"`
	}
	_ = json.Unmarshal(prec.Body.Bytes(), &pout)
	if pout.Config.Photo == "" || !strings.HasPrefix(pout.Config.PhotoURL, "/media/home/") {
		t.Fatalf("photo config = %+v", pout.Config)
	}
	if mrec := do(t, s, http.MethodGet, pout.Config.PhotoURL, ""); mrec.Code != http.StatusOK {
		t.Errorf("photo media = %d", mrec.Code)
	}
	// Delete custom template -> fallback welcome, photo can be cleared.
	rec = do(t, s, http.MethodDelete, "/api/admin/home-templates/"+up.Template.ID, "", ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete template = %d %s", rec.Code, rec.Body.String())
	}
	if body := do(t, s, http.MethodGet, "/", "").Body.String(); !strings.Contains(body, "WELCOME 张三") {
		t.Errorf("fallback welcome missing after template delete")
	}
	if rec := do(t, s, http.MethodDelete, "/api/admin/home/photo", "", ck); rec.Code != http.StatusOK {
		t.Errorf("delete photo = %d", rec.Code)
	}
}
