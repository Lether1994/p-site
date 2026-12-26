// Package server wires HTTP routes for the site: public static pages (with a
// server-rendered unified navigation), the admin auth/settings endpoints and
// later the certificate/portfolio/KB APIs.
package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	stdhtml "html"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Lether1994/p-site/internal/auth"
)

const cookieName = "site_admin"

// Config holds everything the HTTP handler needs.
type Config struct {
	DataDir       string
	WebFS         fs.FS // rooted at the template web/ directory
	ContentFS     fs.FS // optional user content dir, overrides public pages
	SiteCfg       SiteConfig
	AdminHash     string
	AdminHashPath string // optional path to persist password changes
	ConfigPath    string // optional path to persist site config changes
	SessionSecret []byte // >= 32 bytes
	SessionTTL    time.Duration
	Now           func() time.Time
	// GeneratedInitialPassword is set by cmd/site when no ADMIN_PASSWORD /
	// ADMIN_PASSWORD_HASH was configured and a random initial password was
	// generated (and logged once). Such a password is already strong, so the
	// first login does not force changing it. Explicitly configured initial
	// passwords still require changing on first login (when admin.json is absent).
	GeneratedInitialPassword bool
	// TrustProxyHeaders makes clientIP trust CF-Connecting-IP / X-Forwarded-For
	// headers. Off by default: only enable when the service sits behind a
	// reverse proxy that overwrites those headers, otherwise clients can forge
	// them to bypass rate limits.
	TrustProxyHeaders bool
	// SeedSamples seeds first-run demo content (sample portfolio items and a
	// sample knowledge-base doc) when the data dir has no portfolio.json/kb.json
	// yet. Production (cmd/site) sets it; tests leave it off unless they test
	// seeding themselves.
	SeedSamples bool
}

// Server implements http.Handler.
type Server struct {
	cfg       Config
	sessions  *auth.Sessions
	limiter   *auth.Limiter
	dlGate    *downloadGate
	dlLimiter *auth.Limiter
	ai        *aiStore
	adminFS   fs.FS
	mux       *http.ServeMux

	mu             sync.RWMutex
	site           SiteConfig
	adminKey       string
	mustChangePass bool

	resumes  *resumeStore
	tplFS    fs.FS
	tplList  []ResumeTemplate
	tplStore *templateStore

	portfolio *portfolioStore
	home      *homeStore
	certs     *certsStore
	kb        *kbStore
	guestbook *guestbookStore
}

