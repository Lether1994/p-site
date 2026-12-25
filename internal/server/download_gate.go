package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Lether1994/p-site/internal/auth"
)

const (
	downloadCookieName    = "dl_auth"
	downloadCookieTTL     = 2 * time.Hour // short-lived grant; bounded by key expiry too
	maxDownloadStatLines  = 2000
	keepDownloadStatLines = 1500
	maxDownloadKeys       = 30
)

// downloadGate stores certificate download settings: a global download switch,
// manager contact info, multiple named download passwords (one per company),
// and privacy-friendly download statistics. Only PBKDF2 hashes are stored.
type downloadGate struct {
	mu           sync.Mutex
	dir          string
	statePath    string
	statsPath    string
	st           downloadState
	now          func() time.Time
	lastDownload map[string]time.Time // file+key -> last logged download time (burst dedupe)
}

type downloadKey struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Hash      string `json:"hash"`
	ExpiresAt string `json:"expiresAt,omitempty"` // empty = never expires
	UpdatedAt string `json:"updatedAt"`
	CreatedAt string `json:"createdAt"`
}

type downloadState struct {
	DownloadEnabled bool          `json:"downloadEnabled"`
	ContactEmail    string        `json:"contactEmail,omitempty"`
	ContactPhone    string        `json:"contactPhone,omitempty"`
	StatsEnabled    bool          `json:"statsEnabled"`
	Keys            []downloadKey `json:"keys,omitempty"`
}

// legacyDownloadState is the v1 single-password file format, migrated on load.
type legacyDownloadState struct {
	Enabled      bool   `json:"enabled"`
	Hash         string `json:"hash,omitempty"`
	ExpiresAt    string `json:"expiresAt,omitempty"`
	UpdatedAt    string `json:"updatedAt,omitempty"`
	StatsEnabled bool   `json:"statsEnabled"`
}

type downloadKeyView struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	ExpiresAt string `json:"expiresAt,omitempty"`
	UpdatedAt string `json:"updatedAt"`
	CreatedAt string `json:"createdAt"`
	Expired   bool   `json:"expired"`
	Active    bool   `json:"active"`
}

type downloadStatus struct {
	DownloadEnabled bool              `json:"downloadEnabled"`
	ContactEmail    string            `json:"contactEmail,omitempty"`
	ContactPhone    string            `json:"contactPhone,omitempty"`
	StatsEnabled    bool              `json:"statsEnabled"`
	Keys            []downloadKeyView `json:"keys"`
	KeyCount        int               `json:"keyCount"`
}

type downloadStat struct {
	Time  string `json:"time"`
	File  string `json:"file"`
	Event string `json:"event"` // verify_ok | verify_fail | download | denied
	Key   string `json:"key,omitempty"`
	Note  string `json:"note,omitempty"`
}

func newDownloadGate(dataDir string) *downloadGate {
	s := &downloadGate{
		dir:       dataDir,
		statePath: filepath.Join(dataDir, "download-access.json"),
		statsPath: filepath.Join(dataDir, "stats", "downloads.jsonl"),
		now:       time.Now,
		st:        downloadState{DownloadEnabled: false},
	}
	b, err := os.ReadFile(s.statePath)
	if err != nil {
		return s
	}
	if json.Unmarshal(b, &s.st) != nil {
		return s
	}
	if len(s.st.Keys) == 0 {
		var legacy legacyDownloadState
		if json.Unmarshal(b, &legacy) == nil && legacy.Hash != "" {
			now := s.clock().Format(time.RFC3339)
			s.st.Keys = []downloadKey{{
				ID: "dk" + strconv.FormatInt(s.clock().UnixNano(), 36), Name: "默认下载密码",
				Hash: legacy.Hash, ExpiresAt: legacy.ExpiresAt, CreatedAt: now, UpdatedAt: now,
			}}
			s.st.StatsEnabled = legacy.StatsEnabled
			_ = s.persistLocked()
		}
	}
	return s
}

func (g *downloadGate) clock() time.Time {
	if g != nil && g.now != nil {
		return g.now()
	}
	return time.Now()
}

