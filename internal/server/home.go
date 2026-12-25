package server

import (
	"encoding/json"
	"errors"
	"fmt"
	stdhtml "html"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	maxHomeWelcome  = 160
	maxHomeLinks    = 10
	maxHomeLinkName = 40
	maxHomeLinkUser = 80
	maxHomeLinkURL  = 400
	maxHomeTpls     = 12
	homeWelcomeDef  = "你好，欢迎来到我的个人主页。"
)

// HomeSocial is one custom social-platform entry shown on the welcome page.
type HomeSocial struct {
	Name     string `json:"name"`
	Username string `json:"username,omitempty"`
	URL      string `json:"url,omitempty"`
	Icon     string `json:"icon,omitempty"`
	Hidden   bool   `json:"hidden,omitempty"`
}

// HomeContacts are the fixed, optional contact fields (empty = hidden).
type HomeContacts struct {
	Email  string `json:"email,omitempty"`
	Phone  string `json:"phone,omitempty"`
	Mobile string `json:"mobile,omitempty"`
	QQ     string `json:"qq,omitempty"`
	WeChat string `json:"wechat,omitempty"`
}

// HomeConfig is the persisted onboarding/welcome page configuration.
type HomeConfig struct {
	Template string       `json:"template"`
	Welcome  string       `json:"welcome"`
	Photo    string       `json:"photo,omitempty"`
	Contacts HomeContacts `json:"contacts"`
	Links    []HomeSocial `json:"links"`
}

// HomeConfigView is HomeConfig plus derived fields for the admin UI.
type HomeConfigView struct {
	HomeConfig
	PhotoURL string `json:"photoUrl"`
}

// HomeTemplate describes a built-in or imported welcome page template.
type HomeTemplate struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Desc      string `json:"desc,omitempty"`
	Source    string `json:"source,omitempty"`
	CreatedAt string `json:"createdAt,omitempty"`
}

type homeData struct {
	Config    HomeConfig     `json:"config"`
	Templates []HomeTemplate `json:"templates,omitempty"`
}

type homeStore struct {
	mu      sync.Mutex
	dir     string // <DataDir>
	cfg     HomeConfig
	tpls    []HomeTemplate
	hasFile bool
}

var homePhotoNameRe = regexp.MustCompile(`^home-[0-9]{10,20}\.(png|jpg|webp)$`)

var builtinHomeTemplates = []HomeTemplate{
	{ID: "welcome", Name: "经典欢迎页", Desc: "深蓝渐变背景 + 居中圆角照片 + 一句欢迎 + 社交图标", Source: "builtin"},
	{ID: "minimal", Name: "极简白", Desc: "白底留白 + 方形照片 + 简洁欢迎语", Source: "builtin"},
	{ID: "split", Name: "左右分栏", Desc: "左侧大照片 + 右侧欢迎语与联系方式", Source: "builtin"},
	{ID: "aurora", Name: "极光玻璃", Desc: "流动极光背景 + 玻璃拟态卡片 + 圆环照片", Source: "builtin"},
	{ID: "editorial", Name: "杂志编辑风", Desc: "两栏大标题 + 随排照片 + 虚点联系方式（MIT 改编）", Source: "builtin"},
	{ID: "neon", Name: "暗黑霓虹", Desc: "黑底荧光描边 + 光晕圆照 + 终端等宽字（MIT 改编）", Source: "builtin"},
	{ID: "terminal", Name: "极客终端", Desc: "终端窗口 + 等宽命令行 + 照片取景框 + 联系方式", Source: "builtin"},
}

func normalizeHomeContacts(c HomeContacts) HomeContacts {
	c.Email = strings.TrimSpace(c.Email)
	c.Phone = strings.TrimSpace(c.Phone)
	c.Mobile = strings.TrimSpace(c.Mobile)
	c.QQ = strings.TrimSpace(c.QQ)
	c.WeChat = strings.TrimSpace(c.WeChat)
	return c
}

