package server

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/png"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/image/font/opentype"
)

const (
	certsFileName     = "certs.json"
	certsFilesDir     = "cert-files"
	certsPreviewDir   = "certs-preview"
	certsFontsDir     = "certs-fonts"
	maxCertItems      = 60
	maxCertTitle      = 80
	maxCertIssuer     = 80
	maxCertType       = 20
	maxCertDate       = 30
	maxCertDesc       = 400
	maxCertFileBytes  = 15 << 20
	maxCertFontBytes  = 30 << 20
	certPreviewMaxDim = 1400
	maxCertVersions   = 10
	maxCertWatermark  = 80
	maxCertPrevPage   = 999
	defaultCertWMText = "仅供预览，他用无效"
	defaultWMOpacity  = 30
	defaultWMSize     = 20
	defaultWMAngle    = -20
	defaultWMGap      = 70
)

// certAllowedExts lists accepted certificate formats. Images are decoded by
// the Go standard library so a watermarked preview can be generated on the
// server; PDFs are previewed in the admin browser (PDF.js) and the rendered
// page image (first page or the page picked by the admin) is uploaded back as
// the watermarked preview.
var certAllowedExts = map[string]bool{
	".jpg":  true,
	".jpeg": true,
	".png":  true,
	".gif":  true,
	".pdf":  true,
}

func certKindForExt(ext string) (string, bool) {
	ext = strings.ToLower(ext)
	if ext == ".pdf" {
		return "pdf", true
	}
	if certAllowedExts[ext] {
		return "image", true
	}
	return "", false
}

// CertFile is the stored original scan attached to a certificate item.
type CertFile struct {
	Stored string `json:"stored"` // file name under data/cert-files
	Orig   string `json:"orig"`   // original upload name
	Size   int64  `json:"size"`
	Kind   string `json:"kind"` // image
	// PreviewPage is the PDF page (1-based) the admin browser picked as the
	// preview; 0 means the first page (also the default for images).
	PreviewPage int `json:"previewPage,omitempty"`
}

// CertVersion is a previous original file kept for rollback.
type CertVersion struct {
	Version    int    `json:"version"`
	Stored     string `json:"stored"` // file name under data/cert-files
	Orig       string `json:"orig,omitempty"`
	Size       int64  `json:"size,omitempty"`
	Kind       string `json:"kind,omitempty"`
	ReplacedAt string `json:"replacedAt,omitempty"`
}

// CertVersionView is the API-facing version entry.
type CertVersionView struct {
	Version    int    `json:"version"`
	FileName   string `json:"fileName,omitempty"`
	Size       int64  `json:"size,omitempty"`
	Kind       string `json:"kind,omitempty"`
	ReplacedAt string `json:"replacedAt,omitempty"`
}

// CertWatermark configures the view-layer watermark overlay (tiled text +
// diagonal stripes).
type CertWatermark struct {
	Enabled     bool   `json:"enabled"`
	Text        string `json:"text,omitempty"`
	Opacity     int    `json:"opacity,omitempty"` // percent 5..80
	Size        int    `json:"size,omitempty"`    // font px 8..48
	Angle       int    `json:"angle,omitempty"`   // degrees -60..60
	Gap         int    `json:"gap,omitempty"`     // tile spacing px 60..400
	ShowStripes *bool  `json:"showStripes,omitempty"`
	Font        string `json:"font,omitempty"`     // stored file under data/certs-fonts (empty = built-in)
	FontName    string `json:"fontName,omitempty"` // original uploaded file name
}

// CertWatermarkView is the resolved watermark sent to the public page.
type CertWatermarkView struct {
	Enabled     bool   `json:"enabled"`
	Text        string `json:"text"`
	Opacity     int    `json:"opacity"`
	Size        int    `json:"size"`
	Angle       int    `json:"angle"`
	Gap         int    `json:"gap"`
	ShowStripes bool   `json:"showStripes"`
}

// CertItem is one certificate card.
type CertItem struct {
	ID       string        `json:"id"`
	Title    string        `json:"title"`
	Type     string        `json:"type,omitempty"`
	Issuer   string        `json:"issuer,omitempty"`
	Date     string        `json:"date,omitempty"`
	Desc     string        `json:"desc,omitempty"`
	Hidden   bool          `json:"hidden,omitempty"`
	File     *CertFile     `json:"file,omitempty"`
	Versions []CertVersion `json:"versions,omitempty"`
}

// Certs is the document stored in data/certs.json.
type Certs struct {
	Items     []CertItem     `json:"items"`
	Watermark *CertWatermark `json:"watermark,omitempty"`
}

// CertItemView is the API-facing item (adds preview/download URLs).
type CertItemView struct {
	ID             string            `json:"id"`
	Title          string            `json:"title"`
	Type           string            `json:"type,omitempty"`
	Issuer         string            `json:"issuer,omitempty"`
	Date           string            `json:"date,omitempty"`
	Desc           string            `json:"desc,omitempty"`
	Hidden         bool              `json:"hidden,omitempty"`
	Kind           string            `json:"kind"`
	Size           int64             `json:"size"`
	PreviewPage    int               `json:"previewPage,omitempty"`
	FileName       string            `json:"fileName,omitempty"`
	Preview        string            `json:"preview"`
	Download       string            `json:"download,omitempty"`
	CurrentVersion int               `json:"currentVersion,omitempty"`
	Versions       []CertVersionView `json:"versions,omitempty"`
}

// CertsPublic is the public snapshot injected into certs.html / GET /api/certs.
type CertsPublic struct {
	Items     []CertItemView    `json:"items"`
	Watermark CertWatermarkView `json:"watermark"`
}

// certsStore keeps data/certs.json, data/cert-files/* and the generated
// watermarked previews (data/certs-preview/<id>.jpg) in sync.
type certsStore struct {
	mu        sync.Mutex
	dir       string
	path      string
	files     string
	prev      string
	fonts     string
	doc       Certs
	exists    bool
	resolveWM func(string) string // placeholder resolver set by Server

	fontMu    sync.Mutex
	fontCache map[string]*opentype.Font
}

