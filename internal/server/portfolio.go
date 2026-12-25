package server

import (
	"archive/zip"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"
)

const (
	portfolioFileName    = "portfolio.json"
	portfolioFilesDir    = "portfolio-files"
	maxPortfolioItems    = 20
	maxPortfolioTags     = 10
	maxPortfolioTitle    = 80
	maxPortfolioDesc     = 2000
	maxPortfolioIntro    = 600
	maxPortfolioTagLen   = 24
	maxPortfolioLinks    = 5
	maxPortfolioLinkName = 30
	maxPortfolioLinkDesc = 120
)

// portfolioKind describes one supported deliverable type (doc/video/ppt/...).
type portfolioKind struct {
	Key      string
	Label    string
	Exts     []string
	MaxBytes int64
}

var portfolioKinds = []portfolioKind{
	{Key: "image", Label: "图片", Exts: []string{".jpg", ".jpeg", ".png", ".gif", ".webp"}, MaxBytes: 20 << 20},
	{Key: "video", Label: "视频", Exts: []string{".mp4", ".webm", ".mov", ".m4v"}, MaxBytes: 200 << 20},
	{Key: "pdf", Label: "PDF", Exts: []string{".pdf"}, MaxBytes: 50 << 20},
	{Key: "doc", Label: "Word", Exts: []string{".doc", ".docx"}, MaxBytes: 50 << 20},
	{Key: "ppt", Label: "PPT", Exts: []string{".ppt", ".pptx"}, MaxBytes: 100 << 20},
	{Key: "sheet", Label: "表格", Exts: []string{".xls", ".xlsx"}, MaxBytes: 30 << 20},
}

var portfolioMaxUpload int64 = 200 << 20 // 全局上限（视频最大）

// PortfolioFile is the stored file attached to a portfolio item.
type PortfolioFile struct {
	Stored string `json:"stored"` // file name under data/portfolio-files
	Orig   string `json:"orig"`   // original upload name
	Size   int64  `json:"size"`
	Kind   string `json:"kind"` // image|video|pdf|doc|ppt|sheet
}

// PortfolioItem is one deliverable card (document / video / ppt / image ...).
type PortfolioItem struct {
	ID     string         `json:"id"`
	Title  string         `json:"title"`
	Desc   string         `json:"desc,omitempty"`
	Tags   []string       `json:"tags,omitempty"`
	Hidden bool           `json:"hidden,omitempty"`
	File   *PortfolioFile `json:"file,omitempty"`
	// Cover is an optional image shown on the card (video/ppt/doc/... and
	// optionally overriding an image item's thumbnail).
	Cover *PortfolioFile `json:"cover,omitempty"`
}

// Portfolio is the document stored in data/portfolio.json.
type Portfolio struct {
	Intro string          `json:"intro,omitempty"`
	Links []PortfolioLink `json:"links,omitempty"`
	Items []PortfolioItem `json:"items"`
}

// PortfolioLink is one external "more works" destination (B站 / 花瓣网 / own site…).
type PortfolioLink struct {
	Name    string `json:"name"`
	URL     string `json:"url"`
	Desc    string `json:"desc,omitempty"`
	Enabled bool   `json:"enabled"`
}

// PortfolioItemView is the API-facing item (adds file URL and kind label).
type PortfolioItemView struct {
	ID       string                `json:"id"`
	Title    string                `json:"title"`
	Desc     string                `json:"desc,omitempty"`
	Tags     []string              `json:"tags,omitempty"`
	Hidden   bool                  `json:"hidden,omitempty"`
	Kind     string                `json:"kind"`
	KindName string                `json:"kindName"`
	Size     int64                 `json:"size"`
	FileName string                `json:"fileName"`
	URL      string                `json:"url"`
	Cover    string                `json:"cover,omitempty"`
	Preview  *PortfolioPreviewView `json:"preview,omitempty"`
}

type PortfolioPublic struct {
	Intro string              `json:"intro,omitempty"`
	Links []PortfolioLink     `json:"links,omitempty"`
	Items []PortfolioItemView `json:"items"`
}

func portfolioKindForExt(ext string) (portfolioKind, bool) {
	ext = strings.ToLower(ext)
	for _, k := range portfolioKinds {
		for _, e := range k.Exts {
			if e == ext {
				return k, true
			}
		}
	}
	return portfolioKind{}, false
}

