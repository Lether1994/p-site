package server

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
)

const (
	kbFileName       = "kb.json"
	maxKBCategories  = 30
	maxKBCategoryLen = 30
	maxKBDocs        = 200
	maxKBTitle       = 120
	maxKBSummary     = 300
	maxKBTagLen      = 24
	maxKBTags        = 10
	maxKBMarkdown    = 512 << 10
	maxKBFileBytes   = 20 << 20
)

// KBCategory is one knowledge-base category (sidebar group).
type KBCategory struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Order int    `json:"order"`
}

// KBFile describes an uploaded document file attached to a knowledge-base doc.
type KBFile struct {
	Stored string `json:"stored"` // file name under data/kb/files/<docId>/
	Orig   string `json:"orig"`
	Size   int64  `json:"size"`
	Ext    string `json:"ext"` // lower-case extension with dot, e.g. ".pdf"
}

// KBDocMeta is the metadata stored in data/kb.json for one document. A
// Markdown document's body lives in data/kb/docs/<id>.md; an uploaded file
// document (Kind "file") references data/kb/files/<id>/<File.Stored>.
type KBDocMeta struct {
	ID         string   `json:"id"`
	CategoryID string   `json:"categoryId,omitempty"`
	Title      string   `json:"title"`
	Summary    string   `json:"summary,omitempty"`
	Tags       []string `json:"tags,omitempty"`
	Hidden     bool     `json:"hidden,omitempty"`
	Pinned     bool     `json:"pinned,omitempty"`
	Kind       string   `json:"kind,omitempty"` // "" (markdown) | "file"
	File       *KBFile  `json:"file,omitempty"`
	CreatedAt  string   `json:"createdAt"`
	UpdatedAt  string   `json:"updatedAt"`
}

// KBData is the document stored in data/kb.json.
type KBData struct {
	Categories []KBCategory `json:"categories"`
	Docs       []KBDocMeta  `json:"docs"`
}

// KBAdminDoc is a document with its raw Markdown for editing.
type KBAdminDoc struct {
	KBDocMeta
	Markdown string `json:"markdown"`
}

// KBPublicDoc is a document with rendered HTML (Markdown) or a file URL
// (uploaded file documents) for the public page.
type KBPublicDoc struct {
	KBDocMeta
	HTML    string `json:"html"`
	Plain   string `json:"plain"`
	FileURL string `json:"fileUrl,omitempty"`
}

// KBAdminList is the admin list response payload.
type KBAdminList struct {
	Saved      bool         `json:"saved"`
	Categories []KBCategory `json:"categories"`
	Docs       []KBDocMeta  `json:"docs"`
}

// KBPublicView is the public snapshot payload.
type KBPublicView struct {
	Saved      bool          `json:"saved"`
	Categories []KBCategory  `json:"categories"`
	Docs       []KBPublicDoc `json:"docs"`
}

// kbStore keeps data/kb.json, data/kb/docs/*.md and data/kb/files/<doc>/...
// in sync.
type kbStore struct {
	mu       sync.Mutex
	dataDir  string
	path     string
	docsDir  string
	filesDir string
	doc      KBData
	exists   bool
}

func newKBStore(dataDir string, webFS fs.FS, seedSamples bool) *kbStore {
	s := &kbStore{
		dataDir:  dataDir,
		path:     filepath.Join(dataDir, kbFileName),
		docsDir:  filepath.Join(dataDir, "kb", "docs"),
		filesDir: filepath.Join(dataDir, "kb", "files"),
		doc:      KBData{Categories: []KBCategory{}, Docs: []KBDocMeta{}},
	}
	if b, err := os.ReadFile(s.path); err == nil {
		var d KBData
		if json.Unmarshal(b, &d) == nil {
			s.doc = normalizeKB(d)
			s.exists = true
		}
	} else if os.IsNotExist(err) && seedSamples {
		s.seedSamplesLocked(webFS)
	}
	return s
}

