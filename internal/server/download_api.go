package server

import (
	"encoding/csv"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"
)

func (s *Server) certAccessStatus() map[string]any {
	if s.dlGate == nil {
		return map[string]any{"ok": false, "error": "数据目录未配置"}
	}
	st := s.dlGate.status()
	out := map[string]any{
		"ok": true, "downloadEnabled": st.DownloadEnabled,
		"contactEmail": st.ContactEmail, "contactPhone": st.ContactPhone,
		"statsEnabled": st.StatsEnabled, "keys": st.Keys, "keyCount": st.KeyCount,
	}
	return out
}

func (s *Server) handleGetCertAccess(w http.ResponseWriter, _ *http.Request) {
	out := s.certAccessStatus()
	if ok, _ := out["ok"].(bool); !ok {
		writeJSON(w, http.StatusInternalServerError, out)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleUpdateCertAccess(w http.ResponseWriter, r *http.Request) {
	if s.dlGate == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	var u certAccessUpdate
	if err := json.NewDecoder(r.Body).Decode(&u); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式不正确"})
		return
	}
	if err := s.dlGate.updateSettings(u); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, s.certAccessStatus())
}

type certKeyRequest struct {
	Name     string `json:"name"`
	Password string `json:"password"`
	TTLHours *int   `json:"ttlHours"`
}

func parseTTLHours(v *int) (*time.Duration, error) {
	if v == nil {
		return nil, nil
	}
	if *v < 0 || *v > 24*365*10 {
		return nil, errBadTTL
	}
	d := time.Duration(*v) * time.Hour
	return &d, nil
}

type ttlErr struct{}

func (ttlErr) Error() string { return "有效期参数不正确" }

var errBadTTL = ttlErr{}

