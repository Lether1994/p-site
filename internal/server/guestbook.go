package server

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	guestbookFileName     = "guestbook.json"
	maxGuestbookItems     = 2000
	maxGBNick             = 20
	maxGBContent          = 500
	maxGBReply            = 500
	maxGBIntro            = 200
	maxGBLinks            = 3
	gbPostCooldown        = 30 * time.Second
	gbHourlyMax           = 10
	gbChallengeTTL        = 10 * time.Minute
	gbMaxPendingChallenge = 500
)

// GuestbookSettings are the site-level switches for the guestbook module.
type GuestbookSettings struct {
	Enabled         bool   `json:"enabled"`
	RequireApproval bool   `json:"requireApproval"`
	Intro           string `json:"intro,omitempty"`
}

// GuestbookItem is one guestbook message (admin full view; public view strips
// Status and IPHash).
type GuestbookItem struct {
	ID        string `json:"id"`
	Nick      string `json:"nick"`
	Content   string `json:"content"`
	CreatedAt string `json:"createdAt"`
	IPHash    string `json:"ipHash,omitempty"`
	Status    string `json:"status"` // approved | pending | hidden
	Reply     string `json:"reply,omitempty"`
	RepliedAt string `json:"repliedAt,omitempty"`
	Pinned    bool   `json:"pinned,omitempty"`
}

// GuestbookPublicItem is what the public page receives.
type GuestbookPublicItem struct {
	ID        string `json:"id"`
	Nick      string `json:"nick"`
	Content   string `json:"content"`
	CreatedAt string `json:"createdAt"`
	Reply     string `json:"reply,omitempty"`
	RepliedAt string `json:"repliedAt,omitempty"`
	Pinned    bool   `json:"pinned,omitempty"`
}

// GuestbookCounts summarizes vistor messages for the admin panel.
type GuestbookCounts struct {
	Total    int `json:"total"`
	Pending  int `json:"pending"`
	Approved int `json:"approved"`
	Hidden   int `json:"hidden"`
}

// GuestbookAdminView is the admin GET payload.
type GuestbookAdminView struct {
	Saved    bool              `json:"saved"`
	Settings GuestbookSettings `json:"settings"`
	Items    []GuestbookItem   `json:"items"`
	Counts   GuestbookCounts   `json:"counts"`
}

// GuestbookState is the document stored in data/guestbook.json.
type GuestbookState struct {
	Settings GuestbookSettings `json:"settings"`
	Items    []GuestbookItem   `json:"items"`
}

type gbChallenge struct {
	answer  int
	expires time.Time
}

type guestbookStore struct {
	mu    sync.Mutex
	dir   string
	path  string
	st    GuestbookState
	exist bool
	sec   []byte
	now   func() time.Time

	auxMu      sync.Mutex
	challenges map[string]gbChallenge
	lastPost   map[string]time.Time
	hourPosts  map[string][]time.Time
}

func defaultGuestbookSettings() GuestbookSettings {
	return GuestbookSettings{Enabled: true, RequireApproval: true, Intro: "欢迎留言交流，留下想说的话～"}
}

func newGuestbookStore(dataDir string, secret []byte) *guestbookStore {
	g := &guestbookStore{
		dir:        dataDir,
		path:       filepath.Join(dataDir, guestbookFileName),
		st:         GuestbookState{Settings: defaultGuestbookSettings(), Items: []GuestbookItem{}},
		sec:        append([]byte(nil), secret...),
		now:        time.Now,
		challenges: map[string]gbChallenge{},
		lastPost:   map[string]time.Time{},
		hourPosts:  map[string][]time.Time{},
	}
	if len(g.sec) == 0 {
		g.sec = []byte("p-site-guestbook")
	}
	if b, err := os.ReadFile(g.path); err == nil {
		var st GuestbookState
		if json.Unmarshal(b, &st) == nil {
			g.st = normalizeGuestbook(st)
			g.exist = true
		}
	}
	return g
}

func gbRandHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return strings.Repeat("0", n*2)
	}
	return hex.EncodeToString(b)
}

