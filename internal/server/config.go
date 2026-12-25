package server

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Module describes one entry of the default (built-in) side navigation. The
// set of keys is fixed (resume/portfolio/certs/kb); order, label, href and
// visibility are managed from the admin console.
type Module struct {
	Key     string `json:"key"`
	Label   string `json:"label"`
	Href    string `json:"href"`
	Enabled bool   `json:"enabled"`
}

// DockLink is a user-added dock entry that links out to another site.
// It renders after the built-in modules; at most 5 entries are allowed.
type DockLink struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Href    string `json:"href"`
	Icon    string `json:"icon,omitempty"`
	Enabled bool   `json:"enabled"`
}

// SiteConfig is the deployer-supplied identity and module config of the site
// (data/site.config.json). Templates ship with no personal data baked in.
type SiteConfig struct {
	Owner       string     `json:"owner"`
	Badge       string     `json:"badge"`
	Avatar      string     `json:"avatar"` // "" = text badge, "preset:01".."preset:10", "upload:<file>"
	Title       string     `json:"title"`
	Tagline     string     `json:"tagline"`
	Description string     `json:"description,omitempty"`
	PrintTitle  string     `json:"printTitle,omitempty"`
	Modules     []Module   `json:"modules"`
	Dock        []DockLink `json:"dock"`

	// Derived at runtime, never persisted.
	AvatarURL string `json:"avatarUrl,omitempty"`
	BadgeText string `json:"badgeText,omitempty"`
}

var allowedModuleKeys = map[string]bool{
	"home": true, "resume": true, "portfolio": true, "certs": true, "kb": true, "guestbook": true,
}

// DefaultModules returns the built-in modules in their default order.
func DefaultModules() []Module {
	return []Module{
		{Key: "home", Label: "首页", Href: "index.html", Enabled: true},
		{Key: "resume", Label: "简历", Href: "resume.html", Enabled: true},
		{Key: "portfolio", Label: "作品集", Href: "portfolio.html", Enabled: true},
		{Key: "certs", Label: "证书", Href: "certs.html", Enabled: true},
		{Key: "kb", Label: "知识库", Href: "kb.html", Enabled: true},
		{Key: "guestbook", Label: "留言板", Href: "guestbook.html", Enabled: true},
	}
}

// CanonicalModule returns the fixed label/href for a built-in module key.
// Built-in module names are not user editable.
func CanonicalModule(key string) (label, href string, ok bool) {
	switch key {
	case "home":
		return "首页", "index.html", true
	case "resume":
		return "简历", "resume.html", true
	case "portfolio":
		return "作品集", "portfolio.html", true
	case "certs":
		return "证书", "certs.html", true
	case "kb":
		return "知识库", "kb.html", true
	case "guestbook":
		return "留言板", "guestbook.html", true
	}
	return "", "", false
}

// NormalizeSiteConfig fills defaults and clones slices. Identity text fields
// (owner, tagline, description) are kept exactly as configured: empty stays
// empty, so clearing a field in the admin console really clears it.
func NormalizeSiteConfig(c SiteConfig) SiteConfig {
	out := c
	if strings.TrimSpace(out.Title) == "" {
		out.Title = "个人主页"
	}
	out.Modules = append([]Module(nil), c.Modules...)
	if len(out.Modules) == 0 {
		out.Modules = DefaultModules()
	}
	hasHome := false
	for i := range out.Modules {
		// Legacy configs pointed the resume module at index.html (the old
		// resume-first homepage). The resume page now lives at resume.html
		// and index.html is the landing home page.
		if out.Modules[i].Key == "resume" {
			if h := strings.TrimSpace(out.Modules[i].Href); h == "" || h == "index.html" || h == "/index.html" {
				out.Modules[i].Href = "resume.html"
			}
		}
		if out.Modules[i].Key == "home" {
			hasHome = true
			out.Modules[i].Href = "index.html"
		}
	}
	if !hasHome {
		out.Modules = append([]Module{{Key: "home", Label: "首页", Href: "index.html", Enabled: true}}, out.Modules...)
	}
	// Make sure every built-in module exists in older saved configs (e.g. a
	// config saved before the guestbook module was added gets it appended,
	// preserving the user's order and enabled state for existing modules).
	haveMod := map[string]bool{}
	for _, m := range out.Modules {
		haveMod[m.Key] = true
	}
	for _, dm := range DefaultModules() {
		if !haveMod[dm.Key] {
			out.Modules = append(out.Modules, dm)
			haveMod[dm.Key] = true
		}
	}
	out.Dock = append([]DockLink(nil), c.Dock...)
	if out.Dock == nil {
		out.Dock = []DockLink{}
	}
	for i := range out.Dock {
		if out.Dock[i].Icon == "" || dockIconByID[out.Dock[i].Icon] == "" {
			out.Dock[i].Icon = defaultDockIcon
		}
	}
	if strings.TrimSpace(out.Avatar) == "" {
		out.Avatar = ""
	}
	// Derived fields must never be persisted.
	out.AvatarURL = ""
	out.BadgeText = ""
	return out
}