// New validates cfg and builds the router.
func New(cfg Config) (*Server, error) {
	if cfg.WebFS == nil {
		return nil, errors.New("server: WebFS is required")
	}
	if cfg.AdminHash == "" {
		return nil, errors.New("server: AdminHash is required")
	}
	if len(cfg.SessionSecret) < 32 {
		return nil, errors.New("server: SessionSecret must be at least 32 bytes")
	}
	if cfg.SessionTTL <= 0 {
		cfg.SessionTTL = 12 * time.Hour
	}
	adminFS, err := fs.Sub(cfg.WebFS, "admin")
	if err != nil {
		return nil, err
	}
	siteCfg := NormalizeSiteConfig(cfg.SiteCfg)
	if err := ValidateModules(siteCfg.Modules); err != nil {
		return nil, errors.New("server: invalid modules: " + err.Error())
	}

	mustChange := false
	if cfg.AdminHashPath != "" && !cfg.GeneratedInitialPassword {
		if _, serr := os.Stat(cfg.AdminHashPath); os.IsNotExist(serr) {
			// First deployment with an explicitly configured initial password
			// (ADMIN_PASSWORD / ADMIN_PASSWORD_HASH): force changing it on first
			// login. Randomly generated startup passwords skip this.
			mustChange = true
		}
	}
	s := &Server{
		cfg:            cfg,
		adminFS:        adminFS,
		site:           siteCfg,
		adminKey:       cfg.AdminHash,
		mustChangePass: mustChange,
	}
	if cfg.DataDir != "" {
		s.resumes = newResumeStore(cfg.DataDir, cfg.WebFS, cfg.SeedSamples)
	}
	if cfg.DataDir != "" {
		s.dlGate = newDownloadGate(cfg.DataDir)
		if cfg.Now != nil {
			s.dlGate.now = cfg.Now
		}
	}
	if cfg.DataDir != "" {
		s.ai = newAIStore(cfg.DataDir)
	}
	if list, sub, terr := resumeTemplates(cfg.WebFS); terr == nil {
		s.tplList, s.tplFS = list, sub
	}
	if cfg.DataDir != "" {
		s.tplStore = newTemplateStore(cfg.DataDir)
	}
	if cfg.DataDir != "" {
		s.portfolio = newPortfolioStore(cfg.DataDir, cfg.WebFS, cfg.SeedSamples)
		s.home = newHomeStore(cfg.DataDir)
		s.certs = newCertsStore(cfg.DataDir, cfg.WebFS)
		s.kb = newKBStore(cfg.DataDir, cfg.WebFS, cfg.SeedSamples)
		s.guestbook = newGuestbookStore(cfg.DataDir, cfg.SessionSecret)
		s.certs.resolveWM = func(raw string) string {
			c := s.cfgSnap()
			repl := strings.NewReplacer("{owner}", c.Owner, "{site}", c.Title, "{date}", time.Now().Format("2006-01-02"))
			return repl.Replace(raw)
		}
	}
	var sessionEpoch uint64
	if cfg.AdminHashPath != "" {
		if _, ep, ok, lerr := LoadAdminState(cfg.AdminHashPath); lerr == nil && ok {
			sessionEpoch = ep
		}
	}
	s.sessions = &auth.Sessions{Secret: cfg.SessionSecret, TTL: cfg.SessionTTL, Now: cfg.Now, Epoch: sessionEpoch}
	s.limiter = auth.NewLimiter(5, 15*time.Minute, 15*time.Minute)
	s.dlLimiter = auth.NewLimiter(5, 15*time.Minute, 15*time.Minute)
	if cfg.Now != nil {
		s.limiter.Now = cfg.Now
		s.dlLimiter.Now = cfg.Now
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", s.handleHealth)
	mux.HandleFunc("GET /api/site", s.handleSite)
	mux.HandleFunc("POST /api/admin/login", s.handleLogin)
	mux.HandleFunc("POST /api/admin/logout", s.handleLogout)
	mux.Handle("GET /api/admin/session", s.requireAuth(http.HandlerFunc(s.handleSession)))
	mux.Handle("GET /api/admin/overview", s.requireAuth(http.HandlerFunc(s.handleOverview)))
	mux.Handle("GET /api/admin/settings", s.requireAuth(http.HandlerFunc(s.handleGetSettings)))
	mux.Handle("GET /api/admin/dock-icons", s.requireAuth(http.HandlerFunc(s.handleDockIcons)))
	mux.Handle("PUT /api/admin/settings/general", s.requireAuth(http.HandlerFunc(s.handleUpdateGeneral)))
	mux.Handle("PUT /api/admin/settings/modules", s.requireAuth(http.HandlerFunc(s.handleUpdateModules)))
	mux.Handle("POST /api/admin/password", s.requireAuth(http.HandlerFunc(s.handleChangePassword)))
	mux.Handle("POST /api/admin/avatar", s.requireAuth(http.HandlerFunc(s.handleAvatarUpload)))
	mux.HandleFunc("GET /media/avatars/{name}", s.handleAvatarMedia)
	mux.HandleFunc("GET /media/home/{name}", s.handleHomePhotoMedia)
	mux.Handle("GET /api/admin/home", s.requireAuth(http.HandlerFunc(s.handleGetHome)))
	mux.Handle("PUT /api/admin/home", s.requireAuth(http.HandlerFunc(s.handleUpdateHome)))
	mux.Handle("POST /api/admin/home/photo", s.requireAuth(http.HandlerFunc(s.handleHomePhotoUpload)))
	mux.Handle("DELETE /api/admin/home/photo", s.requireAuth(http.HandlerFunc(s.handleHomePhotoDelete)))
	mux.Handle("POST /api/admin/home-templates/upload", s.requireAuth(http.HandlerFunc(s.handleHomeTemplateUpload)))
	mux.Handle("DELETE /api/admin/home-templates/{id}", s.requireAuth(http.HandlerFunc(s.handleHomeTemplateDelete)))
	mux.Handle("GET /api/admin/home-templates/{id}/preview", s.requireAuth(http.HandlerFunc(s.handleHomeTemplatePreview)))

	// Resume manager (upload / preview / choose / edit with versions).
	mux.Handle("GET /api/admin/resumes", s.requireAuth(http.HandlerFunc(s.handleResumeList)))
	mux.Handle("POST /api/admin/resumes/upload", s.requireAuth(http.HandlerFunc(s.handleResumeUpload)))
	mux.Handle("POST /api/admin/resumes/from-template", s.requireAuth(http.HandlerFunc(s.handleResumeFromTemplate)))
	mux.Handle("POST /api/admin/resumes/{id}/activate", s.requireAuth(http.HandlerFunc(s.handleResumeActivate)))
	mux.Handle("POST /api/admin/resumes/{id}/rename", s.requireAuth(http.HandlerFunc(s.handleResumeRename)))
	mux.Handle("DELETE /api/admin/resumes/{id}", s.requireAuth(http.HandlerFunc(s.handleResumeDelete)))
	mux.Handle("GET /api/admin/resumes/{id}/preview", s.requireAuth(http.HandlerFunc(s.handleResumePreview)))
	mux.Handle("GET /api/admin/resumes/{id}/download", s.requireAuth(http.HandlerFunc(s.handleResumeDownload)))
	mux.Handle("GET /api/admin/resumes/{id}/content", s.requireAuth(http.HandlerFunc(s.handleResumeContent)))
	mux.Handle("POST /api/admin/resumes/{id}/save", s.requireAuth(http.HandlerFunc(s.handleResumeSave)))
	mux.Handle("GET /api/admin/resumes/{id}/versions", s.requireAuth(http.HandlerFunc(s.handleResumeVersions)))
	mux.Handle("POST /api/admin/resumes/{id}/restore", s.requireAuth(http.HandlerFunc(s.handleResumeRestore)))
	mux.Handle("POST /api/admin/resumes/{id}/replace", s.requireAuth(http.HandlerFunc(s.handleResumeReplace)))
	mux.Handle("POST /api/admin/resumes/{id}/preview-cache", s.requireAuth(http.HandlerFunc(s.handleResumePreviewCacheUpload)))
	mux.Handle("GET /api/admin/resume-templates", s.requireAuth(http.HandlerFunc(s.handleResumeTemplateList)))
	mux.Handle("POST /api/admin/resume-templates/upload", s.requireAuth(http.HandlerFunc(s.handleResumeTemplateUpload)))
	mux.Handle("DELETE /api/admin/resume-templates/{id}", s.requireAuth(http.HandlerFunc(s.handleResumeTemplateDelete)))
	mux.Handle("POST /api/admin/resume-templates/{id}/restore", s.requireAuth(http.HandlerFunc(s.handleResumeTemplateRestore)))
	mux.Handle("GET /api/admin/resume-templates/{id}/preview", s.requireAuth(http.HandlerFunc(s.handleResumeTemplatePreview)))
	mux.HandleFunc("GET /api/certs", s.handlePublicCerts)
	mux.HandleFunc("GET /cert-preview/{id}", s.handleCertPublicPreview)
	mux.HandleFunc("GET /cert-file/{id}", s.handleCertPublicFile)
	mux.Handle("GET /api/admin/certs", s.requireAuth(http.HandlerFunc(s.handleGetCertsAdmin)))
	mux.Handle("PUT /api/admin/certs", s.requireAuth(http.HandlerFunc(s.handleUpdateCerts)))
	mux.Handle("POST /api/admin/certs/upload", s.requireAuth(http.HandlerFunc(s.handleCertUpload)))
	mux.Handle("POST /api/admin/certs/{id}/replace", s.requireAuth(http.HandlerFunc(s.handleCertReplace)))
	mux.Handle("POST /api/admin/certs/{id}/preview", s.requireAuth(http.HandlerFunc(s.handleCertPreviewUpload)))
	mux.Handle("POST /api/admin/certs/{id}/versions/{ver}/restore", s.requireAuth(http.HandlerFunc(s.handleCertRestoreVersion)))
	mux.Handle("GET /api/admin/cert-watermark", s.requireAuth(http.HandlerFunc(s.handleGetCertWatermark)))
	mux.Handle("PUT /api/admin/cert-watermark", s.requireAuth(http.HandlerFunc(s.handleUpdateCertWatermark)))
	mux.Handle("POST /api/admin/cert-watermark/font", s.requireAuth(http.HandlerFunc(s.handleCertWatermarkFontUpload)))
	mux.Handle("DELETE /api/admin/cert-watermark/font", s.requireAuth(http.HandlerFunc(s.handleCertWatermarkFontClear)))
	mux.Handle("POST /api/admin/cert-watermark/font/select", s.requireAuth(http.HandlerFunc(s.handleCertWatermarkFontSelect)))
	mux.Handle("GET /api/admin/cert-watermark/font/file", s.requireAuth(http.HandlerFunc(s.handleCertWatermarkFontFile)))
	mux.Handle("DELETE /api/admin/certs/{id}", s.requireAuth(http.HandlerFunc(s.handleCertDelete)))
	mux.Handle("GET /api/admin/certs/{id}/file", s.requireAuth(http.HandlerFunc(s.handleCertAdminFile)))
	mux.Handle("GET /api/admin/certs/{id}/preview", s.requireAuth(http.HandlerFunc(s.handleCertAdminPreview)))
	mux.Handle("GET /api/admin/cert-access", s.requireAuth(http.HandlerFunc(s.handleGetCertAccess)))
	mux.Handle("PUT /api/admin/cert-access", s.requireAuth(http.HandlerFunc(s.handleUpdateCertAccess)))
	mux.Handle("POST /api/admin/cert-access/keys", s.requireAuth(http.HandlerFunc(s.handleCreateCertKey)))
	mux.Handle("PUT /api/admin/cert-access/keys/{id}", s.requireAuth(http.HandlerFunc(s.handleUpdateCertKey)))
	mux.Handle("DELETE /api/admin/cert-access/keys/{id}", s.requireAuth(http.HandlerFunc(s.handleDeleteCertKey)))
	mux.Handle("GET /api/admin/download-stats", s.requireAuth(http.HandlerFunc(s.handleDownloadStats)))
	mux.Handle("GET /api/admin/download-stats/export", s.requireAuth(http.HandlerFunc(s.handleExportDownloadStats)))
	mux.Handle("DELETE /api/admin/download-stats", s.requireAuth(http.HandlerFunc(s.handleClearDownloadStats)))
	mux.HandleFunc("GET /api/kb", s.handlePublicKB)
	mux.HandleFunc("GET /kb-files/{docId}/{name}", s.handleKBPublicFile)
	mux.Handle("GET /api/admin/kb", s.requireAuth(http.HandlerFunc(s.handleGetKBAdmin)))
	mux.Handle("PUT /api/admin/kb/categories", s.requireAuth(http.HandlerFunc(s.handleKBSaveCategories)))
	mux.Handle("GET /api/admin/kb/docs/{id}", s.requireAuth(http.HandlerFunc(s.handleKBAdminDoc)))
	mux.Handle("GET /api/admin/kb/docs/{id}/file", s.requireAuth(http.HandlerFunc(s.handleKBAdminFile)))
	mux.Handle("POST /api/admin/kb/docs", s.requireAuth(http.HandlerFunc(s.handleKBCreateDoc)))
	mux.Handle("PUT /api/admin/kb/docs/{id}", s.requireAuth(http.HandlerFunc(s.handleKBUpdateDoc)))
	mux.Handle("DELETE /api/admin/kb/docs/{id}", s.requireAuth(http.HandlerFunc(s.handleKBDeleteDoc)))
	mux.Handle("POST /api/admin/kb/preview", s.requireAuth(http.HandlerFunc(s.handleKBPreview)))
	mux.Handle("POST /api/admin/kb/upload", s.requireAuth(http.HandlerFunc(s.handleKBUpload)))
	mux.Handle("POST /api/admin/kb/upload-docs", s.requireAuth(http.HandlerFunc(s.handleKBUploadDocs)))
	mux.HandleFunc("GET /api/guestbook", s.handlePublicGuestbook)
	mux.HandleFunc("GET /api/guestbook/challenge", s.handleGuestbookChallenge)
	mux.HandleFunc("POST /api/guestbook", s.handleGuestbookSubmit)
	mux.Handle("GET /api/admin/guestbook", s.requireAuth(http.HandlerFunc(s.handleGetGuestbookAdmin)))
	mux.Handle("PUT /api/admin/guestbook/settings", s.requireAuth(http.HandlerFunc(s.handleUpdateGuestbookSettings)))
	mux.Handle("POST /api/admin/guestbook/approve-pending", s.requireAuth(http.HandlerFunc(s.handleApprovePendingGuestbook)))
	mux.Handle("GET /api/admin/guestbook/export", s.requireAuth(http.HandlerFunc(s.handleExportGuestbook)))
	mux.Handle("PUT /api/admin/guestbook/{id}", s.requireAuth(http.HandlerFunc(s.handleUpdateGuestbookItem)))
	mux.Handle("DELETE /api/admin/guestbook/{id}", s.requireAuth(http.HandlerFunc(s.handleDeleteGuestbookItem)))
	mux.HandleFunc("GET /api/cert/access", s.handlePublicCertAccess)
	mux.HandleFunc("GET /api/portfolio", s.handlePublicPortfolio)
	mux.HandleFunc("GET /portfolio-files/{name}", s.handlePortfolioPublicFile)
	mux.HandleFunc("GET /portfolio-preview/{id}/{fp}/{name}", s.handlePortfolioPublicPreviewFile)
	mux.Handle("GET /api/admin/portfolio", s.requireAuth(http.HandlerFunc(s.handleGetPortfolioAdmin)))
	mux.Handle("PUT /api/admin/portfolio", s.requireAuth(http.HandlerFunc(s.handleUpdatePortfolio)))
	mux.Handle("POST /api/admin/portfolio/upload", s.requireAuth(http.HandlerFunc(s.handlePortfolioUpload)))
	mux.Handle("DELETE /api/admin/portfolio/{id}", s.requireAuth(http.HandlerFunc(s.handlePortfolioDelete)))
	mux.Handle("POST /api/admin/portfolio/{id}/replace", s.requireAuth(http.HandlerFunc(s.handlePortfolioReplaceFile)))
	mux.Handle("GET /api/admin/portfolio/{id}/file", s.requireAuth(http.HandlerFunc(s.handlePortfolioAdminFile)))
	mux.Handle("POST /api/admin/portfolio/{id}/preview", s.requireAuth(http.HandlerFunc(s.handlePortfolioPreviewUpload)))
	mux.Handle("GET /api/admin/portfolio/{id}/preview/{fp}/{name}", s.requireAuth(http.HandlerFunc(s.handlePortfolioAdminPreviewFile)))
	mux.Handle("POST /api/admin/portfolio/{id}/cover", s.requireAuth(http.HandlerFunc(s.handlePortfolioCoverUpload)))
	mux.Handle("DELETE /api/admin/portfolio/{id}/cover", s.requireAuth(http.HandlerFunc(s.handlePortfolioCoverDelete)))
	mux.Handle("GET /api/admin/portfolio/{id}/cover", s.requireAuth(http.HandlerFunc(s.handlePortfolioAdminCover)))
	mux.Handle("GET /api/admin/ai-config", s.requireAuth(http.HandlerFunc(s.handleGetAIConfig)))
	mux.Handle("PUT /api/admin/ai-config", s.requireAuth(http.HandlerFunc(s.handleUpdateAIConfig)))
	mux.Handle("POST /api/admin/ai-test", s.requireAuth(http.HandlerFunc(s.handleTestAIConfig)))
	mux.Handle("POST /api/admin/ai-chat", s.requireAuth(http.HandlerFunc(s.handleAIChat)))
	mux.HandleFunc("POST /api/download/verify", s.handleDownloadVerify)
	mux.HandleFunc("GET /api/download/status", s.handleDownloadStatus)
	mux.HandleFunc("GET /resume-file", s.handlePublicResumeFile)
	mux.HandleFunc("GET /resume-preview/{id}/{fp}/{name}", s.handleResumePublicPreviewFile)
	mux.HandleFunc("GET /admin", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/admin/", http.StatusFound)
	})
	adminStatic := http.StripPrefix("/admin/", s.fileHandler(s.adminFS, nil, true))
	mux.Handle("GET /admin/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/admin/")
		// Login and password-setup shells are intentionally public; everything
		// else under /admin/ is gated here so the console HTML is never sent
		// before the session is verified (no flash of the admin UI).
		if name == "login.html" || name == "setup.html" {
			adminStatic.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if c, err := r.Cookie(cookieName); err != nil || !s.sessions.Verify(c.Value) {
			http.Redirect(w, r, "/admin/login.html", http.StatusFound)
			return
		}
		if s.passwordChangeRequired() {
			http.Redirect(w, r, "/admin/setup.html", http.StatusFound)
			return
		}
		adminStatic.ServeHTTP(w, r)
	}))
	mux.Handle("GET /", s.fileHandler(cfg.WebFS, cfg.ContentFS, false))
	s.mux = mux
	return s, nil
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Site-wide noindex: covers static pages, API responses, file downloads and
	// future data/content override pages with one place (the HTML meta tags stay
	// as a second layer).
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	s.mux.ServeHTTP(w, r)
}