func cleanGBText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	var b strings.Builder
	lastNL := false
	for _, r := range s {
		if r == '\n' {
			if lastNL {
				continue
			}
			lastNL = true
			b.WriteRune(r)
			continue
		}
		lastNL = false
		if r == '\t' {
			b.WriteRune(' ')
			continue
		}
		if unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

func normalizeGuestbook(in GuestbookState) GuestbookState {
	out := GuestbookState{Items: []GuestbookItem{}}
	out.Settings = in.Settings
	out.Settings.Intro = clipRunes(strings.TrimSpace(in.Settings.Intro), maxGBIntro)
	if out.Settings.Intro == "" {
		out.Settings.Intro = defaultGuestbookSettings().Intro
	}
	seen := map[string]bool{}
	for _, it := range in.Items {
		it.ID = strings.TrimSpace(it.ID)
		if it.ID == "" || seen[it.ID] {
			it.ID = "gb-" + gbRandHex(5)
		}
		for seen[it.ID] {
			it.ID = "gb-" + gbRandHex(5)
		}
		seen[it.ID] = true
		it.Nick = clipRunes(cleanGBText(it.Nick), maxGBNick)
		if it.Nick == "" {
			it.Nick = "匿名"
		}
		it.Content = clipRunes(cleanGBText(it.Content), maxGBContent)
		if it.Content == "" {
			continue
		}
		it.Reply = clipRunes(cleanGBText(it.Reply), maxGBReply)
		it.CreatedAt = normKBTime(it.CreatedAt)
		if it.CreatedAt == "" {
			it.CreatedAt = time.Now().Format(time.RFC3339)
		}
		it.RepliedAt = normKBTime(it.RepliedAt)
		switch it.Status {
		case "pending", "hidden", "approved":
		default:
			it.Status = "approved"
		}
		out.Items = append(out.Items, it)
	}
	if len(out.Items) > maxGuestbookItems {
		out.Items = out.Items[len(out.Items)-maxGuestbookItems:]
	}
	return out
}

func sortGBItems(items []GuestbookItem) {
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Pinned != items[j].Pinned {
			return items[i].Pinned
		}
		if items[i].CreatedAt != items[j].CreatedAt {
			return items[i].CreatedAt > items[j].CreatedAt
		}
		return items[i].ID > items[j].ID
	})
}