const kbSampleStartMarkdown = `# 快速开始

欢迎使用知识库：左侧按分类折叠显示文件树，右侧直接预览文档；顶部搜索框支持按标题、摘要、正文与标签过滤。

## 在后台编辑

1. 登录后台，打开「模块管理 → 知识库」；
2. 左侧文件树选中文档，右侧直接编辑标题、分类、摘要、标签和正文；
3. 点「保存修改」后，展示页会立即更新。

## 上传已有文档

- 点左侧「上传文档」，一次可以选择多个文件（Markdown / TXT / CSV / JSON / PDF / Word / Excel / PPT / 图片）；
- 上传的 PDF、Office 文档、图片在右侧直接预览，并可下载原文件；
- 文件类文档在后台只修改标题 / 分类 / 摘要 / 标签 / 置顶 / 隐藏；替换文件请删除后重新上传。

## 隐藏与置顶

- 「置顶」让文档排在分类前面；「隐藏」后不在展示页出现，但后台仍然可见和预览。

> 这个「快速开始」与下方示例 PDF 都是全新部署自带的示例文档，可在后台删除或替换成你的内容。
`

// seedSamplesLocked creates a first-run sample category with one Markdown
// guide and one real sample PDF file document, so the knowledge base is
// immediately usable (and its file preview is demoable). Deleting
// data/kb.json reseeds it. Missing PDF asset still seeds the Markdown doc.
func (s *kbStore) seedSamplesLocked(webFS fs.FS) {
	now := time.Now().UTC().Format(time.RFC3339)
	catID := "kbc-sample-guide"
	docs := make([]KBDocMeta, 0, 2)
	mdID := "kb-sample-start"
	if s.exists {
		return
	}
	if err := os.MkdirAll(s.docsDir, 0o700); err != nil {
		return
	}
	if err := os.WriteFile(s.mdPath(mdID), []byte(kbSampleStartMarkdown), 0o600); err != nil {
		return
	}
	docs = append(docs, KBDocMeta{
		ID: mdID, CategoryID: catID, Title: "快速开始",
		Summary: "知识库的使用方法与目录说明", Tags: []string{"指南"},
		Pinned: true, CreatedAt: now, UpdatedAt: now,
	})
	if webFS != nil {
		if b, err := fs.ReadFile(webFS, "assets/samples/portfolio-sample.pdf"); err == nil && len(b) > 0 {
			pdfID := "kb-sample-pdf"
			dir := s.docFilesDir(pdfID)
			if err := os.MkdirAll(dir, 0o700); err == nil {
				stored := "sample.pdf"
				if err := os.WriteFile(filepath.Join(dir, stored), b, 0o600); err == nil {
					docs = append(docs, KBDocMeta{
						ID: pdfID, CategoryID: catID, Title: "示例文档 · 项目复盘",
						Summary: "全新部署自带的示例 PDF 文件，可直接预览并下载原文件",
						Tags:    []string{"示例", "PDF"}, Kind: "file",
						File:      &KBFile{Stored: stored, Orig: "示例作品-项目复盘.pdf", Size: int64(len(b)), Ext: ".pdf"},
						CreatedAt: now, UpdatedAt: now,
					})
				}
			}
		}
	}
	doc := normalizeKB(KBData{
		Categories: []KBCategory{{ID: catID, Name: "使用指南", Order: 0}},
		Docs:       docs,
	})
	if len(doc.Docs) == 0 {
		return
	}
	s.doc = doc
	if err := s.persistLocked(); err != nil {
		s.doc = KBData{Categories: []KBCategory{}, Docs: []KBDocMeta{}}
		return
	}
	s.exists = true
}

func kbDocID() string {
	b := make([]byte, 5)
	if _, err := rand.Read(b); err != nil {
		return "kb-doc"
	}
	return "kb-" + hex.EncodeToString(b)
}

func kbCatID() string {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		return "kbc"
	}
	return "kbc-" + hex.EncodeToString(b)
}

func clipRunes(s string, max int) string {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max])
}

func normKBTime(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t.Format(time.RFC3339)
	}
	if t, err := time.Parse("2006-01-02", v); err == nil {
		return t.Format(time.RFC3339)
	}
	return ""
}

func normKBTags(in []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, t := range in {
		t = strings.TrimSpace(strings.ReplaceAll(t, ",", " "))
		if t == "" {
			continue
		}
		t = clipRunes(t, maxKBTagLen)
		key := strings.ToLower(t)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, t)
		if len(out) >= maxKBTags {
			break
		}
	}
	return out
}