// demoConfig is the out-of-the-box template identity used only when no
// config file exists yet. Once the file exists, empty fields stay empty.
func demoConfig() SiteConfig {
	return NormalizeSiteConfig(SiteConfig{
		Owner:      "张三",
		Title:      "张三 · 个人主页",
		Tagline:    "个人主页",
		PrintTitle: "张三-简历",
		Modules:    DefaultModules(),
		Dock: []DockLink{
			{ID: "github", Label: "GitHub", Href: "https://github.com/Lether1994", Icon: "code", Enabled: true},
		},
	})
}

// LoadSiteConfig reads path; a missing file yields the generic 张三 demo
// identity so a fresh template run shows the finished look with no real
// personal data.
func LoadSiteConfig(path string) (SiteConfig, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return demoConfig(), nil
		}
		return demoConfig(), err
	}
	var cfg SiteConfig
	if err := json.Unmarshal(b, &cfg); err != nil {
		return demoConfig(), err
	}
	return NormalizeSiteConfig(cfg), nil
}

// SaveSiteConfig writes cfg atomically (temp file + rename) as pretty JSON.
func SaveSiteConfig(path string, cfg SiteConfig) error {
	b, err := json.MarshalIndent(NormalizeSiteConfig(cfg), "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return writeFileAtomic(path, b, 0o600)
}

// DeriveAvatar resolves the configured avatar into an image URL (if any) and
// the text shown when no image is used. Rule: empty badge -> first rune of
// owner, else "·". Preset ids 01..10 map to /assets/avatars/avatarNN.svg.
func DeriveAvatar(c SiteConfig) (avatarURL, badgeText string) {
	av := strings.TrimSpace(c.Avatar)
	if strings.HasPrefix(av, "preset:") {
		id := strings.TrimPrefix(av, "preset:")
		if presetAvatarRe.MatchString(id) {
			return "/assets/avatars/avatar" + id + ".svg", ""
		}
	}
	if strings.HasPrefix(av, "upload:") {
		name := strings.TrimPrefix(av, "upload:")
		if uploadNameRe.MatchString(name) {
			return "/media/avatars/" + name, ""
		}
	}
	badge := strings.TrimSpace(c.Badge)
	if badge == "" {
		badge = firstRune(strings.TrimSpace(c.Owner))
	}
	if badge == "" {
		badge = "·"
	}
	return "", badge
}

func firstRune(s string) string {
	for _, r := range s {
		return string(r)
	}
	return ""
}

var (
	presetAvatarRe = regexp.MustCompile(`^(0[1-9]|10)$`)
	uploadNameRe   = regexp.MustCompile(`^avatar-[0-9]{10,20}\.(png|jpg|webp)$`)
)

// ValidateGeneral checks the general (identity) settings.
func ValidateGeneral(g SiteConfig) error {
	if n := utf8.RuneCountInString(strings.TrimSpace(g.Title)); n == 0 || n > 80 {
		return errors.New("站点标题不能为空，且不超过 80 字")
	}
	if utf8.RuneCountInString(g.Owner) > 40 {
		return errors.New("称呼不超过 40 字")
	}
	if utf8.RuneCountInString(g.Badge) > 4 {
		return errors.New("文字徽标不超过 4 字")
	}
	if utf8.RuneCountInString(g.Tagline) > 60 {
		return errors.New("副标题不超过 60 字")
	}
	if utf8.RuneCountInString(g.Description) > 300 {
		return errors.New("站点描述不超过 300 字")
	}
	if utf8.RuneCountInString(g.PrintTitle) > 100 {
		return errors.New("打印文件名不超过 100 字")
	}
	av := strings.TrimSpace(g.Avatar)
	if av != "" {
		if strings.HasPrefix(av, "preset:") {
			if !presetAvatarRe.MatchString(strings.TrimPrefix(av, "preset:")) {
				return errors.New("头像预设编号只能是 01–10")
			}
		} else if strings.HasPrefix(av, "upload:") {
			if !uploadNameRe.MatchString(strings.TrimPrefix(av, "upload:")) {
				return errors.New("上传头像文件名不合法")
			}
		} else {
			return errors.New("头像设置不合法")
		}
	}
	return nil
}

var hrefRe = regexp.MustCompile(`^/?[A-Za-z0-9][A-Za-z0-9._/-]{0,119}$`)
var dockIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

func validHref(href string) bool {
	if !hrefRe.MatchString(href) {
		return false
	}
	if strings.Contains(href, "..") || strings.Contains(href, "//") {
		return false
	}
	low := strings.ToLower(href)
	return !strings.HasPrefix(low, "javascript:") && !strings.HasPrefix(low, "data:")
}

// validDockHref allows a site-relative path or an absolute http(s) URL.
func validDockHref(href string) bool {
	href = strings.TrimSpace(href)
	if href == "" || len(href) > 300 {
		return false
	}
	if validHref(href) {
		return true
	}
	if strings.HasPrefix(href, "https://") || strings.HasPrefix(href, "http://") {
		rest := href[strings.Index(href, "://")+3:]
		if i := strings.IndexAny(rest, "/?#"); i >= 0 {
			rest = rest[:i]
		}
		return rest != "" && !strings.ContainsAny(rest, " \t\r\n\"'<>")
	}
	return false
}

// ValidateModules checks the built-in module list: exactly the fixed built-in keys,
// each once, with a non-empty label and a safe relative href.
func ValidateModules(mods []Module) error {
	if len(mods) != len(allowedModuleKeys) {
		return errors.New("默认模块数量固定为 6 个（首页/简历/作品集/证书/知识库/留言板）")
	}
	seen := map[string]bool{}
	for _, m := range mods {
		if !allowedModuleKeys[m.Key] {
			return errors.New("未知的模块标识：" + m.Key)
		}
		if seen[m.Key] {
			return errors.New("模块重复：" + m.Key)
		}
		seen[m.Key] = true
		if n := utf8.RuneCountInString(strings.TrimSpace(m.Label)); n == 0 || n > 20 {
			return errors.New("模块名称不能为空，且不超过 20 字")
		}
		if !validHref(strings.TrimSpace(m.Href)) {
			return errors.New("默认模块链接只允许站内相对路径，如 index.html 或 /resume.html")
		}
	}
	return nil
}

// ValidateDock checks user-added dock links. At most 5 entries; icon must be
// one of the built-in icon ids (empty is normalized to the default globe).
func ValidateDock(dock []DockLink) error {
	if len(dock) > 5 {
		return errors.New("Dock 接入最多 5 个")
	}
	seenID := map[string]bool{}
	seenLabel := map[string]bool{}
	for _, d := range dock {
		id := strings.TrimSpace(d.ID)
		if !dockIDRe.MatchString(id) {
			return errors.New("Dock 条目标识不合法")
		}
		if seenID[id] {
			return errors.New("Dock 条目标识重复：" + id)
		}
		seenID[id] = true
		label := strings.TrimSpace(d.Label)
		if n := utf8.RuneCountInString(label); n == 0 || n > 20 {
			return errors.New("Dock 名称不能为空，且不超过 20 字")
		}
		if seenLabel[label] {
			return errors.New("Dock 名称重复：" + label)
		}
		seenLabel[label] = true
		if !validDockHref(d.Href) {
			return errors.New("Dock 链接需要是 http(s) 网址或站内相对路径：" + d.Href)
		}
		if d.Icon != "" && dockIconByID[d.Icon] == "" {
			return errors.New("Dock 图标不存在：" + d.Icon)
		}
	}
	return nil
}

// writeFileAtomic writes data to a temp file in the target directory, closes
// it, then renames over path.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+"-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	cleanup := func() { _ = os.Remove(name) }
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	// Best effort: some bind mounts (e.g. Windows drives under WSL) refuse
	// chmod; CreateTemp already created the file 0600, so ignore EPERM.
	_ = os.Chmod(name, perm)
	if err := os.Rename(name, path); err != nil {
		cleanup()
		return err
	}
	return nil
}