func inferHomeIcon(name string) string {
	n := strings.ToLower(strings.TrimSpace(name))
	switch {
	case strings.Contains(n, "b站") || strings.Contains(n, "bilibili") || strings.Contains(n, "哔哩"):
		return "bilibili"
	case strings.Contains(n, "小红书") || strings.Contains(n, "xiaohongshu") || strings.Contains(n, "rednote"):
		return "xiaohongshu"
	case strings.Contains(n, "站酷") || strings.Contains(n, "zcool"):
		return "zcool"
	case strings.Contains(n, "lofter") || strings.Contains(n, "乐乎"):
		return "lofter"
	case strings.Contains(n, "微博") || strings.Contains(n, "weibo"):
		return "weibo"
	case strings.Contains(n, "github"):
		return "github"
	case strings.Contains(n, "qq"):
		return "qq"
	case strings.Contains(n, "微信") || strings.Contains(n, "wechat") || strings.Contains(n, "weixin"):
		return "wechat"
	case strings.Contains(n, "邮箱") || strings.Contains(n, "mail") || strings.Contains(n, "email"):
		return "mail"
	case strings.Contains(n, "电话") || strings.Contains(n, "手机") || strings.Contains(n, "tel") || strings.Contains(n, "phone"):
		return "phone"
	}
	return "link"
}

func defaultHomeConfig() HomeConfig {
	return HomeConfig{
		Template: "welcome",
		Welcome:  homeWelcomeDef,
		Contacts: HomeContacts{},
		Links: []HomeSocial{
			{Name: "B站", Username: "", URL: "https://www.bilibili.com/", Icon: "bilibili"},
			{Name: "小红书", Username: "", URL: "https://www.xiaohongshu.com/", Icon: "xiaohongshu"},
			{Name: "站酷", Username: "", URL: "https://www.zcool.com.cn/", Icon: "zcool"},
			{Name: "LOFTER", Username: "", URL: "https://www.lofter.com/", Icon: "lofter"},
		},
	}
}

func normalizeHomeConfig(c HomeConfig) HomeConfig {
	if strings.TrimSpace(c.Template) == "" {
		c.Template = "welcome"
	}
	c.Welcome = strings.TrimSpace(c.Welcome)
	if c.Welcome == "" {
		c.Welcome = homeWelcomeDef
	}
	c.Photo = strings.TrimSpace(c.Photo)
	c.Contacts = normalizeHomeContacts(c.Contacts)
	out := make([]HomeSocial, 0, len(c.Links))
	for _, l := range c.Links {
		l.Name = strings.TrimSpace(l.Name)
		l.Username = strings.TrimSpace(l.Username)
		l.URL = strings.TrimSpace(l.URL)
		if l.Name == "" && l.URL == "" && l.Username == "" {
			continue
		}
		if l.Icon == "" || homeSocialIcons[l.Icon] == "" {
			l.Icon = inferHomeIcon(l.Name)
		}
		out = append(out, l)
	}
	c.Links = out
	return c
}

func newHomeStore(dataDir string) *homeStore {
	s := &homeStore{dir: dataDir, cfg: defaultHomeConfig()}
	if b, err := os.ReadFile(filepath.Join(dataDir, "home.json")); err == nil {
		var d homeData
		if json.Unmarshal(b, &d) == nil {
			s.cfg = normalizeHomeConfig(d.Config)
			s.tpls = d.Templates
			s.hasFile = true
		}
	}
	return s
}

func (s *homeStore) persistLocked() error {
	b, err := json.MarshalIndent(homeData{Config: s.cfg, Templates: s.tpls}, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return writeFileAtomic(filepath.Join(s.dir, "home.json"), b, 0o600)
}

func (s *homeStore) config() HomeConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.cfg
	c.Links = append([]HomeSocial(nil), s.cfg.Links...)
	return normalizeHomeConfig(c)
}

func (s *homeStore) update(c HomeConfig) (HomeConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg = c
	if err := s.persistLocked(); err != nil {
		return HomeConfig{}, err
	}
	s.hasFile = true
	out := s.cfg
	out.Links = append([]HomeSocial(nil), s.cfg.Links...)
	return out, nil
}