// --- config snapshots ---

func (s *Server) cfgSnap() SiteConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	c := s.site
	c.Modules = append([]Module(nil), s.site.Modules...)
	c.Dock = append([]DockLink(nil), s.site.Dock...)
	if c.Dock == nil {
		c.Dock = []DockLink{}
	}
	c.AvatarURL, c.BadgeText = DeriveAvatar(c)
	return c
}

func (s *Server) currentAdminHash() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.adminKey
}

// passwordChangeRequired reports whether the admin is still using the initial
// password and must set a new one before using the console.
func (s *Server) passwordChangeRequired() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.mustChangePass
}

// --- API handlers ---

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "service": "site"})
}

func (s *Server) handleSite(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.cfgSnap())
}

type loginRequest struct {
	Password string `json:"password"`
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	var req loginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid request"})
		return
	}
	ip := s.clientIP(r)
	if !s.limiter.Allow(ip) {
		w.Header().Set("Retry-After", "600")
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"ok": false, "error": "too many attempts, try again later"})
		return
	}
	if !auth.VerifyPassword(s.currentAdminHash(), req.Password) {
		s.limiter.Fail(ip)
		writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "invalid password"})
		return
	}
	s.limiter.Reset(ip)
	token, err := s.sessions.Issue()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "internal error"})
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   isHTTPS(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(s.cfg.SessionTTL.Seconds()),
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mustChangePassword": s.passwordChangeRequired()})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   isHTTPS(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleSession(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"authenticated": true, "mustChangePassword": s.passwordChangeRequired()})
}

