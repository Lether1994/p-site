package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Resume is one uploaded or edited resume. Every resume keeps a version
// history under versions/: HTML saves append a snapshot, and PDF/DOC/DOCX
// replacements append a new uploaded file version.
type Resume struct {
	ID             string          `json:"id"`
	Name           string          `json:"name"`
	OrigName       string          `json:"origName,omitempty"`
	Type           string          `json:"type"` // html | pdf | doc | docx
	Size           int64           `json:"size"`
	Active         bool            `json:"active"`
	CreatedAt      string          `json:"createdAt"`
	UpdatedAt      string          `json:"updatedAt"`
	CurrentVersion int             `json:"currentVersion,omitempty"`
	Versions       []ResumeVersion `json:"versions,omitempty"`
	TemplateID     string          `json:"templateId,omitempty"`
	PreviewReady   bool            `json:"previewReady,omitempty"`
}

// ResumeVersion is one snapshot of a resume (HTML save or replacement file).
type ResumeVersion struct {
	V       int    `json:"v"`
	File    string `json:"file"`
	Size    int64  `json:"size"`
	SavedAt string `json:"savedAt"`
}

const maxResumeVersions = 10

type resumeStore struct {
	mu  sync.Mutex
	dir string // <DataDir>/resumes
	in  struct {
		Resumes []Resume `json:"resumes"`
	}
}

func newResumeStore(dataDir string, webFS fs.FS, seedSamples bool) *resumeStore {
	s := &resumeStore{dir: filepath.Join(dataDir, "resumes")}
	if b, err := os.ReadFile(filepath.Join(s.dir, "index.json")); err == nil {
		var in struct {
			Resumes []Resume `json:"resumes"`
		}
		if json.Unmarshal(b, &in) == nil {
			s.in.Resumes = in.Resumes
		}
	} else if os.IsNotExist(err) && seedSamples {
		s.seedSamplesLocked(webFS)
	}
	return s
}

// seedSamplesLocked creates a first-run active HTML resume from the built-in
// classic template so a fresh deployment shows a real sample resume (instead
// of the old placeholder page). Deleting data/resumes/index.json reseeds it.
func (s *resumeStore) seedSamplesLocked(webFS fs.FS) {
	if webFS == nil {
		return
	}
	html, err := fs.ReadFile(webFS, "resume-templates/classic.html")
	if err != nil || len(html) == 0 {
		return
	}
	html = bytes.Replace(html, []byte("<title>张三 · 个人主页</title>"), []byte("<title>示例简历 · 张三</title>"), 1)
	if err := os.MkdirAll(s.versDir(), 0o700); err != nil {
		return
	}
	id := "r-sample-resume"
	rel := filepath.ToSlash(filepath.Join("versions", id+"-v1.html"))
	if err := writeFileAtomic(filepath.Join(s.versDir(), id+"-v1.html"), html, 0o600); err != nil {
		return
	}
	now := nowRFC()
	s.in.Resumes = []Resume{{
		ID: id, Name: "示例简历 · 张三", Type: "html", Size: int64(len(html)), Active: true,
		CreatedAt: now, UpdatedAt: now, CurrentVersion: 1,
		Versions:   []ResumeVersion{{V: 1, File: rel, Size: int64(len(html)), SavedAt: now}},
		TemplateID: "classic",
	}}
	if err := s.persistLocked(); err != nil {
		s.in.Resumes = nil
	}
}

func (s *resumeStore) indexPath() string { return filepath.Join(s.dir, "index.json") }
func (s *resumeStore) filesDir() string  { return filepath.Join(s.dir, "files") }
func (s *resumeStore) versDir() string   { return filepath.Join(s.dir, "versions") }