func normalizeKB(in KBData) KBData {
	out := KBData{Categories: []KBCategory{}, Docs: []KBDocMeta{}}
	seenCat := map[string]bool{}
	for _, c := range in.Categories {
		c.ID = strings.TrimSpace(c.ID)
		c.Name = clipRunes(strings.TrimSpace(c.Name), maxKBCategoryLen)
		if c.Name == "" {
			continue
		}
		if c.ID == "" || seenCat[c.ID] {
			c.ID = kbCatID()
		}
		for seenCat[c.ID] {
			c.ID = kbCatID()
		}
		seenCat[c.ID] = true
		out.Categories = append(out.Categories, KBCategory{ID: c.ID, Name: c.Name, Order: len(out.Categories)})
	}
	seenDoc := map[string]bool{}
	for _, d := range in.Docs {
		d.ID = strings.TrimSpace(d.ID)
		if d.ID == "" || seenDoc[d.ID] {
			d.ID = kbDocID()
		}
		for seenDoc[d.ID] {
			d.ID = kbDocID()
		}
		seenDoc[d.ID] = true
		d.Title = clipRunes(strings.TrimSpace(d.Title), maxKBTitle)
		if d.Title == "" {
			d.Title = "未命名文档"
		}
		d.CategoryID = strings.TrimSpace(d.CategoryID)
		if d.CategoryID != "" && !seenCat[d.CategoryID] {
			d.CategoryID = ""
		}
		d.Summary = clipRunes(strings.TrimSpace(d.Summary), maxKBSummary)
		d.Kind = strings.TrimSpace(d.Kind)
		if d.Kind == "file" {
			if d.File == nil || strings.TrimSpace(d.File.Stored) == "" {
				d.Kind, d.File = "", nil
			} else {
				d.File.Stored = filepath.Base(strings.TrimSpace(d.File.Stored))
				d.File.Orig = strings.TrimSpace(d.File.Orig)
				if d.File.Orig == "" {
					d.File.Orig = d.File.Stored
				}
				d.File.Ext = strings.ToLower(strings.TrimSpace(d.File.Ext))
				if d.File.Ext == "" {
					d.File.Ext = strings.ToLower(filepath.Ext(d.File.Stored))
				}
				if d.File.Size < 0 {
					d.File.Size = 0
				}
				if !kbDocFileExts[d.File.Ext] {
					d.Kind, d.File = "", nil
				}
			}
		} else {
			d.Kind, d.File = "", nil
		}
		d.Tags = normKBTags(d.Tags)
		d.CreatedAt = normKBTime(d.CreatedAt)
		d.UpdatedAt = normKBTime(d.UpdatedAt)
		if d.CreatedAt == "" && d.UpdatedAt != "" {
			d.CreatedAt = d.UpdatedAt
		}
		if d.UpdatedAt == "" && d.CreatedAt != "" {
			d.UpdatedAt = d.CreatedAt
		}
		if d.CreatedAt == "" {
			now := time.Now().Format(time.RFC3339)
			d.CreatedAt, d.UpdatedAt = now, now
		}
		out.Docs = append(out.Docs, d)
	}
	return out
}

func sortKBMeta(docs []KBDocMeta) {
	sort.SliceStable(docs, func(i, j int) bool {
		if docs[i].Pinned != docs[j].Pinned {
			return docs[i].Pinned
		}
		if docs[i].UpdatedAt != docs[j].UpdatedAt {
			return docs[i].UpdatedAt > docs[j].UpdatedAt
		}
		return docs[i].Title < docs[j].Title
	})
}

func (s *kbStore) mdPath(id string) string {
	return filepath.Join(s.docsDir, filepath.Base(id)+".md")
}

func (s *kbStore) docFilesDir(id string) string {
	return filepath.Join(s.filesDir, filepath.Base(id))
}