func newCertsStore(dataDir string, webFS fs.FS) *certsStore {
	s := &certsStore{
		dir:       dataDir,
		path:      filepath.Join(dataDir, certsFileName),
		files:     filepath.Join(dataDir, certsFilesDir),
		prev:      filepath.Join(dataDir, certsPreviewDir),
		fonts:     filepath.Join(dataDir, certsFontsDir),
		doc:       Certs{Items: []CertItem{}},
		fontCache: map[string]*opentype.Font{},
	}
	if b, err := os.ReadFile(s.path); err == nil {
		var d Certs
		if json.Unmarshal(b, &d) == nil {
			s.doc = normalizeCerts(d)
			s.exists = true
		}
	} else if os.IsNotExist(err) {
		// First run: seed two sample certificates (image + PDF) from the
		// embedded sample artwork so the admin list and public page are linked
		// to the same items; deleting data/certs.json reseeds them.
		s.seedSamplesLocked(webFS)
	}
	return s
}

// seedSamplesLocked creates the two default sample certificates (image and
// PDF) when no data/certs.json exists yet. It is a no-op when the sample
// assets are missing (e.g. unit tests using a bare WebFS).
func (s *certsStore) seedSamplesLocked(webFS fs.FS) {
	if webFS == nil {
		return
	}
	pngBytes, err1 := fs.ReadFile(webFS, "assets/certs/sample-certificate.png")
	pdfBytes, err2 := fs.ReadFile(webFS, "assets/certs/sample-certificate.pdf")
	if err1 != nil || err2 != nil || len(pngBytes) == 0 || len(pdfBytes) == 0 {
		return
	}
	if err := os.MkdirAll(s.files, 0o700); err != nil {
		return
	}
	imgID, pdfID := "ct-sample-image", "ct-sample-pdf"
	imgStored, pdfStored := imgID+".png", pdfID+".pdf"
	imgPath := filepath.Join(s.files, imgStored)
	if err := os.WriteFile(imgPath, pngBytes, 0o600); err != nil {
		return
	}
	if err := os.WriteFile(filepath.Join(s.files, pdfStored), pdfBytes, 0o600); err != nil {
		_ = os.Remove(imgPath)
		return
	}
	// Both samples share the same sample artwork for their base/preview (the
	// PDF was generated from that artwork); previews get the default
	// watermark baked in.
	if err := os.MkdirAll(s.prev, 0o700); err == nil {
		wm := defaultCertWatermark()
		txt := s.wmText(wm)
		if err := writeCertBaseFromFile(imgPath, s.basePath(imgID)); err == nil {
			_ = bakeCertPreviewFromBase(s.basePath(imgID), s.previewPath(imgID), wm, txt, false, watermarkFont())
		}
		if err := writeCertBaseFromFile(imgPath, s.basePath(pdfID)); err == nil {
			_ = bakeCertPreviewFromBase(s.basePath(pdfID), s.previewPath(pdfID), wm, txt, false, watermarkFont())
		}
	}
	doc := normalizeCerts(Certs{Items: []CertItem{
		{ID: imgID, Title: "示例证书（图片版）", Type: "示例类型", Issuer: "示例颁证机构", Date: "2023.06",
			Desc: "默认示例证书（图片版），可在后台编辑、替换、隐藏或删除。",
			File: &CertFile{Stored: imgStored, Orig: "sample-certificate.png", Size: int64(len(pngBytes)), Kind: "image"}},
		{ID: pdfID, Title: "示例证书（PDF版）", Type: "示例类型", Issuer: "示例颁证机构", Date: "2023.06",
			Desc: "默认示例证书（PDF 版），可在后台编辑、替换、隐藏或删除。",
			File: &CertFile{Stored: pdfStored, Orig: "sample-certificate.pdf", Size: int64(len(pdfBytes)), Kind: "pdf"}},
	}})
	if validateCerts(doc) != nil {
		return
	}
	s.doc = doc
	if err := s.persistLocked(); err != nil {
		s.doc = Certs{Items: []CertItem{}}
		return
	}
	s.exists = true
}

func certID() string {
	b := make([]byte, 5)
	if _, err := rand.Read(b); err != nil {
		return "ct"
	}
	return "ct-" + hex.EncodeToString(b)
}

func normalizeCerts(in Certs) Certs {
	out := Certs{Items: []CertItem{}}
	if in.Watermark != nil {
		w := normWatermark(*in.Watermark)
		out.Watermark = &w
	}
	seen := map[string]bool{}
	for _, it := range in.Items {
		if it.File == nil || strings.TrimSpace(it.File.Stored) == "" {
			continue
		}
		it.ID = strings.TrimSpace(it.ID)
		if it.ID == "" {
			it.ID = certID()
		}
		for seen[it.ID] {
			it.ID = certID()
		}
		seen[it.ID] = true
		it.Title = strings.TrimSpace(it.Title)
		it.Type = strings.TrimSpace(it.Type)
		it.Issuer = strings.TrimSpace(it.Issuer)
		it.Date = strings.TrimSpace(it.Date)
		it.Desc = strings.TrimSpace(it.Desc)
		it.File.Stored = filepath.Base(strings.TrimSpace(it.File.Stored))
		it.File.Orig = strings.TrimSpace(it.File.Orig)
		if k, ok := certKindForExt(filepath.Ext(it.File.Stored)); ok {
			it.File.Kind = k
		} else if strings.EqualFold(it.File.Kind, "pdf") {
			it.File.Kind = "pdf"
		} else {
			it.File.Kind = "image"
		}
		if it.File.Kind != "pdf" || it.File.PreviewPage < 1 || it.File.PreviewPage > maxCertPrevPage {
			it.File.PreviewPage = 0
		}
		vs := make([]CertVersion, 0, len(it.Versions))
		for _, v := range it.Versions {
			v.Stored = filepath.Base(strings.TrimSpace(v.Stored))
			if v.Stored == "" {
				continue
			}
			v.Orig = strings.TrimSpace(v.Orig)
			if k, ok := certKindForExt(filepath.Ext(v.Stored)); ok {
				v.Kind = k
			} else if !strings.EqualFold(v.Kind, "pdf") {
				v.Kind = "image"
			}
			vs = append(vs, v)
		}
		if len(vs) > maxCertVersions {
			vs = vs[len(vs)-maxCertVersions:]
		}
		it.Versions = vs
		if len(out.Items) >= maxCertItems {
			break
		}
		out.Items = append(out.Items, it)
	}
	return out
}