func (s *resumeStore) persistLocked() error {
	b, err := json.MarshalIndent(struct {
		Resumes []Resume `json:"resumes"`
	}{Resumes: s.in.Resumes}, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return writeFileAtomic(s.indexPath(), b, 0o600)
}

func newResumeID() string {
	return "r" + strconv.FormatInt(time.Now().UnixNano(), 36)
}

func nowRFC() string { return time.Now().Format(time.RFC3339) }

// findLocked returns index or -1.
func (s *resumeStore) findLocked(id string) int {
	for i := range s.in.Resumes {
		if s.in.Resumes[i].ID == id {
			return i
		}
	}
	return -1
}

func (s *resumeStore) list() []Resume {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := append([]Resume(nil), s.in.Resumes...)
	if out == nil {
		out = []Resume{}
	}
	return out
}

func (s *resumeStore) get(id string) (Resume, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := s.findLocked(id); i >= 0 {
		return s.in.Resumes[i], true
	}
	return Resume{}, false
}

func (s *resumeStore) active() (Resume, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.in.Resumes {
		if r.Active {
			return r, true
		}
	}
	return Resume{}, false
}

// createHTML creates a new HTML resume (from upload or editor template) with
// version v1. The template itself is never modified: only the copy is written.
func (s *resumeStore) createHTML(name, origName, templateID string, html []byte) (Resume, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := newResumeID()
	rel := filepath.ToSlash(filepath.Join("versions", id+"-v1.html"))
	if err := writeFileAtomic(filepath.Join(s.versDir(), id+"-v1.html"), html, 0o600); err != nil {
		return Resume{}, err
	}
	now := nowRFC()
	r := Resume{
		ID: id, Name: name, OrigName: origName, Type: "html", Size: int64(len(html)),
		CreatedAt: now, UpdatedAt: now, CurrentVersion: 1,
		Versions:   []ResumeVersion{{V: 1, File: rel, Size: int64(len(html)), SavedAt: now}},
		TemplateID: templateID,
	}
	s.in.Resumes = append(s.in.Resumes, r)
	if err := s.persistLocked(); err != nil {
		return Resume{}, err
	}
	return r, nil
}

func (s *resumeStore) createBinary(name, origName, typ string, data []byte) (Resume, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := newResumeID()
	ext := "." + typ
	fname := id + "-v1" + ext
	if err := writeFileAtomic(filepath.Join(s.versDir(), fname), data, 0o600); err != nil {
		return Resume{}, err
	}
	now := nowRFC()
	r := Resume{
		ID: id, Name: name, OrigName: origName, Type: typ, Size: int64(len(data)),
		CreatedAt: now, UpdatedAt: now, CurrentVersion: 1,
		Versions: []ResumeVersion{{V: 1, File: filepath.ToSlash(filepath.Join("versions", fname)), Size: int64(len(data)), SavedAt: now}},
	}
	s.in.Resumes = append(s.in.Resumes, r)
	if err := s.persistLocked(); err != nil {
		return Resume{}, err
	}
	return r, nil
}

// replaceBinary appends a newly uploaded file as the next version of a
// PDF/DOC/DOCX resume (the edit loop: download -> edit locally -> re-upload).
// PDF stays PDF; DOC and DOCX may be switched between each other.
func (s *resumeStore) replaceBinary(id, newTyp, origName string, data []byte) (Resume, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.findLocked(id)
	if i < 0 {
		return Resume{}, errors.New("简历不存在")
	}
	r := &s.in.Resumes[i]
	if r.Type == "html" {
		return Resume{}, errors.New("HTML 简历请在简历编辑里修改保存")
	}
	if r.Type == "pdf" && newTyp != "pdf" {
		return Resume{}, errors.New("PDF 简历只能更新 PDF 文件")
	}
	if (r.Type == "doc" || r.Type == "docx") && newTyp != "doc" && newTyp != "docx" {
		return Resume{}, errors.New("Word 简历只能更新 DOC / DOCX 文件")
	}
	next := r.CurrentVersion + 1
	for _, v := range r.Versions {
		if v.V >= next {
			next = v.V + 1
		}
	}
	fname := fmt.Sprintf("%s-v%d.%s", r.ID, next, newTyp)
	if err := writeFileAtomic(filepath.Join(s.versDir(), fname), data, 0o600); err != nil {
		return Resume{}, err
	}
	now := nowRFC()
	r.Versions = append(r.Versions, ResumeVersion{
		V: next, File: filepath.ToSlash(filepath.Join("versions", fname)), Size: int64(len(data)), SavedAt: now,
	})
	if len(r.Versions) > maxResumeVersions {
		drop := r.Versions[:len(r.Versions)-maxResumeVersions]
		r.Versions = r.Versions[len(r.Versions)-maxResumeVersions:]
		for _, d := range drop {
			_ = os.Remove(filepath.Join(s.dir, filepath.FromSlash(d.File)))
		}
	}
	r.CurrentVersion = next
	r.Type = newTyp
	r.OrigName = origName
	r.Size = int64(len(data))
	r.UpdatedAt = now
	if err := s.persistLocked(); err != nil {
		return Resume{}, err
	}
	return *r, nil
}

func (s *resumeStore) saveVersion(id string, html []byte) (Resume, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.findLocked(id)
	if i < 0 {
		return Resume{}, errors.New("简历不存在")
	}
	r := &s.in.Resumes[i]
	if r.Type != "html" {
		return Resume{}, errors.New("只有 HTML 简历可以编辑保存")
	}
	next := r.CurrentVersion + 1
	for _, v := range r.Versions {
		if v.V >= next {
			next = v.V + 1
		}
	}
	fname := fmt.Sprintf("%s-v%d.html", r.ID, next)
	if err := writeFileAtomic(filepath.Join(s.versDir(), fname), html, 0o600); err != nil {
		return Resume{}, err
	}
	now := nowRFC()
	r.Versions = append(r.Versions, ResumeVersion{
		V: next, File: filepath.ToSlash(filepath.Join("versions", fname)), Size: int64(len(html)), SavedAt: now,
	})
	// Trim oldest versions beyond the cap.
	if len(r.Versions) > maxResumeVersions {
		drop := r.Versions[:len(r.Versions)-maxResumeVersions]
		r.Versions = r.Versions[len(r.Versions)-maxResumeVersions:]
		for _, d := range drop {
			_ = os.Remove(filepath.Join(s.dir, filepath.FromSlash(d.File)))
		}
	}
	r.CurrentVersion = next
	r.Size = int64(len(html))
	r.UpdatedAt = now
	if err := s.persistLocked(); err != nil {
		return Resume{}, err
	}
	return *r, nil
}

func (s *resumeStore) restoreVersion(id string, v int) (Resume, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.findLocked(id)
	if i < 0 {
		return Resume{}, errors.New("简历不存在")
	}
	r := &s.in.Resumes[i]
	found := false
	for _, ver := range r.Versions {
		if ver.V == v {
			found = true
			break
		}
	}
	if !found {
		return Resume{}, errors.New("版本不存在")
	}
	r.CurrentVersion = v
	if r.Type != "html" {
		for _, ver := range r.Versions {
			if ver.V == v {
				r.Size = ver.Size
				if ext := filepath.Ext(ver.File); ext != "" {
					r.Type = strings.TrimPrefix(ext, ".")
				}
				break
			}
		}
	}
	r.UpdatedAt = nowRFC()
	if err := s.persistLocked(); err != nil {
		return Resume{}, err
	}
	return *r, nil
}

func (s *resumeStore) rename(id, name string) (Resume, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.findLocked(id)
	if i < 0 {
		return Resume{}, errors.New("简历不存在")
	}
	s.in.Resumes[i].Name = name
	s.in.Resumes[i].UpdatedAt = nowRFC()
	if err := s.persistLocked(); err != nil {
		return Resume{}, err
	}
	return s.in.Resumes[i], nil
}

// activate marks id active and clears the flag on all others. Returns the
// activated resume.
func (s *resumeStore) activate(id string) (Resume, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.findLocked(id)
	if i < 0 {
		return Resume{}, errors.New("简历不存在")
	}
	for j := range s.in.Resumes {
		s.in.Resumes[j].Active = j == i
	}
	s.in.Resumes[i].UpdatedAt = nowRFC()
	if err := s.persistLocked(); err != nil {
		return Resume{}, err
	}
	return s.in.Resumes[i], nil
}

func (s *resumeStore) remove(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.findLocked(id)
	if i < 0 {
		return errors.New("简历不存在")
	}
	r := s.in.Resumes[i]
	// Best-effort removal of stored files (all versions + legacy files/).
	for _, v := range r.Versions {
		_ = os.Remove(filepath.Join(s.dir, filepath.FromSlash(v.File)))
	}
	if r.Type != "html" {
		_ = os.Remove(filepath.Join(s.filesDir(), r.ID+"."+r.Type))
	}
	_ = os.RemoveAll(filepath.Join(filepath.Dir(s.dir), resumePreviewDirName, filepath.Base(r.ID)))
	s.in.Resumes = append(s.in.Resumes[:i], s.in.Resumes[i+1:]...)
	return s.persistLocked()
}

// content returns the current displayable bytes of a resume.
func (s *resumeStore) content(r Resume) ([]byte, error) {
	if len(r.Versions) > 0 {
		return s.versionBytes(r, r.CurrentVersion)
	}
	// Legacy fallback for binary uploads created before versioning existed.
	if r.Type != "html" {
		if b, err := os.ReadFile(filepath.Join(s.filesDir(), r.ID+"."+r.Type)); err == nil {
			return b, nil
		}
	}
	return nil, errors.New("内容不存在")
}

func (s *resumeStore) versionBytes(r Resume, v int) ([]byte, error) {
	for _, ver := range r.Versions {
		if ver.V == v {
			return os.ReadFile(filepath.Join(s.dir, filepath.FromSlash(ver.File)))
		}
	}
	return nil, errors.New("版本不存在")
}

// templateFS returns the embedded resume template directory (web/resume-templates).
func resumeTemplates(webFS fs.FS) ([]ResumeTemplate, fs.FS, error) {
	sub, err := fs.Sub(webFS, "resume-templates")
	if err != nil {
		return nil, nil, err
	}
	defs := []ResumeTemplate{
		{ID: "classic", Name: "经典单页", Desc: "深蓝头部 + 单栏正文，适合一页纸简历。", Source: "builtin"},
		{ID: "minimal", Name: "简约单栏", Desc: "白底黑字、克制的留白，打印友好。", Source: "builtin"},
		{ID: "sidebar", Name: "双栏侧栏", Desc: "左侧深色信息栏 + 右侧正文，信息分区清晰。", Source: "builtin"},
	}
	for i := range defs {
		defs[i].File = defs[i].ID + ".html"
		if _, err := fs.Stat(sub, defs[i].File); err != nil {
			// Skip templates whose files are missing.
			defs[i].File = ""
		}
	}
	out := defs[:0]
	for _, d := range defs {
		if d.File != "" {
			out = append(out, d)
		}
	}
	return out, sub, nil
}

// ResumeTemplate describes one editor template: either a built-in read-only
// template or a user-uploaded custom template (Source = "custom").
type ResumeTemplate struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Desc   string `json:"desc"`
	Source string `json:"source"` // builtin | custom
	Hidden bool   `json:"hidden,omitempty"`
	File   string `json:"-"`
}