func (s *Server) handleOverview(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true,
		"sections": []map[string]string{
			{"key": "certs", "label": "证书管理", "status": "ready"},
			{"key": "portfolio", "label": "作品集", "status": "ready"},
			{"key": "kb", "label": "知识库", "status": "ready"},
			{"key": "guestbook", "label": "留言板", "status": "ready"},
		},
	})
}

func (s *Server) handleGetSettings(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.cfgSnap())
}

func (s *Server) handleDockIcons(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"icons": dockIconList})
}

// generalSettingsRequest mirrors the editable identity fields.
type generalSettingsRequest struct {
	Owner       string `json:"owner"`
	Badge       string `json:"badge"`
	Avatar      string `json:"avatar"`
	Title       string `json:"title"`
	Tagline     string `json:"tagline"`
	Description string `json:"description"`
	PrintTitle  string `json:"printTitle"`
}

func (s *Server) handleUpdateGeneral(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	var req generalSettingsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式不正确"})
		return
	}
	cand := s.cfgSnap()
	cand.Owner = strings.TrimSpace(req.Owner)
	cand.Badge = strings.TrimSpace(req.Badge)
	cand.Avatar = strings.TrimSpace(req.Avatar)
	cand.Title = strings.TrimSpace(req.Title)
	cand.Tagline = strings.TrimSpace(req.Tagline)
	cand.Description = strings.TrimSpace(req.Description)
	// PrintTitle is edited inside the resume module; keep the stored value
	// unless the caller is the module endpoint.
	if err := ValidateGeneral(cand); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	cand = NormalizeSiteConfig(cand)
	if err := s.persistConfig(cand); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "保存配置失败：" + err.Error()})
		return
	}
	s.mu.Lock()
	s.site = cand
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "config": s.cfgSnap()})
}