func portfolioKindByKey(key string) portfolioKind {
	for _, k := range portfolioKinds {
		if k.Key == key {
			return k
		}
	}
	return portfolioKind{}
}

func portfolioKindLabel(key string) string {
	if k := portfolioKindByKey(key); k.Key != "" {
		return k.Label
	}
	return "文件"
}

// portfolioStore keeps data/portfolio.json + data/portfolio-files/* in sync.
type portfolioStore struct {
	mu     sync.Mutex
	dir    string
	path   string
	files  string
	doc    Portfolio
	exists bool
}

func newPortfolioStore(dataDir string, webFS fs.FS, seedSamples bool) *portfolioStore {
	s := &portfolioStore{
		dir:   dataDir,
		path:  filepath.Join(dataDir, portfolioFileName),
		files: filepath.Join(dataDir, portfolioFilesDir),
		doc:   Portfolio{Items: []PortfolioItem{}},
	}
	if b, err := os.ReadFile(s.path); err == nil {
		var d Portfolio
		if json.Unmarshal(b, &d) == nil {
			s.doc = normalizePortfolio(d)
			s.exists = true
		}
	} else if os.IsNotExist(err) && seedSamples {
		s.seedSamplesLocked(webFS)
	}
	return s
}

// seedSamplesLocked fills a first-run deployment with three real demo works
// (a PDF document, a photo and a PPT deck) from the embedded sample assets so
// the portfolio page shows working previews instead of a placeholder card.
// Deleting data/portfolio.json reseeds them. Missing assets are a no-op.
func (s *portfolioStore) seedSamplesLocked(webFS fs.FS) {
	if webFS == nil {
		return
	}
	type sample struct {
		asset string
		id    string
		orig  string
		kind  string
		title string
		desc  string
		tags  []string
	}
	samples := []sample{
		{
			asset: "assets/samples/portfolio-sample.pdf",
			id:    "pf-sample-pdf", orig: "示例作品-项目复盘.pdf", kind: "pdf",
			title: "示例文档 · 项目复盘", desc: "上传的 PDF 文档示例：点击卡片可在线翻页预览并下载原文件，可在后台替换或删除。",
			tags: []string{"示例", "文档"},
		},
		{
			asset: "assets/samples/portfolio-sample.png",
			id:    "pf-sample-image", orig: "示例图片.png", kind: "image",
			title: "示例图片", desc: "上传的照片/图片示例：支持 JPG / PNG / GIF / WebP，点击可放大预览。",
			tags: []string{"示例", "图片"},
		},
		{
			asset: "assets/samples/portfolio-sample.pptx",
			id:    "pf-sample-ppt", orig: "示例演示文稿.pptx", kind: "ppt",
			title: "示例演示文稿", desc: "上传的 PPT 示例：支持 PPT / PPTX，点击可在线翻页预览。",
			tags: []string{"示例", "PPT"},
		},
	}
	if err := os.MkdirAll(s.files, 0o700); err != nil {
		return
	}
	items := make([]PortfolioItem, 0, len(samples))
	for _, sp := range samples {
		b, err := fs.ReadFile(webFS, sp.asset)
		if err != nil || len(b) == 0 {
			continue
		}
		ext := filepath.Ext(sp.orig)
		if ext == "" {
			ext = filepath.Ext(sp.asset)
		}
		stored := sp.id + ext
		if err := os.WriteFile(filepath.Join(s.files, stored), b, 0o600); err != nil {
			continue
		}
		items = append(items, PortfolioItem{
			ID: sp.id, Title: sp.title, Desc: sp.desc, Tags: sp.tags,
			File: &PortfolioFile{Stored: stored, Orig: sp.orig, Size: int64(len(b)), Kind: sp.kind},
		})
	}
	if len(items) == 0 {
		return
	}
	doc := normalizePortfolio(Portfolio{
		Intro: "以下为全新部署自带的示例素材（文档 / 图片 / 演示文稿），可在后台「模块管理 → 作品集」替换或删除。",
		Items: items,
	})
	if len(doc.Items) == 0 {
		return
	}
	s.doc = doc
	if err := s.persistLocked(); err != nil {
		s.doc = Portfolio{Items: []PortfolioItem{}}
		return
	}
	s.exists = true
}