// validResumeExt maps an upload extension to a resume type.
func resumeTypeFromFilename(name string) (typ, base string, ok bool) {
	ext := strings.ToLower(filepath.Ext(name))
	base = strings.TrimSuffix(name, filepath.Ext(name))
	switch ext {
	case ".html", ".htm":
		return "html", base, true
	case ".pdf":
		return "pdf", base, true
	case ".doc":
		return "doc", base, true
	case ".docx":
		return "docx", base, true
	}
	return "", base, false
}

// ---------- user-uploaded resume templates ----------

const maxUserTemplates = 12

// UserTemplate is a custom HTML template uploaded from the admin console.
type UserTemplate struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Desc      string `json:"desc,omitempty"`
	Size      int64  `json:"size"`
	CreatedAt string `json:"createdAt"`
}

type templateStore struct {
	mu  sync.Mutex
	dir string // <DataDir>/resume-templates
	in  struct {
		Templates      []UserTemplate `json:"templates"`
		HiddenBuiltins []string       `json:"hiddenBuiltins,omitempty"`
	}
}

func newTemplateStore(dataDir string) *templateStore {
	s := &templateStore{dir: filepath.Join(dataDir, "resume-templates")}
	if b, err := os.ReadFile(filepath.Join(s.dir, "index.json")); err == nil {
		var in struct {
			Templates      []UserTemplate `json:"templates"`
			HiddenBuiltins []string       `json:"hiddenBuiltins"`
		}
		if json.Unmarshal(b, &in) == nil {
			s.in.Templates = in.Templates
			s.in.HiddenBuiltins = in.HiddenBuiltins
		}
	}
	return s
}