type modulesRequest struct {
	Modules    []Module   `json:"modules"`
	Dock       []DockLink `json:"dock"`
	PrintTitle string     `json:"printTitle"`
}

func (s *Server) handleUpdateModules(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	var req modulesRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式不正确"})
		return
	}
	mods := make([]Module, 0, len(req.Modules))
	for _, m := range req.Modules {
		m.Key = strings.TrimSpace(m.Key)
		// Built-in module names and hrefs are fixed; only the enabled flag and
		// list order come from the admin console.
		label, href, ok := CanonicalModule(m.Key)
		if !ok {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "未知的模块标识：" + m.Key})
			return
		}
		m.Label = label
		m.Href = href
		mods = append(mods, m)
	}
	if err := ValidateModules(mods); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	dock := make([]DockLink, 0, len(req.Dock))
	for _, d := range req.Dock {
		d.ID = strings.ToLower(strings.TrimSpace(d.ID))
		d.Label = strings.TrimSpace(d.Label)
		d.Href = strings.TrimSpace(d.Href)
		d.Icon = strings.TrimSpace(d.Icon)
		if d.Icon == "" {
			d.Icon = defaultDockIcon
		}
		if d.ID == "" {
			d.ID = "dock-" + strconv.FormatInt(time.Now().UnixNano(), 36)
		}
		dock = append(dock, d)
	}
	if err := ValidateDock(dock); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	printTitle := strings.TrimSpace(req.PrintTitle)
	if utf8.RuneCountInString(printTitle) > 100 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "打印文件名不超过 100 字"})
		return
	}
	cand := s.cfgSnap()
	cand.Modules = mods
	cand.Dock = dock
	cand.PrintTitle = printTitle
	cand = NormalizeSiteConfig(cand)
	if err := s.persistConfig(cand); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "保存配置失败：" + err.Error()})
		return
	}
	s.mu.Lock()
	s.site = cand
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "config": s.cfgSnap()})
}

// handleAvatarUpload accepts a PNG/JPEG/WebP avatar (<= 2 MB), stores it under
// <DataDir>/uploads/avatars/ and switches the site avatar to it.
func (s *Server) handleAvatarUpload(w http.ResponseWriter, r *http.Request) {
	if s.cfg.DataDir == "" {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 3<<20)
	if err := r.ParseMultipartForm(3 << 20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "上传格式不正确或图片太大"})
		return
	}
	file, _, err := r.FormFile("file")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "缺少文件字段 file"})
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, 2<<20+1))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "读取上传文件失败"})
		return
	}
	if len(data) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "文件为空"})
		return
	}
	if len(data) > 2<<20 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "头像图片不能超过 2 MB"})
		return
	}
	exts := map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/webp": ".webp"}
	ext := exts[http.DetectContentType(data)]
	if ext == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "只支持 PNG / JPEG / WebP 图片"})
		return
	}
	name := fmt.Sprintf("avatar-%d%s", time.Now().UnixNano(), ext)
	dir := filepath.Join(s.cfg.DataDir, "uploads", "avatars")
	if err := writeFileAtomic(filepath.Join(dir, name), data, 0o600); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "保存头像失败：" + err.Error()})
		return
	}
	cand := s.cfgSnap()
	cand.Avatar = "upload:" + name
	cand = NormalizeSiteConfig(cand)
	if err := s.persistConfig(cand); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "保存配置失败：" + err.Error()})
		return
	}
	s.mu.Lock()
	s.site = cand
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "config": s.cfgSnap()})
}

// handleAvatarMedia serves uploaded avatar files from the data dir.
func (s *Server) handleAvatarMedia(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if s.cfg.DataDir == "" || !uploadNameRe.MatchString(name) {
		http.NotFound(w, r)
		return
	}
	p := filepath.Join(s.cfg.DataDir, "uploads", "avatars", name)
	f, err := os.Open(p)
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
	if ct := mime.TypeByExtension(path.Ext(name)); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	http.ServeContent(w, r, name, info.ModTime(), f)
}

func (s *Server) persistConfig(c SiteConfig) error {
	if s.cfg.ConfigPath == "" {
		return nil
	}
	return SaveSiteConfig(s.cfg.ConfigPath, c)
}

type changePasswordRequest struct {
	Current string `json:"current"`
	New     string `json:"new"`
}