// AdminHashFile is the on-disk shape of data/admin.json (only written after
// the password is changed in the admin console).
type AdminHashFile struct {
	PasswordHash string `json:"password_hash"`
	// SessionEpoch is bumped on every password change; session tokens carry the
	// epoch they were issued under, so older tokens stop verifying (also after
	// a restart) without needing a server-side session store.
	SessionEpoch uint64 `json:"session_epoch,omitempty"`
}

// LoadAdminState reads data/admin.json (hash + session epoch) if present.
func LoadAdminState(path string) (hash string, epoch uint64, fromFile bool, err error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", 0, false, nil
		}
		return "", 0, false, err
	}
	var f AdminHashFile
	if err := json.Unmarshal(b, &f); err != nil {
		return "", 0, false, err
	}
	if strings.TrimSpace(f.PasswordHash) == "" {
		return "", 0, false, errors.New("admin.json: empty password_hash")
	}
	return f.PasswordHash, f.SessionEpoch, true, nil
}

// LoadAdminHash reads data/admin.json's password hash if present.
func LoadAdminHash(path string) (string, bool, error) {
	hash, _, ok, err := LoadAdminState(path)
	return hash, ok, err
}

// SaveAdminState writes data/admin.json atomically (0600).
func SaveAdminState(path, hash string, epoch uint64) error {
	b, err := json.MarshalIndent(AdminHashFile{PasswordHash: hash, SessionEpoch: epoch}, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return writeFileAtomic(path, b, 0o600)
}