func (s *kbStore) persistLocked() error {
	if err := os.MkdirAll(s.dataDir, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s.doc, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFileAtomic(s.path, b, 0o600); err != nil {
		return err
	}
	s.exists = true
	return nil
}

func (s *kbStore) listLocked() KBAdminList {
	out := KBAdminList{Saved: s.exists, Categories: []KBCategory{}, Docs: []KBDocMeta{}}
	out.Categories = append(out.Categories, s.doc.Categories...)
	out.Docs = append(out.Docs, s.doc.Docs...)
	sortKBMeta(out.Docs)
	return out
}

func (s *kbStore) adminList() KBAdminList {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listLocked()
}

// snapshot returns categories + documents. When public is true hidden
// documents are skipped and Markdown is rendered to HTML.
func (s *kbStore) snapshot(public bool) KBPublicView {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := KBPublicView{Saved: s.exists, Categories: []KBCategory{}, Docs: []KBPublicDoc{}}
	out.Categories = append(out.Categories, s.doc.Categories...)
	metas := make([]KBDocMeta, 0, len(s.doc.Docs))
	for _, d := range s.doc.Docs {
		if public && d.Hidden {
			continue
		}
		metas = append(metas, d)
	}
	sortKBMeta(metas)
	for _, d := range metas {
		if d.Kind == "file" && d.File != nil {
			out.Docs = append(out.Docs, KBPublicDoc{
				KBDocMeta: d,
				FileURL:   "/kb-files/" + url.PathEscape(d.ID) + "/" + url.PathEscape(d.File.Stored),
				Plain:     kbPlainForFile(s.docFilesDir(d.ID), d),
			})
			continue
		}
		md := ""
		if b, err := os.ReadFile(s.mdPath(d.ID)); err == nil {
			md = string(b)
		}
		h := stripLeadingTitle(renderKBMarkdown(md), d.Title)
		out.Docs = append(out.Docs, KBPublicDoc{KBDocMeta: d, HTML: h, Plain: kbPlainText(h)})
	}
	return out
}

func (s *kbStore) adminDoc(id string) (KBAdminDoc, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range s.doc.Docs {
		if d.ID != id {
			continue
		}
		md := ""
		if b, err := os.ReadFile(s.mdPath(id)); err == nil {
			md = string(b)
		}
		return KBAdminDoc{KBDocMeta: d, Markdown: md}, true
	}
	return KBAdminDoc{}, false
}

func (s *kbStore) hasCategoryLocked(id string) bool {
	if id == "" {
		return true
	}
	for _, c := range s.doc.Categories {
		if c.ID == id {
			return true
		}
	}
	return false
}

// saveCategories replaces the ordered category list. Documents pointing to a
// removed category become uncategorised.
func (s *kbStore) saveCategories(in []KBCategory) (KBAdminList, error) {
	names := map[string]bool{}
	seenID := map[string]bool{}
	existing := map[string]string{}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.doc.Categories {
		existing[c.ID] = c.Name
	}
	out := make([]KBCategory, 0, len(in))
	for _, c := range in {
		c.ID = strings.TrimSpace(c.ID)
		c.Name = strings.TrimSpace(c.Name)
		if c.Name == "" {
			return KBAdminList{}, errors.New("分类名称不能为空")
		}
		if utf8.RuneCountInString(c.Name) > maxKBCategoryLen {
			return KBAdminList{}, fmt.Errorf("分类名称不能超过 %d 个字", maxKBCategoryLen)
		}
		key := strings.ToLower(c.Name)
		if names[key] {
			return KBAdminList{}, fmt.Errorf("分类名称「%s」重复", c.Name)
		}
		names[key] = true
		if c.ID == "" || seenID[c.ID] {
			c.ID = ""
			for c.ID == "" || seenID[c.ID] {
				c.ID = kbCatID()
			}
		}
		seenID[c.ID] = true
		out = append(out, KBCategory{ID: c.ID, Name: c.Name, Order: len(out)})
		if len(out) > maxKBCategories {
			return KBAdminList{}, fmt.Errorf("分类最多 %d 个", maxKBCategories)
		}
	}
	keepCat := map[string]bool{}
	for _, c := range out {
		keepCat[c.ID] = true
	}
	for i := range s.doc.Docs {
		if s.doc.Docs[i].CategoryID != "" && !keepCat[s.doc.Docs[i].CategoryID] {
			s.doc.Docs[i].CategoryID = ""
		}
	}
	s.doc.Categories = out
	if err := s.persistLocked(); err != nil {
		return KBAdminList{}, err
	}
	return s.listLocked(), nil
}

// kbDocPatch is the update payload; nil fields stay unchanged.
type kbDocPatch struct {
	Title      *string   `json:"title"`
	CategoryID *string   `json:"categoryId"`
	Summary    *string   `json:"summary"`
	Tags       *[]string `json:"tags"`
	Hidden     *bool     `json:"hidden"`
	Pinned     *bool     `json:"pinned"`
	Markdown   *string   `json:"markdown"`
}

func validateKBTitle(title string) (string, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return "", errors.New("请填写文档标题")
	}
	if utf8.RuneCountInString(title) > maxKBTitle {
		return "", fmt.Errorf("文档标题不能超过 %d 个字", maxKBTitle)
	}
	return title, nil
}

