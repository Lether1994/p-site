package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Lether1994/p-site/internal/auth"
)

func newGBTestServer(t *testing.T) (*Server, string) {
	t.Helper()
	hash, err := auth.HashPassword("pw123456")
	if err != nil {
		t.Fatal(err)
	}
	web := fstest.MapFS{
		"index.html":       &fstest.MapFile{Data: []byte(`<html><head><title>t</title></head><body><nav class="side-nav"></nav></body></html>`)},
		"guestbook.html":   &fstest.MapFile{Data: []byte(`<html><body><nav class="side-nav"></nav><div id="gbApp"></div></body></html>`)},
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

type gbAdminResp struct {
	OK       bool              `json:"ok"`
	Saved    bool              `json:"saved"`
	Settings GuestbookSettings `json:"settings"`
	Items    []GuestbookItem   `json:"items"`
	Counts   GuestbookCounts   `json:"counts"`
	Error    string            `json:"error"`
}

func decodeGBR(t *testing.T, rec *httptest.ResponseRecorder) gbAdminResp {
	t.Helper()
	var out gbAdminResp
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("bad json (%d): %s", rec.Code, rec.Body.String())
	}
	return out
}

func fetchGBChallenge(t *testing.T, s *Server) (id string, a, b int) {
	t.Helper()
	rec := do(t, s, http.MethodGet, "/api/guestbook/challenge", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("challenge = %d", rec.Code)
	}
	var out struct {
		OK   bool   `json:"ok"`
		ID   string `json:"id"`
		A, B int
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.OK || out.ID == "" {
		t.Fatalf("challenge resp = %s", rec.Body.String())
	}
	return out.ID, out.A, out.B
}

func TestGuestbookAuthRequired(t *testing.T) {
	s, _ := newGBTestServer(t)
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/admin/guestbook"},
		{http.MethodPut, "/api/admin/guestbook/settings"},
		{http.MethodPut, "/api/admin/guestbook/gb-x"},
		{http.MethodDelete, "/api/admin/guestbook/gb-x"},
		{http.MethodPost, "/api/admin/guestbook/approve-pending"},
		{http.MethodGet, "/api/admin/guestbook/export"},
	} {
		if rec := do(t, s, tc.method, tc.path, ""); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s = %d, want 401", tc.method, tc.path, rec.Code)
		}
	}
}