func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	var req changePasswordRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式不正确"})
		return
	}
	if !auth.VerifyPassword(s.currentAdminHash(), req.Current) {
		writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "当前密码不正确"})
		return
	}
	if auth.VerifyPassword(s.currentAdminHash(), req.New) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "新密码不能与当前密码相同"})
		return
	}
	if n := utf8.RuneCountInString(req.New); n < 8 || n > 128 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "新密码长度需为 8–128 个字符"})
		return
	}
	hash, err := auth.HashPassword(req.New)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "internal error"})
		return
	}
	nextEpoch := s.sessions.CurrentEpoch() + 1
	if s.cfg.AdminHashPath != "" {
		if err := SaveAdminState(s.cfg.AdminHashPath, hash, nextEpoch); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "保存新密码失败：" + err.Error()})
			return
		}
	}
	s.mu.Lock()
	s.adminKey = hash
	s.mustChangePass = false
	s.mu.Unlock()
	// Bump the session epoch: every cookie issued before this password change
	// stops verifying immediately (this request's own cookie included), and the
	// epoch is persisted alongside the hash so it survives a restart.
	s.sessions.SetEpoch(nextEpoch)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// requireAuth rejects requests without a valid admin session cookie and
// blocks cross-origin state-changing requests (CSRF defence in depth on top
// of SameSite=Lax and JSON-only bodies).
func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Set before any auth/forced-change check so 401/403 responses are also
		// never cached (matches the documented "admin API is always no-store").
		w.Header().Set("Cache-Control", "no-store")
		c, err := r.Cookie(cookieName)
		if err != nil || !s.sessions.Verify(c.Value) {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "unauthorized"})
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if origin := r.Header.Get("Origin"); origin != "" {
				u, perr := url.Parse(origin)
				if perr != nil || (u.Host != "" && !strings.EqualFold(u.Host, r.Host)) {
					writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "origin mismatch"})
					return
				}
			}
		}
		if s.passwordChangeRequired() {
			switch r.URL.Path {
			case "/api/admin/password", "/api/admin/logout", "/api/admin/session":
			default:
				writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "请先修改初始管理密码", "code": "password_change_required"})
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// --- Static files ---

// fileHandler serves static files. Public pages are resolved against content
// first (user-imported files) and fall back to the embedded template FS.
func (s *Server) fileHandler(fsys, content fs.FS, admin bool) http.Handler {
	read := func(name string) ([]byte, fs.FileInfo, error) {
		if !admin {
			switch normHref(name) {
			case "kb.html":
				// Knowledge base is data-driven (data/kb/kb.json + docs/*.md);
				// the embedded page always renders it, so a stale
				// data/content/kb.html template placeholder can't hide it.
				if data, info, err := readFile(fsys, "kb.html"); err == nil {
					return data, info, nil
				}
			case "about.html":
				// Project info page is hardcoded in the release (web/about.html); always
				// use the embedded page so a stale content override can't hide it.
				if data, info, err := readFile(fsys, "about.html"); err == nil {
					return data, info, nil
				}
			case "index.html":
				// Landing welcome page: data/content/home.html overrides the
				// built-in template; otherwise render the selected template from
				// web/home-templates (or the legacy static home.html fallback).
				if content != nil {
					if data, info, err := readFile(content, "home.html"); err == nil {
						return data, info, nil
					} else if !errors.Is(err, fs.ErrNotExist) {
						return nil, nil, err
					}
				}
				if data, ok := s.renderHomePage(fsys); ok {
					return data, resumeFileInfo{name: "index.html", size: int64(len(data))}, nil
				}
				if data, info, err := readFile(fsys, "home.html"); err == nil {
					return data, info, nil
				}
				return readFile(fsys, "home-templates/welcome.html")
			case "resume.html":
				if data, ok := s.activeResumePage(); ok {
					return data, resumeFileInfo{name: "resume.html", size: int64(len(data))}, nil
				}
				// No active resume: data/content/resume.html (or legacy
				// index.html override), then the embedded template resume.
				if content != nil {
					for _, cand := range []string{"resume.html", "index.html"} {
						if data, info, err := readFile(content, cand); err == nil {
							return data, info, nil
						} else if !errors.Is(err, fs.ErrNotExist) {
							return nil, nil, err
						}
					}
				}
				return readFile(fsys, "index.html")
			}
		}
		if content != nil {
			data, info, err := readFile(content, name)
			if err == nil {
				return data, info, nil
			}
			if !errors.Is(err, fs.ErrNotExist) {
				return nil, nil, err
			}
		}
		return readFile(fsys, name)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clean := path.Clean("/" + r.URL.Path)
		rel := strings.TrimPrefix(clean, "/")
		if rel == "" || strings.HasSuffix(r.URL.Path, "/") {
			rel = path.Join(rel, "index.html")
		}
		data, info, err := read(rel)
		if err != nil {
			// Public pages: unknown extension-less paths fall back to index.html
			// (same behaviour as the old Cloudflare SPA fallback rule).
			if !admin && errors.Is(err, fs.ErrNotExist) && r.Method == http.MethodGet && !strings.Contains(path.Base(rel), ".") {
				data, info, err = read("index.html")
				rel = "index.html"
			}
			if err != nil {
				http.NotFound(w, r)
				return
			}
		}
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "SAMEORIGIN")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		ext := strings.ToLower(path.Ext(rel))
		modTime := info.ModTime()
		if ext == ".html" {
			h.Set("Content-Type", "text/html; charset=utf-8")
			// Public HTML embeds live config (nav, title) and must never be
			// served from browser cache or answered with 304, otherwise config
			// changes would keep showing a stale nav/title.
			h.Set("Cache-Control", "no-store")
			modTime = time.Time{}
			if !admin {
				data = s.transformHTML(rel, data)
			}
		} else if ct := mime.TypeByExtension(ext); ct != "" {
			h.Set("Content-Type", ct)
		}
		if admin {
			h.Set("Cache-Control", "no-store")
		}
		http.ServeContent(w, r, path.Base(rel), modTime, bytes.NewReader(data))
	})
}

