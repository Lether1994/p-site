package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Lether1994/p-site/internal/auth"
	"github.com/Lether1994/p-site/web"
)

func TestFreshDeploymentSeedsSampleResume(t *testing.T) {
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
	rec := do(t, s, http.MethodGet, "/resume.html", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("fresh resume page = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"示例科技有限公司", "示例岗位"} {
		if !strings.Contains(body, want) {
			t.Errorf("fresh resume page missing %q (len=%d)", want, len(body))
		}
	}
	if strings.Contains(body, "模板示例（张三）") {
		t.Errorf("fresh resume page still shows the old placeholder note")
	}
	ck := loginCookie(t, s, "pw123456")
	list := do(t, s, http.MethodGet, "/api/admin/resumes", "", ck)
	if list.Code != http.StatusOK {
		t.Fatalf("admin resumes = %d", list.Code)
	}
	var out struct {
		Resumes []Resume `json:"resumes"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Resumes) != 1 || out.Resumes[0].Type != "html" || !out.Resumes[0].Active || out.Resumes[0].TemplateID != "classic" {
		t.Fatalf("seeded admin resumes = %+v", out.Resumes)
	}
	// sample resume content is editable via the admin content endpoint
	content := do(t, s, http.MethodGet, "/api/admin/resumes/"+out.Resumes[0].ID+"/content", "", ck)
	if content.Code != http.StatusOK || !strings.Contains(content.Body.String(), "示例岗位") {
		t.Errorf("seeded resume content = %d", content.Code)
	}
}