func (s *homeStore) setPhoto(name string) (HomeConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.cfg.Photo
	s.cfg.Photo = name
	if err := s.persistLocked(); err != nil {
		s.cfg.Photo = old
		return HomeConfig{}, err
	}
	s.hasFile = true
	if old != "" && old != name {
		_ = os.Remove(filepath.Join(s.dir, "uploads", "home", filepath.Base(old)))
	}
	out := s.cfg
	out.Links = append([]HomeSocial(nil), s.cfg.Links...)
	return out, nil
}

func (s *homeStore) templatePath(id string) string {
	return filepath.Join(s.dir, "home-templates", filepath.Base(id)+".html")
}

func (s *homeStore) templateHTML(id string, webFS fs.FS) ([]byte, bool) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, false
	}
	for _, t := range builtinHomeTemplates {
		if t.ID == id && webFS != nil {
			if b, err := fs.ReadFile(webFS, "home-templates/"+id+".html"); err == nil {
				return b, true
			}
		}
	}
	s.mu.Lock()
	found := false
	for _, t := range s.tpls {
		if t.ID == id {
			found = true
			break
		}
	}
	s.mu.Unlock()
	if !found {
		return nil, false
	}
	if b, err := os.ReadFile(s.templatePath(id)); err == nil {
		return b, true
	}
	return nil, false
}

func (s *homeStore) templates() []HomeTemplate {
	out := append([]HomeTemplate(nil), builtinHomeTemplates...)
	s.mu.Lock()
	for _, t := range s.tpls {
		t.Source = "custom"
		out = append(out, t)
	}
	s.mu.Unlock()
	return out
}

func (s *homeStore) createTemplate(name, desc string, html []byte) (HomeTemplate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.tpls) >= maxHomeTpls {
		return HomeTemplate{}, fmt.Errorf("导入的首页模板最多 %d 个", maxHomeTpls)
	}
	id := "ht" + strconv.FormatInt(time.Now().UnixNano(), 36)
	if err := writeFileAtomic(s.templatePath(id), html, 0o600); err != nil {
		return HomeTemplate{}, err
	}
	t := HomeTemplate{ID: id, Name: name, Desc: desc, CreatedAt: nowRFC()}
	s.tpls = append(s.tpls, t)
	s.cfg.Template = id
	if err := s.persistLocked(); err != nil {
		s.tpls = s.tpls[:len(s.tpls)-1]
		_ = os.Remove(s.templatePath(id))
		return HomeTemplate{}, err
	}
	s.hasFile = true
	t.Source = "custom"
	return t, nil
}

func (s *homeStore) removeTemplate(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := -1
	for i, t := range s.tpls {
		if t.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return errors.New("模板不存在")
	}
	prev := append([]HomeTemplate(nil), s.tpls...)
	prevTpl := s.cfg.Template
	s.tpls = append(s.tpls[:idx], s.tpls[idx+1:]...)
	if s.cfg.Template == id {
		s.cfg.Template = "welcome"
	}
	if err := s.persistLocked(); err != nil {
		s.tpls = prev
		s.cfg.Template = prevTpl
		return err
	}
	_ = os.Remove(s.templatePath(id))
	return nil
}

func (s *Server) homePhotoURL(c HomeConfig) string {
	if c.Photo != "" {
		return "/media/home/" + url.PathEscape(c.Photo)
	}
	cfg := s.cfgSnap()
	if cfg.AvatarURL != "" {
		return cfg.AvatarURL
	}
	return "/assets/home-placeholder.svg"
}

func (s *Server) homeConfigView() HomeConfigView {
	c := s.home.config()
	return HomeConfigView{HomeConfig: c, PhotoURL: s.homePhotoURL(c)}
}

func (s *Server) homePublicConfig() HomeConfigView {
	c := s.home.config()
	visible := make([]HomeSocial, 0, len(c.Links))
	for _, l := range c.Links {
		if !l.Hidden {
			visible = append(visible, l)
		}
	}
	c.Links = visible
	return HomeConfigView{HomeConfig: c, PhotoURL: s.homePhotoURL(c)}
}