func (s *kbStore) createDoc(title, categoryID, summary string, tags []string, hidden, pinned bool, markdown string) (KBAdminDoc, KBAdminList, error) {
	title, err := validateKBTitle(title)
	if err != nil {
		return KBAdminDoc{}, KBAdminList{}, err
	}
	if len(markdown) > maxKBMarkdown {
		return KBAdminDoc{}, KBAdminList{}, fmt.Errorf("Markdown 正文不能超过 %d KB", maxKBMarkdown>>10)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.doc.Docs) >= maxKBDocs {
		return KBAdminDoc{}, KBAdminList{}, fmt.Errorf("文档最多 %d 篇", maxKBDocs)
	}
	categoryID = strings.TrimSpace(categoryID)
	if !s.hasCategoryLocked(categoryID) {
		return KBAdminDoc{}, KBAdminList{}, errors.New("分类不存在，请重新选择")
	}
	now := time.Now().Format(time.RFC3339)
	meta := KBDocMeta{
		ID: kbDocID(), CategoryID: categoryID, Title: title,
		Summary: clipRunes(strings.TrimSpace(summary), maxKBSummary),
		Tags:    normKBTags(tags), Hidden: hidden, Pinned: pinned,
		CreatedAt: now, UpdatedAt: now,
	}
	for s.findDocLocked(meta.ID) >= 0 {
		meta.ID = kbDocID()
	}
	if err := os.MkdirAll(s.docsDir, 0o700); err != nil {
		return KBAdminDoc{}, KBAdminList{}, err
	}
	if err := writeFileAtomic(s.mdPath(meta.ID), []byte(markdown), 0o600); err != nil {
		return KBAdminDoc{}, KBAdminList{}, err
	}
	s.doc.Docs = append(s.doc.Docs, meta)
	if err := s.persistLocked(); err != nil {
		s.doc.Docs = s.doc.Docs[:len(s.doc.Docs)-1]
		_ = os.Remove(s.mdPath(meta.ID))
		return KBAdminDoc{}, KBAdminList{}, err
	}
	return KBAdminDoc{KBDocMeta: meta, Markdown: markdown}, s.listLocked(), nil
}

func (s *kbStore) findDocLocked(id string) int {
	for i := range s.doc.Docs {
		if s.doc.Docs[i].ID == id {
			return i
		}
	}
	return -1
}

func (s *kbStore) updateDoc(id string, p kbDocPatch) (KBAdminDoc, KBAdminList, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := s.findDocLocked(id)
	if idx < 0 {
		return KBAdminDoc{}, KBAdminList{}, errors.New("文档不存在")
	}
	d := &s.doc.Docs[idx]
	contentChanged := false
	if p.Title != nil {
		title, err := validateKBTitle(*p.Title)
		if err != nil {
			return KBAdminDoc{}, KBAdminList{}, err
		}
		if title != d.Title {
			d.Title = title
			contentChanged = true
		}
	}
	if p.CategoryID != nil {
		cid := strings.TrimSpace(*p.CategoryID)
		if !s.hasCategoryLocked(cid) {
			return KBAdminDoc{}, KBAdminList{}, errors.New("分类不存在，请重新选择")
		}
		if cid != d.CategoryID {
			d.CategoryID = cid
			contentChanged = true
		}
	}
	if p.Summary != nil {
		sum := clipRunes(strings.TrimSpace(*p.Summary), maxKBSummary)
		if sum != d.Summary {
			d.Summary = sum
			contentChanged = true
		}
	}
	if p.Tags != nil {
		tags := normKBTags(*p.Tags)
		if strings.Join(tags, "\x00") != strings.Join(d.Tags, "\x00") {
			d.Tags = tags
			contentChanged = true
		}
	}
	if p.Hidden != nil {
		d.Hidden = *p.Hidden
	}
	if p.Pinned != nil {
		d.Pinned = *p.Pinned
	}
	markdown := ""
	if d.Kind != "file" {
		if b, err := os.ReadFile(s.mdPath(id)); err == nil {
			markdown = string(b)
		}
		if p.Markdown != nil {
			if len(*p.Markdown) > maxKBMarkdown {
				return KBAdminDoc{}, KBAdminList{}, fmt.Errorf("Markdown 正文不能超过 %d KB", maxKBMarkdown>>10)
			}
			if *p.Markdown != markdown {
				markdown = *p.Markdown
				contentChanged = true
			}
		}
	}
	if contentChanged {
		d.UpdatedAt = time.Now().Format(time.RFC3339)
		if d.Kind != "file" {
			if err := os.MkdirAll(s.docsDir, 0o700); err != nil {
				return KBAdminDoc{}, KBAdminList{}, err
			}
			if err := writeFileAtomic(s.mdPath(id), []byte(markdown), 0o600); err != nil {
				return KBAdminDoc{}, KBAdminList{}, err
			}
		}
	}
	if err := s.persistLocked(); err != nil {
		return KBAdminDoc{}, KBAdminList{}, err
	}
	return KBAdminDoc{KBDocMeta: *d, Markdown: markdown}, s.listLocked(), nil
}

