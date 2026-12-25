package server

import (
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func (s *Server) guestbookViewPayload(v GuestbookAdminView) map[string]any {
	return map[string]any{
		"ok": true, "saved": v.Saved, "settings": v.Settings, "items": v.Items, "counts": v.Counts,
	}
}

func (g *guestbookStore) settings() GuestbookSettings {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.st.Settings
}

func sameOriginRequest(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

// GET /api/guestbook — public settings + approved messages.
func (s *Server) handlePublicGuestbook(w http.ResponseWriter, _ *http.Request) {
	if s.guestbook == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok": true, "settings": map[string]any{"enabled": false, "intro": ""},
			"items": []GuestbookPublicItem{},
		})
		return
	}
	set, items := s.guestbook.publicView()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "settings": map[string]any{"enabled": set.Enabled, "intro": set.Intro},
		"items": items,
	})
}

// GET /api/guestbook/challenge — issue a one-time arithmetic challenge.
func (s *Server) handleGuestbookChallenge(w http.ResponseWriter, _ *http.Request) {
	if s.guestbook == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	id, a, b := s.guestbook.issueChallenge()
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "a": a, "b": b})
}

// POST /api/guestbook — public submission (honeypot + min fill time +
// arithmetic challenge + per-IP rate limit).
func (s *Server) handleGuestbookSubmit(w http.ResponseWriter, r *http.Request) {
	if s.guestbook == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	if !sameOriginRequest(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "请求来源不正确"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	var req struct {
		Nick          string `json:"nick"`
		Content       string `json:"content"`
		Website       string `json:"website"` // honeypot: must stay empty
		TS            int64  `json:"ts"`
		CaptchaID     string `json:"captchaId"`
		CaptchaAnswer int    `json:"captchaAnswer"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式不正确"})
		return
	}
	if !s.guestbook.settings().Enabled {
		writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "留言板暂未开放留言"})
		return
	}
	if strings.TrimSpace(req.Website) != "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "提交失败，请刷新页面后重试"})
		return
	}
	nowMs := time.Now().UnixMilli()
	elapsed := nowMs - req.TS
	if req.TS <= 0 || elapsed < 1500 || elapsed > int64((2*time.Hour)/time.Millisecond) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "提交过快或页面已过期，请刷新后重试"})
		return
	}
	nick, err := validateGBNick(req.Nick)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	content, err := validateGBContent(req.Content)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	ip := s.clientIP(r)
	if ok, msg := s.guestbook.rateCheck(ip); !ok {
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"ok": false, "error": msg})
		return
	}
	if !s.guestbook.verifyChallenge(req.CaptchaID, req.CaptchaAnswer) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "验证码错误或已过期，请刷新后重试"})
		return
	}
	it, pending, err := s.guestbook.addItem(ip, nick, content)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	s.guestbook.markPost(ip)
	msg := "留言已发布"
	if pending {
		msg = "留言已提交，管理员审核通过后展示"
	}
	payload := map[string]any{"ok": true, "pending": pending, "message": msg}
	if !pending {
		payload["item"] = GuestbookPublicItem{
			ID: it.ID, Nick: it.Nick, Content: it.Content, CreatedAt: it.CreatedAt,
			Reply: it.Reply, RepliedAt: it.RepliedAt, Pinned: it.Pinned,
		}
	}
	writeJSON(w, http.StatusOK, payload)
}

// --- Admin endpoints ---

func (s *Server) handleGetGuestbookAdmin(w http.ResponseWriter, _ *http.Request) {
	if s.guestbook == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	writeJSON(w, http.StatusOK, s.guestbookViewPayload(s.guestbook.adminView()))
}

func (s *Server) handleUpdateGuestbookSettings(w http.ResponseWriter, r *http.Request) {
	if s.guestbook == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	var req struct {
		Enabled         *bool   `json:"enabled"`
		RequireApproval *bool   `json:"requireApproval"`
		Intro           *string `json:"intro"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式不正确"})
		return
	}
	view, err := s.guestbook.updateSettings(req.Enabled, req.RequireApproval, req.Intro)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "保存失败：" + err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, s.guestbookViewPayload(view))
}

func (s *Server) handleUpdateGuestbookItem(w http.ResponseWriter, r *http.Request) {
	if s.guestbook == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	var p gbItemPatch
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式不正确"})
		return
	}
	view, err := s.guestbook.updateItem(r.PathValue("id"), p)
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "不存在") {
			status = http.StatusNotFound
		}
		writeJSON(w, status, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, s.guestbookViewPayload(view))
}

func (s *Server) handleDeleteGuestbookItem(w http.ResponseWriter, r *http.Request) {
	if s.guestbook == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	view, err := s.guestbook.deleteItem(r.PathValue("id"))
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "不存在") {
			status = http.StatusNotFound
		}
		writeJSON(w, status, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, s.guestbookViewPayload(view))
}

func (s *Server) handleApprovePendingGuestbook(w http.ResponseWriter, _ *http.Request) {
	if s.guestbook == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	view, err := s.guestbook.approvePending()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "保存失败：" + err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, s.guestbookViewPayload(view))
}

func (s *Server) handleExportGuestbook(w http.ResponseWriter, _ *http.Request) {
	if s.guestbook == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	items := s.guestbook.allItems()
	name := "guestbook-" + time.Now().Format("20060102-150405") + ".csv"
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("\xEF\xBB\xBF"))
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"时间", "昵称", "状态", "置顶", "内容", "回复", "回复时间", "IP哈希"})
	labels := map[string]string{"approved": "已通过", "pending": "待审核", "hidden": "已隐藏"}
	for _, it := range items {
		st := labels[it.Status]
		if st == "" {
			st = it.Status
		}
		pin := ""
		if it.Pinned {
			pin = "是"
		}
		_ = cw.Write([]string{csvSafeCell(it.CreatedAt), csvSafeCell(it.Nick), csvSafeCell(st), pin, csvSafeCell(it.Content), csvSafeCell(it.Reply), csvSafeCell(it.RepliedAt), csvSafeCell(it.IPHash)})
	}
	cw.Flush()
}