func readFile(fsys fs.FS, name string) ([]byte, fs.FileInfo, error) {
	f, err := fsys.Open(name)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	if info.IsDir() {
		index := path.Join(name, "index.html")
		g, err := fsys.Open(index)
		if err != nil {
			return nil, nil, err
		}
		defer g.Close()
		data, err := io.ReadAll(g)
		if err != nil {
			return nil, nil, err
		}
		gi, err := g.Stat()
		if err != nil {
			return nil, nil, err
		}
		return data, gi, nil
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, nil, err
	}
	return data, info, nil
}

// --- Public HTML rewriting: unified nav, title, config injection ---

var (
	reTitle   = regexp.MustCompile(`(?is)<title[^>]*>.*?</title>`)
	reNav     = regexp.MustCompile(`(?is)<nav[^>]*class="[^"]*\bside-nav\b[^"]*"[^>]*>.*?</nav>`)
	reHeadEnd = regexp.MustCompile(`(?is)</head>`)
	reBodyTag = regexp.MustCompile(`(?is)<body[^>]*>`)
	reBodyEnd = regexp.MustCompile(`(?is)</body>`)
)

const printFabHTML = `<button class="print-fab" id="btnPrint" type="button" title="打印或另存为 PDF" aria-label="打印或另存为 PDF">
  <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M6 9V2h12v7"/><path d="M6 18H4a2 2 0 0 1-2-2v-5a2 2 0 0 1 2-2h16a2 2 0 0 1 2 2v5a2 2 0 0 1-2 2h-2"/><rect x="6" y="14" width="12" height="8"/></svg>
  <span>打印 / PDF</span>
</button>
<script>
(function(){
  if(window.__sitePrintBound) return; window.__sitePrintBound = true;
  var cfg = window.SITE_CONFIG || {};
  var webTitle = document.title;
  window.addEventListener('beforeprint', function(){ document.title = cfg.printTitle || webTitle; });
  window.addEventListener('afterprint', function(){ document.title = webTitle; });
  var btn = document.getElementById('btnPrint');
  if(btn) btn.addEventListener('click', function(){ window.print(); });
})();
</script>
`

// transformHTML rewrites public HTML so every page shares the same
// server-rendered navigation and config-driven title, and receives the
// nav.css stylesheet plus a window.SITE_CONFIG blob for page scripts.
func (s *Server) transformHTML(rel string, in []byte) []byte {
	cfg := s.cfgSnap()
	out := in
	if reTitle.Match(out) {
		title := "<title>" + stdhtml.EscapeString(pageTitle(rel, cfg)) + "</title>"
		out = reTitle.ReplaceAllLiteral(out, []byte(title))
	}
	navHTML := renderNav(rel, cfg)
	if reNav.Match(out) {
		out = reNav.ReplaceAllLiteral(out, []byte(navHTML))
	} else if loc := reBodyTag.FindIndex(out); loc != nil {
		// Pages without a sidebar placeholder (e.g. resume templates) still get
		// the unified navigation injected right after <body>.
		ins := append([]byte(navHTML), out[loc[1]:]...)
		out = append(append([]byte{}, out[:loc[1]]...), ins...)
	}
	// Resume module (index.html): inject the floating print button + script so
	// templates/previews stay clean (no nav/print controls inside them).
	// Wrapper pages (PDF/DOCX display pages) already render their own toolbar
	// with a dedicated print button; injecting the floating button there would
	// print the wrapper (and the PDF viewer UI) instead of the resume itself.
	if cur := normHref(rel); cur == "resume.html" && !bytes.Contains(out, []byte(`class="print-fab"`)) && !bytes.Contains(out, []byte(`rv-btn`)) {
		if loc := reBodyEnd.FindIndex(out); loc != nil {
			ins := append([]byte(printFabHTML), out[loc[0]:]...)
			out = append(append([]byte{}, out[:loc[0]]...), ins...)
		} else {
			out = append(out, []byte(printFabHTML)...)
		}
	}
	if reHeadEnd.Match(out) {
		cfgJSON, err := json.Marshal(cfg)
		if err != nil {
			cfgJSON = []byte("{}")
		}
		inject := "<link rel=\"stylesheet\" href=\"/assets/nav.css\">\n<script>window.SITE_CONFIG=" + string(cfgJSON) + ";window.addEventListener('storage',function(e){if(e.key==='site:config-updated'){location.reload();}});</script>\n"
		// Portfolio page: inject saved portfolio data (even when empty) so the
		// page can replace the built-in template sample. With no saved file the
		// data is absent and the template sample stays visible.
		if normHref(rel) == "portfolio.html" && s.portfolio != nil {
			if snap, saved := s.portfolio.snapshot(true); saved {
				if pj, perr := json.Marshal(snap); perr == nil {
					inject += "<script>window.PORTFOLIO_DATA=" + string(pj) + ";</script>\n"
				}
			}
		}
		if normHref(rel) == "certs.html" && s.certs != nil {
			if snap, saved := s.certs.snapshot(true); saved {
				snap.Watermark = s.certWatermarkPublic()
				if cj, cerr := json.Marshal(snap); cerr == nil {
					inject += "<script>window.CERTS_DATA=" + string(cj) + ";</script>\n"
				}
			}
		}
		if normHref(rel) == "index.html" {
			inject += "<link rel=\"stylesheet\" href=\"/assets/home.css\">\n<script src=\"/assets/home.js\" defer></script>\n"
		}
		if normHref(rel) == "index.html" && s.home != nil {
			if hc, herr := json.Marshal(s.homePublicConfig()); herr == nil {
				inject += "<script>window.HOME_CONFIG=" + string(hc) + ";</script>\n"
			}
		}
		inject += "</head>"
		out = reHeadEnd.ReplaceAllLiteral(out, []byte(inject))
	}
	return out
}

func normHref(h string) string {
	h = strings.TrimSpace(h)
	h = strings.TrimPrefix(h, "/")
	h = strings.TrimPrefix(h, "./")
	return h
}