func TestGuestbookPublicAndModerationFlow(t *testing.T) {
	s, dir := newGBTestServer(t)
	ck := loginCookie(t, s, "pw123456")
	clock := time.Now()
	s.guestbook.now = func() time.Time { return clock }

	// Public defaults: enabled, empty, intro present.
	pub := do(t, s, http.MethodGet, "/api/guestbook", "")
	var pv struct {
		OK       bool            `json:"ok"`
		Settings map[string]any  `json:"settings"`
		Items    []GuestbookItem `json:"items"`
	}
	if err := json.Unmarshal(pub.Body.Bytes(), &pv); err != nil || !pv.OK || len(pv.Items) != 0 {
		t.Fatalf("public initial = %d %s", pub.Code, pub.Body.String())
	}
	if pv.Settings["enabled"] != true {
		t.Errorf("enabled default = %v", pv.Settings["enabled"])
	}

	ts := time.Now().UnixMilli() - 3000
	submit := func(body map[string]any, origin string) *httptest.ResponseRecorder {
		b, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "/api/guestbook", strings.NewReader(string(b)))
		req.Header.Set("Content-Type", "application/json")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		return rec
	}
	base := func() map[string]any {
		id, a, b := fetchGBChallenge(t, s)
		return map[string]any{"nick": "访客甲", "content": "你好，这是第一条留言！", "ts": ts, "captchaId": id, "captchaAnswer": a + b}
	}

	// Honeypot rejected.
	b := base()
	b["website"] = "http://spam.example"
	if rec := submit(b, ""); rec.Code != http.StatusBadRequest {
		t.Errorf("honeypot = %d %s", rec.Code, rec.Body.String())
	}
	// Wrong captcha rejected and challenge consumed.
	b = base()
	b["captchaAnswer"] = -99
	if rec := submit(b, ""); rec.Code != http.StatusBadRequest {
		t.Errorf("bad captcha = %d", rec.Code)
	}
	if rec := submit(b, ""); rec.Code != http.StatusBadRequest {
		t.Errorf("reused captcha = %d", rec.Code)
	}
	// Cross-origin rejected.
	b = base()
	if rec := submit(b, "http://evil.example"); rec.Code != http.StatusForbidden {
		t.Errorf("cross origin = %d", rec.Code)
	}
	// Too-fast submission rejected (ts now).
	b = base()
	b["ts"] = time.Now().UnixMilli()
	if rec := submit(b, ""); rec.Code != http.StatusBadRequest {
		t.Errorf("fast submit = %d %s", rec.Code, rec.Body.String())
	}
	// Valid: pending because requireApproval defaults true.
	b = base()
	rec := submit(b, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"pending":true`) {
		t.Fatalf("valid submit = %d %s", rec.Code, rec.Body.String())
	}
	// Cooldown blocks immediate second post.
	b = base()
	if rec := submit(b, ""); rec.Code != http.StatusTooManyRequests {
		t.Errorf("cooldown = %d %s", rec.Code, rec.Body.String())
	}
	// Still invisible publicly while pending.
	pub = do(t, s, http.MethodGet, "/api/guestbook", "")
	_ = json.Unmarshal(pub.Body.Bytes(), &pv)
	if len(pv.Items) != 0 {
		t.Errorf("pending item leaked publicly: %s", pub.Body.String())
	}
	// Admin sees pending item + ip hash, no raw IP.
	rec = do(t, s, http.MethodGet, "/api/admin/guestbook", "", ck)
	av := decodeGBR(t, rec)
	if len(av.Items) != 1 || av.Items[0].Status != "pending" || av.Items[0].IPHash == "" || av.Counts.Pending != 1 {
		t.Fatalf("admin view = %+v", av)
	}
	itemID := av.Items[0].ID
	if strings.Contains(rec.Body.String(), "192.0.2.1") {
		t.Errorf("admin payload leaked raw ip")
	}
	// Approve + reply + pin.
	rec = do(t, s, http.MethodPut, "/api/admin/guestbook/"+itemID, `{"status":"approved","reply":"感谢留言！","pinned":true}`, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("approve = %d %s", rec.Code, rec.Body.String())
	}
	pub = do(t, s, http.MethodGet, "/api/guestbook", "")
	_ = json.Unmarshal(pub.Body.Bytes(), &pv)
	if len(pv.Items) != 1 || pv.Items[0].Nick != "访客甲" || pv.Items[0].Reply != "感谢留言！" || !pv.Items[0].Pinned {
		t.Fatalf("public after approve = %s", pub.Body.String())
	}
	if strings.Contains(pub.Body.String(), "ipHash") || strings.Contains(pub.Body.String(), `"status"`) {
		t.Errorf("public payload leaked internal fields: %s", pub.Body.String())
	}

	// Turn off approval; next post publishes immediately after cooldown.
	rec = do(t, s, http.MethodPut, "/api/admin/guestbook/settings", `{"requireApproval":false}`, ck)
	if rec.Code != http.StatusOK || decodeGBR(t, rec).Settings.RequireApproval {
		t.Fatalf("settings update = %d %s", rec.Code, rec.Body.String())
	}
	clock = clock.Add(31 * time.Second)
	b = base()
	b["nick"] = "访客乙"
	b["content"] = "直接发布"
	rec = submit(b, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"pending":false`) {
		t.Fatalf("direct submit = %d %s", rec.Code, rec.Body.String())
	}
	pub = do(t, s, http.MethodGet, "/api/guestbook", "")
	_ = json.Unmarshal(pub.Body.Bytes(), &pv)
	if len(pv.Items) != 2 {
		t.Errorf("public items = %d, want 2", len(pv.Items))
	}

	// Disabled blocks submissions.
	rec = do(t, s, http.MethodPut, "/api/admin/guestbook/settings", `{"enabled":false}`, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("disable = %d", rec.Code)
	}
	clock = clock.Add(31 * time.Second)
	b = base()
	b["nick"] = "访客丙"
	rec = submit(b, "")
	if rec.Code != http.StatusForbidden {
		t.Errorf("disabled submit = %d %s", rec.Code, rec.Body.String())
	}
	rec = do(t, s, http.MethodPut, "/api/admin/guestbook/settings", `{"enabled":true}`, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("re-enable = %d", rec.Code)
	}

	// Too many links rejected.
	clock = clock.Add(31 * time.Second)
	b = base()
	b["content"] = "http://a.com http://b.com http://c.com http://d.com"
	if rec := submit(b, ""); rec.Code != http.StatusBadRequest {
		t.Errorf("too many links = %d %s", rec.Code, rec.Body.String())
	}

	// Export CSV contains BOM-free body headers after BOM + rows.
	rec = do(t, s, http.MethodGet, "/api/admin/guestbook/export", "", ck)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "text/csv") {
		t.Fatalf("export = %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if !strings.Contains(rec.Body.String(), "时间,昵称,状态,置顶,内容,回复,回复时间,IP哈希") || !strings.Contains(rec.Body.String(), "已通过") {
		t.Errorf("export csv missing header/rows")
	}

	// Delete removes from public and admin.
	rec = do(t, s, http.MethodDelete, "/api/admin/guestbook/"+itemID, "", ck)
	if rec.Code != http.StatusOK || decodeGBR(t, rec).Counts.Total != 1 {
		t.Fatalf("delete = %d %s", rec.Code, rec.Body.String())
	}
	// Reload from disk: remaining item persisted.
	s2, err := New(Config{DataDir: dir, WebFS: fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("x")}}, AdminHash: hashForGBTest(t), SessionSecret: []byte("0123456789abcdef0123456789abcdef")})
	if err != nil {
		t.Fatal(err)
	}
	ck2 := loginCookie(t, s2, "pw123456")
	av2 := decodeGBR(t, do(t, s2, http.MethodGet, "/api/admin/guestbook", "", ck2))
	if len(av2.Items) != 1 || av2.Items[0].Nick != "访客乙" {
		t.Fatalf("reloaded items = %+v", av2.Items)
	}
}

func hashForGBTest(t *testing.T) string {
	t.Helper()
	h, err := auth.HashPassword("pw123456")
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestCSVSafeCellAndGuestbookExport(t *testing.T) {
	cases := map[string]string{
		"=1+1": "'=1+1", "+A1": "'+A1", "-2": "'-2", "@SUM(A1)": "'@SUM(A1)",
		"\tfoo": "'\tfoo", " =1+1": "' =1+1", "正常文本": "正常文本", "": "",
	}
	for in, want := range cases {
		if got := csvSafeCell(in); got != want {
			t.Errorf("csvSafeCell(%q) = %q, want %q", in, got, want)
		}
	}
	s, _ := newGBTestServer(t)
	ck := loginCookie(t, s, "pw123456")
	if _, _, err := s.guestbook.addItem("203.0.113.9", "=1+1", "@SUM(A1:A2)"); err != nil {
		t.Fatal(err)
	}
	rec := do(t, s, http.MethodGet, "/api/admin/guestbook/export", "", ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("export = %d %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "'=1+1") || !strings.Contains(body, "'@SUM(A1:A2)") {
		t.Errorf("guestbook CSV formulas not neutralised: %q", body)
	}
}