// normalizeLinks trims fields and drops entries with an empty URL.
func normalizeLinks(in []PortfolioLink) []PortfolioLink {
	out := make([]PortfolioLink, 0, len(in))
	for _, lk := range in {
		lk.Name = strings.TrimSpace(lk.Name)
		lk.URL = strings.TrimSpace(lk.URL)
		lk.Desc = strings.TrimSpace(lk.Desc)
		if lk.URL == "" {
			continue
		}
		out = append(out, lk)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// normalizePortfolio trims fields, drops file-less items (legacy text-only
// records from the first prototype) and de-duplicates tags.
func normalizePortfolio(in Portfolio) Portfolio {
	out := Portfolio{Intro: strings.TrimSpace(in.Intro), Links: normalizeLinks(in.Links), Items: []PortfolioItem{}}
	seen := map[string]bool{}
	for _, it := range in.Items {
		if it.File == nil || strings.TrimSpace(it.File.Stored) == "" {
			continue
		}
		it.ID = strings.TrimSpace(it.ID)
		if it.ID == "" {
			it.ID = portfolioID()
		}
		for seen[it.ID] {
			it.ID = portfolioID()
		}
		seen[it.ID] = true
		it.Title = strings.TrimSpace(it.Title)
		it.Desc = strings.TrimSpace(it.Desc)
		it.File.Stored = filepath.Base(strings.TrimSpace(it.File.Stored))
		it.File.Orig = strings.TrimSpace(it.File.Orig)
		it.File.Kind = strings.TrimSpace(it.File.Kind)
		if it.Cover != nil {
			it.Cover.Stored = filepath.Base(strings.TrimSpace(it.Cover.Stored))
			if it.Cover.Stored == "" || it.Cover.Stored == it.File.Stored {
				it.Cover = nil
			} else {
				it.Cover.Orig = strings.TrimSpace(it.Cover.Orig)
				it.Cover.Kind = "image"
			}
		}
		tags := make([]string, 0, len(it.Tags))
		seenTags := map[string]bool{}
		for _, t := range it.Tags {
			t = strings.TrimSpace(t)
			if t == "" || seenTags[t] {
				continue
			}
			seenTags[t] = true
			tags = append(tags, t)
		}
		it.Tags = tags
		if len(out.Items) >= maxPortfolioItems {
			break
		}
		out.Items = append(out.Items, it)
	}
	return out
}

func validatePortfolio(d Portfolio) error {
	if utf8.RuneCountInString(d.Intro) > maxPortfolioIntro {
		return fmt.Errorf("页面说明不超过 %d 字", maxPortfolioIntro)
	}
	if len(d.Links) > maxPortfolioLinks {
		return fmt.Errorf("更多作品链接最多 %d 个", maxPortfolioLinks)
	}
	for i, lk := range d.Links {
		n := i + 1
		if lk.Name == "" {
			return fmt.Errorf("第 %d 个链接缺少名称", n)
		}
		if utf8.RuneCountInString(lk.Name) > maxPortfolioLinkName {
			return fmt.Errorf("第 %d 个链接名称不超过 %d 字", n, maxPortfolioLinkName)
		}
		u := lk.URL
		okURL := strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://") || (strings.HasPrefix(u, "/") && !strings.HasPrefix(u, "//"))
		if len(u) > 400 || !okURL {
			return fmt.Errorf("第 %d 个链接需以 http://、https:// 或 / 开头", n)
		}
		if utf8.RuneCountInString(lk.Desc) > maxPortfolioLinkDesc {
			return fmt.Errorf("第 %d 个链接描述不超过 %d 字", n, maxPortfolioLinkDesc)
		}
	}
	if len(d.Items) > maxPortfolioItems {
		return fmt.Errorf("作品最多 %d 个", maxPortfolioItems)
	}
	for i, it := range d.Items {
		n := i + 1
		if it.File == nil || it.File.Stored == "" {
			return fmt.Errorf("第 %d 个作品缺少文件", n)
		}
		if it.Title == "" {
			return fmt.Errorf("第 %d 个作品缺少标题", n)
		}
		if utf8.RuneCountInString(it.Title) > maxPortfolioTitle {
			return fmt.Errorf("第 %d 个作品标题不超过 %d 字", n, maxPortfolioTitle)
		}
		if utf8.RuneCountInString(it.Desc) > maxPortfolioDesc {
			return fmt.Errorf("第 %d 个作品描述不超过 %d 字", n, maxPortfolioDesc)
		}
		if len(it.Tags) > maxPortfolioTags {
			return fmt.Errorf("第 %d 个作品标签最多 %d 个", n, maxPortfolioTags)
		}
		for _, t := range it.Tags {
			if utf8.RuneCountInString(t) > maxPortfolioTagLen {
				return fmt.Errorf("第 %d 个作品的标签不超过 %d 字", n, maxPortfolioTagLen)
			}
		}
	}
	return nil
}

func portfolioID() string {
	b := make([]byte, 5)
	if _, err := rand.Read(b); err != nil {
		return "pf"
	}
	return "pf-" + hex.EncodeToString(b)
}

// --- views ---

func (s *portfolioStore) viewItem(it PortfolioItem, public bool) PortfolioItemView {
	v := PortfolioItemView{
		ID: it.ID, Title: it.Title, Desc: it.Desc, Hidden: it.Hidden,
		Tags: append([]string(nil), it.Tags...),
	}
	if it.File != nil {
		v.Kind = it.File.Kind
		v.KindName = portfolioKindLabel(it.File.Kind)
		v.Size = it.File.Size
		v.FileName = it.File.Orig
		if public {
			v.URL = "/portfolio-files/" + url.PathEscape(it.File.Stored)
		} else {
			v.URL = "/api/admin/portfolio/" + url.PathEscape(it.ID) + "/file"
		}
	}
	if it.Cover != nil {
		if public {
			v.Cover = "/portfolio-files/" + url.PathEscape(it.Cover.Stored)
		} else {
			v.Cover = "/api/admin/portfolio/" + url.PathEscape(it.ID) + "/cover"
		}
		if fp := cacheContentTag(filepath.Join(s.files, filepath.Base(it.Cover.Stored))); fp != "" {
			v.Cover += "?v=" + url.QueryEscape(fp)
		}
	}
	if pv := s.previewView(it, public); pv != nil {
		v.Preview = pv
	}
	return v
}

// snapshot returns the whole document (admin, includes hidden, admin URLs) or
// the visitor-facing subset (hidden removed, public URLs).
func (s *portfolioStore) snapshot(public bool) (PortfolioPublic, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := PortfolioPublic{Intro: s.doc.Intro, Links: s.doc.Links, Items: []PortfolioItemView{}}
	for _, it := range s.doc.Items {
		if public && it.Hidden {
			continue
		}
		out.Items = append(out.Items, s.viewItem(it, public))
	}
	return out, s.exists
}

func (s *portfolioStore) find(id string) (PortfolioItem, bool) {
	for _, it := range s.doc.Items {
		if it.ID == id {
			return it, true
		}
	}
	return PortfolioItem{}, false
}

func (s *portfolioStore) findStored(stored string) (PortfolioItem, bool) {
	for _, it := range s.doc.Items {
		if it.File != nil && it.File.Stored == stored {
			return it, true
		}
		if it.Cover != nil && it.Cover.Stored == stored {
			return it, true
		}
	}
	return PortfolioItem{}, false
}

// storedOrigName reports whether stored is an item's file or cover and returns
// the original upload name to use for Content-Disposition.
func storedOrigName(it PortfolioItem, stored string) (string, bool) {
	if it.File != nil && it.File.Stored == stored {
		return it.File.Orig, true
	}
	if it.Cover != nil && it.Cover.Stored == stored {
		return it.Cover.Orig, true
	}
	return "", false
}

func (s *portfolioStore) persistLocked() error {
	if err := os.MkdirAll(s.files, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s.doc, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return writeFileAtomic(s.path, b, 0o600)
}

// saveFile streams an upload into data/portfolio-files, enforcing the kind's
// size limit. It returns the stored file metadata (stored name uses itemID).
func (s *portfolioStore) saveFile(itemID, origName string, r io.Reader) (*PortfolioFile, error) {
	origName = filepath.Base(strings.TrimSpace(origName))
	ext := strings.ToLower(filepath.Ext(origName))
	kind, ok := portfolioKindForExt(ext)
	if !ok {
		return nil, errors.New("不支持的文件类型（支持图片/视频/PDF/Word/PPT/表格）")
	}
	if err := os.MkdirAll(s.files, 0o700); err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(s.files, ".upload-*")
	if err != nil {
		return nil, err
	}
	tmpName := tmp.Name()
	limited := io.LimitReader(r, kind.MaxBytes+1)
	n, copyErr := io.Copy(tmp, limited)
	closeErr := tmp.Close()
	if copyErr != nil || closeErr != nil {
		os.Remove(tmpName)
		return nil, errors.New("读取上传文件失败")
	}
	if n == 0 {
		os.Remove(tmpName)
		return nil, errors.New("文件为空")
	}
	if n > kind.MaxBytes {
		os.Remove(tmpName)
		return nil, fmt.Errorf("%s 文件不能超过 %s", kind.Label, humanSize(kind.MaxBytes))
	}
	stored := itemID + ext
	final := filepath.Join(s.files, stored)
	if err := os.Rename(tmpName, final); err != nil {
		os.Remove(tmpName)
		return nil, err
	}
	return &PortfolioFile{Stored: stored, Orig: origName, Size: n, Kind: kind.Key}, nil
}

func humanSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%d MB", n>>20)
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", n>>10)
	default:
		return fmt.Sprintf("%d B", n)
	}
}

// updateMeta replaces intro + item metadata (title/desc/tags/hidden) and order
// from the admin list. Files are preserved by ID; removed items delete files.
func (s *portfolioStore) updateMeta(in Portfolio) (PortfolioPublic, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	byID := map[string]PortfolioItem{}
	for _, it := range s.doc.Items {
		byID[it.ID] = it
	}
	out := Portfolio{Intro: strings.TrimSpace(in.Intro), Links: normalizeLinks(in.Links), Items: []PortfolioItem{}}
	kept := map[string]bool{}
	for _, it := range in.Items {
		old, ok := byID[strings.TrimSpace(it.ID)]
		if !ok {
			return PortfolioPublic{}, errors.New("未知的作品 id：" + it.ID)
		}
		if kept[old.ID] {
			return PortfolioPublic{}, errors.New("作品 id 重复：" + old.ID)
		}
		kept[old.ID] = true
		old.Title = strings.TrimSpace(it.Title)
		old.Desc = strings.TrimSpace(it.Desc)
		old.Hidden = it.Hidden
		var tags []string
		seen := map[string]bool{}
		for _, t := range it.Tags {
			t = strings.TrimSpace(t)
			if t == "" || seen[t] {
				continue
			}
			seen[t] = true
			tags = append(tags, t)
		}
		old.Tags = tags
		out.Items = append(out.Items, old)
	}
	out = normalizePortfolio(out)
	if err := validatePortfolio(out); err != nil {
		return PortfolioPublic{}, err
	}
	prev := s.doc
	s.doc = out
	if err := s.persistLocked(); err != nil {
		s.doc = prev
		return PortfolioPublic{}, err
	}
	s.exists = true
	// Delete files of items removed from the list.
	for id, old := range byID {
		if !kept[id] {
			if old.File != nil {
				_ = os.Remove(filepath.Join(s.files, filepath.Base(old.File.Stored)))
			}
			if old.Cover != nil {
				_ = os.Remove(filepath.Join(s.files, filepath.Base(old.Cover.Stored)))
			}
		}
	}
	res := PortfolioPublic{Intro: s.doc.Intro, Links: s.doc.Links, Items: []PortfolioItemView{}}
	for _, it := range s.doc.Items {
		res.Items = append(res.Items, s.viewItem(it, false))
	}
	return res, nil
}

// deleteItem removes an item and its file.
func (s *portfolioStore) deleteItem(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var removed *PortfolioItem
	kept := make([]PortfolioItem, 0, len(s.doc.Items))
	for i := range s.doc.Items {
		if s.doc.Items[i].ID == id {
			it := s.doc.Items[i]
			removed = &it
			continue
		}
		kept = append(kept, s.doc.Items[i])
	}
	if removed == nil {
		return errors.New("作品不存在")
	}
	prev := s.doc
	s.doc = Portfolio{Intro: s.doc.Intro, Links: s.doc.Links, Items: kept}
	if err := s.persistLocked(); err != nil {
		s.doc = prev
		return err
	}
	if removed.File != nil {
		_ = os.Remove(filepath.Join(s.files, filepath.Base(removed.File.Stored)))
	}
	if removed.Cover != nil {
		_ = os.Remove(filepath.Join(s.files, filepath.Base(removed.Cover.Stored)))
	}
	_ = os.RemoveAll(s.previewDir(id))
	return nil
}

// replaceFile swaps the file of an item, keeping its id/metadata.
func (s *portfolioStore) replaceFile(id, origName string, r io.Reader) (PortfolioPublic, error) {
	s.mu.Lock()
	idx := -1
	for i := range s.doc.Items {
		if s.doc.Items[i].ID == id {
			idx = i
			break
		}
	}
	s.mu.Unlock()
	if idx < 0 {
		return PortfolioPublic{}, errors.New("作品不存在")
	}
	file, err := s.saveFile(id, origName, r)
	if err != nil {
		return PortfolioPublic{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	idx = -1
	for i := range s.doc.Items {
		if s.doc.Items[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		_ = os.Remove(filepath.Join(s.files, filepath.Base(file.Stored)))
		return PortfolioPublic{}, errors.New("作品不存在")
	}
	old := s.doc.Items[idx].File
	oldCover := s.doc.Items[idx].Cover
	s.doc.Items[idx].File = file
	if err := s.persistLocked(); err != nil {
		s.doc.Items[idx].File = old
		_ = os.Remove(filepath.Join(s.files, filepath.Base(file.Stored)))
		return PortfolioPublic{}, err
	}
	if old != nil && old.Stored != file.Stored {
		_ = os.Remove(filepath.Join(s.files, filepath.Base(old.Stored)))
	}
	if file.Kind == "image" {
		// Image covers are derived thumbnails: always regenerate for the new image.
		newCov := s.autoCoverFromImage(id, file.Stored)
		s.doc.Items[idx].Cover = newCov
		if perr := s.persistLocked(); perr != nil {
			s.doc.Items[idx].Cover = oldCover
			if newCov != nil {
				_ = os.Remove(filepath.Join(s.files, filepath.Base(newCov.Stored)))
			}
		} else if oldCover != nil && (newCov == nil || oldCover.Stored != newCov.Stored) {
			_ = os.Remove(filepath.Join(s.files, filepath.Base(oldCover.Stored)))
		}
	} else if old != nil && old.Kind == "image" && s.doc.Items[idx].Cover != nil {
		// Replaced an image with another kind: drop the auto thumbnail.
		_ = os.Remove(filepath.Join(s.files, filepath.Base(s.doc.Items[idx].Cover.Stored)))
		s.doc.Items[idx].Cover = nil
		_ = s.persistLocked()
	}
	if s.doc.Items[idx].Cover == nil && file.Kind != "image" {
		if cov := s.autoCoverFromZip(id, file.Stored); cov != nil {
			s.doc.Items[idx].Cover = cov
			if perr := s.persistLocked(); perr != nil {
				s.doc.Items[idx].Cover = nil
				_ = os.Remove(filepath.Join(s.files, filepath.Base(cov.Stored)))
			}
		}
	}
	res := PortfolioPublic{Intro: s.doc.Intro, Links: s.doc.Links, Items: []PortfolioItemView{}}
	for _, it := range s.doc.Items {
		res.Items = append(res.Items, s.viewItem(it, false))
	}
	return res, nil
}

// autoCoverFromZip extracts docProps/thumbnail.(jpeg|jpg|png) from an OOXML
// package (.docx/.xlsx) and stores it as <id>-cover.<ext>. Office/WPS
// normally embed a first-page thumbnail there. .pptx is skipped: its
// docProps thumbnail is often the template's blank placeholder, so the admin
// UI renders a real first-slide cover instead (or the default cover shows).
func (s *portfolioStore) autoCoverFromZip(itemID, stored string) *PortfolioFile {
	switch strings.ToLower(filepath.Ext(stored)) {
	case ".docx", ".xlsx":
	default:
		return nil
	}
	zr, err := zip.OpenReader(filepath.Join(s.files, filepath.Base(stored)))
	if err != nil {
		return nil
	}
	defer zr.Close()
	for _, f := range zr.File {
		name := strings.ToLower(f.Name)
		if name != "docprops/thumbnail.jpeg" && name != "docprops/thumbnail.jpg" && name != "docprops/thumbnail.png" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil
		}
		data, err := io.ReadAll(io.LimitReader(rc, 5<<20+1))
		rc.Close()
		if err != nil || len(data) == 0 || len(data) > 5<<20 {
			return nil
		}
		cext := ".jpg"
		if strings.HasSuffix(name, ".png") {
			cext = ".png"
		}
		if err := os.MkdirAll(s.files, 0o700); err != nil {
			return nil
		}
		dst := itemID + "-cover" + cext
		if err := writeFileAtomic(filepath.Join(s.files, dst), data, 0o600); err != nil {
			return nil
		}
		return &PortfolioFile{Stored: dst, Orig: "自动封面" + cext, Size: int64(len(data)), Kind: "image"}
	}
	return nil
}

const maxPortfolioCover = 10 << 20 // 10 MB

// saveCover stores a cover image (jpg/png/gif/webp) as <id>-cover<ext>.
func (s *portfolioStore) saveCover(itemID, origName string, r io.Reader) (*PortfolioFile, error) {
	origName = filepath.Base(strings.TrimSpace(origName))
	ext := strings.ToLower(filepath.Ext(origName))
	okExt := false
	for _, e := range []string{".jpg", ".jpeg", ".png", ".gif", ".webp"} {
		if e == ext {
			okExt = true
			break
		}
	}
	if !okExt {
		return nil, errors.New("封面仅支持图片（jpg/png/gif/webp）")
	}
	if err := os.MkdirAll(s.files, 0o700); err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(s.files, ".cover-*")
	if err != nil {
		return nil, err
	}
	tmpName := tmp.Name()
	n, copyErr := io.Copy(tmp, io.LimitReader(r, maxPortfolioCover+1))
	closeErr := tmp.Close()
	if copyErr != nil || closeErr != nil {
		os.Remove(tmpName)
		return nil, errors.New("读取上传文件失败")
	}
	if n == 0 {
		os.Remove(tmpName)
		return nil, errors.New("文件为空")
	}
	if n > maxPortfolioCover {
		os.Remove(tmpName)
		return nil, fmt.Errorf("封面不能超过 %s", humanSize(maxPortfolioCover))
	}
	stored := itemID + "-cover" + ext
	if err := os.Rename(tmpName, filepath.Join(s.files, stored)); err != nil {
		os.Remove(tmpName)
		return nil, err
	}
	return &PortfolioFile{Stored: stored, Orig: origName, Size: n, Kind: "image"}, nil
}

// setCover replaces (or sets) an item's cover image.
func (s *portfolioStore) setCover(id, origName string, r io.Reader) (PortfolioPublic, error) {
	s.mu.Lock()
	_, ok := s.find(id)
	s.mu.Unlock()
	if !ok {
		return PortfolioPublic{}, errors.New("作品不存在")
	}
	cover, err := s.saveCover(id, origName, r)
	if err != nil {
		return PortfolioPublic{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := -1
	for i := range s.doc.Items {
		if s.doc.Items[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		_ = os.Remove(filepath.Join(s.files, filepath.Base(cover.Stored)))
		return PortfolioPublic{}, errors.New("作品不存在")
	}
	old := s.doc.Items[idx].Cover
	s.doc.Items[idx].Cover = cover
	if err := s.persistLocked(); err != nil {
		s.doc.Items[idx].Cover = old
		_ = os.Remove(filepath.Join(s.files, filepath.Base(cover.Stored)))
		return PortfolioPublic{}, err
	}
	if old != nil && old.Stored != cover.Stored {
		_ = os.Remove(filepath.Join(s.files, filepath.Base(old.Stored)))
	}
	res := PortfolioPublic{Intro: s.doc.Intro, Links: s.doc.Links, Items: []PortfolioItemView{}}
	for _, it := range s.doc.Items {
		res.Items = append(res.Items, s.viewItem(it, false))
	}
	return res, nil
}

// removeCover clears an item's cover image.
func (s *portfolioStore) removeCover(id string) (PortfolioPublic, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := -1
	for i := range s.doc.Items {
		if s.doc.Items[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return PortfolioPublic{}, errors.New("作品不存在")
	}
	old := s.doc.Items[idx].Cover
	if old == nil {
		return PortfolioPublic{}, errors.New("该作品没有封面")
	}
	s.doc.Items[idx].Cover = nil
	if err := s.persistLocked(); err != nil {
		s.doc.Items[idx].Cover = old
		return PortfolioPublic{}, err
	}
	_ = os.Remove(filepath.Join(s.files, filepath.Base(old.Stored)))
	res := PortfolioPublic{Intro: s.doc.Intro, Links: s.doc.Links, Items: []PortfolioItemView{}}
	for _, it := range s.doc.Items {
		res.Items = append(res.Items, s.viewItem(it, false))
	}
	return res, nil
}