func homeValidSocialURL(u string) bool {
	u = strings.TrimSpace(u)
	if u == "" {
		return true
	}
	if utf8.RuneCountInString(u) > maxHomeLinkURL {
		return false
	}
	lower := strings.ToLower(u)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "mailto:") || strings.HasPrefix(lower, "tel:") {
		return true
	}
	return strings.HasPrefix(u, "/") && !strings.HasPrefix(u, "//")
}

func validateHomeConfig(c HomeConfig) error {
	if n := utf8.RuneCountInString(c.Welcome); n == 0 || n > maxHomeWelcome {
		return fmt.Errorf("欢迎语不能为空，且不超过 %d 字", maxHomeWelcome)
	}
	ct := c.Contacts
	if utf8.RuneCountInString(ct.Email) > 120 {
		return errors.New("邮箱不超过 120 字")
	}
	if ct.Email != "" && (!strings.Contains(ct.Email, "@") || strings.ContainsAny(ct.Email, " \t\r\n<>")) {
		return errors.New("邮箱格式不正确")
	}
	if utf8.RuneCountInString(ct.Phone) > 40 || utf8.RuneCountInString(ct.Mobile) > 40 {
		return errors.New("电话/手机不超过 40 字")
	}
	if utf8.RuneCountInString(ct.QQ) > 80 {
		return errors.New("QQ 号不超过 80 字")
	}
	if utf8.RuneCountInString(ct.WeChat) > 80 {
		return errors.New("微信号不超过 80 字")
	}
	if len(c.Links) > maxHomeLinks {
		return fmt.Errorf("社交平台最多 %d 条", maxHomeLinks)
	}
	for _, l := range c.Links {
		if utf8.RuneCountInString(l.Name) == 0 || utf8.RuneCountInString(l.Name) > maxHomeLinkName {
			return fmt.Errorf("社交平台名称不能为空，且不超过 %d 字", maxHomeLinkName)
		}
		if utf8.RuneCountInString(l.Username) > maxHomeLinkUser {
			return fmt.Errorf("平台「%s」用户名不超过 %d 字", l.Name, maxHomeLinkUser)
		}
		if !homeValidSocialURL(l.URL) {
			return fmt.Errorf("平台「%s」链接需为 http(s)://、mailto:、tel: 或站内路径", l.Name)
		}
		if _, ok := homeSocialIcons[l.Icon]; !ok {
			return fmt.Errorf("平台「%s」图标不存在：%s", l.Name, l.Icon)
		}
	}
	return nil
}