func validateCerts(d Certs) error {
	if len(d.Items) > maxCertItems {
		return fmt.Errorf("证书最多 %d 条", maxCertItems)
	}
	for i, it := range d.Items {
		n := i + 1
		if it.File == nil || it.File.Stored == "" {
			return fmt.Errorf("第 %d 条证书缺少图片", n)
		}
		if it.Title == "" {
			return fmt.Errorf("第 %d 条证书缺少名称", n)
		}
		if utf8.RuneCountInString(it.Title) > maxCertTitle {
			return fmt.Errorf("第 %d 条证书名称不超过 %d 字", n, maxCertTitle)
		}
		if utf8.RuneCountInString(it.Issuer) > maxCertIssuer {
			return fmt.Errorf("第 %d 条颁发机构不超过 %d 字", n, maxCertIssuer)
		}
		if utf8.RuneCountInString(it.Type) > maxCertType {
			return fmt.Errorf("第 %d 条证书类型不超过 %d 字", n, maxCertType)
		}
		if utf8.RuneCountInString(it.Date) > maxCertDate {
			return fmt.Errorf("第 %d 条获证时间不超过 %d 字", n, maxCertDate)
		}
		if utf8.RuneCountInString(it.Desc) > maxCertDesc {
			return fmt.Errorf("第 %d 条说明不超过 %d 字", n, maxCertDesc)
		}
		for _, v := range it.Versions {
			if utf8.RuneCountInString(v.Orig) > 200 {
				return fmt.Errorf("第 %d 条历史版本文件名过长", n)
			}
		}
	}
	return nil
}

func (s *certsStore) previewPath(id string) string {
	return filepath.Join(s.prev, filepath.Base(id)+".jpg")
}

// basePath is the clean (watermark-free) resized JPEG that previews are
// baked from, so watermark setting changes can re-bake without re-uploading.
func (s *certsStore) basePath(id string) string {
	return filepath.Join(s.prev, filepath.Base(id)+".base.jpg")
}