func (s *templateStore) persistLocked() error {
	b, err := json.MarshalIndent(struct {
		Templates      []UserTemplate `json:"templates"`
		HiddenBuiltins []string       `json:"hiddenBuiltins,omitempty"`
	}{Templates: s.in.Templates, HiddenBuiltins: s.in.HiddenBuiltins}, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return writeFileAtomic(filepath.Join(s.dir, "index.json"), b, 0o600)
}

func (s *templateStore) list() []UserTemplate {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := append([]UserTemplate(nil), s.in.Templates...)
	if out == nil {
		out = []UserTemplate{}
	}
	return out
}

func (s *templateStore) get(id string) (UserTemplate, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.in.Templates {
		if t.ID == id {
			return t, true
		}
	}
	return UserTemplate{}, false
}

func (s *templateStore) create(name, desc string, html []byte) (UserTemplate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.in.Templates) >= maxUserTemplates {
		return UserTemplate{}, errors.New("自定义模板最多 12 个")
	}
	id := "tpl" + strconv.FormatInt(time.Now().UnixNano(), 36)
	if err := writeFileAtomic(filepath.Join(s.dir, "files", id+".html"), html, 0o600); err != nil {
		return UserTemplate{}, err
	}
	t := UserTemplate{ID: id, Name: name, Desc: desc, Size: int64(len(html)), CreatedAt: nowRFC()}
	s.in.Templates = append(s.in.Templates, t)
	if err := s.persistLocked(); err != nil {
		return UserTemplate{}, err
	}
	return t, nil
}