var homeSocialIcons = map[string]string{
	"link":        `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="9"/><path d="M3 12h18"/><path d="M12 3a14.5 14.5 0 0 1 0 18a14.5 14.5 0 0 1 0-18z"/></svg>`,
	"bilibili":    `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="6" width="18" height="13" rx="3"/><path d="m8 3 2.5 3M16 3l-2.5 3"/><path d="M8.5 11v2.5M15.5 11v2.5"/></svg>`,
	"xiaohongshu": `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><path d="M5 5h14v10a4 4 0 0 1-4 4H9a4 4 0 0 1-4-4z"/><path d="M9 9h6M9 13h4"/><path d="M8 21h8"/></svg>`,
	"zcool":       `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><path d="M4 6h16L9 18h11"/></svg>`,
	"lofter":      `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><path d="M5 4v16h14"/><path d="M9 9h7M9 13h5"/></svg>`,
	"mail":        `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="5" width="18" height="14" rx="2"/><path d="m3 7 9 6 9-6"/></svg>`,
	"wechat":      `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M4 11a6 5 0 0 1 12 0 6 5 0 0 1-12 0z"/><path d="M8 14l-1.5 3L10 15.5"/><circle cx="8" cy="10.5" r=".6" fill="currentColor"/><circle cx="12" cy="10.5" r=".6" fill="currentColor"/><path d="M14 9a5.5 4.5 0 0 1 6 4 5.5 4.5 0 0 1-4 4.3L17.5 20 14.5 18"/></svg>`,
	"github":      `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M9 19c-4 1.5-4-2-6-2.5"/><path d="M15 21v-3.5c0-1 .1-1.4-.5-2 2.8-.3 5.5-1.4 5.5-6a4.6 4.6 0 0 0-1.3-3.2 4.2 4.2 0 0 0-.1-3.2s-1.1-.3-3.5 1.3a12 12 0 0 0-6.2 0C6.5 2.4 5.4 2.7 5.4 2.7a4.2 4.2 0 0 0-.1 3.2A4.6 4.6 0 0 0 4 9.1c0 4.6 2.7 5.7 5.5 6-.6.6-.6 1.2-.5 2V21"/></svg>`,
	"qq":          `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M12 3c3.5 0 5 2.7 5 6 0 1.6.6 2.6 1.5 4 .8 1.3.5 3-1 3-.7 0-1.4-.4-2-.9-.8 1.4-2.2 2.2-3.5 2.2s-2.7-.8-3.5-2.2c-.6.5-1.3.9-2 .9-1.5 0-1.8-1.7-1-3 .9-1.4 1.5-2.4 1.5-4 0-3.3 1.5-6 5-6z"/><path d="M9.5 10.5h.01M14.5 10.5h.01"/></svg>`,
	"weibo":       `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><ellipse cx="10" cy="14" rx="7" ry="5"/><circle cx="9" cy="14" r="2"/><path d="M16 4a5 5 0 0 1 4 4M16 7a2.5 2.5 0 0 1 2 2"/></svg>`,
}