func (g *downloadGate) persistLocked() error {
	b, err := json.MarshalIndent(g.st, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return writeFileAtomic(g.statePath, b, 0o600)
}

func keyExpired(k downloadKey, now time.Time) bool {
	if k.ExpiresAt == "" {
		return false
	}
	t, err := time.Parse(time.RFC3339, k.ExpiresAt)
	return err != nil || !t.After(now)
}

func (g *downloadGate) keyViewLocked(k downloadKey) downloadKeyView {
	exp := keyExpired(k, g.clock())
	return downloadKeyView{
		ID: k.ID, Name: k.Name, ExpiresAt: k.ExpiresAt, UpdatedAt: k.UpdatedAt, CreatedAt: k.CreatedAt,
		Expired: exp, Active: !exp,
	}
}

func (g *downloadGate) status() downloadStatus {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.statusLocked()
}

func (g *downloadGate) statusLocked() downloadStatus {
	out := downloadStatus{
		DownloadEnabled: g.st.DownloadEnabled, ContactEmail: g.st.ContactEmail, ContactPhone: g.st.ContactPhone,
		StatsEnabled: g.st.StatsEnabled, Keys: []downloadKeyView{},
	}
	for _, k := range g.st.Keys {
		out.Keys = append(out.Keys, g.keyViewLocked(k))
	}
	out.KeyCount = len(out.Keys)
	return out
}

func (g *downloadGate) createKey(name, password string, ttl time.Duration) (downloadKey, error) {
	name = strings.TrimSpace(name)
	if n := utf8.RuneCountInString(name); n == 0 || n > 30 {
		return downloadKey{}, errors.New("名称不能为空，且不超过 30 字（例如公司名）")
	}
	if n := utf8.RuneCountInString(password); n < 4 || n > 64 {
		return downloadKey{}, errors.New("下载密码长度需为 4–64 位")
	}
	// Passwords must be unique so download stats always attribute a download to
	// exactly one named key. (Check against all keys, including expired ones;
	// delete the old key first if you want to reuse its password.)
	g.mu.Lock()
	existing := append([]downloadKey(nil), g.st.Keys...)
	g.mu.Unlock()
	for _, k := range existing {
		if auth.VerifyPassword(k.Hash, password) {
			return downloadKey{}, fmt.Errorf("该密码已被下载密码「%s」使用，请换一个密码，或先删除旧口令", k.Name)
		}
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return downloadKey{}, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.st.Keys) >= maxDownloadKeys {
		return downloadKey{}, fmt.Errorf("下载密码最多 %d 个", maxDownloadKeys)
	}
	now := g.clock()
	k := downloadKey{
		ID: "dk" + strconv.FormatInt(now.UnixNano(), 36), Name: name, Hash: hash,
		CreatedAt: now.Format(time.RFC3339), UpdatedAt: now.Format(time.RFC3339),
	}
	if ttl > 0 {
		k.ExpiresAt = now.Add(ttl).Format(time.RFC3339)
	}
	g.st.Keys = append(g.st.Keys, k)
	if err := g.persistLocked(); err != nil {
		return downloadKey{}, err
	}
	return k, nil
}

// updateKey renames a key, optionally changes its password and resets its TTL.
func (g *downloadGate) updateKey(id string, name *string, password *string, ttl *time.Duration) (downloadKey, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for i := range g.st.Keys {
		if g.st.Keys[i].ID != id {
			continue
		}
		k := &g.st.Keys[i]
		if name != nil {
			n := strings.TrimSpace(*name)
			if cnt := utf8.RuneCountInString(n); cnt == 0 || cnt > 30 {
				return downloadKey{}, errors.New("名称不能为空，且不超过 30 字")
			}
			k.Name = n
		}
		if password != nil {
			if cnt := utf8.RuneCountInString(*password); cnt < 4 || cnt > 64 {
				return downloadKey{}, errors.New("下载密码长度需为 4–64 位")
			}
			h, err := auth.HashPassword(*password)
			if err != nil {
				return downloadKey{}, err
			}
			k.Hash = h
			k.UpdatedAt = g.clock().Format(time.RFC3339)
			k.ExpiresAt = ""
			if ttl != nil && *ttl > 0 {
				k.ExpiresAt = g.clock().Add(*ttl).Format(time.RFC3339)
			}
		} else if ttl != nil {
			k.ExpiresAt = ""
			if *ttl > 0 {
				k.ExpiresAt = g.clock().Add(*ttl).Format(time.RFC3339)
			}
			k.UpdatedAt = g.clock().Format(time.RFC3339)
		}
		if err := g.persistLocked(); err != nil {
			return downloadKey{}, err
		}
		return *k, nil
	}
	return downloadKey{}, errors.New("下载密码不存在")
}

func (g *downloadGate) deleteKey(id string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	for i, k := range g.st.Keys {
		if k.ID == id {
			g.st.Keys = append(g.st.Keys[:i], g.st.Keys[i+1:]...)
			return g.persistLocked()
		}
	}
	return errors.New("下载密码不存在")
}

type certAccessUpdate struct {
	DownloadEnabled *bool   `json:"downloadEnabled"`
	ContactEmail    *string `json:"contactEmail"`
	ContactPhone    *string `json:"contactPhone"`
	StatsEnabled    *bool   `json:"statsEnabled"`
}

func (g *downloadGate) updateSettings(u certAccessUpdate) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if u.DownloadEnabled != nil {
		g.st.DownloadEnabled = *u.DownloadEnabled
	}
	if u.ContactEmail != nil {
		v := strings.TrimSpace(*u.ContactEmail)
		if utf8.RuneCountInString(v) > 120 || (v != "" && (!strings.Contains(v, "@") || strings.ContainsAny(v, " \t\r\n"))) {
			return errors.New("管理人邮箱格式不正确")
		}
		g.st.ContactEmail = v
	}
	if u.ContactPhone != nil {
		v := strings.TrimSpace(*u.ContactPhone)
		if utf8.RuneCountInString(v) > 30 {
			return errors.New("管理人电话不超过 30 个字符")
		}
		g.st.ContactPhone = v
	}
	if u.StatsEnabled != nil {
		g.st.StatsEnabled = *u.StatsEnabled
	}
	return g.persistLocked()
}