func (s *Server) handleCreateCertKey(w http.ResponseWriter, r *http.Request) {
	if s.dlGate == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	var req certKeyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式不正确"})
		return
	}
	ttl, err := parseTTLHours(req.TTLHours)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	var d time.Duration
	if ttl != nil {
		d = *ttl
	} else {
		// Default validity for new download keys: 24 hours (explicit 0 = never).
		d = 24 * time.Hour
	}
	k, err := s.dlGate.createKey(req.Name, strings.TrimSpace(req.Password), d)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	out := s.certAccessStatus()
	out["key"] = s.dlGate.status().Keys
	// return the created key id explicitly
	out["createdId"] = k.ID
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleUpdateCertKey(w http.ResponseWriter, r *http.Request) {
	if s.dlGate == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	var req struct {
		Name     *string `json:"name"`
		Password *string `json:"password"`
		TTLHours *int    `json:"ttlHours"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式不正确"})
		return
	}
	var pw *string
	if req.Password != nil {
		p := strings.TrimSpace(*req.Password)
		if p == "" {
			pw = nil // empty means keep current password
		} else {
			pw = &p
		}
	}
	ttl, err := parseTTLHours(req.TTLHours)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if _, err := s.dlGate.updateKey(r.PathValue("id"), req.Name, pw, ttl); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, s.certAccessStatus())
}

func (s *Server) handleDeleteCertKey(w http.ResponseWriter, r *http.Request) {
	if s.dlGate == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	if err := s.dlGate.deleteKey(r.PathValue("id")); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, s.certAccessStatus())
}

func (s *Server) handleDownloadStats(w http.ResponseWriter, r *http.Request) {
	if s.dlGate == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}
	st := s.dlGate.status()
	sum := s.dlGate.stats(limit)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "statsEnabled": st.StatsEnabled,
		"total": sum.Total, "byEvent": sum.ByEvent, "byFile": sum.ByFile, "byKey": sum.ByKey, "recent": sum.Recent,
	})
}

// handleExportDownloadStats streams the full download statistics as a CSV
// file (UTF-8 with BOM so Excel opens Chinese text correctly).
func (s *Server) handleExportDownloadStats(w http.ResponseWriter, _ *http.Request) {
	if s.dlGate == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	rows := s.dlGate.allStats()
	labels := map[string]string{
		"verify_ok": "口令校验成功", "verify_fail": "口令校验失败",
		"download": "文件下载", "denied": "下载被拒",
	}
	name := "download-stats-" + time.Now().Format("20060102-150405") + ".csv"
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("\xEF\xBB\xBF"))
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"时间", "事件", "下载密码 / 公司", "文件", "备注"})
	for _, it := range rows {
		ev := labels[it.Event]
		if ev == "" {
			ev = it.Event
		}
		_ = cw.Write([]string{csvSafeCell(it.Time), csvSafeCell(ev), csvSafeCell(it.Key), csvSafeCell(it.File), csvSafeCell(it.Note)})
	}
	cw.Flush()
}

func (s *Server) handleClearDownloadStats(w http.ResponseWriter, _ *http.Request) {
	if s.dlGate == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	if err := s.dlGate.clearStats(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "清空失败：" + err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

type verifyDownloadRequest struct {
	Password string `json:"password"`
}

// Public certificate download status: whether downloads are open and who to
// contact when they are closed.
func (s *Server) handlePublicCertAccess(w http.ResponseWriter, _ *http.Request) {
	if s.dlGate == nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "downloadEnabled": false})
		return
	}
	st := s.dlGate.status()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "downloadEnabled": st.DownloadEnabled,
		"contactEmail": st.ContactEmail, "contactPhone": st.ContactPhone,
		"keyCount": st.KeyCount,
	})
}

// handleDownloadVerify checks a candidate password against all active named
// keys (public endpoint, rate limited) and sets a short-lived HttpOnly grant
// cookie bound to that key.
func (s *Server) handleDownloadVerify(w http.ResponseWriter, r *http.Request) {
	if s.dlGate == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	ip := s.clientIP(r)
	if !s.dlLimiter.Allow(ip) {
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"ok": false, "error": "尝试次数过多，请稍后再试"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	var req verifyDownloadRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式不正确"})
		return
	}
	st := s.dlGate.status()
	if !st.DownloadEnabled {
		s.dlGate.recordKey("(口令校验)", "denied", "", "下载已关闭")
		writeJSON(w, http.StatusForbidden, map[string]any{
			"ok": false, "error": "下载已关闭，如需下载请联系管理人",
			"contactEmail": st.ContactEmail, "contactPhone": st.ContactPhone,
		})
		return
	}
	key, msg := s.dlGate.matchKey(strings.TrimSpace(req.Password))
	if msg != "" {
		s.dlLimiter.Fail(ip)
		s.dlGate.recordKey("(口令校验)", "verify_fail", "", msg)
		status := http.StatusUnauthorized
		if strings.Contains(msg, "尚未设置") || strings.Contains(msg, "已过期") {
			status = http.StatusBadRequest
		}
		writeJSON(w, status, map[string]any{"ok": false, "error": msg})
		return
	}
	s.dlLimiter.Reset(ip)
	s.dlGate.recordKey("(口令校验)", "verify_ok", key.Name, "")
	exp := time.Now().Add(downloadCookieTTL)
	if pe := key.ExpiresAt; pe != "" {
		if t, err := time.Parse(time.RFC3339, pe); err == nil && t.Before(exp) {
			exp = t
		}
	}
	http.SetCookie(w, s.downloadGrantCookie(r, key, exp))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "keyName": key.Name, "expiresAt": exp.Format(time.RFC3339)})
}

func (s *Server) handleDownloadStatus(w http.ResponseWriter, r *http.Request) {
	if s.dlGate == nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "downloadEnabled": false, "authorized": false})
		return
	}
	st := s.dlGate.status()
	key, authorized := s.downloadGrant(r)
	name := ""
	if authorized {
		name = key.Name
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "downloadEnabled": st.DownloadEnabled, "authorized": authorized,
		"keyName": name, "contactEmail": st.ContactEmail, "contactPhone": st.ContactPhone,
	})
}