func (s *certsStore) persistLocked() error {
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

func (s *certsStore) viewItem(it CertItem, public bool) CertItemView {
	v := CertItemView{
		ID: it.ID, Title: it.Title, Type: it.Type, Issuer: it.Issuer, Date: it.Date, Desc: it.Desc, Hidden: it.Hidden,
	}
	if it.File != nil {
		v.Kind = it.File.Kind
		v.Size = it.File.Size
		v.FileName = it.File.Orig
		if !public {
			v.PreviewPage = it.File.PreviewPage
		}
	}
	maxVer := 0
	for _, ver := range it.Versions {
		if ver.Version > maxVer {
			maxVer = ver.Version
		}
	}
	v.CurrentVersion = maxVer + 1
	if len(it.Versions) > 0 {
		vs := make([]CertVersionView, 0, len(it.Versions))
		for _, ver := range it.Versions {
			vs = append(vs, CertVersionView{
				Version: ver.Version, FileName: ver.Orig, Size: ver.Size, Kind: ver.Kind, ReplacedAt: ver.ReplacedAt,
			})
		}
		v.Versions = vs
	}
	if public {
		v.Hidden = false
		v.Preview = "/cert-preview/" + url.PathEscape(it.ID)
		v.Download = "/cert-file/" + url.PathEscape(it.ID) + "?dl=1"
	} else {
		v.Preview = "/api/admin/certs/" + url.PathEscape(it.ID) + "/preview"
		v.Download = "/api/admin/certs/" + url.PathEscape(it.ID) + "/file?dl=1"
	}
	// Only advertise a preview URL once a preview file exists (PDFs get their
	// preview after the admin browser renders the chosen page).
	if _, err := os.Stat(s.previewPath(it.ID)); err != nil {
		v.Preview = ""
	} else if fp := cacheContentTag(s.previewPath(it.ID)); fp != "" {
		v.Preview += "?v=" + url.QueryEscape(fp)
	}
	return v
}

func (s *certsStore) snapshot(public bool) (CertsPublic, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := CertsPublic{Items: []CertItemView{}}
	for _, it := range s.doc.Items {
		if public && it.Hidden {
			continue
		}
		out.Items = append(out.Items, s.viewItem(it, public))
	}
	return out, s.exists
}

// find expects the caller to hold s.mu.
func (s *certsStore) find(id string) (CertItem, bool) {
	for _, it := range s.doc.Items {
		if it.ID == id {
			return it, true
		}
	}
	return CertItem{}, false
}

func (s *certsStore) adminViewLocked() CertsPublic {
	res := CertsPublic{Items: []CertItemView{}}
	for _, it := range s.doc.Items {
		res.Items = append(res.Items, s.viewItem(it, false))
	}
	return res
}

// certPrepared is a validated upload sitting in a temp file under
// data/cert-files, waiting to be committed under its final name.
type certPrepared struct {
	tmp  string
	ext  string
	orig string
	size int64
	kind string
}

// prepareCertFile validates an uploaded certificate (image or PDF) and keeps
// it in a temp file; nothing else is touched, so a failed validation never
// disturbs an existing certificate file.
func (s *certsStore) prepareCertFile(origName string, r io.Reader) (*certPrepared, error) {
	origName = filepath.Base(strings.TrimSpace(origName))
	ext := strings.ToLower(filepath.Ext(origName))
	kind, ok := certKindForExt(ext)
	if !ok {
		return nil, errors.New("证书仅支持 JPG / PNG / GIF 图片或 PDF")
	}
	if err := os.MkdirAll(s.files, 0o700); err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(s.files, ".cert-*")
	if err != nil {
		return nil, err
	}
	tmpName := tmp.Name()
	n, copyErr := io.Copy(tmp, io.LimitReader(r, maxCertFileBytes+1))
	closeErr := tmp.Close()
	if copyErr != nil || closeErr != nil {
		os.Remove(tmpName)
		return nil, errors.New("读取上传文件失败")
	}
	if n == 0 {
		os.Remove(tmpName)
		return nil, errors.New("文件为空")
	}
	if n > maxCertFileBytes {
		os.Remove(tmpName)
		return nil, fmt.Errorf("证书文件不能超过 %s", humanSize(maxCertFileBytes))
	}
	if kind == "image" && !certImageOK(tmpName) {
		os.Remove(tmpName)
		return nil, errors.New("图片无法解析，请上传 JPG / PNG / GIF 图片")
	}
	if kind == "pdf" && !looksLikePDF(tmpName) {
		os.Remove(tmpName)
		return nil, errors.New("PDF 文件无法解析，请重新导出后上传")
	}
	return &certPrepared{tmp: tmpName, ext: ext, orig: origName, size: n, kind: kind}, nil
}

// finalizeCertFile moves a prepared upload to data/cert-files/<id><ext> and
// generates the clean base + watermarked preview for images (PDFs get theirs
// later from the admin browser via setPreviewFromImage).
func (s *certsStore) finalizeCertFile(id string, p *certPrepared, wm CertWatermark) (*CertFile, error) {
	stored := id + p.ext
	final := filepath.Join(s.files, stored)
	if err := os.Rename(p.tmp, final); err != nil {
		return nil, err
	}
	p.tmp = ""
	if p.kind == "image" {
		if err := os.MkdirAll(s.prev, 0o700); err != nil {
			_ = os.Remove(final)
			return nil, err
		}
		if err := writeCertBaseFromFile(final, s.basePath(id)); err != nil {
			_ = os.Remove(final)
			return nil, errors.New("生成预览底图失败：" + err.Error())
		}
		if err := bakeCertPreviewFromBase(s.basePath(id), s.previewPath(id), wm, s.wmText(wm), false, s.fontFor(wm)); err != nil {
			_ = os.Remove(final)
			_ = os.Remove(s.basePath(id))
			_ = os.Remove(s.previewPath(id))
			return nil, errors.New("生成水印预览失败：" + err.Error())
		}
	}
	return &CertFile{Stored: stored, Orig: p.orig, Size: p.size, Kind: p.kind}, nil
}

// saveCertFile validates and stores an uploaded certificate under
// data/cert-files/<id><ext>. When any step fails nothing is left behind.
func (s *certsStore) saveCertFile(id, origName string, r io.Reader) (*CertFile, error) {
	p, err := s.prepareCertFile(origName, r)
	if err != nil {
		return nil, err
	}
	wm := s.watermark()
	cf, ferr := s.finalizeCertFile(id, p, wm)
	if ferr != nil {
		if p.tmp != "" {
			_ = os.Remove(p.tmp)
		}
		return nil, ferr
	}
	return cf, nil
}

func looksLikePDF(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	b := make([]byte, 5)
	if _, err := io.ReadFull(f, b); err != nil {
		return false
	}
	return string(b) == "%PDF-"
}

// wmLocked returns the current watermark settings (caller holds s.mu).
func (s *certsStore) wmLocked() CertWatermark {
	if s.doc.Watermark == nil {
		return defaultCertWatermark()
	}
	return normWatermark(*s.doc.Watermark)
}

// wmText resolves watermark text placeholders via the Server resolver.
func (s *certsStore) wmText(wm CertWatermark) string {
	raw := wm.Text
	if strings.TrimSpace(raw) == "" {
		raw = defaultCertWMText
	}
	if s.resolveWM != nil {
		raw = s.resolveWM(raw)
	}
	out := cleanWatermarkText(raw)
	if out == "" {
		out = defaultCertWMText
	}
	return out
}

// ensureBaseLocked makes sure a clean resized base JPEG exists for id. For
// PDF certificates without a base yet it adopts an existing preview (legacy
// data) and reports skipStripes=true because that preview already has stripes.
func (s *certsStore) ensureBaseLocked(id string, it *CertItem) (skipStripes bool, ok bool) {
	base := s.basePath(id)
	if _, err := os.Stat(base); err == nil {
		return false, true
	}
	if it == nil || it.File == nil {
		return false, false
	}
	if it.File.Kind == "image" {
		if err := writeCertBaseFromFile(filepath.Join(s.files, filepath.Base(it.File.Stored)), base); err == nil {
			return false, true
		}
		return false, false
	}
	if prev, err := os.ReadFile(s.previewPath(id)); err == nil && len(prev) > 0 {
		if err := os.MkdirAll(s.prev, 0o700); err == nil && writeFileAtomic(base, prev, 0o600) == nil {
			return true, true
		}
	}
	return false, false
}

// bakePreviewLocked (re)builds the public watermarked preview from the base.
func (s *certsStore) bakePreviewLocked(id string, it *CertItem, wm CertWatermark) error {
	skip, ok := s.ensureBaseLocked(id, it)
	if !ok {
		return errors.New("缺少预览底图")
	}
	return bakeCertPreviewFromBase(s.basePath(id), s.previewPath(id), wm, s.wmText(wm), skip, s.fontFor(wm))
}

// rebakeAllPreviewsLocked re-bakes every preview so watermark changes take
// effect immediately (caller holds s.mu).
func (s *certsStore) rebakeAllPreviewsLocked() {
	wm := s.wmLocked()
	for i := range s.doc.Items {
		it := &s.doc.Items[i]
		if it.File == nil {
			continue
		}
		_ = s.bakePreviewLocked(it.ID, it, wm)
	}
}

// rebuildPreview lazily regenerates a missing preview for the public handler.
func (s *certsStore) rebuildPreview(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	it, ok := s.find(id)
	if !ok {
		return errors.New("证书不存在")
	}
	return s.bakePreviewLocked(it.ID, &it, s.wmLocked())
}

// setPreviewFromImage stores a clean base + baked preview rendered by the
// admin browser (used for PDF certificates, whose preview page is rendered by
// PDF.js). The uploaded image has no watermark; text/stripes are baked here.
// page is the 1-based PDF page the browser rendered (0 = leave the stored
// choice untouched) and is persisted so the admin page can show/edit it.
func (s *certsStore) setPreviewFromImage(id string, page int, r io.Reader) error {
	if page < 0 || page > maxCertPrevPage {
		return fmt.Errorf("预览页码必须在 1–%d 之间", maxCertPrevPage)
	}
	data, err := io.ReadAll(io.LimitReader(r, 8<<20+1))
	if err != nil || len(data) == 0 {
		return errors.New("读取预览图失败")
	}
	if len(data) > 8<<20 {
		return errors.New("预览图不能超过 8 MB")
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return errors.New("预览图无法解析")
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
		return errors.New("证书不存在")
	}
	it := &s.doc.Items[idx]
	if it.File == nil {
		return errors.New("证书原件缺失")
	}
	prevPage := it.File.PreviewPage
	if page > 0 {
		it.File.PreviewPage = page
	}
	restorePage := func() { it.File.PreviewPage = prevPage }
	if err := os.MkdirAll(s.prev, 0o700); err != nil {
		restorePage()
		return err
	}
	if err := writeCertBaseFile(s.basePath(id), img); err != nil {
		restorePage()
		return err
	}
	wm := s.wmLocked()
	if err := bakeCertPreviewFromBase(s.basePath(id), s.previewPath(id), wm, s.wmText(wm), false, s.fontFor(wm)); err != nil {
		restorePage()
		return err
	}
	if err := s.persistLocked(); err != nil {
		restorePage()
		return err
	}
	return nil
}

func certImageOK(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		return false
	}
	b := img.Bounds()
	return b.Dx() > 0 && b.Dy() > 0
}