// matchKey finds the active key whose password matches.
func (g *downloadGate) matchKey(password string) (downloadKey, string) {
	g.mu.Lock()
	if !g.st.DownloadEnabled {
		g.mu.Unlock()
		return downloadKey{}, "下载已关闭，如需下载请联系管理人"
	}
	now := g.clock()
	keys := append([]downloadKey(nil), g.st.Keys...)
	g.mu.Unlock()
	if len(keys) == 0 {
		return downloadKey{}, "尚未设置下载密码"
	}
	hasActive := false
	for _, k := range keys {
		if keyExpired(k, now) {
			continue
		}
		hasActive = true
		if auth.VerifyPassword(k.Hash, password) {
			return k, ""
		}
	}
	if !hasActive {
		return downloadKey{}, "下载密码已过期，请联系管理人重新获取"
	}
	return downloadKey{}, "下载密码不正确"
}

// ---------- download grant cookie ----------

func signDownloadGrant(secret []byte, keyID string, exp int64, version string) string {
	mac := hmac.New(sha256.New, secret)
	fmt.Fprintf(mac, "dl|%s|%d|%s", keyID, exp, version)
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *Server) downloadGrantCookie(r *http.Request, key downloadKey, exp time.Time) *http.Cookie {
	expUnix := exp.Unix()
	version := key.Hash + "|" + key.UpdatedAt
	sig := signDownloadGrant(s.cfg.SessionSecret, key.ID, expUnix, version)
	return &http.Cookie{
		Name:     downloadCookieName,
		Value:    key.ID + "." + strconv.FormatInt(expUnix, 10) + "." + sig,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPS(r),
		Expires:  exp,
	}
}

// downloadGrant returns the active key authorized by the request cookie, if any.
func (s *Server) downloadGrant(r *http.Request) (downloadKey, bool) {
	if s.dlGate == nil {
		return downloadKey{}, false
	}
	c, err := r.Cookie(downloadCookieName)
	if err != nil {
		return downloadKey{}, false
	}
	parts := strings.Split(c.Value, ".")
	if len(parts) != 3 {
		return downloadKey{}, false
	}
	keyID, expStr, sig := parts[0], parts[1], parts[2]
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || time.Now().Unix() >= exp {
		return downloadKey{}, false
	}
	g := s.dlGate
	g.mu.Lock()
	enabled := g.st.DownloadEnabled
	var key downloadKey
	found := false
	for _, k := range g.st.Keys {
		if k.ID == keyID {
			key, found = k, true
			break
		}
	}
	g.mu.Unlock()
	if !enabled || !found || keyExpired(key, time.Now()) {
		return downloadKey{}, false
	}
	version := key.Hash + "|" + key.UpdatedAt
	want := signDownloadGrant(s.cfg.SessionSecret, key.ID, exp, version)
	if !hmac.Equal([]byte(want), []byte(sig)) {
		return downloadKey{}, false
	}
	return key, true
}

func (s *Server) downloadAuthorized(r *http.Request) bool {
	_, ok := s.downloadGrant(r)
	return ok
}

// ---------- stats ----------

func (g *downloadGate) record(file, event, note string) {
	g.recordKey(file, event, "", note)
}