func (s *templateStore) isHidden(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, h := range s.in.HiddenBuiltins {
		if h == id {
			return true
		}
	}
	return false
}

// hideBuiltin soft-deletes a built-in template: it only disappears from the
// template list (the HTML stays embedded and restore brings it back).
func (s *templateStore) hideBuiltin(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, h := range s.in.HiddenBuiltins {
		if h == id {
			return nil
		}
	}
	s.in.HiddenBuiltins = append(s.in.HiddenBuiltins, id)
	return s.persistLocked()
}

func (s *templateStore) restoreBuiltin(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.in.HiddenBuiltins[:0]
	for _, h := range s.in.HiddenBuiltins {
		if h != id {
			out = append(out, h)
		}
	}
	s.in.HiddenBuiltins = out
	return s.persistLocked()
}

func (s *templateStore) content(t UserTemplate) ([]byte, error) {
	return os.ReadFile(filepath.Join(s.dir, "files", t.ID+".html"))
}

func (s *templateStore) remove(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, t := range s.in.Templates {
		if t.ID == id {
			_ = os.Remove(filepath.Join(s.dir, "files", id+".html"))
			s.in.Templates = append(s.in.Templates[:i], s.in.Templates[i+1:]...)
			return s.persistLocked()
		}
	}
	return errors.New("模板不存在")
}