// addItemWithID appends a certificate whose id matches the saved file prefix.
func (s *certsStore) addItemWithID(id, title, certType, issuer, date, desc string, file *CertFile) (CertItem, error) {
	if title == "" && file != nil {
		title = strings.TrimSuffix(file.Orig, filepath.Ext(file.Orig))
	}
	item := CertItem{
		ID: id, Title: strings.TrimSpace(title), Type: strings.TrimSpace(certType),
		Issuer: strings.TrimSpace(issuer), Date: strings.TrimSpace(date),
		Desc: strings.TrimSpace(desc), File: file,
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.doc.Items) >= maxCertItems {
		return CertItem{}, fmt.Errorf("证书最多 %d 条", maxCertItems)
	}
	next := Certs{Items: append(append([]CertItem(nil), s.doc.Items...), item), Watermark: s.doc.Watermark}
	next = normalizeCerts(next)
	if err := validateCerts(next); err != nil {
		return CertItem{}, err
	}
	prev := s.doc
	s.doc = next
	if err := s.persistLocked(); err != nil {
		s.doc = prev
		return CertItem{}, err
	}
	s.exists = true
	return item, nil
}

// updateMeta replaces item metadata/order from the admin list. Files are kept
// by ID; items removed from the list are deleted together with their files.
func (s *certsStore) updateMeta(in Certs) (CertsPublic, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	byID := map[string]CertItem{}
	for _, it := range s.doc.Items {
		byID[it.ID] = it
	}
	out := Certs{Items: []CertItem{}, Watermark: s.doc.Watermark}
	kept := map[string]bool{}
	for _, it := range in.Items {
		old, ok := byID[strings.TrimSpace(it.ID)]
		if !ok {
			return CertsPublic{}, errors.New("未知的证书 id：" + it.ID)
		}
		if kept[old.ID] {
			return CertsPublic{}, errors.New("证书 id 重复：" + old.ID)
		}
		kept[old.ID] = true
		old.Title = strings.TrimSpace(it.Title)
		old.Type = strings.TrimSpace(it.Type)
		old.Issuer = strings.TrimSpace(it.Issuer)
		old.Date = strings.TrimSpace(it.Date)
		old.Desc = strings.TrimSpace(it.Desc)
		old.Hidden = it.Hidden
		out.Items = append(out.Items, old)
	}
	out = normalizeCerts(out)
	if err := validateCerts(out); err != nil {
		return CertsPublic{}, err
	}
	prev := s.doc
	s.doc = out
	if err := s.persistLocked(); err != nil {
		s.doc = prev
		return CertsPublic{}, err
	}
	s.exists = true
	for id, old := range byID {
		if !kept[id] {
			if old.File != nil {
				_ = os.Remove(filepath.Join(s.files, filepath.Base(old.File.Stored)))
			}
			for _, v := range old.Versions {
				_ = os.Remove(filepath.Join(s.files, filepath.Base(v.Stored)))
			}
			_ = os.Remove(s.previewPath(id))
			_ = os.Remove(s.basePath(id))
		}
	}
	return s.adminViewLocked(), nil
}