func cleanTelHref(v string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(v) {
		if (r >= '0' && r <= '9') || r == '+' || r == '-' || r == '(' || r == ')' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func homeSocialHTML(c HomeConfig) string {
	var b strings.Builder
	writeLink := func(href, class string, iconID, label, val string) {
		icon := homeSocialIcons[iconID]
		if icon == "" {
			icon = homeSocialIcons["link"]
		}
		lower := strings.ToLower(href)
		target := ""
		if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
			target = ` target="_blank" rel="noopener"`
		}
		b.WriteString(`<a class="` + class + `" href="` + stdhtml.EscapeString(href) + `"` + target + `>` + icon + `<span class="hs-name">` + stdhtml.EscapeString(label) + `</span>`)
		if val != "" {
			b.WriteString(`<span class="hs-val">` + stdhtml.EscapeString(val) + `</span>`)
		}
		b.WriteString(`</a>`)
	}
	writeCopy := func(iconID, label, val string) {
		icon := homeSocialIcons[iconID]
		if icon == "" {
			icon = homeSocialIcons["link"]
		}
		b.WriteString(`<button type="button" class="hs-link hs-copy" data-copy="` + stdhtml.EscapeString(val) + `" title="点击复制">` + icon + `<span class="hs-name">` + stdhtml.EscapeString(label) + `</span><span class="hs-val">` + stdhtml.EscapeString(val) + `</span><span class="hs-copy-tag">复制</span></button>`)
	}
	ct := normalizeHomeContacts(c.Contacts)
	if ct.Email != "" {
		writeLink("mailto:"+ct.Email, "hs-link", "mail", "邮箱", ct.Email)
	}
	if ct.Phone != "" {
		writeLink("tel:"+cleanTelHref(ct.Phone), "hs-link", "phone", "电话", ct.Phone)
	}
	if ct.Mobile != "" {
		writeLink("tel:"+cleanTelHref(ct.Mobile), "hs-link", "mobile", "手机", ct.Mobile)
	}
	if ct.QQ != "" {
		writeCopy("qq", "QQ", ct.QQ)
	}
	if ct.WeChat != "" {
		writeCopy("wechat", "微信", ct.WeChat)
	}
	for _, l := range c.Links {
		if l.Hidden {
			continue
		}
		name := strings.TrimSpace(l.Name)
		if name == "" {
			continue
		}
		icon := homeSocialIcons[l.Icon]
		if icon == "" {
			icon = homeSocialIcons["link"]
		}
		u := strings.TrimSpace(l.URL)
		un := strings.TrimSpace(l.Username)
		if u != "" {
			b.WriteString(`<a class="hs-link" href="` + stdhtml.EscapeString(u) + `" target="_blank" rel="noopener">` + icon + `<span class="hs-name">` + stdhtml.EscapeString(name) + `</span>`)
			if un != "" {
				b.WriteString(`<span class="hs-val">` + stdhtml.EscapeString(un) + `</span>`)
			}
			b.WriteString(`</a>`)
		} else if un != "" {
			b.WriteString(`<span class="hs-link">` + icon + `<span class="hs-name">` + stdhtml.EscapeString(name) + `</span><span class="hs-val">` + stdhtml.EscapeString(un) + `</span></span>`)
		} else {
			b.WriteString(`<span class="hs-link">` + icon + `<span class="hs-name">` + stdhtml.EscapeString(name) + `</span></span>`)
		}
	}
	if b.Len() == 0 {
		return `<span class="hs-empty">暂未设置联系方式</span>`
	}
	return b.String()
}

func renderHomeTemplate(tpl []byte, c HomeConfig, site SiteConfig, photoURL string) []byte {
	owner := strings.TrimSpace(site.Owner)
	if owner == "" {
		owner = "个人主页"
	}
	welcome := strings.TrimSpace(c.Welcome)
	if welcome == "" {
		welcome = homeWelcomeDef
	}
	rep := strings.NewReplacer(
		"{{owner}}", stdhtml.EscapeString(owner),
		"{{welcome}}", stdhtml.EscapeString(welcome),
		"{{tagline}}", stdhtml.EscapeString(strings.TrimSpace(site.Tagline)),
		"{{photo_url}}", stdhtml.EscapeString(photoURL),
		"{{social}}", homeSocialHTML(c),
	)
	return []byte(rep.Replace(string(tpl)))
}

// renderHomePage renders the selected welcome template with tokens replaced.
func (s *Server) renderHomePage(fsys fs.FS) ([]byte, bool) {
	if s.home == nil {
		return nil, false
	}
	c := s.home.config()
	tpl, ok := s.home.templateHTML(c.Template, fsys)
	if !ok {
		c.Template = "welcome"
		tpl, ok = s.home.templateHTML("welcome", fsys)
		if !ok {
			return nil, false
		}
	}
	photoURL := s.homePhotoURL(c)
	site := s.cfgSnap()
	return renderHomeTemplate(tpl, c, site, photoURL), true
}

// --- admin API ---

func (s *Server) handleGetHome(w http.ResponseWriter, _ *http.Request) {
	if s.home == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "config": s.homeConfigView(), "templates": s.home.templates()})
}

type homeUpdateRequest struct {
	Template string       `json:"template"`
	Welcome  string       `json:"welcome"`
	Contacts HomeContacts `json:"contacts"`
	Links    []HomeSocial `json:"links"`
}

func (s *Server) handleUpdateHome(w http.ResponseWriter, r *http.Request) {
	if s.home == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
	var req homeUpdateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式不正确"})
		return
	}
	req.Template = strings.TrimSpace(req.Template)
	if req.Template == "" {
		req.Template = "welcome"
	}
	if _, ok := s.home.templateHTML(req.Template, s.cfg.WebFS); !ok {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "首页模板不存在"})
		return
	}
	links := make([]HomeSocial, 0, len(req.Links))
	for _, l := range req.Links {
		l.Name = strings.TrimSpace(l.Name)
		l.Username = strings.TrimSpace(l.Username)
		l.URL = strings.TrimSpace(l.URL)
		l.Icon = strings.TrimSpace(l.Icon)
		if l.Name == "" && l.URL == "" && l.Username == "" {
			continue
		}
		if l.Icon == "" || homeSocialIcons[l.Icon] == "" {
			l.Icon = inferHomeIcon(l.Name)
		}
		links = append(links, l)
	}
	cur := s.home.config()
	c := HomeConfig{Template: req.Template, Welcome: strings.TrimSpace(req.Welcome), Photo: cur.Photo, Contacts: normalizeHomeContacts(req.Contacts), Links: links}
	if err := validateHomeConfig(c); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	c = normalizeHomeConfig(c)
	if _, err := s.home.update(c); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "保存首页配置失败：" + err.Error()})
		return
	}
	s.notifySiteChanged()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "config": s.homeConfigView(), "templates": s.home.templates()})
}