func (s *kbStore) deleteDoc(id string) (KBAdminList, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := s.findDocLocked(id)
	if idx < 0 {
		return KBAdminList{}, errors.New("文档不存在")
	}
	s.doc.Docs = append(s.doc.Docs[:idx], s.doc.Docs[idx+1:]...)
	if err := s.persistLocked(); err != nil {
		return KBAdminList{}, err
	}
	_ = os.Remove(s.mdPath(id))
	_ = os.RemoveAll(s.docFilesDir(id))
	return s.listLocked(), nil
}

// kbDocFileExts are extensions accepted for uploaded knowledge-base
// documents (Markdown uploads are converted to editable markdown docs).
var kbDocFileExts = map[string]bool{
	".md": true, ".txt": true, ".csv": true, ".json": true,
	".pdf":  true,
	".docx": true, ".xlsx": true, ".xlsm": true, ".pptx": true,
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true,
}

func kbPlainForFile(dir string, d KBDocMeta) string {
	parts := []string{d.Title, d.Summary, strings.Join(d.Tags, " ")}
	if d.File != nil && (d.File.Ext == ".txt" || d.File.Ext == ".csv" || d.File.Ext == ".json") {
		if b, err := os.ReadFile(filepath.Join(dir, d.File.Stored)); err == nil {
			parts = append(parts, clipRunes(string(b), 2000))
		}
	}
	return clipRunes(strings.TrimSpace(strings.Join(parts, " ")), 4000)
}