// deleteItem removes one certificate, its original file and its preview.
func (s *certsStore) deleteItem(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var removed *CertItem
	kept := make([]CertItem, 0, len(s.doc.Items))
	for i := range s.doc.Items {
		if s.doc.Items[i].ID == id {
			it := s.doc.Items[i]
			removed = &it
			continue
		}
		kept = append(kept, s.doc.Items[i])
	}
	if removed == nil {
		return errors.New("证书不存在")
	}
	prev := s.doc
	s.doc = Certs{Items: kept, Watermark: prev.Watermark}
	if err := s.persistLocked(); err != nil {
		s.doc = prev
		return err
	}
	if removed.File != nil {
		_ = os.Remove(filepath.Join(s.files, filepath.Base(removed.File.Stored)))
	}
	for _, v := range removed.Versions {
		_ = os.Remove(filepath.Join(s.files, filepath.Base(v.Stored)))
	}
	_ = os.Remove(s.previewPath(id))
	_ = os.Remove(s.basePath(id))
	return nil
}

// nowStamp returns the timestamp stored with a replaced certificate version.
func nowStamp() string {
	return time.Now().Format("2006-01-02 15:04")
}

func certCurrentVersion(it CertItem) int {
	maxVer := 0
	for _, v := range it.Versions {
		if v.Version > maxVer {
			maxVer = v.Version
		}
	}
	return maxVer + 1
}

// trimCertVersions keeps at most maxCertVersions entries (newest last) and
// returns the stored file names that were dropped.
func trimCertVersions(vs []CertVersion) ([]CertVersion, []string) {
	if len(vs) <= maxCertVersions {
		return vs, nil
	}
	drop := vs[:len(vs)-maxCertVersions]
	names := make([]string, 0, len(drop))
	for _, d := range drop {
		if d.Stored != "" {
			names = append(names, filepath.Base(d.Stored))
		}
	}
	return append([]CertVersion(nil), vs[len(vs)-maxCertVersions:]...), names
}

// replaceFile swaps the original of an existing certificate, keeping
// id/metadata and archiving the previous original as a version snapshot.
func (s *certsStore) replaceFile(id, origName string, r io.Reader) (CertsPublic, error) {
	p, err := s.prepareCertFile(origName, r)
	if err != nil {
		return CertsPublic{}, err
	}
	cleanupTmp := func() {
		if p.tmp != "" {
			_ = os.Remove(p.tmp)
		}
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
		cleanupTmp()
		return CertsPublic{}, errors.New("证书不存在")
	}
	it := &s.doc.Items[idx]
	old := it.File
	prevVersions := append([]CertVersion(nil), it.Versions...)
	curVer := certCurrentVersion(*it)
	wm := s.wmLocked()

	// 1) archive the previous original under a versioned file name.
	var archived *CertVersion
	archStored := ""
	if old != nil {
		archStored = id + "-v" + strconv.Itoa(curVer) + strings.ToLower(filepath.Ext(old.Stored))
		oldPath := filepath.Join(s.files, filepath.Base(old.Stored))
		if rerr := os.Rename(oldPath, filepath.Join(s.files, archStored)); rerr == nil {
			archived = &CertVersion{
				Version: curVer, Stored: archStored, Orig: old.Orig, Size: old.Size,
				Kind: old.Kind, ReplacedAt: nowStamp(),
			}
		} else if !os.IsNotExist(rerr) {
			cleanupTmp()
			return CertsPublic{}, errors.New("归档旧版本失败：" + rerr.Error())
		}
	}
	rollbackArchive := func() {
		if archived != nil {
			_ = os.Rename(filepath.Join(s.files, archStored), filepath.Join(s.files, filepath.Base(old.Stored)))
		}
	}

	// 2) commit the new file under <id><ext> (generates base + preview for images).
	newFile, ferr := s.finalizeCertFile(id, p, wm)
	if ferr != nil {
		rollbackArchive()
		cleanupTmp()
		return CertsPublic{}, ferr
	}

	// 3) update metadata / versions and persist.
	it.File = newFile
	itVersions := prevVersions
	if archived != nil {
		itVersions = append(append([]CertVersion(nil), prevVersions...), *archived)
	}
	itVersions, dropped := trimCertVersions(itVersions)
	it.Versions = itVersions
	if newFile.Kind == "pdf" {
		// A PDF has no server-generated preview; drop the previous preview and
		// base and let the admin browser render/upload a new first-page preview.
		_ = os.Remove(s.previewPath(id))
		_ = os.Remove(s.basePath(id))
	}
	if perr := s.persistLocked(); perr != nil {
		it.File = old
		it.Versions = prevVersions
		_ = os.Remove(filepath.Join(s.files, filepath.Base(newFile.Stored)))
		rollbackArchive()
		_ = os.Remove(s.basePath(id))
		if old != nil && old.Kind == "image" {
			if _, ok := s.ensureBaseLocked(id, it); ok {
				_ = s.bakePreviewLocked(id, it, wm)
			}
		}
		return CertsPublic{}, perr
	}
	for _, name := range dropped {
		_ = os.Remove(filepath.Join(s.files, name))
	}
	return s.adminViewLocked(), nil
}