func (s *Server) notifySiteChanged() {}

func (s *Server) handleHomePhotoUpload(w http.ResponseWriter, r *http.Request) {
	if s.home == nil || s.cfg.DataDir == "" {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 9<<20)
	if err := r.ParseMultipartForm(9 << 20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "上传失败或图片过大（上限 8 MB）"})
		return
	}
	file, _, err := r.FormFile("file")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "缺少文件字段 file"})
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, 8<<20+1))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "读取图片失败"})
		return
	}
	if len(data) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "文件为空"})
		return
	}
	if len(data) > 8<<20 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "照片不能超过 8 MB"})
		return
	}
	exts := map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/webp": ".webp"}
	ext := exts[http.DetectContentType(data)]
	if ext == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "照片只支持 PNG / JPEG / WebP"})
		return
	}
	// Keep the original bytes untouched (only the filename changes per upload so
	// the immutable cache URL is unique). Compression/resizing was tried and
	// reverted: it made photos blurry, and immutable caching already makes
	// repeat views free.
	name := fmt.Sprintf("home-%d%s", time.Now().UnixNano(), ext)
	if err := writeFileAtomic(filepath.Join(s.cfg.DataDir, "uploads", "home", name), data, 0o600); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "保存照片失败：" + err.Error()})
		return
	}
	if _, err := s.home.setPhoto(name); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "保存首页配置失败：" + err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "config": s.homeConfigView()})
}

func (s *Server) handleHomePhotoDelete(w http.ResponseWriter, _ *http.Request) {
	if s.home == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	if _, err := s.home.setPhoto(""); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "清除照片失败：" + err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "config": s.homeConfigView()})
}

func (s *Server) handleHomePhotoMedia(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if s.cfg.DataDir == "" || !homePhotoNameRe.MatchString(name) {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(filepath.Join(s.cfg.DataDir, "uploads", "home", name))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	if ct := mime.TypeByExtension(filepath.Ext(name)); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	http.ServeContent(w, r, name, info.ModTime(), f)
}

func (s *Server) handleHomeTemplateUpload(w http.ResponseWriter, r *http.Request) {
	if s.home == nil {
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
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "首页模板只支持 HTML 文件（.html / .htm）"})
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
	if utf8.RuneCountInString(desc) > 60 {
		desc = string([]rune(desc)[:60])
	}
	tpl, err := s.home.createTemplate(name, desc, data)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "导入失败：" + err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "template": tpl, "config": s.homeConfigView(), "templates": s.home.templates()})
}

func (s *Server) handleHomeTemplateDelete(w http.ResponseWriter, r *http.Request) {
	if s.home == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	id := r.PathValue("id")
	if err := s.home.removeTemplate(id); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "config": s.homeConfigView(), "templates": s.home.templates()})
}

func (s *Server) handleHomeTemplatePreview(w http.ResponseWriter, r *http.Request) {
	if s.home == nil {
		http.NotFound(w, r)
		return
	}
	tpl, ok := s.home.templateHTML(r.PathValue("id"), s.cfg.WebFS)
	if !ok {
		http.NotFound(w, r)
		return
	}
	c := s.home.config()
	out := renderHomeTemplate(tpl, c, s.cfgSnap(), s.homePhotoURL(c))
	// Preview with the same unified navigation / title / config injection as the
	// real homepage, so template cards preview the true integrated look.
	out = s.transformHTML("index.html", out)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	// Preview HTML may come from an imported template: sandbox it even when
	// opened top-level (the admin iframe also carries the sandbox attribute).
	w.Header().Set("Content-Security-Policy", "sandbox allow-same-origin")
	_, _ = w.Write(out)
}