func pageTitle(rel string, cfg SiteConfig) string {
	r := normHref(rel)
	if r == "about.html" {
		return "关于项目 · P-site"
	}
	if r != "index.html" {
		for _, m := range cfg.Modules {
			if m.Enabled && normHref(m.Href) == r {
				if cfg.Owner != "" {
					return m.Label + " · " + cfg.Owner
				}
				return m.Label
			}
		}
	}
	if cfg.Title != "" {
		return cfg.Title
	}
	return "个人主页"
}

var moduleIcons = map[string]string{
	"home":      `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><path d="M3 10.5 12 3l9 7.5"/><path d="M5 9.5V21h14V9.5"/><path d="M9.5 21v-6h5v6"/></svg>`,
	"resume":    `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><path d="M14 2v6h6"/><path d="M8 13h8M8 17h8M8 9h2"/></svg>`,
	"portfolio": `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="3" width="7" height="7" rx="1.5"/><rect x="14" y="3" width="7" height="7" rx="1.5"/><rect x="3" y="14" width="7" height="7" rx="1.5"/><rect x="14" y="14" width="7" height="7" rx="1.5"/></svg>`,
	"certs":     `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="9" r="5.5"/><path d="M8.5 13.5 7 22l5-2.6L17 22l-1.5-8.5"/></svg>`,
	"kb":        `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><path d="M4 4.5A2.5 2.5 0 0 1 6.5 2H20v17H6.5A2.5 2.5 0 0 0 4 21.5z"/><path d="M4 19a2.5 2.5 0 0 1 2.5-2.5H20"/><path d="M8 6h8M8 9.5h6"/></svg>`,
	"guestbook": `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><path d="M21 12a8.5 8.5 0 0 1-8.5 8.5H4l2-3.2A8.5 8.5 0 1 1 21 12z"/><path d="M8 10h8M8 13.5h5"/></svg>`,
}

const dockNavIcon = `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="9"/><path d="M3 12h18"/><path d="M12 3a14.5 14.5 0 0 1 0 18a14.5 14.5 0 0 1 0-18z"/></svg>`

const adminNavIcon = `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9a1.65 1.65 0 0 0 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z"/></svg>`

const projectNavIcon = `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="9"/><path d="M12 10.5v5.5"/><circle cx="12" cy="7.6" r=".9" fill="currentColor" stroke="none"/></svg>`

// renderNav builds the single canonical side navigation from cfg. It is
// injected into every public HTML page so all pages stay identical.
func renderNav(rel string, cfg SiteConfig) string {
	var b strings.Builder
	b.WriteString(`<nav class="side-nav" aria-label="站点导航">`)
	b.WriteString(`<div class="nav-brand">`)
	avatarURL := cfg.AvatarURL
	badge := cfg.BadgeText
	if avatarURL == "" && badge == "" {
		avatarURL, badge = DeriveAvatar(cfg)
	}
	if avatarURL != "" {
		b.WriteString(`<div class="nav-badge nav-avatar" aria-hidden="true"><img src="` + stdhtml.EscapeString(avatarURL) + `" alt=""></div>`)
	} else {
		b.WriteString(`<div class="nav-badge" aria-hidden="true">` + stdhtml.EscapeString(badge) + `</div>`)
	}
	owner := cfg.Owner
	tagline := cfg.Tagline
	b.WriteString(`<div>`)
	if owner != "" {
		b.WriteString(`<b>` + stdhtml.EscapeString(owner) + `</b>`)
	}
	if tagline != "" {
		b.WriteString(`<small>` + stdhtml.EscapeString(tagline) + `</small>`)
	}
	b.WriteString(`</div>`)
	b.WriteString(`</div>`)
	cur := normHref(rel)
	for _, m := range cfg.Modules {
		if !m.Enabled {
			continue
		}
		active := ""
		if normHref(m.Href) == cur {
			active = " active"
		}
		icon := moduleIcons[m.Key]
		if icon == "" {
			icon = moduleIcons["resume"]
		}
		b.WriteString(`<a class="nav-item` + active + `" href="` + stdhtml.EscapeString(m.Href) + `" title="` + stdhtml.EscapeString(m.Label) + `">` + icon + `<span class="lbl">` + stdhtml.EscapeString(m.Label) + `</span></a>`)
	}
	for _, d := range cfg.Dock {
		if !d.Enabled {
			continue
		}
		icon := dockIconByID[d.Icon]
		if icon == "" {
			icon = dockIconByID[defaultDockIcon]
		}
		b.WriteString(`<a class="nav-item" href="` + stdhtml.EscapeString(d.Href) + `" target="_blank" rel="noopener" title="` + stdhtml.EscapeString(d.Label) + `">` + icon + `<span class="lbl">` + stdhtml.EscapeString(d.Label) + `</span></a>`)
	}
	b.WriteString(`<div class="nav-spacer"></div><div class="nav-sep"></div>`)
	b.WriteString(`<a class="nav-item" href="/admin/" title="管理后台">` + adminNavIcon + `<span class="lbl">管理</span></a>`)
	activeProject := ""
	if cur == "about.html" {
		activeProject = " active"
	}
	b.WriteString(`<a class="nav-item nav-project` + activeProject + `" href="/about.html" title="关于项目">` + projectNavIcon + `<span class="lbl">关于项目</span></a>`)
	b.WriteString(`</nav>`)
	return b.String()
}

// --- helpers ---

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func isHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		return true
	}
	return strings.Contains(r.Header.Get("CF-Visitor"), `"https"`)
}

// clientIP returns the client address used for rate limiting and IP hashes.
// Proxy headers are only honoured when Config.TrustProxyHeaders is enabled.
func (s *Server) clientIP(r *http.Request) string {
	if s.cfg.TrustProxyHeaders {
		if ip := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); ip != "" {
			return ip
		}
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			if i := strings.IndexByte(xff, ','); i > 0 {
				return strings.TrimSpace(xff[:i])
			}
			return strings.TrimSpace(xff)
		}
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}