// restoreVersion makes an archived version the current original again; the
// previously current original is archived as a new history entry.
func (s *certsStore) restoreVersion(id string, ver int) (CertsPublic, error) {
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
		return CertsPublic{}, errors.New("证书不存在")
	}
	it := &s.doc.Items[idx]
	vi := -1
	for i, v := range it.Versions {
		if v.Version == ver {
			vi = i
			break
		}
	}
	if vi < 0 {
		return CertsPublic{}, errors.New("版本不存在")
	}
	target := it.Versions[vi]
	old := it.File
	if old == nil {
		return CertsPublic{}, errors.New("当前证书文件缺失")
	}
	prevVersions := append([]CertVersion(nil), it.Versions...)
	curVer := certCurrentVersion(*it)

	// Archive the current original.
	archStored := id + "-v" + strconv.Itoa(curVer) + strings.ToLower(filepath.Ext(old.Stored))
	archivedPath := filepath.Join(s.files, archStored)
	oldPath := filepath.Join(s.files, filepath.Base(old.Stored))
	archived := false
	if rerr := os.Rename(oldPath, archivedPath); rerr == nil {
		archived = true
	} else if !os.IsNotExist(rerr) {
		return CertsPublic{}, errors.New("归档当前版本失败：" + rerr.Error())
	}
	// Move the chosen version file into the current slot.
	curExt := strings.ToLower(filepath.Ext(target.Stored))
	curStored := id + curExt
	curPath := filepath.Join(s.files, curStored)
	targetPath := filepath.Join(s.files, filepath.Base(target.Stored))
	if rerr := os.Rename(targetPath, curPath); rerr != nil {
		if archived {
			_ = os.Rename(archivedPath, oldPath)
		}
		return CertsPublic{}, errors.New("切换版本文件失败：" + rerr.Error())
	}
	newVersions := make([]CertVersion, 0, len(prevVersions))
	for i, v := range prevVersions {
		if i != vi {
			newVersions = append(newVersions, v)
		}
	}
	if archived {
		newVersions = append(newVersions, CertVersion{
			Version: curVer, Stored: archStored, Orig: old.Orig, Size: old.Size,
			Kind: old.Kind, ReplacedAt: nowStamp(),
		})
	}
	newVersions, dropped := trimCertVersions(newVersions)
	it.File = &CertFile{Stored: curStored, Orig: target.Orig, Size: target.Size, Kind: target.Kind}
	it.Versions = newVersions

	if it.File.Kind == "image" {
		rebuild := func() error {
			if perr := os.MkdirAll(s.prev, 0o700); perr != nil {
				return perr
			}
			if perr := writeCertBaseFromFile(curPath, s.basePath(id)); perr != nil {
				return errors.New("生成预览底图失败：" + perr.Error())
			}
			wm := s.wmLocked()
			if perr := bakeCertPreviewFromBase(s.basePath(id), s.previewPath(id), wm, s.wmText(wm), false, s.fontFor(wm)); perr != nil {
				return errors.New("生成水印预览失败：" + perr.Error())
			}
			return nil
		}
		if bizErr := rebuild(); bizErr != nil {
			_ = os.Remove(s.basePath(id))
			_ = os.Rename(curPath, targetPath)
			if archived {
				_ = os.Rename(archivedPath, oldPath)
			}
			return CertsPublic{}, bizErr
		}
	} else {
		_ = os.Remove(s.previewPath(id))
		_ = os.Remove(s.basePath(id))
	}
	if perr := s.persistLocked(); perr != nil {
		it.File = old
		it.Versions = prevVersions
		_ = os.Rename(curPath, targetPath)
		if archived {
			_ = os.Rename(archivedPath, oldPath)
		}
		_ = os.Remove(s.basePath(id))
		if old.Kind == "image" {
			if _, ok := s.ensureBaseLocked(id, it); ok {
				_ = s.bakePreviewLocked(id, it, s.wmLocked())
			}
		}
		return CertsPublic{}, perr
	}
	for _, name := range dropped {
		_ = os.Remove(filepath.Join(s.files, name))
	}
	return s.adminViewLocked(), nil
}

// defaultCertWatermark returns the default watermark settings.
func defaultCertWatermark() CertWatermark {
	st := true
	return CertWatermark{
		Enabled: true, Text: defaultCertWMText, Opacity: defaultWMOpacity,
		Size: defaultWMSize, Angle: defaultWMAngle, Gap: defaultWMGap, ShowStripes: &st,
	}
}

// normWatermark trims/clamps watermark settings into valid ranges.
func normWatermark(in CertWatermark) CertWatermark {
	out := in
	out.Text = strings.TrimSpace(out.Text)
	if out.Text == "" {
		out.Text = defaultCertWMText
	}
	if rs := []rune(out.Text); len(rs) > maxCertWatermark {
		out.Text = string(rs[:maxCertWatermark])
	}
	switch {
	case out.Opacity == 0:
		out.Opacity = defaultWMOpacity
	case out.Opacity < 5:
		out.Opacity = 5
	case out.Opacity > 80:
		out.Opacity = 80
	}
	switch {
	case out.Size == 0:
		out.Size = defaultWMSize
	case out.Size < 8:
		out.Size = 8
	case out.Size > 48:
		out.Size = 48
	}
	if out.Angle < -60 {
		out.Angle = -60
	} else if out.Angle > 60 {
		out.Angle = 60
	}
	switch {
	case out.Gap == 0:
		out.Gap = defaultWMGap
	case out.Gap < 60:
		out.Gap = 60
	case out.Gap > 400:
		out.Gap = 400
	}
	if out.ShowStripes == nil {
		st := true
		out.ShowStripes = &st
	}
	out.Font = filepath.Base(strings.TrimSpace(out.Font))
	if out.Font == "." {
		out.Font = ""
	}
	if strings.HasPrefix(out.Font, "font-") {
		// custom uploaded font file
	} else if _, ok := certBuiltinFontByID(strings.ToLower(out.Font)); ok {
		out.Font = strings.ToLower(out.Font)
		if out.Font != "sans" {
			out.FontName = ""
		}
	} else {
		out.Font = ""
	}
	out.FontName = strings.TrimSpace(out.FontName)
	if rs := []rune(out.FontName); len(rs) > 120 {
		out.FontName = string(rs[:120])
	}
	return out
}

// fontPath returns the stored path of an uploaded watermark font.
func (s *certsStore) fontPath(name string) string {
	return filepath.Join(s.fonts, filepath.Base(name))
}