// createFileDoc stores an uploaded document file as a file-type KB document.
// .md files become regular editable Markdown documents instead.
func (s *kbStore) createFileDoc(origName string, data []byte, categoryID string) (KBAdminDoc, KBAdminList, error) {
	origName = kbSafeFileName(origName)
	ext := strings.ToLower(filepath.Ext(origName))
	if len(data) == 0 {
		return KBAdminDoc{}, KBAdminList{}, errors.New("文件为空")
	}
	if len(data) > maxKBFileBytes {
		return KBAdminDoc{}, KBAdminList{}, fmt.Errorf("文档不能超过 %s", humanSize(maxKBFileBytes))
	}
	title := strings.TrimSuffix(origName, filepath.Ext(origName))
	title = clipRunes(strings.TrimSpace(title), maxKBTitle)
	if title == "" {
		title = "未命名文档"
	}
	if ext == ".md" {
		if len(data) > maxKBMarkdown {
			return KBAdminDoc{}, KBAdminList{}, fmt.Errorf("Markdown 正文不能超过 %d KB", maxKBMarkdown>>10)
		}
		doc, list, err := s.createDoc(title, categoryID, "", nil, false, false, string(data))
		return doc, list, err
	}
	if ext == ".svg" || !kbDocFileExts[ext] {
		return KBAdminDoc{}, KBAdminList{}, errors.New("仅支持 Markdown / TXT / CSV / JSON / PDF / Word(docx) / Excel(xlsx,xlsm) / PPT(pptx) / 图片")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.doc.Docs) >= maxKBDocs {
		return KBAdminDoc{}, KBAdminList{}, fmt.Errorf("文档最多 %d 篇", maxKBDocs)
	}
	categoryID = strings.TrimSpace(categoryID)
	if !s.hasCategoryLocked(categoryID) {
		return KBAdminDoc{}, KBAdminList{}, errors.New("分类不存在，请重新选择")
	}
	id := kbDocID()
	for s.findDocLocked(id) >= 0 {
		id = kbDocID()
	}
	dir := s.docFilesDir(id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return KBAdminDoc{}, KBAdminList{}, err
	}
	if err := writeFileAtomic(filepath.Join(dir, origName), data, 0o600); err != nil {
		return KBAdminDoc{}, KBAdminList{}, err
	}
	now := time.Now().Format(time.RFC3339)
	meta := KBDocMeta{
		ID: id, CategoryID: categoryID, Title: title, Kind: "file",
		File:      &KBFile{Stored: origName, Orig: origName, Size: int64(len(data)), Ext: ext},
		CreatedAt: now, UpdatedAt: now,
	}
	s.doc.Docs = append(s.doc.Docs, meta)
	if err := s.persistLocked(); err != nil {
		s.doc.Docs = s.doc.Docs[:len(s.doc.Docs)-1]
		_ = os.RemoveAll(dir)
		return KBAdminDoc{}, KBAdminList{}, err
	}
	return KBAdminDoc{KBDocMeta: meta}, s.listLocked(), nil
}

var kbAllowedFileExts = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true,
	".pdf": true, ".txt": true, ".md": true, ".zip": true,
	".doc": true, ".docx": true, ".xls": true, ".xlsx": true, ".ppt": true, ".pptx": true,
}

func kbSafeFileName(orig string) string {
	name := filepath.Base(strings.TrimSpace(orig))
	name = strings.Map(func(r rune) rune {
		switch r {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|', '\x00':
			return '-'
		}
		return r
	}, name)
	name = strings.Trim(name, ". ")
	if name == "" {
		name = "file"
	}
	if utf8.RuneCountInString(name) > 80 {
		ext := filepath.Ext(name)
		name = clipRunes(strings.TrimSuffix(name, ext), 70) + ext
	}
	return name
}