func (g *guestbookStore) persistLocked() error {
	if err := os.MkdirAll(g.dir, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(g.st, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFileAtomic(g.path, b, 0o600); err != nil {
		return err
	}
	g.exist = true
	return nil
}

func (g *guestbookStore) hashIP(ip string) string {
	if ip == "" {
		return ""
	}
	h := sha256.New()
	h.Write(g.sec)
	h.Write([]byte("|guestbook|"))
	h.Write([]byte(ip))
	return hex.EncodeToString(h.Sum(nil))[:12]
}

func (g *guestbookStore) countLocked() GuestbookCounts {
	c := GuestbookCounts{Total: len(g.st.Items)}
	for _, it := range g.st.Items {
		switch it.Status {
		case "pending":
			c.Pending++
		case "hidden":
			c.Hidden++
		default:
			c.Approved++
		}
	}
	return c
}

func (g *guestbookStore) adminView() GuestbookAdminView {
	g.mu.Lock()
	defer g.mu.Unlock()
	items := append([]GuestbookItem(nil), g.st.Items...)
	sortGBItems(items)
	return GuestbookAdminView{Saved: g.exist, Settings: g.st.Settings, Items: items, Counts: g.countLocked()}
}

// publicView returns settings + approved public items.
func (g *guestbookStore) publicView() (GuestbookSettings, []GuestbookPublicItem) {
	g.mu.Lock()
	defer g.mu.Unlock()
	set := g.st.Settings
	set.RequireApproval = false // not needed by the public page
	items := []GuestbookItem{}
	for _, it := range g.st.Items {
		if it.Status == "approved" {
			items = append(items, it)
		}
	}
	sortGBItems(items)
	out := make([]GuestbookPublicItem, 0, len(items))
	for _, it := range items {
		out = append(out, GuestbookPublicItem{
			ID: it.ID, Nick: it.Nick, Content: it.Content, CreatedAt: it.CreatedAt,
			Reply: it.Reply, RepliedAt: it.RepliedAt, Pinned: it.Pinned,
		})
	}
	return set, out
}

func (g *guestbookStore) issueChallenge() (string, int, int) {
	a := gbRandInt(1, 9)
	b := gbRandInt(1, 9)
	id := "gbc-" + gbRandHex(6)
	now := g.now()
	g.auxMu.Lock()
	defer g.auxMu.Unlock()
	for k, v := range g.challenges {
		if now.After(v.expires) {
			delete(g.challenges, k)
		}
	}
	if len(g.challenges) >= gbMaxPendingChallenge {
		g.challenges = map[string]gbChallenge{}
	}
	g.challenges[id] = gbChallenge{answer: a + b, expires: now.Add(gbChallengeTTL)}
	return id, a, b
}

func gbRandInt(min, max int) int {
	n := int64(max - min + 1)
	if n <= 0 {
		return min
	}
	v, err := rand.Int(rand.Reader, big.NewInt(n))
	if err != nil {
		return min
	}
	return min + int(v.Int64())
}

// verifyChallenge consumes the challenge id (single use).
func (g *guestbookStore) verifyChallenge(id string, answer int) bool {
	id = strings.TrimSpace(id)
	if id == "" {
		return false
	}
	g.auxMu.Lock()
	defer g.auxMu.Unlock()
	ch, ok := g.challenges[id]
	delete(g.challenges, id)
	if !ok {
		return false
	}
	if g.now().After(ch.expires) {
		return false
	}
	return ch.answer == answer
}

// rateCheck verifies per-IP cooldown and hourly quota; markPost records a
// successful submission afterwards.
func (g *guestbookStore) rateCheck(ip string) (bool, string) {
	if ip == "" {
		ip = "unknown"
	}
	now := g.now()
	g.auxMu.Lock()
	defer g.auxMu.Unlock()
	if t, ok := g.lastPost[ip]; ok {
		if d := now.Sub(t); d >= 0 && d < gbPostCooldown {
			sec := int((gbPostCooldown - d).Seconds()) + 1
			return false, fmt.Sprintf("提交太频繁，请 %d 秒后再试", sec)
		}
	}
	arr := g.hourPosts[ip]
	kept := arr[:0]
	for _, t := range arr {
		if now.Sub(t) < time.Hour {
			kept = append(kept, t)
		}
	}
	if len(kept) >= gbHourlyMax {
		g.hourPosts[ip] = kept
		return false, "本小时留言次数已达上限，请稍后再试"
	}
	if len(kept) == 0 {
		delete(g.hourPosts, ip)
	} else {
		g.hourPosts[ip] = kept
	}
	return true, ""
}

func (g *guestbookStore) markPost(ip string) {
	if ip == "" {
		ip = "unknown"
	}
	now := g.now()
	g.auxMu.Lock()
	defer g.auxMu.Unlock()
	g.lastPost[ip] = now
	g.hourPosts[ip] = append(g.hourPosts[ip], now)
	if len(g.lastPost) > 2000 {
		for k, t := range g.lastPost {
			if now.Sub(t) > time.Hour {
				delete(g.lastPost, k)
			}
		}
	}
}

var gbLinkRe = regexp.MustCompile(`(?i)(https?://|www\.)`)

func gbLinkCount(s string) int {
	return len(gbLinkRe.FindAllStringIndex(s, -1))
}

func validateGBNick(nick string) (string, error) {
	nick = cleanGBText(nick)
	if utf8.RuneCountInString(nick) < 1 {
		return "", errors.New("请填写昵称")
	}
	if strings.Contains(nick, "\n") {
		return "", errors.New("昵称不能包含换行")
	}
	if utf8.RuneCountInString(nick) > maxGBNick {
		return "", fmt.Errorf("昵称不能超过 %d 个字", maxGBNick)
	}
	return nick, nil
}

func validateGBContent(content string) (string, error) {
	content = cleanGBText(content)
	n := utf8.RuneCountInString(content)
	if n < 1 {
		return "", errors.New("请填写留言内容")
	}
	if n > maxGBContent {
		return "", fmt.Errorf("留言内容不能超过 %d 个字", maxGBContent)
	}
	if gbLinkCount(content) > maxGBLinks {
		return "", errors.New("留言中链接过多，请精简后再提交")
	}
	return content, nil
}

// addItem stores a new visitor message, returning it plus whether it is
// pending moderation.
func (g *guestbookStore) addItem(ip, nick, content string) (GuestbookItem, bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.st.Items) >= maxGuestbookItems {
		idx := -1
		for i, it := range g.st.Items {
			if it.Pinned {
				continue
			}
			if idx == -1 || it.CreatedAt < g.st.Items[idx].CreatedAt {
				idx = i
			}
		}
		if idx < 0 {
			return GuestbookItem{}, false, errors.New("留言数量已达上限，请稍后再试")
		}
		g.st.Items = append(g.st.Items[:idx], g.st.Items[idx+1:]...)
	}
	status := "approved"
	pending := false
	if g.st.Settings.RequireApproval {
		status = "pending"
		pending = true
	}
	it := GuestbookItem{
		ID: "gb-" + gbRandHex(5), Nick: nick, Content: content,
		CreatedAt: g.now().Format(time.RFC3339), IPHash: g.hashIP(ip), Status: status,
	}
	g.st.Items = append(g.st.Items, it)
	if err := g.persistLocked(); err != nil {
		g.st.Items = g.st.Items[:len(g.st.Items)-1]
		return GuestbookItem{}, false, err
	}
	return it, pending, nil
}

// updateSettings applies any non-nil settings fields.
func (g *guestbookStore) updateSettings(enabled, requireApproval *bool, intro *string) (GuestbookAdminView, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if enabled != nil {
		g.st.Settings.Enabled = *enabled
	}
	if requireApproval != nil {
		g.st.Settings.RequireApproval = *requireApproval
	}
	if intro != nil {
		in := clipRunes(strings.TrimSpace(*intro), maxGBIntro)
		if in == "" {
			in = defaultGuestbookSettings().Intro
		}
		g.st.Settings.Intro = in
	}
	if err := g.persistLocked(); err != nil {
		return GuestbookAdminView{}, err
	}
	return g.adminViewLocked(), nil
}

type gbItemPatch struct {
	Status *string `json:"status"`
	Reply  *string `json:"reply"`
	Pinned *bool   `json:"pinned"`
}

func (g *guestbookStore) updateItem(id string, p gbItemPatch) (GuestbookAdminView, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	idx := -1
	for i := range g.st.Items {
		if g.st.Items[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return GuestbookAdminView{}, errors.New("留言不存在")
	}
	it := &g.st.Items[idx]
	if p.Status != nil {
		switch *p.Status {
		case "approved", "pending", "hidden":
			it.Status = *p.Status
		default:
			return GuestbookAdminView{}, errors.New("状态不正确")
		}
	}
	if p.Reply != nil {
		rep := clipRunes(cleanGBText(*p.Reply), maxGBReply)
		if rep != it.Reply {
			it.Reply = rep
			if rep != "" {
				it.RepliedAt = g.now().Format(time.RFC3339)
			} else {
				it.RepliedAt = ""
			}
		}
	}
	if p.Pinned != nil {
		it.Pinned = *p.Pinned
	}
	if err := g.persistLocked(); err != nil {
		return GuestbookAdminView{}, err
	}
	return g.adminViewLocked(), nil
}

func (g *guestbookStore) deleteItem(id string) (GuestbookAdminView, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	idx := -1
	for i := range g.st.Items {
		if g.st.Items[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return GuestbookAdminView{}, errors.New("留言不存在")
	}
	g.st.Items = append(g.st.Items[:idx], g.st.Items[idx+1:]...)
	if err := g.persistLocked(); err != nil {
		return GuestbookAdminView{}, err
	}
	return g.adminViewLocked(), nil
}

func (g *guestbookStore) approvePending() (GuestbookAdminView, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	changed := false
	for i := range g.st.Items {
		if g.st.Items[i].Status == "pending" {
			g.st.Items[i].Status = "approved"
			changed = true
		}
	}
	if !changed {
		return g.adminViewLocked(), nil
	}
	if err := g.persistLocked(); err != nil {
		return GuestbookAdminView{}, err
	}
	return g.adminViewLocked(), nil
}

// allItems returns every item sorted for display/export.
func (g *guestbookStore) allItems() []GuestbookItem {
	g.mu.Lock()
	defer g.mu.Unlock()
	items := append([]GuestbookItem(nil), g.st.Items...)
	sortGBItems(items)
	return items
}

func (g *guestbookStore) adminViewLocked() GuestbookAdminView {
	items := append([]GuestbookItem(nil), g.st.Items...)
	sortGBItems(items)
	return GuestbookAdminView{Saved: g.exist, Settings: g.st.Settings, Items: items, Counts: g.countLocked()}
}