// fontFor returns the parsed watermark font for wm: either an uploaded custom
// font (stored name "font-…") or a built-in font id (sans / serif / kai);
// falls back to the built-in sans font.
func (s *certsStore) fontFor(wm CertWatermark) *opentype.Font {
	name := filepath.Base(strings.TrimSpace(wm.Font))
	if strings.HasPrefix(name, "font-") {
		s.fontMu.Lock()
		cached := s.fontCache[name]
		s.fontMu.Unlock()
		if cached != nil {
			return cached
		}
		if b, err := os.ReadFile(s.fontPath(name)); err == nil {
			if f, perr := opentype.Parse(b); perr == nil {
				s.fontMu.Lock()
				s.fontCache[name] = f
				s.fontMu.Unlock()
				return f
			}
		}
	} else if name != "" && name != "." {
		if f := builtinWatermarkFont(name); f != nil {
			return f
		}
	}
	return watermarkFont()
}

// setWatermarkFontID switches to a built-in font id (sans / serif / kai) and
// re-bakes all previews. Any previously uploaded custom font file is removed.
func (s *certsStore) setWatermarkFontID(id string) (CertWatermark, error) {
	id = strings.ToLower(strings.TrimSpace(id))
	if _, ok := certBuiltinFontByID(id); !ok {
		return CertWatermark{}, errors.New("未知的内置字体")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prev := s.doc
	wm := s.wmLocked()
	oldFont := wm.Font
	wm.Font = id
	wm.FontName = ""
	s.doc.Watermark = &wm
	if err := s.persistLocked(); err != nil {
		s.doc = prev
		return CertWatermark{}, err
	}
	s.exists = true
	if strings.HasPrefix(oldFont, "font-") {
		_ = os.Remove(s.fontPath(oldFont))
		s.fontMu.Lock()
		delete(s.fontCache, filepath.Base(oldFont))
		s.fontMu.Unlock()
	}
	s.rebakeAllPreviewsLocked()
	return wm, nil
}

// setWatermarkFont validates and stores an uploaded TTF/OTF font, makes it
// the active watermark font and re-bakes all previews.
func (s *certsStore) setWatermarkFont(origName string, r io.Reader) (CertWatermark, error) {
	origName = filepath.Base(strings.TrimSpace(origName))
	ext := strings.ToLower(filepath.Ext(origName))
	if ext != ".ttf" && ext != ".otf" {
		return CertWatermark{}, errors.New("仅支持 TTF / OTF 字体文件（TTC 请先导出为单个字体）")
	}
	data, err := io.ReadAll(io.LimitReader(r, maxCertFontBytes+1))
	if err != nil || len(data) == 0 {
		return CertWatermark{}, errors.New("读取字体文件失败")
	}
	if len(data) > maxCertFontBytes {
		return CertWatermark{}, fmt.Errorf("字体文件不能超过 %s", humanSize(maxCertFontBytes))
	}
	if _, perr := opentype.Parse(data); perr != nil {
		return CertWatermark{}, errors.New("字体文件无法解析，请上传有效的 TTF / OTF 字体")
	}
	if err := os.MkdirAll(s.fonts, 0o700); err != nil {
		return CertWatermark{}, err
	}
	stored := "font-" + strings.TrimPrefix(certID(), "ct-") + ext
	if err := os.WriteFile(s.fontPath(stored), data, 0o600); err != nil {
		return CertWatermark{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prev := s.doc
	wm := s.wmLocked()
	oldFont := wm.Font
	wm.Font = stored
	wm.FontName = origName
	if rs := []rune(wm.FontName); len(rs) > 120 {
		wm.FontName = string(rs[:120])
	}
	s.doc.Watermark = &wm
	if err := s.persistLocked(); err != nil {
		s.doc = prev
		_ = os.Remove(s.fontPath(stored))
		return CertWatermark{}, err
	}
	s.exists = true
	if oldFont != "" && oldFont != stored {
		_ = os.Remove(s.fontPath(oldFont))
		s.fontMu.Lock()
		delete(s.fontCache, filepath.Base(oldFont))
		s.fontMu.Unlock()
	}
	s.rebakeAllPreviewsLocked()
	return wm, nil
}

// clearWatermarkFont removes the custom font and reverts to the built-in one.
func (s *certsStore) clearWatermarkFont() (CertWatermark, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	prev := s.doc
	wm := s.wmLocked()
	oldFont := wm.Font
	wm.Font = ""
	wm.FontName = ""
	s.doc.Watermark = &wm
	if err := s.persistLocked(); err != nil {
		s.doc = prev
		return CertWatermark{}, err
	}
	s.exists = true
	if oldFont != "" {
		_ = os.Remove(s.fontPath(oldFont))
		s.fontMu.Lock()
		delete(s.fontCache, filepath.Base(oldFont))
		s.fontMu.Unlock()
	}
	s.rebakeAllPreviewsLocked()
	return wm, nil
}

// watermark returns the stored watermark settings (or defaults).
func (s *certsStore) watermark() CertWatermark {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.doc.Watermark == nil {
		return defaultCertWatermark()
	}
	return normWatermark(*s.doc.Watermark)
}

// setWatermark stores watermark settings (view-layer text + tile params).
func (s *certsStore) setWatermark(in CertWatermark) (CertWatermark, error) {
	if utf8.RuneCountInString(strings.TrimSpace(in.Text)) > maxCertWatermark {
		return CertWatermark{}, fmt.Errorf("水印内容不超过 %d 字", maxCertWatermark)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prev := s.doc
	if strings.TrimSpace(in.Font) == "" {
		// Text/param saves from the UI don't carry the font fields; keep the
		// currently selected custom font unless it is explicitly cleared.
		cur := s.wmLocked()
		in.Font = cur.Font
		in.FontName = cur.FontName
	}
	wm := normWatermark(in)
	s.doc.Watermark = &wm
	if err := s.persistLocked(); err != nil {
		s.doc = prev
		return CertWatermark{}, err
	}
	s.exists = true
	// Re-bake every preview so the new text/params apply immediately.
	s.rebakeAllPreviewsLocked()
	return wm, nil
}