// saveFile validates and stores an attachment for one document.
func (s *kbStore) saveFile(docID, origName string, r io.Reader) (string, string, error) {
	docID = strings.TrimSpace(docID)
	if docID == "" {
		return "", "", errors.New("请先保存文档后再上传附件")
	}
	ext := strings.ToLower(filepath.Ext(origName))
	if ext == ".svg" || !kbAllowedFileExts[ext] {
		return "", "", errors.New("仅支持图片（PNG/JPG/GIF/WebP）、PDF、文本/Markdown、Office 文档或 ZIP 附件")
	}
	data, err := io.ReadAll(io.LimitReader(r, maxKBFileBytes+1))
	if err != nil {
		return "", "", errors.New("读取上传文件失败")
	}
	if len(data) == 0 {
		return "", "", errors.New("文件为空")
	}
	if len(data) > maxKBFileBytes {
		return "", "", fmt.Errorf("附件不能超过 %s", humanSize(maxKBFileBytes))
	}
	// Basic content sniffing so a mislabeled executable can't masquerade as an
	// image/PDF.
	sniffN := len(data)
	if sniffN > 512 {
		sniffN = 512
	}
	sniff := http.DetectContentType(data[:sniffN])
	if strings.HasPrefix(ext, ".pn") || ext == ".jpg" || ext == ".jpeg" || ext == ".gif" || ext == ".webp" {
		if !strings.HasPrefix(sniff, "image/") {
			return "", "", errors.New("图片内容无法识别，请上传真实的图片文件")
		}
	}
	if ext == ".pdf" && !bytes.HasPrefix(data, []byte("%PDF")) {
		return "", "", errors.New("PDF 文件无法识别，请重新导出后上传")
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.findDocLocked(docID) < 0 {
		return "", "", errors.New("文档不存在，请先保存文档")
	}
	dir := s.docFilesDir(docID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", err
	}
	name := kbSafeFileName(origName)
	base := strings.TrimSuffix(name, filepath.Ext(name))
	for i := 1; ; i++ {
		if i > 1 {
			name = fmt.Sprintf("%s-%d%s", base, i, ext)
		}
		if _, err := os.Stat(filepath.Join(dir, name)); os.IsNotExist(err) {
			break
		}
		if i > 999 {
			return "", "", errors.New("同名附件过多，请重命名后上传")
		}
	}
	if err := writeFileAtomic(filepath.Join(dir, name), data, 0o600); err != nil {
		return "", "", err
	}
	return "/kb-files/" + url.PathEscape(docID) + "/" + url.PathEscape(name), name, nil
}

// adminFile resolves a file-type document's stored file for admin preview /
// download (hidden documents included).
func (s *kbStore) adminFile(id string) (string, string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := s.findDocLocked(id)
	if idx < 0 {
		return "", "", false
	}
	d := s.doc.Docs[idx]
	if d.Kind != "file" || d.File == nil {
		return "", "", false
	}
	p := filepath.Join(s.docFilesDir(id), filepath.Base(d.File.Stored))
	if fi, err := os.Stat(p); err != nil || fi.IsDir() {
		return "", "", false
	}
	return p, d.File.Orig, true
}

// publicFile resolves an attachment path for a publicly visible document.
func (s *kbStore) publicFile(docID, name string) (string, bool) {
	docID = strings.TrimSpace(docID)
	name = strings.TrimSpace(name)
	if docID == "" || name == "" || filepath.Base(docID) != docID || filepath.Base(name) != name {
		return "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := s.findDocLocked(docID)
	if idx < 0 || s.doc.Docs[idx].Hidden {
		return "", false
	}
	p := filepath.Join(s.filesDir, docID, name)
	if fi, err := os.Stat(p); err != nil || fi.IsDir() {
		return "", false
	}
	return p, true
}

var kbMarkdown = goldmark.New(
	goldmark.WithExtensions(extension.GFM),
	goldmark.WithParserOptions(parser.WithAutoHeadingID()),
)

var kbTagRe = regexp.MustCompile(`(?s)<[^>]*>`)
var kbSpaceRe = regexp.MustCompile(`\s+`)
var kbHrefRe = regexp.MustCompile(`(?i)(href|src)\s*=\s*"([^"]*)"`)

// sanitizeKBHTML blocks scriptable URL schemes in links/images produced by
// Markdown (goldmark already omits raw HTML by default).
func sanitizeKBHTML(in string) string {
	return kbHrefRe.ReplaceAllStringFunc(in, func(m string) string {
		sub := kbHrefRe.FindStringSubmatch(m)
		attr, val := sub[1], strings.ToLower(strings.TrimSpace(sub[2]))
		if strings.HasPrefix(val, "javascript:") || strings.HasPrefix(val, "vbscript:") || strings.HasPrefix(val, "data:") {
			return attr + `="#"`
		}
		return m
	})
}

func renderKBMarkdown(src string) string {
	var buf bytes.Buffer
	if err := kbMarkdown.Convert([]byte(src), &buf); err != nil {
		return "<p>" + html.EscapeString(src) + "</p>"
	}
	return sanitizeKBHTML(buf.String())
}

var kbLeadingH1Re = regexp.MustCompile(`(?is)^\s*<h1[^>]*>(.*?)</h1>\s*`)

// stripLeadingTitle removes a leading Markdown H1 when it repeats the document
// title (the public page already shows the title in its own header).
func stripLeadingTitle(htmlStr, title string) string {
	m := kbLeadingH1Re.FindStringSubmatch(htmlStr)
	if len(m) < 2 {
		return htmlStr
	}
	txt := html.UnescapeString(kbTagRe.ReplaceAllString(m[1], " "))
	txt = kbSpaceRe.ReplaceAllString(strings.TrimSpace(txt), " ")
	if strings.EqualFold(strings.TrimSpace(txt), strings.TrimSpace(title)) {
		return strings.TrimLeft(htmlStr[len(m[0]):], "\n")
	}
	return htmlStr
}

func kbPlainText(htmlStr string) string {
	t := kbTagRe.ReplaceAllString(htmlStr, " ")
	t = html.UnescapeString(t)
	t = kbSpaceRe.ReplaceAllString(t, " ")
	return clipRunes(strings.TrimSpace(t), 4000)
}