func (g *downloadGate) recordKey(file, event, keyName, note string) {
	if g == nil {
		return
	}
	g.mu.Lock()
	enabled := g.st.StatsEnabled
	if !enabled {
		g.mu.Unlock()
		return
	}
	now := g.clock()
	if event == "download" {
		// Browsers / download managers can fire several requests for one user
		// download (retries / range requests); coalesce bursts within 10s so
		// one download is recorded once.
		if g.lastDownload == nil {
			g.lastDownload = map[string]time.Time{}
		}
		dk := file + "\x00" + keyName
		if t, ok := g.lastDownload[dk]; ok && now.Sub(t) < 10*time.Second {
			g.mu.Unlock()
			return
		}
		g.lastDownload[dk] = now
	}
	line, err := json.Marshal(downloadStat{Time: now.Format(time.RFC3339), File: file, Event: event, Key: keyName, Note: note})
	if err != nil {
		g.mu.Unlock()
		return
	}
	statsPath := g.statsPath
	g.mu.Unlock()

	_ = os.MkdirAll(filepath.Dir(statsPath), 0o700)
	f, err := os.OpenFile(statsPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	_, _ = f.Write(append(line, '\n'))
	_ = f.Close()
	g.trimStats(statsPath)
}

func (g *downloadGate) trimStats(statsPath string) {
	b, err := os.ReadFile(statsPath)
	if err != nil {
		return
	}
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(lines) <= maxDownloadStatLines {
		return
	}
	lines = lines[len(lines)-keepDownloadStatLines:]
	_ = writeFileAtomic(statsPath, []byte(strings.Join(lines, "\n")+"\n"), 0o600)
}

type downloadStatsSummary struct {
	Total   int            `json:"total"`
	ByEvent map[string]int `json:"byEvent"`
	ByFile  map[string]int `json:"byFile"`
	ByKey   map[string]int `json:"byKey"`
	Recent  []downloadStat `json:"recent"`
}

// dedupeDownloadStats collapses same-file/same-key "download" rows that are
// within 10 seconds of the previous kept one (historical bursts and browser
// retries), leaving other events untouched.
func dedupeDownloadStats(rows []downloadStat) []downloadStat {
	out := make([]downloadStat, 0, len(rows))
	last := map[string]time.Time{}
	for _, it := range rows {
		if it.Event == "download" {
			if t, err := time.Parse(time.RFC3339, it.Time); err == nil {
				k := it.File + "\x00" + it.Key
				if prev, ok := last[k]; ok && t.Sub(prev) < 10*time.Second && !t.Before(prev) {
					continue
				}
				last[k] = t
			}
		}
		out = append(out, it)
	}
	return out
}

func (g *downloadGate) stats(limit int) downloadStatsSummary {
	sum := downloadStatsSummary{ByEvent: map[string]int{}, ByFile: map[string]int{}, ByKey: map[string]int{}, Recent: []downloadStat{}}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if g == nil {
		return sum
	}
	g.mu.Lock()
	statsPath := g.statsPath
	g.mu.Unlock()
	b, err := os.ReadFile(statsPath)
	if err != nil {
		return sum
	}
	parsed := []downloadStat{}
	for _, ln := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if strings.TrimSpace(ln) == "" {
			continue
		}
		var it downloadStat
		if json.Unmarshal([]byte(ln), &it) != nil {
			continue
		}
		parsed = append(parsed, it)
	}
	for _, it := range dedupeDownloadStats(parsed) {
		sum.Total++
		sum.ByEvent[it.Event]++
		if it.File != "" {
			sum.ByFile[it.File]++
		}
		if it.Key != "" {
			sum.ByKey[it.Key]++
		}
		sum.Recent = append(sum.Recent, it)
	}
	for i, j := 0, len(sum.Recent)-1; i < j; i, j = i+1, j-1 {
		sum.Recent[i], sum.Recent[j] = sum.Recent[j], sum.Recent[i]
	}
	if len(sum.Recent) > limit {
		sum.Recent = sum.Recent[:limit]
	}
	return sum
}

// allStats returns every stored stat entry in chronological order (oldest
// first) for CSV export.
func (g *downloadGate) allStats() []downloadStat {
	out := []downloadStat{}
	if g == nil {
		return out
	}
	g.mu.Lock()
	statsPath := g.statsPath
	g.mu.Unlock()
	b, err := os.ReadFile(statsPath)
	if err != nil {
		return out
	}
	rows := []downloadStat{}
	for _, ln := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		ln = strings.TrimSpace(ln)
		if ln == "" {
			continue
		}
		var it downloadStat
		if json.Unmarshal([]byte(ln), &it) == nil {
			rows = append(rows, it)
		}
	}
	return dedupeDownloadStats(rows)
}

func (g *downloadGate) clearStats() error {
	if g == nil {
		return nil
	}
	err := os.Remove(g.statsPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
